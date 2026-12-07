// scheduler.go 均匀启动最早到期的目标，两个执行槽限制慢请求的资源占用。
// 30 秒任务预算与可配置的控制决策间隔独立；停机等待执行者退出。见 docs/dashboard.md。
package tracker

import (
	"context"
	"sync"
	"time"

	"bili-history-tracker/backend/internal/storage"
)

type Scheduler struct {
	tracker *Tracker
	store   *storage.Store
	log     *Log
}

// NewScheduler 使用进程内控制配置，不再把 SQL 批大小当作吞吐配额。
func NewScheduler(t *Tracker, store *storage.Store, log *Log) *Scheduler {
	return &Scheduler{t, store, log}
}

// Run 等待预算和执行槽，逐个领取；没有任务时至多每秒检查，不忙循环。
func (s *Scheduler) Run(ctx context.Context) {
	c, err := s.tracker.SchedulerControl()
	if err != nil {
		s.warn(err)
		return
	}
	slots := make(chan struct{}, 2)
	var workers sync.WaitGroup
	defer workers.Wait()
	for ctx.Err() == nil {
		now := time.Now()
		snapshot := c.Snapshot()
		if now.UnixMilli() >= snapshot.State.NextDecision {
			d, err := s.store.SchedulingDemand(ctx, s.tracker.platform, now, s.tracker.runningKeys())
			if err == nil {
				err = c.Evaluate(ctx, d, now)
			}
			if err != nil && ctx.Err() == nil {
				s.warn(err)
			}
		}
		wait := c.taskWait(now, false)
		if wait == 0 && len(slots) < cap(slots) {
			target, found, err := s.store.NextScheduledTarget(ctx, s.tracker.platform, now, s.tracker.runningKeys())
			if err != nil && ctx.Err() == nil {
				s.warn(err)
			}
			if err == nil && found && s.tracker.beginTarget(target.TargetType, target.TargetID, false) == nil {
				current, valid, checkErr := s.store.CheckScheduledTarget(ctx, target)
				if checkErr != nil || !valid || ctx.Err() != nil {
					s.tracker.endTarget(target.TargetType, target.TargetID)
					if checkErr != nil && ctx.Err() == nil {
						s.warn(checkErr)
					}
				} else if wait = c.taskWait(time.Now(), true); wait > 0 {
					s.tracker.endTarget(target.TargetType, target.TargetID)
				} else {
					slots <- struct{}{}
					workers.Add(1)
					go func() { defer workers.Done(); defer func() { <-slots }(); s.execute(ctx, current, c); c.signal() }()
					continue
				}
			}
		}
		if wait <= 0 {
			wait = time.Second
		}
		wait = min(wait, time.Second)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-c.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// execute 接受已经登记并复核的目标；忙/暂停/删除从不调用本方法。
func (s *Scheduler) execute(ctx context.Context, target storage.Target, c *QuotaController) {
	defer s.tracker.endTarget(target.TargetType, target.TargetID)
	started := time.Now()
	s.tracker.activity.start(started)
	query, cancel := context.WithTimeout(ctx, 2*time.Minute)
	stop := context.AfterFunc(s.tracker.workCtx, cancel)
	defer stop()
	defer cancel()
	outcome := s.tracker.runTarget(query, target)
	if ctx.Err() != nil || s.tracker.workCtx.Err() != nil {
		return
	}
	if outcome == "" {
		return
	}
	elapsed := time.Since(started)
	s.tracker.activity.record(outcome == "ok", elapsed)
	c.completed(outcome == "ok", elapsed)
	if err := s.store.MarkScheduledRun(ctx, target, time.Now()); err != nil {
		s.warn(err)
	}
}

func (s *Scheduler) warn(err error) {
	s.log.Add(Entry{Time: time.Now(), Level: "error", Action: "schedule", Message: "store_failed", Detail: err.Error()})
}
