// 本机下载和回放路由。只挂到 Agent 已认证的同源路由树。
package download

import (
	"bili-history-tracker/client/agent/internal/browser"
	"bili-history-tracker/client/agent/internal/taskqueue"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, e error) {
	w.Header().Set("Content-Type", "application/json")
	code, status := "download", http.StatusBadRequest
	if errors.Is(e, taskqueue.ErrFull) {
		code, status = "queue_full", http.StatusTooManyRequests
	}
	w.WriteHeader(status)
	send(w, map[string]any{"error": map[string]string{"message": e.Error(), "code": code}})
}

var invalid = errors.New("下载参数或本地记录无效")

func input(r *http.Request, v any) bool {
	b, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil || len(b) > 65536 {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func (s *Service) register(dir string) (Archive, error) {
	m, meta, e := readArchive(Archive{BV: filepath.Base(dir), Dir: dir})
	if e != nil {
		return Archive{}, e
	}
	for _, p := range m.Parts {
		if p.File != "" {
			if !availableMedia(dir, p) {
				return Archive{}, errors.New("媒体缺失或校验失败")
			}
			h, n, e := digest(filepath.Join(dir, p.File))
			if e != nil || p.Hash != h || n != p.Size {
				return Archive{}, errors.New("媒体缺失或校验失败")
			}
		}
	}
	// 扫描既有目录不能把重新登记的时间显示为内容更新时间。
	var updated int64
	for _, stamp := range m.Updated {
		updated = max(updated, stamp)
	}
	return Archive{m.BV, meta.Title, dir, updated}, nil
}

// Routes 注册下载控制、导入和范围读取。调用方负责 Host、会话及 CSRF。
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/downloads/tools", func(w http.ResponseWriter, r *http.Request) { send(w, suggestTools()) })
	mux.HandleFunc("GET /api/downloads/settings", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		v, e := s.readSettings()
		s.mu.Unlock()
		if e != nil {
			fail(w, e)
			return
		}
		send(w, v)
	})
	mux.HandleFunc("GET /api/downloads", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		tasks := s.rowsLocked()
		// 兼容旧网页读取目录。运行队列不再持久化偏好。
		v, _ := s.readSettings()
		b, e := json.Marshal(struct {
			Inbox       intakeStats
			Tasks       []row
			Archives    map[string]Archive
			Root, Tools string
		}{s.stats(), tasks, s.state.Archives, v.Root, v.Tools})
		s.mu.Unlock()
		if e != nil {
			fail(w, e)
			return
		}
		send(w, json.RawMessage(b))
	})
	mux.HandleFunc("GET /api/downloads/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		// 常见的待转入查询无需等待其他投稿落库，交接期间以正式记录为准。
		s.intake.mu.Lock()
		e, pending := s.intake.q.Lookup(id)
		active := s.intake.active[e.Key]
		s.intake.mu.Unlock()
		if pending && active.ID != id {
			send(w, temporary(e))
			return
		}
		s.mu.Lock()
		for _, t := range s.state.Tasks {
			if t.ID == id {
				b, err := json.Marshal(row{Task: t})
				s.mu.Unlock()
				if err != nil {
					fail(w, err)
					return
				}
				send(w, json.RawMessage(b))
				return
			}
		}
		s.mu.Unlock()
		fail(w, invalid)
	})
	mux.HandleFunc("PUT /api/downloads/settings", func(w http.ResponseWriter, r *http.Request) {
		// 先读已有值，兼容旧页面只提交 Root 和 Tools。
		var patch json.RawMessage
		if !input(r, &patch) || len(patch) == 0 || patch[0] != '{' {
			fail(w, invalid)
			return
		}
		s.mu.Lock()
		v, e := s.readSettings()
		if e == nil {
			d := json.NewDecoder(bytes.NewReader(patch))
			d.DisallowUnknownFields()
			if d.Decode(&v) != nil {
				e = invalid
			} else {
				e = s.writeSettings(v)
			}
		}
		s.mu.Unlock()
		if e != nil {
			fail(w, e)
			return
		}
		send(w, v)
	})
	for _, path := range []string{"/api/downloads", "/api/downloads/preview", "/api/downloads/quick"} {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			var o struct {
				Options
				CIDs []int64
			}
			if !input(r, &o) || !bvName.MatchString(o.BV) {
				fail(w, invalid)
				return
			}
			if path == "/api/downloads/preview" {
				v, _, e := s.preview(r.Context(), o.BV)
				if e != nil {
					fail(w, e)
					return
				}
				send(w, v)
				return
			}
			result, e := s.submit(o.Options, path == "/api/downloads/quick", o.CIDs, r.Header.Get("Idempotency-Key"))
			if e != nil {
				fail(w, e)
				return
			}
			send(w, result)
		})
	}
	mux.HandleFunc("POST /api/downloads/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		if e := s.control(r.PathValue("id"), r.PathValue("action")); e != nil {
			fail(w, e)
			return
		}
		send(w, true)
	})
	mux.HandleFunc("POST /api/archives/scan", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		v, e := s.readSettings()
		s.mu.Unlock()
		if e != nil {
			fail(w, e)
			return
		}
		root := v.Root
		files, e := os.ReadDir(root)
		if e != nil {
			fail(w, errors.New("无法读取视频目录"))
			return
		}
		var found []Archive
		var skipped []string
		for _, f := range files {
			if !bvName.MatchString(f.Name()) || !f.IsDir() {
				continue
			}
			a, err := s.register(filepath.Join(root, f.Name()))
			if err != nil {
				skipped = append(skipped, f.Name())
				continue
			}
			found = append(found, a)
		}
		e = s.mutate(func() error {
			// 扫描过程中可能已接管任务。提交索引前核对最新状态，包含已取消但尚未退出的执行线程。
			busy := make(map[string]bool)
			for _, t := range s.state.Tasks {
				if t.active() || t.ID == s.running {
					busy[t.BV] = true
				}
			}
			for _, a := range found {
				if busy[a.BV] || s.pendingBV(a.BV) {
					skipped = append(skipped, a.BV)
					continue
				}
				if old, ok := s.state.Archives[a.BV]; ok && old.Dir != a.Dir {
					if _, err := os.Stat(old.Dir); !os.IsNotExist(err) {
						skipped = append(skipped, a.BV)
						continue
					}
				}
				s.state.Archives[a.BV] = a
			}
			return nil
		})
		if e != nil {
			fail(w, e)
			return
		}
		send(w, map[string]any{"skipped": skipped})
	})
	mux.HandleFunc("GET /api/archives", s.archiveList)
	mux.HandleFunc("GET /api/archives/{bv}", s.archive)
	mux.HandleFunc("GET /api/archives/{bv}/{kind}", s.archive)
	mux.HandleFunc("GET /api/archives/{bv}/{kind}/{key}", s.archive)
	mux.HandleFunc("POST /api/archives/{bv}/open", s.archive)
	mux.HandleFunc("POST /api/archives/{bv}/organize", func(w http.ResponseWriter, r *http.Request) {
		if err := s.organize(r.PathValue("bv")); err != nil {
			fail(w, err)
			return
		}
		send(w, true)
	})
}
func (s *Service) archive(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	a, ok := s.state.Archives[r.PathValue("bv")]
	s.mu.Unlock()
	if !ok {
		fail(w, invalid)
		return
	}
	m, e := manifest(a.Dir)
	if e != nil || m.BV != a.BV {
		fail(w, invalid)
		return
	}
	if r.Method == "POST" {
		if e = browser.Open(a.Dir); e != nil {
			fail(w, e)
			return
		}
		send(w, true)
		return
	}
	kind, key := r.PathValue("kind"), r.PathValue("key")
	if kind == "" {
		info, e := archiveInfo(a, m)
		if e != nil {
			fail(w, invalid)
			return
		}
		// 只屏蔽本次读取的播放入口，原清单继续用于字幕定位及媒体恢复。
		// 旧网页依赖 File 选择默认分 P，新网页还能区别未下载和文件不可用。
		unavailable := make(map[string]bool)
		for cid, p := range m.Parts {
			if p.File != "" && !availableMedia(a.Dir, p) {
				unavailable[cid] = true
				p.File = ""
				m.Parts[cid] = p
			}
		}
		send(w, struct {
			Manifest
			Info             Info
			UnavailableMedia map[string]bool `json:",omitempty"`
		}{m, info, unavailable})
		return
	}
	if kind == "subtitles" {
		cues, err := readSubtitles(a.Dir, m, key, r.URL.Query().Get("track"))
		if err != nil {
			fail(w, invalid)
			return
		}
		send(w, cues)
		return
	}
	if kind == "media" {
		p, ok := m.Parts[key]
		if !ok || !availableMedia(a.Dir, p) {
			fail(w, invalid)
			return
		}
		f, err := os.Open(filepath.Join(a.Dir, p.File))
		if err != nil {
			fail(w, invalid)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() != p.Size {
			fail(w, invalid)
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, p.File, st.ModTime(), f)
		return
	}
	if kind != "comments" && kind != "replies" && kind != "danmaku" && kind != "changes" {
		fail(w, invalid)
		return
	}
	q := r.URL.Query()
	threads := q.Get("threads") == "1" && (kind == "comments" || kind == "replies")
	path := filepath.Join(a.Dir, "content.db")
	if kind == "danmaku" {
		if _, ok := m.Parts[key]; !ok {
			fail(w, invalid)
			return
		}
		if q.Get("window") == "1" {
			page, err := readPlaybackWindow(r.Context(), path, key, q)
			if err != nil {
				fail(w, invalid)
				return
			}
			send(w, page)
			return
		}
	}
	if _, e = os.Stat(path); os.IsNotExist(e) {
		if threads {
			send(w, threadPage{Items: []localRecord{}})
		} else {
			send(w, []Record{})
		}
		return
	}
	db, e := dbAt(path)
	if e != nil {
		fail(w, invalid)
		return
	}
	defer db.Close()
	page, _ := strconv.Atoi(q.Get("page"))
	off := max(0, min(page, 1000000)-1) * 50
	if kind == "changes" {
		rows, e := db.QueryContext(r.Context(), "SELECT scope,id,kind,at,old FROM change_events ORDER BY at DESC,rowid DESC LIMIT 50 OFFSET ?", off)
		if e != nil {
			fail(w, invalid)
			return
		}
		defer rows.Close()
		list := []any{}
		for rows.Next() {
			var x struct {
				Scope, ID, Kind, Old string
				At                   int64
			}
			if rows.Scan(&x.Scope, &x.ID, &x.Kind, &x.At, &x.Old) != nil {
				fail(w, invalid)
				return
			}
			list = append(list, x)
		}
		send(w, list)
		return
	}
	where := "scope=?"
	args := []any{"评论"}
	order := "rowid"
	limit := 50
	if kind == "danmaku" {
		start, _ := strconv.ParseInt(q.Get("start"), 10, 64)
		where += " AND ms>=? AND ms<?"
		args = []any{key, start, start + 60000}
		order = "ms,id"
		limit = 5000
		off = 0
	} else {
		if q.Get("all") != "1" {
			where += " AND root=?"
			if kind == "comments" {
				key = "0"
			}
			args = append(args, key)
		}
		switch q.Get("order") {
		case "likes":
			order = "likes DESC,id"
		case "time":
			order = "ms DESC,id"
		}
	}
	switch q.Get("filter") {
	case "missing":
		where += " AND status<>'正常'"
	case "visible":
		where += " AND visible=1"
	case "new":
		where += newRecordFilter
		args = append(args, args[0], args[0])
	}
	if threads {
		preview := kind == "comments" && q.Get("all") != "1"
		if kind == "replies" {
			order = "ms,id"
		}
		page, err := readThreads(r.Context(), db, where, order, args, off, preview)
		if err != nil {
			fail(w, invalid)
			return
		}
		send(w, page)
		return
	}
	list, e := readRecords(r.Context(), db, where+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, limit, off)...)
	if e != nil {
		fail(w, invalid)
		return
	}
	send(w, list)
}
