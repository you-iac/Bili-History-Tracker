// scheduler.go 从既有调度目标读取周期需求，并保护并发的目标修改；不保存控制参数。见 docs/scheduler-control.md。
package storage

import (
	"context"
	"encoding/json"
	"time"
)

// SchedulerDemand 采用所有启用目标的周期，不把失败后暂时移出队列视为成功。
type SchedulerDemand struct {
	Enabled   int64   `json:"enabled"`
	Backlog   int64   `json:"backlog"`
	Rate      float64 `json:"rate"`
	OldestDue *int64  `json:"oldest_due"`
}

// SchedulingDemand 在一次 SQL 快照中读取周期总需求与排除在途的到期积压。
func (s *Store) SchedulingDemand(ctx context.Context, platform string, now time.Time, running []string) (SchedulerDemand, error) {
	keys, err := json.Marshal(running)
	if err != nil {
		return SchedulerDemand{}, err
	}
	var d SchedulerDemand
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(1.0/MAX(interval_seconds,60)),0),
COALESCE(SUM(CASE WHEN next_run_at<=? AND target_type||':'||target_id NOT IN (SELECT value FROM json_each(?) WHERE value IS NOT NULL) THEN 1 ELSE 0 END),0),
MIN(CASE WHEN next_run_at<=? AND target_type||':'||target_id NOT IN (SELECT value FROM json_each(?) WHERE value IS NOT NULL) THEN next_run_at END)
FROM tracking_targets WHERE enabled=1 AND platform=?`, now.UnixMilli(), string(keys), now.UnixMilli(), string(keys), platform).Scan(&d.Enabled, &d.Rate, &d.Backlog, &d.OldestDue)
	return d, err
}

// NextScheduledTarget 排除所有在途目标，再取一个最早到期目标，不预取整批旧配置。
func (s *Store) NextScheduledTarget(ctx context.Context, platform string, now time.Time, running []string) (Target, bool, error) {
	keys, err := json.Marshal(running)
	if err != nil {
		return Target{}, false, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT platform,target_type,target_id,interval_seconds,next_run_at,last_run_at,enabled,created_at FROM tracking_targets
WHERE platform=? AND enabled=1 AND next_run_at<=? AND target_type||':'||target_id NOT IN (SELECT value FROM json_each(?) WHERE value IS NOT NULL) ORDER BY next_run_at,target_type,target_id LIMIT 1`, platform, now.UnixMilli(), string(keys))
	if err != nil {
		return Target{}, false, err
	}
	defer rows.Close()
	targets, err := scanTargets(rows)
	if err != nil || len(targets) == 0 {
		return Target{}, false, err
	}
	return targets[0], true, nil
}

// MarkScheduledRun 不覆盖执行期间的删除、暂停和周期修改；未执行不能调用。
func (s *Store) MarkScheduledRun(ctx context.Context, t Target, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tracking_targets SET last_run_at=?,next_run_at=?+interval_seconds*1000
WHERE platform=? AND target_type=? AND target_id=? AND enabled=1 AND next_run_at=?`, at.UnixMilli(), at.UnixMilli(), t.Platform, t.TargetType, t.TargetID, t.NextRunAt)
	return err
}

// CheckScheduledTarget 在登记执行后复核目标，防止使用删除、暂停或改周期前的预取快照。
func (s *Store) CheckScheduledTarget(ctx context.Context, t Target) (Target, bool, error) {
	current, exists, err := s.TrackingTarget(ctx, t.Platform, t.TargetType, t.TargetID)
	return current, exists && current.Enabled && current.NextRunAt == t.NextRunAt, err
}
