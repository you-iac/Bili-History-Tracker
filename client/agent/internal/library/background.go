// background.go 共用定时唤醒和退出管理，历史与投稿各有一个执行槽，长历史任务不阻塞 UP。
// 平台请求由同一个适配器节流；每类任务仍保留自己的目标、周期和预算。
package library

import (
	"context"
	"sync"
	"time"
)

// RunBackground 绑定 Agent 生命周期。调用者取消 ctx 后，本方法等待所有工作退出。
func (s *Service) RunBackground(ctx context.Context) {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	historyDone := make(chan error, 1)
	uploadsDone := make(chan error, 1)
	historyRunning, uploadsRunning := false, false
	var historyDue time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-historyDone:
			historyRunning = false
			historyDue = time.Now().Add(s.interactionInterval())
			continue
		case err := <-uploadsDone:
			uploadsRunning = false
			s.uploads.mu.Lock()
			s.uploads.runtimeError = ""
			if err != nil && ctx.Err() == nil {
				s.uploads.runtimeError = err.Error()
			}
			s.uploads.mu.Unlock()
			continue
		case <-s.interactionWake:
			historyDue = time.Time{}
		case <-s.uploads.wake:
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		cfg, _, problem := s.reloadBackground()
		s.mu.Lock()
		source := s.uploadSource
		s.mu.Unlock()
		if source != nil {
			source.SetUploadRequestInterval(time.Duration(cfg.Scheduler.MinRequestIntervalMS) * time.Millisecond)
		}
		if !historyRunning && !time.Now().Before(historyDue) && s.InteractionSettings().Enabled {
			historyRunning = true
			workers.Add(1)
			go func() { defer workers.Done(); historyDone <- s.runInteractionsOnce(ctx, false) }()
		}
		if !uploadsRunning && problem == "" && cfg.NewUploads.Enabled && source != nil {
			uploadsRunning = true
			workers.Add(1)
			go func() { defer workers.Done(); uploadsDone <- s.RunUploadsRound(ctx) }()
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(time.Duration(cfg.Scheduler.TickSeconds) * time.Second)
	}
}
