// 下载请求消费者执行网络预检。正式下载循环无需等待下一条请求解析，反之亦然。
package download

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/taskqueue"
)

var retryDelays = [...]time.Duration{5 * time.Second, 15 * time.Second, time.Minute}

func (s *Service) consume(ctx context.Context) {
	q := s.intake.q
	for {
		d, err := q.Receive(ctx)
		if err != nil {
			return
		}
		s.intake.mu.Lock()
		s.intake.stats.LastQueueMs = time.Since(d.Created).Milliseconds()
		s.intake.mu.Unlock()
		if err = s.transferRequest(d); err == nil || d.Context.Err() != nil {
			continue
		}
		var upstream *bilibili.Error
		if errors.As(err, &upstream) {
			switch upstream.Code {
			case "network", "upstream":
				if d.Attempts < len(retryDelays) {
					if q.Retry(d.Token, time.Now().Add(retryDelays[d.Attempts]), upstream.Message) == nil {
						s.intake.mu.Lock()
						s.intake.stats.Retries++
						s.intake.mu.Unlock()
					}
					continue
				}
			case "rate_limited", "restricted":
				delay := max(time.Minute, upstream.RetryAfter)
				if upstream.Code == "restricted" {
					delay = max(delay, 15*time.Minute)
				}
				if q.Defer(d.Token, time.Now().Add(delay), upstream.Message) == nil {
					s.intake.mu.Lock()
					s.intake.stats.Cooldowns++
					s.intake.mu.Unlock()
				}
				continue
			}
		}
		// 暂停和取消会撤销原凭证。迟到的失败不能覆盖用户决定。
		_ = q.Fail(d.Token, err.Error())
	}
}

func (s *Service) transferRequest(d delivery) error {
	// 先核对已交接记录。确认丢失后的重新投递不应再次依赖网络。
	s.mu.Lock()
	for _, t := range s.state.Tasks {
		if t.ID == d.ID {
			defer s.mu.Unlock()
			if t.BV != d.Key {
				return conflict
			}
			return s.confirm(d)
		}
	}
	s.mu.Unlock()
	cookie := s.cookie()
	if d.Payload.session != sha256.Sum256([]byte(cookie)) {
		return errors.New("请恢复提交时的账号会话后重试，或取消后重新提交")
	}
	var times bilibili.RequestTimes
	v, account, err := s.previewWith(bilibili.MeasureRequests(d.Context, &times), d.Key, cookie)
	s.intake.mu.Lock()
	s.intake.stats.LastGateMs = times.Wait.Milliseconds()
	s.intake.stats.LastHTTPMs = times.HTTP.Milliseconds()
	s.intake.stats.LastRequests = times.Requests
	s.intake.mu.Unlock()
	if err != nil {
		return err
	}
	return s.accept(d, v, account)
}

// accept 与控制操作串行，网络访问在锁外。只在正式记录提交成功后才移除消息。
func (s *Service) accept(d delivery, v Info, account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.intake.q
	if !q.Current(d.Token) || d.Context.Err() != nil {
		return taskqueue.ErrStale
	}
	i := d.Payload
	if s.moving || i.session != sha256.Sum256([]byte(s.cookie())) {
		return errors.New("目录或账号会话已变更")
	}
	if v.Bvid != d.Key || !i.matchesCIDs(v) {
		return errors.New("投稿分 P 已变化，请重新选择")
	}
	if a, ok := s.state.Archives[d.Key]; ok && a.Dir != i.dir {
		return errors.New("投稿目录已变更，请取消后重新提交")
	}
	sequence := 1
	for _, t := range s.state.Tasks {
		if t.BV != d.Key {
			continue
		}
		if t.ID == d.ID {
			return s.confirm(d)
		}
		if t.active() {
			return conflict
		}
		sequence = max(sequence, t.Sequence+1)
	}
	t := Task{ID: d.ID, Created: d.Created.Unix(), Sequence: sequence, Options: i.expand(v), Info: v, Dir: i.dir, Account: account, Status: "等待中"}
	if err := buildItems(&t); err != nil {
		return err
	}
	old := s.state.Tasks
	if d.Priority {
		s.state.Tasks = append([]Task{t}, old...)
	} else {
		s.state.Tasks = append(old, t)
	}
	start, previousFault := time.Now(), s.fault
	err := s.save()
	elapsed := time.Since(start)
	s.intake.mu.Lock()
	s.intake.stats.LastSaveMs = elapsed.Milliseconds()
	s.intake.mu.Unlock()
	if err != nil {
		// 本次建单已回滚，不能让它阻塞更早的正式任务。
		s.state.Tasks, s.fault = old, previousFault
		return errors.New("无法保存正式下载任务，请检查工作目录后重试")
	}
	return s.confirm(d)
}

// 持有 Service.mu 时调用。只有正式记录已经提交，才能补确认。
func (s *Service) accepted(id string) bool {
	for _, t := range s.state.Tasks {
		if t.ID == id {
			return true
		}
	}
	return false
}

func (s *Service) confirm(d delivery) error {
	q := s.intake.q
	if err := q.Ack(d.Token); err != nil && q.Current(d.Token) {
		return q.Defer(d.Token, time.Now().Add(time.Second), "等待确认已保存的下载任务")
	}
	return nil
}
