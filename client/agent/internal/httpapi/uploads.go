// uploads.go 暴露本地新投稿、任务覆盖和显式关注；检查请求只唤醒有预算的后台队列。
package httpapi

import (
	"io"
	"net/http"
	"strconv"

	"bili-history-tracker/client/agent/internal/library"
)

func (s *Server) uploadRoutes() {
	s.mux.HandleFunc("GET /api/new-uploads/creators", func(w http.ResponseWriter, r *http.Request) {
		page, e := positivePage(r, "page")
		limit, le := boundedLimit(r, "limit")
		q, qe := library.SearchQuery("video", r.URL.Query().Get("q"))
		if e != nil || le != nil || qe != nil || len(q) > 300 {
			apiError(w, 400, "invalid_input", "新投稿查询条件无效。")
			return
		}
		data, e := s.library.NewUploadCreators(q, r.URL.Query().Get("sort"), page, limit)
		if e != nil {
			writeError(w, e)
			return
		}
		writeJSON(w, 200, map[string]any{"catalog": data, "configured": s.service.Config().Configured})
	})
	s.mux.HandleFunc("GET /api/new-uploads/creators/{id}/videos", func(w http.ResponseWriter, r *http.Request) {
		owner, oe := library.Normalize("creator", r.PathValue("id"))
		page, pe := positivePage(r, "page")
		q, qe := library.SearchQuery("video", r.URL.Query().Get("q"))
		limit := 5
		var le error
		if raw := r.URL.Query().Get("limit"); raw != "" {
			limit, le = strconv.Atoi(raw)
		}
		if oe != nil || pe != nil || qe != nil || le != nil || limit < 1 || limit > 20 || len(q) > 300 {
			apiError(w, 400, "invalid_input", "UP 投稿查询条件无效。")
			return
		}
		data, e := s.library.NewUploadVideos(q, owner, page, limit)
		if e != nil {
			writeError(w, e)
			return
		}
		writeJSON(w, 200, data)
	})
	s.mux.HandleFunc("GET /api/new-uploads/schema", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/schema+json")
		_, _ = io.WriteString(w, library.BackgroundSchema())
	})
	s.mux.HandleFunc("GET /api/new-uploads", func(w http.ResponseWriter, r *http.Request) {
		page, e := positivePage(r, "page")
		limit, le := boundedLimit(r, "limit")
		q, qe := library.SearchQuery("video", r.URL.Query().Get("q"))
		owner := r.URL.Query().Get("creator_id")
		var oe error
		if owner != "" {
			owner, oe = library.Normalize("creator", owner)
		}
		if e != nil || le != nil || qe != nil || oe != nil || len(q) > 300 {
			apiError(w, 400, "invalid_input", "新投稿查询条件无效。")
			return
		}
		data, e := s.library.NewUploads(q, owner, page, limit)
		if e != nil {
			writeError(w, e)
			return
		}
		writeJSON(w, 200, map[string]any{"catalog": data, "configured": s.service.Config().Configured})
	})
	s.mux.HandleFunc("GET /api/new-uploads/checks", func(w http.ResponseWriter, r *http.Request) {
		page, e := positivePage(r, "page")
		limit, le := boundedLimit(r, "limit")
		if e != nil || le != nil {
			apiError(w, 400, "invalid_input", "页码无效。")
			return
		}
		items, total, e := s.library.UploadChecks(page, limit)
		if e != nil {
			writeError(w, e)
			return
		}
		writeJSON(w, 200, map[string]any{"items": items, "total": total})
	})
	s.mux.HandleFunc("POST /api/new-uploads/check", func(w http.ResponseWriter, r *http.Request) {
		s.library.RequestUploadsCheck()
		writeJSON(w, 202, map[string]bool{"queued": true})
	})
	s.mux.HandleFunc("POST /api/new-uploads/{id}/follow", func(w http.ResponseWriter, r *http.Request) {
		id, e := library.Normalize("video", r.PathValue("id"))
		if e != nil {
			writeError(w, e)
			return
		}
		f, e := s.library.FollowUpload(r.Context(), id)
		if e != nil {
			writeError(w, e)
			return
		}
		writeJSON(w, 200, f)
	})
}
