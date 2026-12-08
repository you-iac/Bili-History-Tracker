// sections_test.go 验证片段白名单、仅查询本模块、缓存参数隔离与失败/取消边界。
package publicview

import (
	"context"
	"errors"
	"html"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"bili-history-tracker/backend/internal/storage"
)

// Done 的通知用于确认跟随请求已经进入合并等待，避免依赖 sleep 的并发测试。
type waitingContext struct {
	context.Context
	joined chan struct{}
}

func (c waitingContext) Done() <-chan struct{} {
	select {
	case c.joined <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestCancelledLeaderDoesNotFailAnActiveFollower(t *testing.T) {
	r := &readerStub{catalogBlock: make(chan struct{}), started: make(chan struct{}, 1)}
	s := newTestServer(t, r)
	q, _ := parseQuery(url.Values{})
	leader, cancelLeader := context.WithCancel(context.Background())
	defer cancelLeader()
	follower, cancelFollower := context.WithCancel(context.Background())
	defer cancelFollower()
	joined := make(chan struct{}, 1)
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { _, err := s.loadSection(leader, q, "creators"); first <- err }()
	<-r.started
	go func() {
		_, err := s.loadSection(waitingContext{Context: follower, joined: joined}, q, "creators")
		second <- err
	}()
	<-joined
	cancelLeader()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-r.started:
	case err := <-second:
		t.Fatalf("follower inherited leader cancellation: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("follower did not retry")
	}
	close(r.catalogBlock)
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if r.catalogCalls.Load() != 2 || len(s.flights) != 0 {
		t.Fatal("unexpected reads or leaked flight")
	}
}

func sectionRequest(s *Server, section, query string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/public/sections/"+section+query, nil)
	r.SetPathValue("section", section)
	s.ServeSection(w, r)
	return w
}

func TestSectionsOnlyReadTheirOwnData(t *testing.T) {
	for _, section := range []string{"creators", "updates", "availability"} {
		t.Run(section, func(t *testing.T) {
			r := &readerStub{}
			s := newTestServer(t, r)
			w := sectionRequest(s, section, "?rank=growth&issue=collection&issues_page=2&updates_page=2&creators_page=2")
			if w.Code != 200 || w.Header().Get("X-Public-Section") != section || !strings.Contains(w.Body.String(), `data-public-section="`+section+`"`) {
				t.Fatal(w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "<html") || strings.Contains(w.Body.String(), "<script") || strings.Contains(w.Body.String(), "DATABASE_SECRET") {
				t.Fatal("not an isolated public fragment")
			}
			if r.calls.Load() != 0 || r.seriesCalls.Load() != 0 {
				t.Fatal("fragment read summary or chart")
			}
			wantCatalog, wantVersions := int64(1), int64(0)
			if section == "updates" {
				wantCatalog, wantVersions = 0, 1
			}
			if r.catalogCalls.Load() != wantCatalog || r.versionCalls.Load() != wantVersions {
				t.Fatal("unrelated queries", r.catalogCalls.Load(), r.versionCalls.Load())
			}
		})
	}
}

func TestSectionCacheRebuildsLinksWithCurrentOtherPages(t *testing.T) {
	r := &readerStub{}
	s := newTestServer(t, r)
	first := sectionRequest(s, "creators", "?creators_page=1&updates_page=2&issues_page=2")
	second := sectionRequest(s, "creators", "?updates_page=3&issues_page=4&issue=collection")
	if first.Code != 200 || second.Code != 200 || r.catalogCalls.Load() != 1 || len(s.cache) != 1 {
		t.Fatal("unrelated parameters fragmented cache", r.catalogCalls.Load(), len(s.cache))
	}
	body := second.Body.String()
	for _, want := range []string{"updates_page=3", "issues_page=4", "issue=collection", "&lt;script&gt;"} {
		if !strings.Contains(body, want) {
			t.Fatal("stale cached link or unsafe title", want, body)
		}
	}
	third := sectionRequest(s, "creators", "?rank=growth")
	if third.Code != 200 || r.catalogCalls.Load() != 2 {
		t.Fatal("own sort did not invalidate cache")
	}
	sectionRequest(s, "updates", "")
	if len(s.cache) != 3 || r.versionCalls.Load() != 1 {
		t.Fatal("different modules share cache identity")
	}
}

// clampedPagerReader 模拟存储层把越界请求改为最后一页。
type clampedPagerReader struct{ readerStub }

func (r *clampedPagerReader) Catalog(ctx context.Context, platform string, f storage.CatalogFilter, now time.Time) (storage.ContentPage, error) {
	f.Page = min(f.Page, 2)
	return r.readerStub.Catalog(ctx, platform, f, now)
}

func (r *clampedPagerReader) Versions(_ context.Context, _, _, _, _ string, _, page, limit int) (storage.VersionPage, error) {
	return storage.VersionPage{Page: min(page, 2), Limit: limit, Total: limit + 1}, nil
}

func TestOutOfRangePagerUsesClampedPage(t *testing.T) {
	s, err := New(&clampedPagerReader{}, "bilibili")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ section, param, previous string }{
		{"creators", "creators_page", "/?creators_page=1&issue=collection&issues_page=2&q=video&rank=growth&updates_page=2#creators"},
		{"updates", "updates_page", "/?creators_page=2&issue=collection&issues_page=2&q=video&rank=growth&updates_page=1#updates"},
		{"availability", "issues_page", "/?creators_page=2&issue=collection&issues_page=1&q=video&rank=growth&updates_page=2#availability"},
	} {
		t.Run(tc.section, func(t *testing.T) {
			params := url.Values{
				"creators_page": {"2"}, "updates_page": {"2"}, "issues_page": {"2"},
				"q": {"video"}, "rank": {"growth"}, "issue": {"collection"},
			}
			params.Set(tc.param, "100")
			query := "?" + params.Encode()
			full := httptest.NewRecorder()
			s.ServeHTTP(full, httptest.NewRequest("GET", "/"+query, nil))
			for _, w := range []*httptest.ResponseRecorder{full, sectionRequest(s, tc.section, query)} {
				body := w.Body.String()
				if w.Code != 200 || strings.Contains(body, "100 / 2 页") ||
					!strings.Contains(body, "2 / 2 页") ||
					!strings.Contains(body, `data-public-param="`+tc.param+`" href="`+html.EscapeString(tc.previous)+`">上一页</a><span aria-disabled="true">下一页</span>`) {
					t.Fatalf("status %d: expected page 2/2 with previous link %s and no next link", w.Code, tc.previous)
				}
			}
		})
	}
}

func TestSectionErrorsAndHead(t *testing.T) {
	r := &readerStub{catalogFailure: errors.New("sqlite C:/private.db")}
	s := newTestServer(t, r)
	for i := 0; i < 2; i++ {
		w := sectionRequest(s, "creators", "")
		if w.Code != 503 || strings.Contains(w.Body.String(), "private.db") || w.Header().Get("Retry-After") == "" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if r.catalogCalls.Load() != 2 || len(s.cache) != 0 {
		t.Fatal("cached failed read")
	}
	if w := sectionRequest(s, "logs", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if w := sectionRequest(s, "creators", "?rank=invalid"); w.Code != 400 {
		t.Fatal(w.Code)
	}
	r.catalogFailure = nil
	for _, method := range []string{"HEAD", "POST"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/public/sections/creators", nil)
		req.SetPathValue("section", "creators")
		s.ServeSection(w, req)
		if method == "HEAD" && (w.Code != 200 || w.Body.Len() != 0) {
			t.Fatal("HEAD", w.Code)
		}
		if method == "POST" && w.Code != 405 {
			t.Fatal("write method accepted", w.Code)
		}
	}
}

func TestSectionReadersShareGateAndCancelWithoutLeaking(t *testing.T) {
	r := &readerStub{catalogBlock: make(chan struct{}), started: make(chan struct{}, 1)}
	s := newTestServer(t, r)
	q, _ := parseQuery(url.Values{})
	done := make(chan error, 1)
	go func() { _, err := s.loadSection(context.Background(), q, "creators"); done <- err }()
	<-r.started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, section := range []string{"creators", "updates"} {
		if _, err := s.loadSection(ctx, q, section); !errors.Is(err, context.Canceled) {
			t.Fatal(section, err)
		}
	}
	if r.versionCalls.Load() != 0 {
		t.Fatal("cancelled queued query ran")
	}
	close(r.catalogBlock)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if r.catalogCalls.Load() != 1 || len(s.flights) != 0 {
		t.Fatal("duplicate or leaked flight")
	}
}
