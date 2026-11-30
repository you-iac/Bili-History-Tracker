// sections.go 提供三个白名单只读 HTML 片段，独立调用 storage 读取并共用有界缓存。
// 模块缓存忽略其他列表参数，渲染时重新组合页内链接。见 docs/public-overview.md。
package publicview

import (
	"bytes"
	"context"
	"net/http"
	"time"
)

func knownSection(section string) bool {
	return section == "creators" || section == "updates" || section == "availability"
}

func sectionQuery(q query, section string) query {
	base := query{Rank: "popular", Issue: "unavailable", CreatorsPage: 1, UpdatesPage: 1, IssuesPage: 1}
	switch section {
	case "creators":
		base.Q, base.Rank, base.CreatorsPage = q.Q, q.Rank, q.CreatorsPage
	case "updates":
		base.UpdatesPage = q.UpdatesPage
	case "availability":
		base.Issue, base.IssuesPage = q.Issue, q.IssuesPage
	default:
		return q
	}
	return base
}

func (s *Server) readSection(ctx context.Context, q query, section string, now time.Time) (pageData, error) {
	switch section {
	case "creators":
		return s.readCreators(ctx, q, now)
	case "updates":
		return s.readUpdates(ctx, q)
	case "availability":
		return s.readIssues(ctx, q, now, false)
	default:
		return s.read(ctx, q, now)
	}
}

// ServeSection 由公共路由设置 section PathValue，仅 GET/HEAD；未知模块返回404。
// 成功仅返回匹配模块的 HTML；错误为通用文本，前端必须验证类型与 X-Public-Section。
func (s *Server) ServeSection(w http.ResponseWriter, r *http.Request) {
	section := r.PathValue("section")
	if !knownSection(section) {
		http.NotFound(w, r)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", 405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	q, err := parseQuery(r.URL.Query())
	if err != nil {
		http.Error(w, "查询参数无效。", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	data, err := s.loadSection(ctx, q, section)
	if err != nil {
		w.Header().Set("Retry-After", "2")
		http.Error(w, "暂时无法读取公开记录，请稍后重试。", 503)
		return
	}
	var output bytes.Buffer
	if err = s.templates.ExecuteTemplate(&output, section, decorate(data, q)); err != nil {
		http.Error(w, "模块暂时无法显示。", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Public-Section", section)
	if r.Method != "HEAD" {
		_, _ = w.Write(output.Bytes())
	}
}
