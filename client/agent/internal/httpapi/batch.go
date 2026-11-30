// batch.go 接入关注本页的有界批量确认，扫描资料在网络请求前由Agent捕获。
// 继承会话/来源/CSRF保护，不接收网页元数据，不更改单条关注。见 docs/client-batch-follow.md。
package httpapi

import (
	"math"
	"net/http"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/library"
)

func (s *Server) followBatch(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IDs       []string `json:"ids"`
		CreatorID string   `json:"creator_id,omitempty"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.CreatorID != "" {
		id, err := library.Normalize("creator", input.CreatorID)
		if err != nil || id != input.CreatorID {
			apiError(w, 400, "invalid_input", "UP标识无效。")
			return
		}
	}
	result := s.service.Result(0, math.MaxInt)
	if input.CreatorID != "" && (result.Job == nil || result.Job.CreatorID != input.CreatorID) {
		apiError(w, 409, "scan_changed", "扫描结果已切换，请重新读取投稿列表。")
		return
	}
	owner := ""
	videos := map[string]bilibili.Video{}
	if result.Job != nil {
		owner = result.Job.CreatorID
		wanted := map[string]bool{}
		for _, id := range input.IDs {
			wanted[id] = true
		}
		for _, video := range result.Videos {
			if wanted[video.ID] {
				videos[video.ID] = video
			}
		}
	}
	reply, err := s.library.FollowBatch(r.Context(), input.IDs, owner, videos)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, reply)
}
