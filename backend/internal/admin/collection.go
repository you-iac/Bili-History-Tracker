// collection.go 为管理页提供只读的实时采集统计与 SQLite 历史窗口。见 docs/dashboard.md。
package admin

import (
	"log"
	"net/http"
	"time"

	"bili-history-tracker/backend/internal/storage"
)

func (s *Server) collectionActivity(w http.ResponseWriter, r *http.Request) {
	rangeName := r.URL.Query().Get("range")
	if rangeName == "" || rangeName == "live" {
		if s.tracker == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "实时统计暂不可用"})
			return
		}
		writeJSON(w, http.StatusOK, s.tracker.CollectionActivity().Live())
		return
	}

	days := map[string]int{"24h": 1, "7d": 7, "30d": 30}[rangeName]
	if days == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的统计范围"})
		return
	}
	const bucket = 30 * time.Minute
	now := time.Now()
	to := now.Truncate(bucket).Add(bucket)
	from := to.Add(-time.Duration(days) * 24 * time.Hour)
	windows, err := s.store.CollectionHistory(r.Context(), s.platform, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		log.Printf("read collection history: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法读取采集历史"})
		return
	}
	var backlog *storage.VideoBacklog
	if s.tracker != nil {
		backlog = s.tracker.CollectionActivity().Live().Backlog
	}
	writeJSON(w, http.StatusOK, struct {
		From    int64                      `json:"from"`
		Bucket  int64                      `json:"bucket_ms"`
		Now     int64                      `json:"now"`
		Points  []storage.CollectionWindow `json:"points"`
		Backlog *storage.VideoBacklog      `json:"backlog"`
	}{from.UnixMilli(), bucket.Milliseconds(), now.UnixMilli(), windows, backlog})
}
