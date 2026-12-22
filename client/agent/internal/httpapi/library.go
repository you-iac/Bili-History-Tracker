// library.go 将本地关注和远程读取接入已有会话/来源/CSRF 保护，不将平台 Cookie 传给服务器。
// 提供公开工作台、自动关注和受保护的目录设置；见 docs/client-library.md、docs/client-workspace.md、docs/client-catalog.md。
package httpapi

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/library"
	"bili-history-tracker/client/agent/internal/remote"
)

func (s *Server) libraryRoutes() {
	s.detailSourceRoutes()
	s.mux.HandleFunc("POST /api/follows/batch", s.followBatch)
	s.mux.HandleFunc("POST /api/follows/refresh", func(w http.ResponseWriter, r *http.Request) {
		count, err := s.library.SyncSummaries(r.Context(), r.URL.Query().Get("kind"), r.URL.Query()["id"]...)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, map[string]int{"synced": count})
	})
	s.mux.HandleFunc("GET /api/creator-videos/{id}", s.creatorVideos)
	s.mux.HandleFunc("GET /api/images/{kind}/{id}", func(w http.ResponseWriter, r *http.Request) {
		seq := int64(0)
		var err error
		if raw := r.URL.Query().Get("seq"); raw != "" {
			seq, err = strconv.ParseInt(raw, 10, 64)
		}
		if err != nil || seq < 0 {
			apiError(w, 400, "invalid_input", "图片版本无效。")
			return
		}
		result, err := s.library.Image(r.Context(), r.PathValue("kind"), r.PathValue("id"), seq)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, result)
	})
	s.mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.store.DirectoryInfo()) })
	s.mux.HandleFunc("PUT /api/settings/directory", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Directory string `json:"data_directory"`
		}
		if !decode(w, r, &input) {
			return
		}
		if err := s.switchDirectory(input.Directory); err != nil {
			apiError(w, 400, "directory_error", err.Error())
			return
		}
		writeJSON(w, 200, s.store.DirectoryInfo())
	})
	s.mux.HandleFunc("GET /api/remote/connection", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"server_url": s.library.Connection()})
	})
	s.mux.HandleFunc("PUT /api/remote/connection", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			URL string `json:"server_url"`
		}
		if !decode(w, r, &input) {
			return
		}
		if err := s.library.Configure(input.URL); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"server_url": s.library.Connection()})
	})
	s.mux.HandleFunc("POST /api/remote/test", func(w http.ResponseWriter, r *http.Request) {
		if err := s.library.Test(r.Context()); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	s.mux.HandleFunc("GET /api/follows", s.follows)
	s.mux.HandleFunc("GET /api/overview", func(w http.ResponseWriter, r *http.Request) {
		data := s.library.Dashboard()
		if data.Error != "" {
			apiError(w, 500, "storage_error", data.Error)
			return
		}
		writeJSON(w, 200, data)
	})
	s.mux.HandleFunc("POST /api/overview/refresh", func(w http.ResponseWriter, r *http.Request) {
		read := s.library.RefreshOverview
		if r.URL.Query().Get("summary") == "1" {
			read = s.library.RefreshOverviewSummary
		}
		data, err := read(r.Context())
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, data)
	})
	s.mux.HandleFunc("GET /api/remote/search", func(w http.ResponseWriter, r *http.Request) {
		kind := r.URL.Query().Get("kind")
		page, pageErr := positivePage(r, "page")
		q, queryErr := library.SearchQuery(kind, r.URL.Query().Get("q"))
		if (kind != "creator" && kind != "video") || pageErr != nil || queryErr != nil || strings.TrimSpace(q) == "" || len(q) > 300 {
			apiError(w, 400, "invalid_input", "请输入有效的关键词或目标标识。")
			return
		}
		data, err := s.library.SearchRecorded(r.Context(), kind, q, page)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, data)
	})
	s.mux.HandleFunc("GET /api/remote/catalog", func(w http.ResponseWriter, r *http.Request) {
		page, err := positivePage(r, "page")
		q := r.URL.Query().Get("q")
		q, queryErr := library.SearchQuery(r.URL.Query().Get("kind"), q)
		order := r.URL.Query().Get("sort")
		owner := r.URL.Query().Get("owner")
		if owner != "" && queryErr == nil {
			_, queryErr = library.Normalize("creator", owner)
		}
		if err != nil || queryErr != nil || len(q) > 300 || !library.ValidSort(order) {
			apiError(w, 400, "invalid_input", "搜索条件或页码无效。")
			return
		}
		data, err := s.library.Search(r.Context(), r.URL.Query().Get("kind"), q, page, remote.CatalogOptions{Sort: order, OwnerID: owner})
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, data)
	})
	s.mux.HandleFunc("POST /api/follows", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		}
		if !decode(w, r, &input) {
			return
		}
		// 网络提交期间可能切换扫描任务，关注来源必须取用户发起操作时的上下文。
		var discovery *bilibili.Video
		owner := ""
		if input.Kind == "video" {
			id, _ := library.Normalize("video", input.ID)
			result := s.service.Result(0, math.MaxInt)
			if result.Job != nil {
				for _, v := range result.Videos {
					if v.ID == id {
						copy := v
						discovery = &copy
						owner = result.Job.CreatorID
						break
					}
				}
			}
		}
		f, err := s.library.Follow(r.Context(), input.Kind, input.ID)
		if err != nil {
			writeError(w, err)
			return
		}
		if discovery != nil {
			f, err = s.library.RememberDiscovery(f.ID, owner, *discovery)
			if err != nil {
				writeError(w, err)
				return
			}
		}
		writeJSON(w, 200, f)
	})
	s.mux.HandleFunc("DELETE /api/follows/{kind}/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.library.Remove(r.PathValue("kind"), r.PathValue("id")); err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	s.mux.HandleFunc("POST /api/follows/{kind}/{id}/refresh", func(w http.ResponseWriter, r *http.Request) {
		f, err := s.library.Refresh(r.Context(), r.PathValue("kind"), r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, f)
	})
	s.mux.HandleFunc("POST /api/follows/{kind}/{id}/submit", func(w http.ResponseWriter, r *http.Request) {
		f, err := s.library.Submit(r.Context(), r.PathValue("kind"), r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 200, f)
	})
	s.mux.HandleFunc("GET /api/library/{kind}/{id}", s.libraryDetail)
}
func (s *Server) follows(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	page, err := positivePage(r, "page")
	limit, limitErr := boundedLimit(r, "limit")
	q, queryErr := library.SearchQuery(kind, r.URL.Query().Get("q"))
	order, owner := r.URL.Query().Get("sort"), r.URL.Query().Get("owner")
	if owner != "" && queryErr == nil {
		_, queryErr = library.Normalize("creator", owner)
	}
	if err != nil || limitErr != nil || queryErr != nil || len(q) > 300 || !library.ValidSort(order) || (kind != "" && kind != "creator" && kind != "video") {
		apiError(w, 400, "invalid_input", "关注类型、页码或每页数量无效。")
		return
	}
	data := s.library.ListCatalog(kind, q, page, limit, r.URL.Query().Get("pending") == "1", order, owner)
	if data.Error != "" {
		apiError(w, 500, "storage_error", data.Error)
		return
	}
	writeJSON(w, 200, data)
}

// creatorVideos 组合已有扫描结果、本地关注和当前页已下载的视频，不启动扫描或下载。
func (s *Server) creatorVideos(w http.ResponseWriter, r *http.Request) {
	id, err := library.Normalize("creator", r.PathValue("id"))
	page, pageErr := positivePage(r, "page")
	limit, limitErr := boundedLimit(r, "limit")
	q, queryErr := library.SearchQuery("video", r.URL.Query().Get("q"))
	order, scope := r.URL.Query().Get("sort"), r.URL.Query().Get("scope")
	if err != nil || pageErr != nil || limitErr != nil || queryErr != nil || len(q) > 300 || !library.ValidSort(order) || (scope != "followed" && scope != "discovered") {
		apiError(w, 400, "invalid_input", "UP 投稿查询条件无效。")
		return
	}
	result := s.service.Result(0, math.MaxInt)
	elsewhere := result.Job != nil && result.Job.CreatorID != id && (result.Job.State == "running" || result.Job.State == "cancelling")
	if result.Job == nil || result.Job.CreatorID != id {
		result.Job = nil
		result.Videos = nil
	}
	var data any
	var ids []string
	if scope == "followed" {
		catalog := s.library.ListCatalog("video", q, page, limit, false, order, id, result.Videos)
		if catalog.Error != "" {
			apiError(w, 500, "storage_error", catalog.Error)
			return
		}
		data = catalog
		for _, item := range catalog.Items {
			ids = append(ids, item.ID)
		}
	} else {
		catalog := s.library.ScanCatalog(result.Videos, id, q, order, page, limit)
		if catalog.Error != "" {
			apiError(w, 500, "storage_error", catalog.Error)
			return
		}
		data = catalog
		for _, item := range catalog.Items {
			ids = append(ids, item.ID)
		}
	}
	downloaded := []string{}
	var stages any = map[string]any{}
	if s.downloads != nil {
		downloaded = s.downloads.DownloadedVideos(r.Context(), ids)
		stages = s.downloads.Stages(ids)
	}
	writeJSON(w, 200, map[string]any{"catalog": data, "downloaded": downloaded, "download_stages": stages, "job": result.Job, "configured": s.service.Config().Configured, "busy_elsewhere": elsewhere})
}
func boundedLimit(r *http.Request, name string) (int, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 12 || n > 48 {
		return 0, strconv.ErrRange
	}
	return n, nil
}
func positivePage(r *http.Request, name string) (int, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(raw)
	if err == nil && (n < 1 || n > 100000) {
		return 0, strconv.ErrRange
	}
	return n, err
}
func (s *Server) libraryDetail(w http.ResponseWriter, r *http.Request) {
	page, err := positivePage(r, "page")
	seq := int64(0)
	if raw := r.URL.Query().Get("seq"); raw != "" && err == nil {
		seq, err = strconv.ParseInt(raw, 10, 64)
		if seq < 1 {
			err = strconv.ErrRange
		}
	}
	if err != nil {
		apiError(w, 400, "invalid_input", "版本或页码无效。")
		return
	}
	detail, err := s.library.Detail(r.Context(), r.PathValue("kind"), r.PathValue("id"), page, seq, r.URL.Query().Get("days"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, detail)
}
