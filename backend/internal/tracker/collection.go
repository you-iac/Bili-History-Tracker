// collection.go 聚合真实调度结果，独立于调度轮次采样视频积压。见 docs/dashboard.md。
package tracker

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"bili-history-tracker/backend/internal/storage"
)

const (
	collectionTick = 30 * time.Second
	collectionSpan = 30 * time.Minute
	realtimeSlots  = int(time.Hour / collectionTick)
	retryHistory   = 24 * time.Hour
)

// CollectionPoint 是一个 30 秒窗口内的调度结果、成功耗时和可选的视频积压采样。
// SuccessDurationMS 只累计成功目标，页面用 SuccessDurationMS / Success 计算平均成功耗时。
type CollectionPoint struct {
	Started           int64  `json:"started"`
	At                int64  `json:"at"`
	Success           int64  `json:"success"`
	SuccessDurationMS int64  `json:"success_duration_ms"`
	Failure           int64  `json:"failure"`
	Backlog           *int64 `json:"backlog"`
}

// CollectionLive 是从当前进程启动以来可用的最近一小时统计。
type CollectionLive struct {
	StartAt int64                 `json:"from"`
	Bucket  int64                 `json:"bucket_ms"`
	Now     int64                 `json:"now"`
	Points  []CollectionPoint     `json:"points"`
	Backlog *storage.VideoBacklog `json:"backlog"`
}

// CollectionActivity 保留有界的实时窗口和待写入的半小时摘要。
// 调度器只更新内存，采样与数据库写入由单独的循环负责。
type CollectionActivity struct {
	tracker *Tracker
	started time.Time
	writeID string
	mu      sync.Mutex
	live    [realtimeSlots]CollectionPoint
	pending map[int64]storage.CollectionWindow
	backlog *storage.VideoBacklog
}

func (a *CollectionActivity) point(at time.Time) *CollectionPoint {
	bucket := at.Truncate(collectionTick).UnixMilli()
	slot := &a.live[bucket/collectionTick.Milliseconds()%int64(len(a.live))]
	if slot.At != bucket {
		*slot = CollectionPoint{At: bucket}
	}
	return slot
}

func (a *CollectionActivity) record(success bool, elapsed time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// 取时刻与落桶共用一把锁，避免刷新刚封口的窗口后出现迟到计数。
	at := time.Now()
	point := a.point(at)
	key := at.Truncate(collectionSpan).UnixMilli()
	window := a.pending[key]
	window.StartAt = key
	if success {
		point.Success++
		window.Success++
		// 失败目标的耗时主要是超时，混入平均会失真，只统计成功目标。
		ms := max(0, elapsed.Milliseconds())
		point.SuccessDurationMS += ms
		window.SuccessDurationMS += ms
	} else {
		point.Failure++
		window.Failure++
	}
	a.pending[key] = window
}

func (a *CollectionActivity) start(at time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.point(at).Started++
}

func (a *CollectionActivity) observe(at time.Time, sample *storage.VideoBacklog) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := at.Truncate(collectionSpan).UnixMilli()
	window := a.pending[key]
	window.StartAt = key
	if sample != nil {
		a.backlog = sample
		a.point(at).Backlog = &sample.Count
		window.Backlog, window.SampledAt = &sample.Count, &sample.At
		if window.Peak == nil || sample.Count > *window.Peak {
			window.Peak = &sample.Count
		}
	}
	a.pending[key] = window
}

// Live 返回当前桶和之前 119 个桶的时间轴。启动前的桶缺失，运行期空闲桶计为零。
func (a *CollectionActivity) Live() CollectionLive {
	a.mu.Lock()
	defer a.mu.Unlock()
	at := time.Now()
	last := at.Truncate(collectionTick)
	first := last.Add(-time.Duration(realtimeSlots-1) * collectionTick)
	result := CollectionLive{StartAt: first.UnixMilli(), Now: at.UnixMilli(), Bucket: collectionTick.Milliseconds(),
		Points: make([]CollectionPoint, 0, realtimeSlots), Backlog: a.backlog}
	start := a.started.Truncate(collectionTick)
	if first.After(start) {
		start = first
	}
	for t := start; !t.After(last); t = t.Add(collectionTick) {
		key := t.UnixMilli()
		point := a.live[key/collectionTick.Milliseconds()%int64(len(a.live))]
		if point.At != key {
			point = CollectionPoint{At: key}
		}
		result.Points = append(result.Points, point)
	}
	return result
}

// Run 在启动时和每个 30 秒边界尝试采样。只有已经闭合的窗口会写入 SQLite。
func (a *CollectionActivity) Run(ctx context.Context) {
	for ctx.Err() == nil {
		at := time.Now()
		sampleCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		sample, err := a.tracker.store.DueVideoBacklog(sampleCtx, a.tracker.platform, at, a.tracker.runningVideoIDs())
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.warn("backlog_sample_failed", err.Error())
			a.observe(at, nil)
		} else {
			a.observe(at, &sample)
		}
		writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := a.flush(writeCtx, time.Now(), false); err != nil && ctx.Err() == nil {
			a.warn("history_write_failed", err.Error())
		}
		cancel()
		timer := time.NewTimer(time.Until(at.Truncate(collectionTick).Add(collectionTick)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// Flush 保存未写入的窗口和当前部分窗口。调用前须停止采样和调度。
func (a *CollectionActivity) Flush(ctx context.Context) error {
	return a.flush(ctx, time.Now(), true)
}

func (a *CollectionActivity) flush(ctx context.Context, now time.Time, includeCurrent bool) error {
	current := now.Truncate(collectionSpan).UnixMilli()
	cutoff := now.Add(-retryHistory).Truncate(collectionSpan).UnixMilli()
	a.mu.Lock()
	windows := make([]storage.CollectionWindow, 0)
	expired := false
	for key, window := range a.pending {
		if key < cutoff {
			delete(a.pending, key)
			expired = true
			continue
		}
		if key < current || (includeCurrent && key == current) {
			start := max(key, a.started.UnixMilli())
			end := min(key+collectionSpan.Milliseconds(), now.UnixMilli())
			window.ObservedMS = max(0, end-start)
			windows = append(windows, window)
		}
	}
	a.mu.Unlock()
	if expired {
		a.warn("history_window_expired", "部分统计窗口在 24 小时内未能写入")
	}
	sort.Slice(windows, func(i, j int) bool { return windows[i].StartAt < windows[j].StartAt })
	for _, window := range windows {
		if err := a.tracker.store.SaveCollectionWindow(ctx, a.tracker.platform, a.writeID, window); err != nil {
			return err
		}
		a.mu.Lock()
		delete(a.pending, window.StartAt)
		a.mu.Unlock()
	}
	return nil
}

func (a *CollectionActivity) warn(message, detail string) {
	a.tracker.log.Add(Entry{Level: "warn", Action: "collection_activity", Message: message, Detail: detail})
}

func (t *Tracker) runningVideoIDs() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]string, 0)
	for key := range t.running {
		if id, ok := strings.CutPrefix(key, "video:"); ok {
			ids = append(ids, id)
		}
	}
	return ids
}
