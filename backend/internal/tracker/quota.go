// quota.go 以正常周期需求和积压追赶目标控制配额，在内存记录配置与决策。
// 任务启动与真实 HTTP 请求分别限额；所有请求共享平台冷却。见 docs/dashboard.md。
package tracker

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"bili-history-tracker/backend/internal/source"
	"bili-history-tracker/backend/internal/storage"
)

const (
	quotaWindow = 30 * time.Second
	// 连续多少个决策周期不健康时按持续异常处理；冷却期间停止任务并保留观察窗口。
	persistentFailureDecisions = 5
	persistentFailureCooldown  = 2 * time.Minute
)

// QuotaController 由一个服务进程拥有；锁同时保护配置变更、限额和状态快照。
type QuotaController struct {
	mu                     sync.Mutex
	record                 SchedulerRecord
	wake                   chan struct{}
	taskStarts, httpStarts []time.Time
	lastTask, lastHTTP     time.Time
	attempts, failures     int
	unhealthyStreak        int
	duration               time.Duration
	history                []SchedulerDecision
	sequence               uint64
}

// SchedulerControl 按需从程序默认值初始化，不读取数据库或配置文件。
func (t *Tracker) SchedulerControl() (*QuotaController, error) {
	t.controlOnce.Do(func() {
		cfg := DefaultSchedulerConfig()
		t.controlErr = cfg.Validate()
		if t.controlErr == nil {
			t.control = &QuotaController{record: SchedulerRecord{Version: 1, Config: cfg, State: SchedulerState{Quota: cfg.Quota, Reason: "initial"}}, wake: make(chan struct{}, 1)}
		}
	})
	return t.control, t.controlErr
}

// TargetInterval 为新目标读取默认周期；已有目标始终使用其保存的 interval_seconds。
func (t *Tracker) TargetInterval() time.Duration {
	c, err := t.SchedulerControl()
	if err != nil {
		return DefaultInterval
	}
	return time.Duration(c.Snapshot().Config.DefaultSeconds) * time.Second
}

type QuotaSnapshot struct{ SchedulerRecord }

func (c *QuotaController) Snapshot() QuotaSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return QuotaSnapshot{c.record}
}
func (c *QuotaController) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// applyLocked 更新本次进程状态，最多保留最近100条决策；调用方须持有锁。
func (c *QuotaController) applyLocked(r SchedulerRecord, reason string, at time.Time) {
	r.State.Reason = reason
	c.sequence++
	event := SchedulerDecision{ID: fmt.Sprint(c.sequence), At: at.UnixMilli(), Reason: reason, Record: r}
	c.history = append([]SchedulerDecision{event}, c.history...)
	if len(c.history) > 100 {
		c.history = c.history[:100]
	}
	c.record = r
	c.signal()
}

// History 返回本次运行的最近控制记录副本，按时间倒序；重启不恢复。
func (c *QuotaController) History() []SchedulerDecision {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]SchedulerDecision{}, c.history...)
}

// Update 验证版本并原子应用到内存；手动模式立即设置配额，自动模式仅重设下一次决策时间。
func (c *QuotaController) Update(ctx context.Context, version int64, cfg SchedulerConfig, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if version != c.record.Version {
		return ErrSchedulerConflict
	}
	r := c.record
	r.Version++
	r.Config = cfg
	if cfg.CatchupSeconds != c.record.Config.CatchupSeconds || (cfg.CatchupSeconds == 0 && cfg.DefaultSeconds != c.record.Config.DefaultSeconds) {
		r.State.CatchupUntil = 0
	}
	if cfg.Mode == "manual" {
		r.State.Quota = cfg.Quota
	} else if r.State.Quota > cfg.MaxQuota {
		r.State.Quota = cfg.MaxQuota
	}
	r.State.NextDecision = now.Add(time.Duration(cfg.DecisionSeconds) * time.Second).UnixMilli()
	c.unhealthyStreak = 0
	c.applyLocked(r, "settings", now)
	return nil
}

// quotaDecision 是无 I/O 的控制律，便于用虚拟时间验证大规模需求和步长。
func quotaDecision(cfg SchedulerConfig, old SchedulerState, d storage.SchedulerDemand, now time.Time, healthy bool) SchedulerState {
	s := old
	s.Demand = d
	s.EvaluatedAt = now.UnixMilli()
	s.NextDecision = now.Add(time.Duration(cfg.DecisionSeconds) * time.Second).UnixMilli()
	h := cfg.CatchupSeconds
	if h == 0 {
		h = cfg.DefaultSeconds
	}
	if d.Backlog == 0 {
		s.CatchupUntil = 0
	} else {
		if s.CatchupUntil == 0 {
			s.CatchupUntil = now.Add(time.Duration(h) * time.Second).UnixMilli()
		}
		h = max(cfg.DecisionSeconds, (s.CatchupUntil-now.UnixMilli()+999)/1000)
	}
	ceil := func(v float64) int { return int(math.Min(math.Ceil(v), float64(math.MaxInt32))) }
	s.Base = ceil(30 * d.Rate)
	s.Needed = ceil(30 * (d.Rate + float64(d.Backlog)/float64(h)))
	s.Reason = "hold"
	if cfg.Mode == "manual" {
		s.Reason = "manual"
		return s
	}
	if now.UnixMilli() < s.CooldownUntil {
		s.Reason = "cooldown"
		return s
	}
	if !healthy {
		s.Reason = "unhealthy"
		return s
	}
	if old.EvaluatedAt == 0 {
		s.Reason = "initial"
		return s
	}
	goal := min(cfg.MaxQuota, max(cfg.MinQuota, s.Needed))
	if goal > s.Quota {
		s.Quota += min(5, goal-s.Quota)
		s.Reason = "increase"
	}
	if goal < s.Quota {
		s.Quota -= min(5, s.Quota-goal)
		s.Reason = "decrease"
	}
	if s.Needed > cfg.MaxQuota && s.Quota == cfg.MaxQuota {
		s.Reason = "capacity_limited"
	}
	return s
}

// Evaluate 不补跑错过的周期，决策最密也只每个配置间隔一次。
func (c *QuotaController) Evaluate(ctx context.Context, d storage.SchedulerDemand, now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if now.UnixMilli() < c.record.State.NextDecision {
		return nil
	}
	healthy := !(c.attempts >= 5 && c.failures*5 >= c.attempts) && !(c.attempts >= 3 && c.duration/time.Duration(c.attempts) > 10*time.Second)
	r := c.record
	r.State = quotaDecision(r.Config, r.State, d, now, healthy)
	if healthy {
		c.unhealthyStreak = 0
	} else if now.UnixMilli() >= r.State.CooldownUntil {
		// 明确限流会单独减半；这里覆盖持续超时、连续失败等没有限流响应的异常。
		c.unhealthyStreak++
		if c.unhealthyStreak >= persistentFailureDecisions {
			until := now.Add(persistentFailureCooldown)
			r.State.Quota = max(1, r.State.Quota/2)
			r.State.CooldownUntil = until.UnixMilli()
			r.State.NextDecision = max(r.State.NextDecision,
				until.Add(time.Duration(r.Config.DecisionSeconds)*time.Second).UnixMilli())
			r.State.Reason = "persistent_failure"
			c.unhealthyStreak = 0
		}
	}
	c.applyLocked(r, r.State.Reason, now)
	c.attempts = 0
	c.failures = 0
	c.duration = 0
	return nil
}

func (c *QuotaController) completed(success bool, elapsed time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attempts++
	if !success {
		c.failures++
	}
	c.duration += elapsed
}

// waitBudget 在任意连续窗口内限额，并均匀铺开请求；降低配额不会清空已用预算。
func waitBudget(starts []time.Time, last, now time.Time, limit int, window time.Duration) ([]time.Time, time.Duration) {
	first := 0
	for first < len(starts) && !starts[first].After(now.Add(-window)) {
		first++
	}
	starts = starts[first:]
	wait := time.Duration(0)
	if len(starts) >= limit {
		wait = starts[len(starts)-limit].Add(window).Sub(now)
	}
	if !last.IsZero() {
		wait = max(wait, last.Add(window/time.Duration(limit)).Sub(now))
	}
	return starts, max(0, wait)
}

func (c *QuotaController) taskWait(now time.Time, consume bool) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if remaining := time.UnixMilli(c.record.State.CooldownUntil).Sub(now); remaining > 0 {
		return remaining
	}
	var wait time.Duration
	c.taskStarts, wait = waitBudget(c.taskStarts, c.lastTask, now, c.record.State.Quota, quotaWindow)
	if wait == 0 && consume {
		c.taskStarts = append(c.taskStarts, now)
		c.lastTask = now
	}
	return wait
}

// Wait 为 Provider 的每个真实 HTTP 请求获取共享预算；取消时不消耗预算。
func (c *QuotaController) Wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := time.Now()
		c.mu.Lock()
		wait := time.UnixMilli(c.record.State.CooldownUntil).Sub(now)
		var pace time.Duration
		c.httpStarts, pace = waitBudget(c.httpStarts, c.lastHTTP, now, c.record.Config.HTTPQuota, quotaWindow)
		wait = max(wait, pace)
		if wait <= 0 {
			c.httpStarts = append(c.httpStarts, now)
			c.lastHTTP = now
			c.mu.Unlock()
			return nil
		}
		c.mu.Unlock()
		timer := time.NewTimer(min(wait, time.Second))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-c.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// Observe 收到明确限流时立即减半并冷却；同一冷却期仅延长截止时间，不重复处罚。
// 冷却仅在本进程内有效，重启恢复程序默认状态。
func (c *QuotaController) Observe(err error) { c.limitAt(err, time.Now()) }
func (c *QuotaController) limitAt(err error, now time.Time) {
	var upstream *source.Error
	if !errors.As(err, &upstream) || !(upstream.Kind == source.RateLimited || upstream.HTTPStatus == 429 || upstream.UpstreamCode == -799) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	until := upstream.RetryAt
	if !until.After(now) {
		until = now.Add(2 * time.Minute)
	}
	r := c.record
	reason := "rate_limited"
	if now.UnixMilli() < r.State.CooldownUntil {
		if until.UnixMilli() <= r.State.CooldownUntil {
			return
		}
		reason = "cooldown_extended"
	} else {
		r.State.Quota = max(1, r.State.Quota/2)
	}
	r.State.CooldownUntil = until.UnixMilli()
	r.State.Reason = reason
	r.State.NextDecision = max(r.State.NextDecision, until.Add(time.Duration(r.Config.DecisionSeconds)*time.Second).UnixMilli())
	c.unhealthyStreak = 0
	c.applyLocked(r, reason, now)
}

func (t *Tracker) runningKeys() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	keys := make([]string, 0, len(t.running))
	for key := range t.running {
		keys = append(keys, key)
	}
	return keys
}
