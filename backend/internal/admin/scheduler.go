// scheduler.go 为本机后台提供调度控制状态、临时配置修改与本次运行决策历史，不触发上游查询。
// 写入沿用同源 JSON 约束，版本冲突不会覆盖其他修改。见 docs/dashboard.md。
package admin

import (
	"errors"
	"log"
	"net/http"
	"time"

	"bili-history-tracker/backend/internal/tracker"
)

func (s *Server) schedulerControl(w http.ResponseWriter, r *http.Request) {
	if s.tracker == nil {
		writeJSON(w, 503, map[string]string{"error": "调度器暂不可用"})
		return
	}
	c, err := s.tracker.SchedulerControl()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "无法读取调度配置"})
		return
	}
	if r.Method == http.MethodPost {
		if !sameOriginJSON(w, r) {
			return
		}
		var request struct {
			Version int64                   `json:"version"`
			Config  tracker.SchedulerConfig `json:"config"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		if err = request.Config.Validate(); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if err = c.Update(r.Context(), request.Version, request.Config, time.Now()); err != nil {
			if errors.Is(err, tracker.ErrSchedulerConflict) {
				writeJSON(w, 409, map[string]string{"error": err.Error()})
			} else {
				log.Printf("apply scheduler: %v", err)
				writeJSON(w, 500, map[string]string{"error": "无法应用调度设置，请稍后重试。"})
			}
			return
		}
	}
	writeJSON(w, 200, struct {
		Snapshot any                         `json:"snapshot"`
		History  []tracker.SchedulerDecision `json:"history"`
		Now      int64                       `json:"now"`
	}{c.Snapshot(), c.History(), time.Now().UnixMilli()})
}
