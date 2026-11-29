// Package publicview 提供独立的公开只读总览和详情，复用 storage 的查询、聚合和状态筛选。
// 只接收 Reader，不依赖 admin、tracker、discovery 或写接口；浏览不请求上游或改变跟踪。
// 模块职责、缓存与公开字段见 docs/public-overview.md，导航见 docs/architecture.md。
package publicview

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"sync"
	"time"

	"bili-history-tracker/backend/internal/storage"
)

// Reader 只包含本地已保存信息的读取；实现须遵守 context，不产生采集或写入副作用。
type Reader interface {
	Summary(context.Context, string, time.Time) (storage.DashboardSummary, error)
	Catalog(context.Context, string, storage.CatalogFilter, time.Time) (storage.ContentPage, error)
	Versions(context.Context, string, string, string, string, int, int, int) (storage.VersionPage, error)
	CollectionSeries(context.Context, string, time.Time) (storage.MetricSeries, error)
}

//go:embed templates/*.html assets/*
var files embed.FS

const cacheTTL = 10 * time.Second
const cacheCapacity = 32

type cacheEntry struct {
	data    pageData
	expires time.Time
}
type cacheKey struct {
	Query   query
	Section string
}
type flight struct {
	done chan struct{}
	data pageData
	err  error
}
type asset struct {
	data        []byte
	contentType string
}

// Server 可并发使用；缓存有容量和有效期上限，所有数据加载共用一个读取门。
type Server struct {
	reader                Reader
	platform              string
	templates             *template.Template
	assets                map[string]asset
	css, js, navigationJS string
	detailCSS, detailJS   string
	mu                    sync.Mutex
	cache                 map[cacheKey]cacheEntry
	flights               map[cacheKey]*flight
	readGate              chan struct{}
	now                   func() time.Time
}

// New 创建指定平台的公开页；reader 与平台不可为空，模板或嵌入资源无效时返回错误。
func New(reader Reader, platform string) (*Server, error) {
	if reader == nil || platform == "" {
		return nil, errors.New("public overview requires reader and platform")
	}
	templates, err := template.New("").Funcs(functions()).ParseFS(files, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse public overview: %w", err)
	}
	s := &Server{reader: reader, platform: platform, templates: templates, assets: map[string]asset{}, cache: map[cacheKey]cacheEntry{}, flights: map[cacheKey]*flight{}, readGate: make(chan struct{}, 1), now: time.Now}
	for _, input := range []struct{ file, kind string }{{"overview.css", "text/css; charset=utf-8"}, {"overview.js", "text/javascript; charset=utf-8"}, {"navigation.js", "text/javascript; charset=utf-8"}} {
		data, err := files.ReadFile("assets/" + input.file)
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(data)
		path := fmt.Sprintf("/public-assets/%x-%s", digest[:6], input.file)
		s.assets[path] = asset{data: data, contentType: input.kind}
		if input.file == "overview.css" {
			s.css = path
		} else if input.file == "overview.js" {
			s.js = path
		} else {
			s.navigationJS = path
		}
	}
	if err := s.detailAssets(); err != nil {
		return nil, err
	}
	return s, nil
}

// IsAsset 仅识别本模块带内容摘要的完整资源名，不提供目录浏览或任意文件服务。
func (s *Server) IsAsset(path string) bool { _, ok := s.assets[path]; return ok }

// ServeAsset 仅接受 GET/HEAD，不读取数据库；名称带内容摘要，可长期缓存。
func (s *Server) ServeAsset(w http.ResponseWriter, r *http.Request) {
	a, ok := s.assets[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", 405)
		return
	}
	w.Header().Set("Content-Type", a.contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	if r.Method != "HEAD" {
		_, _ = w.Write(a.data)
	}
}

// ServeHTTP 只渲染根路径，分页、搜索和排序都仍在这一个页面。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", 405)
		return
	}
	q, err := parseQuery(r.URL.Query())
	status := 200
	data := pageData{}
	if err != nil {
		status = 400
		data.Error = "查询参数无效，请使用页面上的筛选和分页。"
	} else {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		data, err = s.load(ctx, q)
		cancel()
		if err != nil {
			status = 503
			data = pageData{Error: "暂时无法读取公开记录，请稍后刷新。"}
		}
	}
	data = decorate(data, q)
	data.CSS, data.JS, data.NavigationJS = s.css, s.js, s.navigationJS
	var output bytes.Buffer
	if err = s.templates.ExecuteTemplate(&output, "overview", data); err != nil {
		http.Error(w, "页面暂时无法显示。", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; style-src 'self'; script-src 'self'; img-src https://hdslb.com https://*.hdslb.com https://biliimg.com https://*.biliimg.com; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	if status == 503 {
		w.Header().Set("Retry-After", "2")
	}
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(output.Bytes())
	}
}

func (s *Server) load(ctx context.Context, q query) (pageData, error) {
	return s.loadSection(ctx, q, "")
}

func (s *Server) loadSection(ctx context.Context, q query, section string) (pageData, error) {
	key := cacheKey{Query: sectionQuery(q, section), Section: section}
	for {
		s.mu.Lock()
		if entry, ok := s.cache[key]; ok && s.now().Before(entry.expires) {
			s.mu.Unlock()
			return entry.data, nil
		}
		pending := s.flights[key]
		if pending == nil {
			break
		} // 保持锁，下面登记新的合并读取。
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return pageData{}, ctx.Err()
		case <-pending.done:
			// 旧请求的取消不能传染给仍有效的新请求；用本请求的剩余预算重试。
			if ctx.Err() == nil && (errors.Is(pending.err, context.Canceled) || errors.Is(pending.err, context.DeadlineExceeded)) {
				continue
			}
			return pending.data, pending.err
		}
	}
	pending := &flight{done: make(chan struct{})}
	s.flights[key] = pending
	s.mu.Unlock()
	var data pageData
	var err error
	select {
	case s.readGate <- struct{}{}:
		data, err = s.readSection(ctx, key.Query, section, s.now())
		<-s.readGate
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	s.mu.Lock()
	if err == nil {
		now := s.now()
		for key, entry := range s.cache {
			if !now.Before(entry.expires) {
				delete(s.cache, key)
			}
		}
		if len(s.cache) >= cacheCapacity {
			var oldest cacheKey
			var expiry time.Time
			for key, entry := range s.cache {
				if expiry.IsZero() || entry.expires.Before(expiry) {
					oldest, expiry = key, entry.expires
				}
			}
			delete(s.cache, oldest)
		}
		s.cache[key] = cacheEntry{data: data, expires: now.Add(cacheTTL)}
	}
	pending.data, pending.err = data, err
	delete(s.flights, key)
	close(pending.done)
	s.mu.Unlock()
	return data, err
}
