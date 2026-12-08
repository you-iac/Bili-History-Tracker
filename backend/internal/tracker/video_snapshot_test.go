// video_snapshot_test.go 验证普通采集与公开申请的视频资料、日采样和错误边界。
package tracker

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"bili-history-tracker/backend/internal/source"
	"bili-history-tracker/backend/internal/storage"
)

type snapshotQuerier struct {
	fakeQuerier
	comments *int64
}

func (q *snapshotQuerier) GetVideo(ctx context.Context, platform, id string) (source.Video, error) {
	video, err := q.fakeQuerier.GetVideo(ctx, platform, id)
	video.CommentCount = q.comments
	return video, err
}

const snapshotVideoID = "BV1oa41137pj"

func TestVideoSnapshotMetrics(t *testing.T) {
	ctx := context.Background()
	zero, seven := int64(0), int64(7)
	for _, entry := range []string{"collection", "request"} {
		for _, sample := range []struct {
			name  string
			count *int64
		}{{"positive", &seven}, {"missing", nil}, {"zero", &zero}} {
			t.Run(entry+"/"+sample.name, func(t *testing.T) {
				trk, store, _ := newTestTracker(t)
				trk.queries = &snapshotQuerier{comments: sample.count}
				if entry == "request" {
					if state, err := trk.RequestTarget(ctx, "video", snapshotVideoID); state != "tracking" || err != nil {
						t.Fatalf("request state=%q err=%v", state, err)
					}
				} else if outcome := trk.executeTarget(ctx, storage.Target{Platform: "bilibili", TargetType: "video", TargetID: snapshotVideoID}); outcome != "ok" {
					t.Fatalf("collection outcome=%q", outcome)
				}

				var column sql.NullInt64
				if err := store.DB().QueryRow(`SELECT comment_count FROM videos WHERE platform = 'bilibili' AND video_id = ?`, snapshotVideoID).Scan(&column); err != nil {
					t.Fatal(err)
				}
				viewAt, view, err := snapshotMetric(store, "view")
				if err != nil || view != 100 {
					t.Fatalf("view=%d err=%v", view, err)
				}
				commentAt, comment, err := snapshotMetric(store, "comment")
				if sample.count == nil {
					if column.Valid || !errors.Is(err, sql.ErrNoRows) {
						t.Fatalf("missing comment produced column=%+v sample=%d err=%v", column, comment, err)
					}
				} else if !column.Valid || column.Int64 != *sample.count || err != nil || comment != *sample.count || commentAt != viewAt {
					t.Fatalf("want comment=%d at=%d, got column=%+v sample=%d at=%d err=%v", *sample.count, viewAt, column, comment, commentAt, err)
				}
			})
		}
	}
}

func TestVideoSnapshotMetricWriteFailure(t *testing.T) {
	ctx := context.Background()
	t.Run("collection warns and continues", func(t *testing.T) {
		trk, store, log := newTestTracker(t)
		rejectSnapshotMetric(t, store, "view")
		if outcome := trk.executeTarget(ctx, storage.Target{Platform: "bilibili", TargetType: "video", TargetID: snapshotVideoID}); outcome != "ok" {
			t.Fatalf("collection outcome=%q", outcome)
		}
		if _, comment, err := snapshotMetric(store, "comment"); err != nil || comment != 7 {
			t.Fatalf("comment=%d err=%v", comment, err)
		}
		for _, entry := range log.Recent(10) {
			if entry.Level == "warn" && entry.Action == "metric" && entry.Message == "store_failed" && strings.Contains(entry.Detail, "test metric failure") {
				return
			}
		}
		t.Fatal("missing metric warning")
	})
	t.Run("request returns persist error after partial write", func(t *testing.T) {
		trk, store, _ := newTestTracker(t)
		rejectSnapshotMetric(t, store, "comment")
		state, err := trk.RequestTarget(ctx, "video", snapshotVideoID)
		var failure *RequestError
		if state != "" || !errors.As(err, &failure) || failure.Stage != "persist" || failure.Outcome != "unknown" || !errors.Is(err, ErrTargetStorage) || !strings.Contains(err.Error(), "test metric failure") {
			t.Fatalf("state=%q err=%v", state, err)
		}
		if count, err := store.VideoVersionCount(ctx, "bilibili", snapshotVideoID); err != nil || count != 1 {
			t.Fatalf("video versions=%d err=%v", count, err)
		}
		if _, view, err := snapshotMetric(store, "view"); err != nil || view != 100 {
			t.Fatalf("view=%d err=%v", view, err)
		}
		if _, _, err := snapshotMetric(store, "comment"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("comment lookup err=%v, want no rows", err)
		}
		if exists, err := store.HasTarget(ctx, "bilibili", "video", snapshotVideoID); err != nil || exists {
			t.Fatalf("target exists=%v err=%v", exists, err)
		}
	})
}

func snapshotMetric(store *storage.Store, metric string) (at, value int64, err error) {
	err = store.DB().QueryRow(`SELECT sampled_at, value FROM metric_samples
WHERE platform = 'bilibili' AND subject_type = 'video' AND subject_id = ? AND metric = ?`, snapshotVideoID, metric).Scan(&at, &value)
	return
}

func rejectSnapshotMetric(t *testing.T, store *storage.Store, metric string) {
	t.Helper()
	if _, err := store.DB().Exec(`CREATE TABLE rejected_metric (name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO rejected_metric VALUES (?)`, metric); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`CREATE TRIGGER reject_metric BEFORE INSERT ON metric_samples
WHEN NEW.metric = (SELECT name FROM rejected_metric)
BEGIN SELECT RAISE(ABORT, 'test metric failure'); END`); err != nil {
		t.Fatal(err)
	}
}
