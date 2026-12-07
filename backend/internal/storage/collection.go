// collection.go 读取当前视频调度积压并保存半小时聚合记录。见 docs/dashboard.md。
package storage

import (
	"context"
	"encoding/json"
	"time"
)

// CollectionWindow 是一个半小时内的已完成结果、成功耗时与视频积压采样摘要。
// 积压字段为 nil 表示期间没有取得采样，0 表示确实没有积压。
// SuccessDurationMS 只累计成功目标，平均成功耗时 = SuccessDurationMS / Success。
type CollectionWindow struct {
	StartAt           int64  `json:"at"`
	Success           int64  `json:"success"`
	SuccessDurationMS int64  `json:"success_duration_ms"`
	Failure           int64  `json:"failure"`
	ObservedMS        int64  `json:"observed_ms"`
	Backlog           *int64 `json:"backlog"`
	Peak              *int64 `json:"backlog_peak"`
	SampledAt         *int64 `json:"sampled_at"`
}

// VideoBacklog 是已到期、待执行的视频数量和最早到期时刻。
type VideoBacklog struct {
	At        int64  `json:"at"`
	Count     int64  `json:"count"`
	OldestDue *int64 `json:"oldest_due"`
}

// DueVideoBacklog 在同一 SQL 快照里排除运行中的视频并计算总量和最早到期时刻。
func (s *Store) DueVideoBacklog(ctx context.Context, platform string, at time.Time, running []string) (VideoBacklog, error) {
	ids, err := json.Marshal(running)
	if err != nil {
		return VideoBacklog{}, err
	}
	sample := VideoBacklog{At: at.UnixMilli()}
	err = s.db.QueryRowContext(ctx, `
SELECT COUNT(*), MIN(next_run_at)
FROM tracking_targets
WHERE enabled = 1 AND next_run_at <= ? AND platform = ? AND target_type = 'video'
  AND target_id NOT IN (SELECT value FROM json_each(?) WHERE value IS NOT NULL)`,
		sample.At, platform, string(ids)).Scan(&sample.Count, &sample.OldestDue)
	return sample, err
}

// SaveCollectionWindow 合并同一半小时内不同运行时段的增量。
// 同一半小时内，每个服务进程用自己的 writeID 提交一次，重试沿用该 ID。
func (s *Store) SaveCollectionWindow(ctx context.Context, platform, writeID string, window CollectionWindow) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO collection_activity
    (platform, start_at, success, failure, success_duration_ms, observed_ms, backlog_last, backlog_peak, sampled_at, write_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(platform, start_at) DO UPDATE SET
    success = collection_activity.success + excluded.success,
    failure = collection_activity.failure + excluded.failure,
    success_duration_ms = collection_activity.success_duration_ms + excluded.success_duration_ms,
    observed_ms = MIN(1800000, collection_activity.observed_ms + excluded.observed_ms),
    backlog_last = CASE WHEN excluded.sampled_at >= COALESCE(collection_activity.sampled_at, 0)
                        THEN excluded.backlog_last ELSE collection_activity.backlog_last END,
    backlog_peak = CASE WHEN collection_activity.backlog_peak IS NULL THEN excluded.backlog_peak
                        WHEN excluded.backlog_peak IS NULL THEN collection_activity.backlog_peak
                        ELSE MAX(collection_activity.backlog_peak, excluded.backlog_peak) END,
    sampled_at = COALESCE(MAX(collection_activity.sampled_at, excluded.sampled_at),
                          collection_activity.sampled_at, excluded.sampled_at),
    write_id = excluded.write_id
WHERE collection_activity.write_id <> excluded.write_id`,
		platform, window.StartAt, window.Success, window.Failure, window.SuccessDurationMS, window.ObservedMS, window.Backlog, window.Peak, window.SampledAt, writeID)
	return err
}

// CollectionHistory 返回 [from, to) 内已写入的半小时窗口，按时间递增。
func (s *Store) CollectionHistory(ctx context.Context, platform string, from, to int64) ([]CollectionWindow, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT start_at, success, failure, success_duration_ms, observed_ms, backlog_last, backlog_peak, sampled_at
FROM collection_activity WHERE platform = ? AND start_at >= ? AND start_at < ? ORDER BY start_at`, platform, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	windows := []CollectionWindow{}
	for rows.Next() {
		var w CollectionWindow
		if err := rows.Scan(&w.StartAt, &w.Success, &w.Failure, &w.SuccessDurationMS, &w.ObservedMS, &w.Backlog, &w.Peak, &w.SampledAt); err != nil {
			return nil, err
		}
		windows = append(windows, w)
	}
	return windows, rows.Err()
}
