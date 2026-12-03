// collection_test.go 验证调度入口、积压采样和统计窗口的写入边界。
package tracker

import (
	"context"
	"testing"
	"time"

	"bili-history-tracker/backend/internal/source"
	"bili-history-tracker/backend/internal/storage"
)

type collectionQuerier struct{ fakeQuerier }

func (q *collectionQuerier) GetVideo(ctx context.Context, platform, id string) (source.Video, error) {
	if id == "failed" {
		return source.Video{}, &source.Error{Kind: source.UpstreamFailure}
	}
	return q.fakeQuerier.GetVideo(ctx, platform, id)
}

func TestScheduledCollectionCountsExecutedTargets(t *testing.T) {
	trk, store, log := newTestTracker(t)
	trk.queries = &collectionQuerier{}
	ctx := context.Background()
	due := time.Now().Add(-time.Hour)
	for _, id := range []string{"success", "failed", "busy"} {
		if err := store.AddTarget(ctx, "bilibili", "video", id, 3*time.Hour, due); err != nil {
			t.Fatal(err)
		}
	}
	if err := trk.beginTarget("video", "busy", false); err != nil {
		t.Fatal(err)
	}
	backlog, err := store.DueVideoBacklog(ctx, "bilibili", time.Now(), trk.runningVideoIDs())
	if err != nil || backlog.Count != 2 || backlog.OldestDue == nil || *backlog.OldestDue != due.UnixMilli() {
		t.Fatalf("initial backlog = %+v, err=%v", backlog, err)
	}

	c, err := trk.SchedulerControl()
	if err != nil {
		t.Fatal(err)
	}
	scheduler := NewScheduler(trk, store, log)
	targets, err := store.DueTargets(ctx, time.Now(), 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if trk.beginTarget(target.TargetType, target.TargetID, false) == nil {
			scheduler.execute(ctx, target, c)
		}
	}
	trk.endTarget("video", "busy")
	trk.RunNow(storage.Target{Platform: "bilibili", TargetType: "video", TargetID: "manual"})
	trk.Wait()
	var success, failure int64
	for _, point := range trk.CollectionActivity().Live().Points {
		success += point.Success
		failure += point.Failure
	}
	if success != 1 || failure != 1 {
		t.Fatalf("completed scheduled results = %d/%d, want 1/1", success, failure)
	}
}

func TestCollectionClosesWindowsAndRetries(t *testing.T) {
	trk, store, _ := newTestTracker(t)
	a := trk.CollectionActivity()
	start := time.Now().Truncate(collectionSpan).Add(-collectionSpan)
	a.started = start.Add(time.Minute)
	older := start.Add(2 * time.Minute)
	newer := start.Add(29*time.Minute + 30*time.Second)
	a.observe(older, &storage.VideoBacklog{At: older.UnixMilli(), Count: 8})
	a.observe(newer, &storage.VideoBacklog{At: newer.UnixMilli(), Count: 0})
	ctx := context.Background()
	read := func() []storage.CollectionWindow {
		t.Helper()
		rows, err := store.CollectionHistory(ctx, "bilibili", start.UnixMilli(), start.Add(2*collectionSpan).UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if err := a.flush(ctx, newer, false); err != nil || len(read()) != 0 {
		t.Fatalf("open window was written, err=%v", err)
	}
	end := start.Add(collectionSpan)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := a.flush(canceled, end, false); err == nil || len(read()) != 0 {
		t.Fatalf("canceled write modified the DB, err=%v", err)
	}
	if err := a.flush(ctx, end, false); err != nil {
		t.Fatal(err)
	}
	rows := read()
	if len(rows) != 1 || rows[0].ObservedMS != (29*time.Minute).Milliseconds() ||
		rows[0].Backlog == nil || *rows[0].Backlog != 0 || rows[0].Peak == nil || *rows[0].Peak != 8 {
		t.Fatalf("closed window = %+v", rows)
	}
	a.observe(end, nil)
	if err := a.flush(ctx, end.Add(time.Minute), true); err != nil {
		t.Fatal(err)
	}
	rows = read()
	if len(rows) != 2 || rows[1].ObservedMS != time.Minute.Milliseconds() || rows[1].Backlog != nil {
		t.Fatalf("shutdown window = %+v", rows)
	}
}
