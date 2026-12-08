// scheduler_test.go 验证混合目标需求、执行期间修改保护和 schema 5 的升级及失败恢复。
package storage

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestSchedulingDemandScopeAndCompletionChanges(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now()
	due := now.Add(-time.Hour)
	for _, entry := range []struct {
		kind, id string
		period   time.Duration
	}{{"video", "waiting", time.Hour}, {"creator", "running", 2 * time.Hour}, {"video", "future", time.Hour}} {
		at := due
		if entry.id == "future" {
			at = now.Add(time.Hour)
		}
		if err := s.AddTarget(ctx, "bilibili", entry.kind, entry.id, entry.period, at); err != nil {
			t.Fatal(err)
		}
	}
	d, err := s.SchedulingDemand(ctx, "bilibili", now, []string{"creator:running"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Enabled != 3 || d.Backlog != 1 || math.Abs(d.Rate-(2.0/3600+1.0/7200)) > 1e-12 {
		t.Fatalf("demand=%+v", d)
	}
	d, err = s.SchedulingDemand(ctx, "bilibili", now, nil)
	if err != nil || d.Backlog != 2 {
		t.Fatalf("nil running list=%+v %v", d, err)
	}
	target, ok, err := s.NextScheduledTarget(ctx, "bilibili", now, []string{"creator:running"})
	if err != nil || !ok || target.TargetID != "waiting" {
		t.Fatalf("target=%+v %v", target, err)
	}
	if err = s.SetTargetInterval(ctx, "bilibili", "video", "waiting", 4*time.Hour); err != nil {
		t.Fatal(err)
	}
	if err = s.MarkScheduledRun(ctx, target, now); err != nil {
		t.Fatal(err)
	}
	current, _, err := s.TrackingTarget(ctx, "bilibili", "video", "waiting")
	if err != nil || current.NextRunAt != now.Add(4*time.Hour).UnixMilli() {
		t.Fatalf("overwrote changed period: %+v %v", current, err)
	}
	if _, err = s.DB().Exec(`UPDATE tracking_targets SET enabled=0 WHERE target_id='running'`); err != nil {
		t.Fatal(err)
	}
	current, _, err = s.TrackingTarget(ctx, "bilibili", "creator", "running")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MarkScheduledRun(ctx, current, now); err != nil {
		t.Fatal(err)
	}
	paused, _, _ := s.TrackingTarget(ctx, "bilibili", "creator", "running")
	if paused.NextRunAt != due.UnixMilli() {
		t.Fatal("paused target advanced")
	}
	if err = s.RemoveTarget(ctx, "bilibili", "creator", "running"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err = s.CheckScheduledTarget(ctx, current); ok || err != nil {
		t.Fatalf("deleted target accepted: %v %v", ok, err)
	}
}
