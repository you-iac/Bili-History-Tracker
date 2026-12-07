// quota_test.go 用虚拟时间验证控制律、限流恢复和预算，用真实执行入口验证有界并发。
package tracker

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"bili-history-tracker/backend/internal/source"
	"bili-history-tracker/backend/internal/storage"
)

func TestQuotaDemandAndMaximumStep(t *testing.T) {
	cfg := DefaultSchedulerConfig()
	cfg.MaxQuota = 100
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	d := storage.SchedulerDemand{Enabled: 11429, Backlog: 3000, Rate: 11429.0 / 10800}
	s := SchedulerState{Quota: 20, EvaluatedAt: now.Add(-time.Minute).UnixMilli()}
	for index, expected := range []int{25, 30, 35, 40, 42} {
		s = quotaDecision(cfg, s, d, now, true)
		needed := 41
		if index == 4 {
			needed = 42
		}
		if s.Quota != expected || s.Needed != needed || s.Base != 32 {
			t.Fatalf("state=%+v want quota=%d base=32 need=41", s, expected)
		}
		now = now.Add(5 * time.Minute)
	}
	cfg.CatchupSeconds = 7200
	s.CatchupUntil = 0
	s = quotaDecision(cfg, s, d, now, true)
	if s.Needed != 45 || s.Quota != 45 {
		t.Fatalf("2-hour catchup=%+v", s)
	}
	d.Backlog = 0
	for _, want := range []int{40, 35, 32} {
		s = quotaDecision(cfg, s, d, now, true)
		if s.Quota != want {
			t.Fatalf("downward state=%+v want=%d", s, want)
		}
	}
	s = quotaDecision(cfg, s, storage.SchedulerDemand{}, now, true)
	if s.Quota != 27 {
		t.Fatalf("empty population jumped: %+v", s)
	}
	cfg.Mode = "manual"
	s.Quota = 20
	s = quotaDecision(cfg, s, d, now, true)
	if s.Quota != 20 || s.Needed != 32 {
		t.Fatalf("manual state=%+v", s)
	}
	cfg.Mode = "auto"
	s = quotaDecision(cfg, s, d, now, false)
	if s.Quota != 20 || s.Reason != "unhealthy" {
		t.Fatalf("unhealthy state=%+v", s)
	}
	cfg.MaxQuota = 20
	s = quotaDecision(cfg, s, d, now, true)
	if s.Quota != 20 || s.Reason != "capacity_limited" {
		t.Fatalf("hard cap=%+v", s)
	}
}

func TestQuotaVirtualTimeCatchup12000Targets(t *testing.T) {
	cfg := DefaultSchedulerConfig()
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	start := now
	state := SchedulerState{Quota: 20, EvaluatedAt: now.Add(-time.Minute).UnixMilli()}
	debt := 3000.0
	rate := 12000.0 / 10800
	for step := 0; step < 36; step++ {
		before := state.Quota
		state = quotaDecision(cfg, state, storage.SchedulerDemand{Enabled: 12000, Backlog: int64(math.Ceil(debt)), Rate: rate}, now, true)
		if math.Abs(float64(state.Quota-before)) > 5 || state.Quota > cfg.MaxQuota {
			t.Fatalf("unbounded adjustment: %+v", state)
		}
		if state.CatchupUntil != start.Add(3*time.Hour).UnixMilli() {
			t.Fatal("catchup deadline moved on reevaluation")
		}
		// 单目标一次请求、0.3秒、两个槽、独立上游2次/秒的流体模型。
		capacity := min(float64(state.Quota)/30, 2.0, 2.0/0.3)
		debt = max(0, debt+(rate-capacity)*300)
		now = now.Add(5 * time.Minute)
	}
	if debt > 0 {
		t.Fatalf("feasible catchup missed deadline: backlog=%.2f", debt)
	}
}

func TestQuotaIntervalsRestartDefaultsAndRateLimit(t *testing.T) {
	for _, interval := range []int64{30, 60, 300, 600} {
		t.Run(fmt.Sprint(interval), func(t *testing.T) {
			trk, store, _ := newTestTracker(t)
			c, err := trk.SchedulerControl()
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			cfg := c.Snapshot().Config
			cfg.DecisionSeconds = interval
			if err = c.Update(context.Background(), 1, cfg, now); err != nil {
				t.Fatal(err)
			}
			d := storage.SchedulerDemand{Rate: 2, Backlog: 600, Enabled: 21600}
			if err = c.Evaluate(context.Background(), d, now.Add(time.Duration(interval)*time.Second-time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			if c.Snapshot().State.Quota != 20 {
				t.Fatal("changed before decision deadline")
			}
			now = now.Add(time.Duration(interval) * time.Second)
			if err = c.Evaluate(context.Background(), d, now); err != nil {
				t.Fatal(err)
			}
			// 首次决策建立基线，下一次才改变配额。
			now = now.Add(time.Duration(interval) * time.Second)
			if err = c.Evaluate(context.Background(), d, now); err != nil {
				t.Fatal(err)
			}
			if c.Snapshot().State.Quota != 25 {
				t.Fatalf("quota=%d", c.Snapshot().State.Quota)
			}
			limit := &source.Error{Kind: source.RateLimited, RetryAt: now.Add(2 * time.Minute)}
			c.limitAt(limit, now)
			for range 4 {
				c.limitAt(limit, now.Add(time.Second))
			}
			if s := c.Snapshot().State; s.Quota != 12 || s.CooldownUntil != limit.RetryAt.UnixMilli() {
				t.Fatalf("duplicate limit penalty: %+v", s)
			}
			fresh := New(store, &fakeQuerier{}, trk.log, "bilibili")
			restored, err := fresh.SchedulerControl()
			if err != nil {
				t.Fatal(err)
			}
			if s := restored.Snapshot(); s.State.Quota != 20 || s.Config.DecisionSeconds != 300 || s.State.CooldownUntil != 0 || s.Config.Mode != "auto" || len(restored.History()) != 0 {
				t.Fatalf("restart did not restore defaults: %+v", s)
			}
			c.limitAt(&source.Error{Kind: source.AccessRestricted, HTTPStatus: 403}, now.Add(4*time.Minute))
			if c.Snapshot().State.Quota != 12 {
				t.Fatal("permission error changed global quota")
			}
		})
	}
}

func TestQuotaRespectsUpstreamCooldown(t *testing.T) {
	trk, _, _ := newTestTracker(t)
	control, err := trk.SchedulerControl()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	firstDeadline := now.Add(10 * time.Minute)
	upstreamLimit := &source.Error{Kind: source.RateLimited, RetryAt: firstDeadline}
	control.limitAt(upstreamLimit, now)
	if wait := control.taskWait(now.Add(2*time.Minute), true); wait != 8*time.Minute {
		t.Fatalf("task wait after two minutes = %s, want 8m", wait)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := control.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("HTTP request during cooldown returned %v", err)
	}

	control.limitAt(&source.Error{Kind: source.RateLimited}, now.Add(time.Minute))
	if got := control.Snapshot().State.CooldownUntil; got != firstDeadline.UnixMilli() {
		t.Fatalf("later response shortened cooldown to %d", got)
	}
	nextDeadline := now.Add(25 * time.Hour)
	control.limitAt(&source.Error{Kind: source.RateLimited, RetryAt: nextDeadline}, now.Add(time.Minute))
	if state := control.Snapshot().State; state.CooldownUntil != nextDeadline.UnixMilli() || state.Quota != 10 {
		t.Fatalf("extended cooldown = %+v, want deadline %v and quota 10", state, nextDeadline)
	}
	if wait := control.taskWait(nextDeadline, true); wait != 0 {
		t.Fatalf("task cannot resume at cooldown expiry: waits %s", wait)
	}

	control.limitAt(&source.Error{Kind: source.RateLimited}, nextDeadline)
	if state := control.Snapshot().State; state.CooldownUntil != nextDeadline.Add(2*time.Minute).UnixMilli() || state.Quota != 5 {
		t.Fatalf("new rate limit should halve quota and cool down for two minutes: %+v", state)
	}
}

func TestQuotaSettingsAreMemoryOnlyAndAtomic(t *testing.T) {
	trk, store, _ := newTestTracker(t)
	c, err := trk.SchedulerControl()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cfg := c.Snapshot().Config
	cfg.Mode = "manual"
	cfg.Quota = 33
	cfg.DefaultSeconds = 7200
	if err = c.Update(ctx, 1, cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	if trk.TargetInterval() != 2*time.Hour || c.Snapshot().State.Quota != 33 {
		t.Fatal("manual settings not applied")
	}
	if err = c.Update(ctx, 1, cfg, time.Now()); !errors.Is(err, ErrSchedulerConflict) {
		t.Fatalf("stale version accepted: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	cfg.Quota = 40
	if err = c.Update(canceled, 2, cfg, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled update=%v", err)
	}
	cfg.DecisionSeconds = 29
	if err = c.Update(ctx, 2, cfg, time.Now()); err == nil {
		t.Fatal("invalid interval applied")
	}
	if c.Snapshot().Version != 2 || c.Snapshot().State.Quota != 33 {
		t.Fatal("rejected update changed state")
	}
	var version, tables int
	if err = store.DB().QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err = store.DB().QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('scheduler_control','scheduler_decisions')").Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if version != 5 || tables != 0 {
		t.Fatalf("control changed schema: version=%d tables=%d", version, tables)
	}
	for range 110 {
		r := c.Snapshot()
		if err = c.Update(ctx, r.Version, r.Config, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.History()) != 100 {
		t.Fatalf("history was not bounded: %d", len(c.History()))
	}
	fresh := New(store, &fakeQuerier{}, trk.log, "bilibili")
	reset, err := fresh.SchedulerControl()
	if err != nil {
		t.Fatal(err)
	}
	if s := reset.Snapshot(); s.Config != DefaultSchedulerConfig() || s.State.Quota != 20 || s.Version != 1 || len(reset.History()) != 0 {
		t.Fatalf("new process restored runtime settings: %+v", s)
	}
}

func TestQuotaDefaultAppliesOnlyToNewTargets(t *testing.T) {
	trk, store, _ := newTestTracker(t)
	ctx := context.Background()
	if err := store.AddTarget(ctx, "bilibili", "video", "old", 3*time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	c, err := trk.SchedulerControl()
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.Snapshot().Config
	cfg.DefaultSeconds = 7200
	if err = c.Update(ctx, 1, cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err = trk.RequestTarget(ctx, "video", "new"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int64{"old": 10800, "new": 7200} {
		target, ok, err := store.TrackingTarget(ctx, "bilibili", "video", id)
		if err != nil || !ok || target.IntervalSeconds != want {
			t.Fatalf("target=%+v expected period=%d err=%v", target, want, err)
		}
	}
}

func TestQuotaSlidingWindowAndCancellation(t *testing.T) {
	now := time.Now()
	starts := []time.Time{}
	last := time.Time{}
	for i := 0; i < 60; i++ {
		at := now.Add(time.Duration(i) * 500 * time.Millisecond)
		var wait time.Duration
		starts, wait = waitBudget(starts, last, at, 60, quotaWindow)
		if wait != 0 {
			t.Fatalf("unexpected wait at %d: %v", i, wait)
		}
		starts = append(starts, at)
		last = at
	}
	_, wait := waitBudget(starts, last, now.Add(29900*time.Millisecond), 60, quotaWindow)
	if wait <= 0 {
		t.Fatal("allowed more than 60 starts in a rolling window")
	}
	_, wait = waitBudget(starts, last, now.Add(30*time.Second), 30, quotaWindow)
	if wait <= 0 {
		t.Fatal("reducing quota erased used capacity")
	}
	trk, _, _ := newTestTracker(t)
	c, err := trk.SchedulerControl()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err = c.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request=%v", err)
	}
	if len(c.httpStarts) != 1 {
		t.Fatal("canceled request consumed budget")
	}
}

type slowQuotaQuerier struct {
	fakeQuerier
	started chan string
}

func (q *slowQuotaQuerier) GetVideo(ctx context.Context, platform, id string) (source.Video, error) {
	q.started <- id
	if id == "00-slow" {
		<-ctx.Done()
		return source.Video{}, ctx.Err()
	}
	return q.fakeQuerier.GetVideo(ctx, platform, id)
}

func TestSchedulerSlowTargetDoesNotBlockOtherTargets(t *testing.T) {
	trk, store, log := newTestTracker(t)
	q := &slowQuotaQuerier{started: make(chan string, 4)}
	trk.queries = q
	c, err := trk.SchedulerControl()
	if err != nil {
		t.Fatal(err)
	}
	cfg := c.Snapshot().Config
	cfg.Mode = "manual"
	cfg.Quota = 600
	cfg.MaxQuota = 600
	if err = c.Update(context.Background(), 1, cfg, time.Now()); err != nil {
		t.Fatal(err)
	}
	due := time.Now().Add(-time.Hour)
	for _, id := range []string{"00-slow", "01-fast", "busy"} {
		if err = store.AddTarget(context.Background(), "bilibili", "video", id, time.Hour, due); err != nil {
			t.Fatal(err)
		}
	}
	if err = trk.beginTarget("video", "busy", false); err != nil {
		t.Fatal(err)
	}
	defer trk.endTarget("video", "busy")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); NewScheduler(trk, store, log).Run(ctx) }()
	for _, want := range []string{"00-slow", "01-fast"} {
		select {
		case id := <-q.started:
			if id != want {
				t.Fatalf("start=%s want=%s", id, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("slow target blocked dispatch")
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		target, _, err := store.TrackingTarget(context.Background(), "bilibili", "video", "01-fast")
		if err != nil {
			t.Fatal(err)
		}
		if target.LastRunAt != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fast target did not finish while slow target was in flight")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("scheduler did not stop")
	}
	var success, failure int64
	for _, p := range trk.activity.Live().Points {
		success += p.Success
		failure += p.Failure
	}
	if success != 1 || failure != 0 {
		t.Fatalf("shutdown counted as failure: %d/%d", success, failure)
	}
	busy, _, err := store.TrackingTarget(context.Background(), "bilibili", "video", "busy")
	if err != nil || busy.NextRunAt != due.UnixMilli() {
		t.Fatal("busy target was rescheduled")
	}
}

// TestQuotaPersistentFailureHalvesAndCoolsDown 验证连续 5 个异常决策才减半，
// 中间一次健康决策会清零连续计数，冷却期间暂停任务。
func TestQuotaPersistentFailureHalvesAndCoolsDown(t *testing.T) {
	trk, _, _ := newTestTracker(t)
	c, err := trk.SchedulerControl()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	cfg := c.Snapshot().Config
	cfg.DecisionSeconds = 30
	if err = c.Update(ctx, 1, cfg, now); err != nil {
		t.Fatal(err)
	}
	demand := storage.SchedulerDemand{Rate: 20.0 / 30, Enabled: 1}
	unhealthyCycle := func() {
		now = now.Add(30 * time.Second)
		for range 6 {
			c.completed(false, 11*time.Second)
		}
		if err := c.Evaluate(ctx, demand, now); err != nil {
			t.Fatal(err)
		}
	}
	for range 4 {
		unhealthyCycle()
	}
	if s := c.Snapshot().State; s.Quota != 20 || s.CooldownUntil != 0 || s.Reason != "unhealthy" {
		t.Fatalf("halved before five unhealthy decisions: %+v", s)
	}
	now = now.Add(30 * time.Second)
	for range 5 {
		c.completed(true, 100*time.Millisecond)
	}
	if err := c.Evaluate(ctx, demand, now); err != nil {
		t.Fatal(err)
	}
	if s := c.Snapshot().State; s.Quota != 20 || s.Reason != "hold" {
		t.Fatalf("healthy decision did not reset streak: %+v", s)
	}
	for range 4 {
		unhealthyCycle()
	}
	if s := c.Snapshot().State; s.Quota != 20 || s.CooldownUntil != 0 {
		t.Fatalf("streak did not restart after healthy decision: %+v", s)
	}
	unhealthyCycle()
	s := c.Snapshot().State
	until := now.Add(persistentFailureCooldown).UnixMilli()
	if s.Quota != 10 || s.CooldownUntil != until || s.Reason != "persistent_failure" {
		t.Fatalf("persistent failure state = %+v, want quota=10 cooldown=%d", s, until)
	}
	if s.NextDecision < until+30_000 {
		t.Fatalf("next decision %d is inside cooldown %d", s.NextDecision, until)
	}
	if wait := c.taskWait(now, false); wait <= 0 {
		t.Fatal("cooldown did not block task dispatch")
	}
	if history := c.History(); len(history) == 0 || history[0].Reason != "persistent_failure" {
		t.Fatalf("decision history = %+v", history)
	}
}
