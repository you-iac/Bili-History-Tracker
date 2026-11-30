// server_test.go 使用只有读取能力的桩验证公开投影、模板转义及有界缓存。
package publicview

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bili-history-tracker/backend/internal/storage"
)

type readerStub struct {
	calls                                   atomic.Int64
	catalogCalls, versionCalls, seriesCalls atomic.Int64
	block                                   chan struct{}
	catalogBlock                            chan struct{}
	started                                 chan struct{}
	failure                                 error
	catalogFailure                          error
}

func (r *readerStub) Summary(ctx context.Context, _ string, _ time.Time) (storage.DashboardSummary, error) {
	r.calls.Add(1)
	if r.started != nil {
		select {
		case r.started <- struct{}{}:
		default:
		}
	}
	if r.block != nil {
		select {
		case <-ctx.Done():
			return storage.DashboardSummary{}, ctx.Err()
		case <-r.block:
		}
	}
	return storage.DashboardSummary{Videos: 7393, Creators: 348, Updates: 42}, r.failure
}
func (r *readerStub) Catalog(ctx context.Context, _ string, f storage.CatalogFilter, _ time.Time) (storage.ContentPage, error) {
	r.catalogCalls.Add(1)
	if r.catalogBlock != nil {
		if r.started != nil {
			select {
			case r.started <- struct{}{}:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return storage.ContentPage{}, ctx.Err()
		case <-r.catalogBlock:
		}
	}
	if r.catalogFailure != nil {
		return storage.ContentPage{}, r.catalogFailure
	}
	page := storage.ContentPage{Page: f.Page, Limit: f.Limit, Total: 9}
	if f.Kind == "creator" {
		page.Items = []storage.ContentItem{{ID: "123", Name: `<script>alert("x")</script>`, Cover: "https://evil.example/private", FailureReason: "DATABASE_SECRET", NextRunAt: 123, Seq: 0}}
	} else {
		page.Items = []storage.ContentItem{{ID: "BV123", Name: "视频", LastResult: "not_found", FailureReason: "DATABASE_SECRET"}}
	}
	return page, nil
}
func (r *readerStub) Versions(context.Context, string, string, string, string, int, int, int) (storage.VersionPage, error) {
	r.versionCalls.Add(1)
	return storage.VersionPage{Page: 1, Limit: 8, Total: 0}, nil
}
func (r *readerStub) CollectionSeries(context.Context, string, time.Time) (storage.MetricSeries, error) {
	r.seriesCalls.Add(1)
	return storage.MetricSeries{Points: []storage.MetricPoint{{At: 1, Value: 7393}}}, nil
}
func newTestServer(t *testing.T, r *readerStub) *Server {
	t.Helper()
	s, err := New(r, "bilibili")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPublicProjectionAndEscaping(t *testing.T) {
	r := &readerStub{}
	s := newTestServer(t, r)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	body := w.Body.String()
	if w.Code != 200 {
		t.Fatal(w.Code, body)
	}
	for _, want := range []string{"7,393", "348", "42", "&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;", "作者资料待补全", "查看每日统计"} {
		if !strings.Contains(body, want) {
			t.Fatal("missing", want)
		}
	}
	for _, forbidden := range []string{"DATABASE_SECRET", "evil.example", "/manage", "/targets", `method="post"`, `<script>alert(`, "next_run_at"} {
		if strings.Contains(body, forbidden) {
			t.Fatal("leaked", forbidden)
		}
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Header())
	}
	if !strings.Contains(body, "—</strong>") {
		t.Fatal("unknown follower count was not preserved")
	}
	for _, path := range []string{s.css, s.js} {
		a := httptest.NewRecorder()
		s.ServeAsset(a, httptest.NewRequest("GET", path, nil))
		if a.Code != 200 || a.Body.Len() == 0 || !strings.Contains(a.Header().Get("Cache-Control"), "immutable") {
			t.Fatal(a.Code, a.Header())
		}
	}
	if s.IsAsset("/public-assets/../server.go") {
		t.Fatal("path traversal")
	}
	head := httptest.NewRecorder()
	s.ServeHTTP(head, httptest.NewRequest("HEAD", "/", nil))
	if head.Code != 200 || head.Body.Len() != 0 {
		t.Fatal(head)
	}
}

func TestErrorsAreGenericAndNotCached(t *testing.T) {
	r := &readerStub{failure: errors.New("sqlite at C:/private/secret.db")}
	s := newTestServer(t, r)
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != 503 || strings.Contains(w.Body.String(), "secret.db") || w.Header().Get("Retry-After") == "" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if r.calls.Load() != 2 {
		t.Fatal("failure cached")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/?rank=sql", nil))
	if w.Code != 400 || r.calls.Load() != 2 {
		t.Fatal(w.Code)
	}
}

func TestCacheCoalescesExpiresAndBounds(t *testing.T) {
	r := &readerStub{block: make(chan struct{}), started: make(chan struct{}, 1)}
	s := newTestServer(t, r)
	q, _ := parseQuery(url.Values{})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			if _, err := s.load(context.Background(), q); err != nil {
				t.Error(err)
			}
		})
	}
	<-r.started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.load(ctx, q); !errors.Is(err, context.Canceled) {
		t.Fatal("waiting request ignored cancellation", err)
	}
	close(r.block)
	wg.Wait()
	if r.calls.Load() != 1 {
		t.Fatal("unmerged reads", r.calls.Load())
	}
	now := time.Now().Add(cacheTTL + time.Second)
	s.now = func() time.Time { return now }
	if _, err := s.load(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if r.calls.Load() != 2 {
		t.Fatal("expired cache reused")
	}
	for i := 0; i < cacheCapacity+5; i++ {
		item := q
		item.Q = fmt.Sprint(i)
		if _, err := s.load(context.Background(), item); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.cache) != cacheCapacity {
		t.Fatal("unbounded", len(s.cache))
	}
	now = now.Add(cacheTTL + time.Second)
	if _, err := s.load(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if len(s.cache) != 1 {
		t.Fatal("expired entries retained")
	}
}

func TestQueryLinksAndImageOrigins(t *testing.T) {
	q, err := parseQuery(url.Values{"q": {" 名称 "}, "creators_page": {"3"}, "updates_page": {"2"}, "issues_page": {"4"}, "secret": {"bad"}})
	if err != nil {
		t.Fatal(err)
	}
	link := q.link("rank", "growth", "creators")
	u, _ := url.Parse(link)
	if u.Query().Get("creators_page") != "" || u.Query().Get("updates_page") != "2" || u.Query().Get("q") != "名称" || u.Query().Get("secret") != "" {
		t.Fatal(link)
	}
	for _, v := range []url.Values{{"q": {strings.Repeat("中", 81)}}, {"rank": {"drop"}}, {"issue": {"all"}}, {"issues_page": {"0"}}, {"updates_page": {"100001"}}} {
		if _, err := parseQuery(v); err == nil {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"javascript:alert(1)", "https://hdslb.com.evil/a", "https://user@i0.hdslb.com/a", "https://i0.hdslb.com:8080/a", "data:image/png;base64,1"} {
		if imageURL(v) != "" {
			t.Fatal(v)
		}
	}
	if imageURL("//i0.hdslb.com/a") != "https://i0.hdslb.com/a" || imageURL("http://i0.hdslb.com/a") != "https://i0.hdslb.com/a" {
		t.Fatal("image upgrade")
	}
}
