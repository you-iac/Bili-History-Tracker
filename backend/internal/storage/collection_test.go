// collection_test.go 验证历史窗口去重、跨重启合并和积压查询的范围。
package storage

import (
	"context"
	"testing"
	"time"
)

func TestCollectionWindowMerge(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	at := time.Now().Truncate(30 * time.Minute).UnixMilli()
	older, later := at+10000, at+60000
	first, second := int64(8), int64(2)
	windows := []struct {
		id string
		w  CollectionWindow
	}{
		{"a", CollectionWindow{StartAt: at, Success: 4, SuccessDurationMS: 400, ObservedMS: 100000, Backlog: &first, Peak: &first, SampledAt: &older}},
		{"b", CollectionWindow{StartAt: at, Failure: 3, ObservedMS: 200000, Backlog: &second, Peak: &second, SampledAt: &later}},
		{"b", CollectionWindow{StartAt: at, Failure: 3, ObservedMS: 200000, Backlog: &second, Peak: &second, SampledAt: &later}},
		{"c", CollectionWindow{StartAt: at, Success: 2, SuccessDurationMS: 200, ObservedMS: 60000}},
	}
	for _, window := range windows {
		if err := store.SaveCollectionWindow(ctx, "bilibili", window.id, window.w); err != nil {
			t.Fatal(err)
		}
	}
	history, err := store.CollectionHistory(ctx, "bilibili", at, at+1800000)
	if err != nil || len(history) != 1 {
		t.Fatalf("history = %+v, err=%v", history, err)
	}
	w := history[0]
	if w.Success != 6 || w.SuccessDurationMS != 600 || w.Failure != 3 || w.ObservedMS != 360000 ||
		w.Backlog == nil || *w.Backlog != 2 || w.Peak == nil || *w.Peak != 8 {
		t.Fatalf("merged window = %+v", w)
	}
}

func TestDueVideoBacklogScope(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now()
	old := now.Add(-2 * time.Hour)
	if _, err := store.DB().Exec(`INSERT INTO tracking_targets
	(platform,target_type,target_id,interval_seconds,next_run_at,created_at,enabled) VALUES
	('bilibili','video','running',10800,?,1,1),
	('bilibili','video','waiting',10800,?,1,1),
	('bilibili','video','future',10800,?,1,1),
	('bilibili','video','disabled',10800,1,1,0),
	('bilibili','creator','creator',10800,1,1,1),
	('another','video','elsewhere',10800,1,1,1)`, old.Add(-time.Hour).UnixMilli(), old.UnixMilli(), now.Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	w, err := store.DueVideoBacklog(ctx, "bilibili", now, []string{"running"})
	if err != nil || w.Count != 1 || w.OldestDue == nil || *w.OldestDue != old.UnixMilli() {
		t.Fatalf("sample = %+v, err=%v", w, err)
	}
}
