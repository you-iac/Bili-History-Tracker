// pending.go 分批核对关注和重试申请，不采集本地周期指标。
// 每轮最多3项，失败指数退避至15分钟；申请幂等且可取消。见 docs/client-workspace.md。
package library

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// pendingCandidatesLocked 给申请两项、复核一项份额，空闲份额可借用；组内最久未核对优先。
// 新增项目不能挤占全部旧确认复核；退避、人工处理和在途项目不占份额。
func (s *Service) pendingCandidatesLocked(now time.Time) []Follow {
	if s.state.ServerURL == "" {
		return nil
	}
	lanes := [][]Follow{{}, {}}
	for lane := range lanes {
		if s.records != nil {
			where := "attention=0 AND pending=? AND next_attempt<=? AND (pending=1 OR checked<=? OR run_id<>?)"
			pending := lane == 0
			lanes[lane] = s.selectFollowsLocked(where, []any{pending, now.UnixMilli(), now.Add(-15 * time.Minute).UnixMilli(), s.state.session}, "ORDER BY max(added/1000000,checked,next_attempt),added,kind,id LIMIT "+fmt.Sprint(3+len(s.inFlight)))
		} else {
			for _, f := range s.state.Follows {
				due := f.CheckedAt == nil || now.Sub(*f.CheckedAt) >= 15*time.Minute
				if f.Pending == (lane == 0) && !f.NeedsAttention && (f.Pending || due) && (f.NextAttempt == nil || !f.NextAttempt.After(now)) {
					lanes[lane] = append(lanes[lane], f)
				}
			}
			sort.SliceStable(lanes[lane], func(i, j int) bool {
				a, b := lanes[lane][i], lanes[lane][j]
				priority := func(f Follow) time.Time {
					at := f.AddedAt
					if f.CheckedAt != nil && f.CheckedAt.After(at) {
						at = *f.CheckedAt
					}
					if f.NextAttempt != nil && f.NextAttempt.After(at) {
						at = *f.NextAttempt
					}
					return at
				}
				if aa, bb := priority(a), priority(b); !aa.Equal(bb) {
					return aa.Before(bb)
				}
				if !a.AddedAt.Equal(b.AddedAt) {
					return a.AddedAt.Before(b.AddedAt)
				}
				return targetKey(a.Kind, a.ID) < targetKey(b.Kind, b.ID)
			})
		}
		filtered := []Follow{}
		for _, f := range lanes[lane] {
			if !s.inFlight[targetKey(f.Kind, f.ID)] {
				filtered = append(filtered, f)
			}
		}
		lanes[lane] = filtered
	}
	result := []Follow{}
	for _, lane := range []int{0, 0, 1, 0, 1, 1} {
		if len(result) == 3 {
			break
		}
		if len(lanes[lane]) > 0 {
			result = append(result, lanes[lane][0])
			lanes[lane] = lanes[lane][1:]
		}
	}
	return result
}

// RunPending 与Agent主生命周期绑定，启动及连接更改后处理待提交项；无需网页保持打开。
func (s *Service) RunPending(ctx context.Context) {
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-timer.C:
		}
		s.mu.Lock()
		pending := s.pendingCandidatesLocked(time.Now())
		s.mu.Unlock()
		refreshed := map[string][]string{}
		for _, f := range pending {
			if ctx.Err() != nil {
				return
			}
			attempt, cancel := context.WithTimeout(ctx, reconcileTimeout)
			_, err := s.Reconcile(attempt, f.Kind, f.ID, false)
			cancel()
			if err == nil {
				if s.current != nil {
					refreshed[f.Kind] = append(refreshed[f.Kind], f.ID)
					continue
				}
				refresh, cancel := context.WithTimeout(ctx, refreshTimeout)
				_, _ = s.Refresh(refresh, f.Kind, f.ID)
				cancel()
			}
		}
		for _, kind := range []string{"creator", "video"} {
			if ids := refreshed[kind]; len(ids) > 0 && ctx.Err() == nil {
				refresh, cancel := context.WithTimeout(ctx, refreshTimeout)
				_, _ = s.SyncSummaries(refresh, kind, ids...)
				cancel()
			}
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(30 * time.Second)
	}
}
