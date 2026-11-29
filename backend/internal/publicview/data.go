// data.go 将 storage 只读结果投影为公开页面字段，不把完整持久模型、调度配置或错误正文传给模板。
// 页内查询参数、短缓存身份和链接均按固定白名单规范化。见 docs/public-overview.md。
package publicview

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bili-history-tracker/backend/internal/storage"
)

type query struct {
	Q, Rank, Issue                        string
	CreatorsPage, UpdatesPage, IssuesPage int
}
type pager struct {
	Page, Pages, Total int
	Previous, Next     string
}
type tab struct {
	Label, URL string
	Current    bool
}
type creator struct {
	ID, Name, Cover, Initial, URL string
	Metric, Growth                *int64
	Videos, At                    int64
	Pending                       bool
}
type update struct {
	Kind, ID, Name, URL string
	Seq, At             int64
}
type issue struct {
	ID, Name, Owner, URL, Label, Tone  string
	LastSuccess, LastFailure, Failures int64
}
type pageData struct {
	CSS, JS, Error                                             string
	VideosCount, CreatorsCount, UpdatesCount, UnavailableCount int64
	Creators                                                   []creator
	Updates                                                    []update
	Issues                                                     []issue
	CreatorPager, UpdatePager, IssuePager                      pager
	CreatorTabs, IssueTabs                                     []tab
	Query, Rank, IssueFilter, SeriesJSON, AvailabilityURL      string
	Series                                                     storage.MetricSeries
	FetchedAt                                                  time.Time
}

func parseQuery(v url.Values) (query, error) {
	q := query{Q: strings.TrimSpace(v.Get("q")), Rank: v.Get("rank"), Issue: v.Get("issue")}
	if utf8.RuneCountInString(q.Q) > 80 || !utf8.ValidString(q.Q) {
		return q, errors.New("invalid search")
	}
	if q.Rank == "" {
		q.Rank = "popular"
	}
	if q.Rank != "popular" && q.Rank != "growth" {
		return q, errors.New("invalid rank")
	}
	if q.Issue == "" {
		q.Issue = "unavailable"
	}
	if q.Issue != "unavailable" && q.Issue != "collection" && q.Issue != "stale" {
		return q, errors.New("invalid issue")
	}
	for name, destination := range map[string]*int{"creators_page": &q.CreatorsPage, "updates_page": &q.UpdatesPage, "issues_page": &q.IssuesPage} {
		value := v.Get(name)
		*destination = 1
		if value != "" {
			page, err := strconv.Atoi(value)
			if err != nil || page < 1 || page > 100000 {
				return q, errors.New("invalid page")
			}
			*destination = page
		}
	}
	return q, nil
}

func (q query) values() url.Values {
	v := url.Values{}
	if q.Q != "" {
		v.Set("q", q.Q)
	}
	if q.Rank != "popular" {
		v.Set("rank", q.Rank)
	}
	if q.Issue != "unavailable" {
		v.Set("issue", q.Issue)
	}
	for name, page := range map[string]int{"creators_page": q.CreatorsPage, "updates_page": q.UpdatesPage, "issues_page": q.IssuesPage} {
		if page > 1 {
			v.Set(name, strconv.Itoa(page))
		}
	}
	return v
}
func (q query) link(name, value, anchor string) string {
	v := q.values()
	v.Set(name, value)
	if name == "rank" {
		v.Del("creators_page")
	}
	if name == "issue" {
		v.Del("issues_page")
	}
	return "/?" + v.Encode() + "#" + anchor
}
func makePager(q query, page, limit, total int, name, anchor string) pager {
	p := pager{Page: page, Pages: max(1, (total+limit-1)/limit), Total: total}
	if page > 1 {
		p.Previous = q.link(name, strconv.Itoa(page-1), anchor)
	}
	if page < p.Pages {
		p.Next = q.link(name, strconv.Itoa(page+1), anchor)
	}
	return p
}

func (s *Server) read(ctx context.Context, q query, now time.Time) (pageData, error) {
	data := pageData{Creators: []creator{}, Updates: []update{}, Issues: []issue{}, Query: q.Q, Rank: q.Rank, IssueFilter: q.Issue, FetchedAt: now}
	summary, err := s.reader.Summary(ctx, s.platform, now)
	if err != nil {
		return data, err
	}
	data.VideosCount, data.CreatorsCount, data.UpdatesCount = summary.Videos, summary.Creators, summary.Updates
	creators, err := s.reader.Catalog(ctx, s.platform, storage.CatalogFilter{Kind: "creator", Sort: q.Rank, Q: q.Q, Page: q.CreatorsPage, Limit: 6}, now)
	if err != nil {
		return data, err
	}
	for _, item := range creators.Items {
		data.Creators = append(data.Creators, creator{ID: item.ID, Name: displayName(item.Name, item.ID), Cover: imageURL(item.Cover), Initial: initial(item.Name), URL: sourceURL("creator", item.ID), Metric: item.Metric, Growth: item.Growth, Videos: item.VideoCount, At: item.ObservedAt, Pending: item.Seq == 0})
	}
	data.CreatorPager = makePager(q, creators.Page, creators.Limit, creators.Total, "creators_page", "creators")
	versions, err := s.reader.Versions(ctx, s.platform, "", "", "", 7, q.UpdatesPage, 8)
	if err != nil {
		return data, err
	}
	for _, item := range versions.Items {
		data.Updates = append(data.Updates, update{Kind: item.Kind, ID: item.ID, Name: displayName(item.Name, item.ID), URL: sourceURL(item.Kind, item.ID), Seq: item.Seq, At: item.At})
	}
	data.UpdatePager = makePager(q, versions.Page, versions.Limit, versions.Total, "updates_page", "updates")
	unavailableFilter := storage.CatalogFilter{Kind: "video", State: "unavailable", Page: 1, Limit: 1}
	if q.Issue == "unavailable" {
		unavailableFilter.Page = q.IssuesPage
		unavailableFilter.Limit = 8
	}
	unavailable, err := s.reader.Catalog(ctx, s.platform, unavailableFilter, now)
	if err != nil {
		return data, err
	}
	data.UnavailableCount = int64(unavailable.Total)
	issues := unavailable
	if q.Issue != "unavailable" {
		state := "query_errors"
		if q.Issue == "stale" {
			state = "stale"
		}
		issues, err = s.reader.Catalog(ctx, s.platform, storage.CatalogFilter{Kind: "video", State: state, Page: q.IssuesPage, Limit: 8}, now)
		if err != nil {
			return data, err
		}
	}
	for _, item := range issues.Items {
		label, tone := issueLabel(item.LastResult)
		if q.Issue == "stale" {
			label, tone = "数据较旧", "muted"
		}
		data.Issues = append(data.Issues, issue{ID: item.ID, Name: displayName(item.Name, item.ID), Owner: item.OwnerName, URL: sourceURL("video", item.ID), Label: label, Tone: tone, LastSuccess: item.LastSuccessAt, LastFailure: item.LastFailureAt, Failures: item.Failures})
	}
	data.IssuePager = makePager(q, issues.Page, issues.Limit, issues.Total, "issues_page", "availability")
	series, err := s.reader.CollectionSeries(ctx, s.platform, now)
	if err != nil {
		return data, err
	}
	encoded, err := json.Marshal(series)
	if err != nil {
		return data, err
	}
	data.SeriesJSON = string(encoded)
	data.Series = series
	data.AvailabilityURL = q.link("issue", "unavailable", "availability")
	for _, choice := range []struct{ value, label string }{{"popular", "粉丝排行"}, {"growth", "近 7 日涨粉"}} {
		data.CreatorTabs = append(data.CreatorTabs, tab{Label: choice.label, URL: q.link("rank", choice.value, "creators"), Current: q.Rank == choice.value})
	}
	for _, choice := range []struct{ value, label string }{{"unavailable", "访问异常"}, {"collection", "采集异常"}, {"stale", "数据较旧"}} {
		data.IssueTabs = append(data.IssueTabs, tab{Label: choice.label, URL: q.link("issue", choice.value, "availability"), Current: q.Issue == choice.value})
	}
	return data, nil
}

func displayName(name, id string) string {
	if strings.TrimSpace(name) == "" {
		return id
	}
	return name
}
func initial(name string) string {
	for _, r := range strings.TrimSpace(name) {
		return string(r)
	}
	return "B"
}
func sourceURL(kind, id string) string {
	if kind == "creator" {
		return "https://space.bilibili.com/" + url.PathEscape(id)
	}
	return "https://www.bilibili.com/video/" + url.PathEscape(id)
}
func imageURL(value string) string {
	if strings.HasPrefix(value, "//") {
		value = "https:" + value
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.Port() != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	allowed := false
	for _, domain := range []string{"hdslb.com", "biliimg.com"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			allowed = true
		}
	}
	if !allowed {
		return ""
	}
	u.Scheme = "https"
	u.Host = host
	return u.String()
}
func issueLabel(code string) (string, string) {
	switch code {
	case "not_found":
		return "最近查询未找到", "amber"
	case "access_restricted":
		return "访问受限", "violet"
	case "rate_limited":
		return "采集被限流", "muted"
	case "store_failed":
		return "记录保存异常", "muted"
	case "upstream_failure":
		return "上游查询失败", "muted"
	default:
		return "采集暂未完成", "muted"
	}
}
