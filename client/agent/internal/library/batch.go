// batch.go 为关注本页提供“远端确认后落盘”的独立流程，不创建待提交的私人关注。
// 失败项由页面保留；忽略尾项继续，结果未知时下次先查状态。见 docs/client-batch-follow.md。
package library

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/remote"
)

type BatchFollowResult struct {
	ID      string `json:"id"`
	OK      bool   `json:"ok"`
	Ignored bool   `json:"ignored,omitempty"`
	Error   string `json:"error,omitempty"`
}

type BatchFollowReply struct {
	Results []BatchFollowResult `json:"results"`
}

type batchFollowCall struct {
	cancelled bool
}

// cancelBatchFollow 在持锁时调用；取关/另一条显式新增使旧批量结果失效。
func (s *Service) cancelBatchFollow(kind, id string) {
	if call := s.batchRequests[kind+":"+id]; call != nil {
		call.cancelled = true
	}
}

// FollowBatch 接受1至10个不同视频ID；扫描资料须由受信Agent捕获，不接受网页上传元数据。
// 单条Follow行为不变。所有网络操作在锁外，成功项一次原子保存；切服/取关后不回写。
func (s *Service) FollowBatch(ctx context.Context, ids []string, owner string, videos map[string]bilibili.Video) (BatchFollowReply, error) {
	if len(ids) < 1 || len(ids) > remote.BatchLimit {
		return BatchFollowReply{}, &Error{Message: "每批需要1至10个不同视频ID。", Status: 400}
	}
	seen := map[string]bool{}
	for _, id := range ids {
		normalized, err := Normalize("video", id)
		if err != nil || normalized != id || seen[id] {
			return BatchFollowReply{}, &Error{Message: "视频ID无效或重复。", Status: 400}
		}
		seen[id] = true
	}
	ctx, cancel := context.WithTimeout(ctx, reconcileTimeout)
	defer cancel()
	reply := BatchFollowReply{Results: make([]BatchFollowResult, len(ids))}
	calls := map[string]*batchFollowCall{}
	checks := map[string]bool{}
	s.mu.Lock()
	base, epoch := s.state.ServerURL, s.serverEpoch
	count := s.countLocked()
	if err := s.readErrorLocked(); err != nil {
		s.mu.Unlock()
		return BatchFollowReply{}, err
	}
	existing := map[string]bool{}
	for _, f := range s.followSliceLocked("video", ids...) {
		existing[f.Kind+":"+f.ID] = true
	}
	// 读取失败不能作为“尚未关注”，登记在途与发送远端申请前先返回错误。
	if err := s.readErrorLocked(); err != nil {
		s.mu.Unlock()
		return reply, err
	}
	for i, id := range ids {
		key := "video:" + id
		reply.Results[i].ID = id
		switch {
		case existing[key]:
			reply.Results[i].OK = true
		case base == "":
			reply.Results[i].Error = "请先配置服务器地址。"
		case s.inFlight[key]:
			reply.Results[i].Error = "目标正在核对，请稍后重试。"
		case count+len(calls) >= maxFollows:
			reply.Results[i].Error = "本地关注已达100000项上限。"
		default:
			call := &batchFollowCall{}
			calls[id], s.batchRequests[key] = call, call
			s.inFlight[key] = true
			checks[id] = s.batchUncertain[key]
		}
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for id := range calls {
			delete(s.inFlight, "video:"+id)
			delete(s.batchRequests, "video:"+id)
		}
	}()
	markUncertain := func(id string, uncertain bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if epoch == s.serverEpoch {
			if uncertain {
				s.batchUncertain["video:"+id] = true
			} else {
				delete(s.batchUncertain, "video:"+id)
			}
		}
	}
	confirmed := map[string]remote.Status{}
	positions := []int{}
	targets := []remote.BatchTarget{}
	for i, id := range ids {
		if calls[id] == nil {
			continue
		}
		s.mu.Lock()
		valid := epoch == s.serverEpoch && !calls[id].cancelled
		s.mu.Unlock()
		if !valid {
			reply.Results[i].Error = "服务器或本地关注已改变，请重新关注。"
			continue
		}
		if checks[id] {
			status, err := s.client.Status(ctx, base, "video", id)
			if err != nil {
				reply.Results[i].Error = err.Error()
				continue
			}
			if status.Tracking {
				confirmed[id] = status
				continue
			}
			markUncertain(id, false)
			if status.TrackingState == "paused" {
				reply.Results[i].Error = "目标已被服务器暂停，请联系管理员。"
				continue
			}
		}
		positions = append(positions, i)
		targets = append(targets, remote.BatchTarget{Kind: "video", ID: id})
	}
	// 状态读取期间也可能切服/取关，实际提交前再次筛掉失效目标。
	eligible, activePositions := []remote.BatchTarget{}, []int{}
	s.mu.Lock()
	for n, target := range targets {
		if epoch != s.serverEpoch || calls[target.ID].cancelled {
			reply.Results[positions[n]].Error = "服务器或本地关注已改变，请重新关注。"
			continue
		}
		eligible = append(eligible, target)
		activePositions = append(activePositions, positions[n])
		s.batchUncertain["video:"+target.ID] = true
	}
	s.mu.Unlock()
	targets, positions = eligible, activePositions
	if len(targets) > 0 {
		batch, err := s.client.SubmitBatch(ctx, base, targets)
		for n, i := range positions {
			id := ids[i]
			switch {
			case err != nil:
				reply.Results[i].Error = err.Error()
				var failure *remote.Error
				if errors.As(err, &failure) && failure.Outcome == "not_applied" {
					markUncertain(id, false)
				}
			case n >= len(batch.Results):
				reply.Results[i].Ignored = true
				markUncertain(id, false)
			case batch.Results[n].Error != nil:
				failure := batch.Results[n].Error
				reply.Results[i].Error = failure.Error()
				markUncertain(id, failure.Outcome != "not_applied" && failure.Outcome != "confirmed")
			default:
				confirmed[id] = *batch.Results[n].Status
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.copyState()
	count = s.countLocked()
	if err := s.readErrorLocked(); err != nil {
		return reply, err
	}
	added := []int{}
	for i, id := range ids {
		status, ok := confirmed[id]
		if !ok {
			continue
		}
		if epoch != s.serverEpoch || calls[id].cancelled {
			reply.Results[i].Error = "服务器或本地关注已改变，请重新关注。"
			continue
		}
		if count+len(added) >= maxFollows {
			reply.Results[i].Error = "本地关注已达100000项上限。"
			continue
		}
		now := time.Now().UTC()
		f := Follow{Identity: rand.Text(), Kind: "video", ID: id, AddedAt: now, CheckedAt: &now, Status: &status, ServerURL: base}
		if video, ok := videos[id]; ok {
			f.DiscoveryOwnerID, f.Discovery = owner, &video
		}
		next.Follows = append(next.Follows, f)
		added = append(added, i)
	}
	if len(added) > 0 {
		err := s.save(next)
		for _, i := range added {
			if err != nil {
				reply.Results[i].Error = err.Error()
			} else {
				reply.Results[i].OK = true
				delete(s.batchUncertain, "video:"+ids[i])
			}
		}
	}
	return reply, nil
}
