// page_test.go 覆盖公开 HTML、旧 JSON 协商、只读副作用和静态资源限额边界。
package publicapi

import (
	"encoding/json"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestOverviewNegotiationAndReadOnly(t *testing.T) {
	s, store, q := dashboardServer(t)
	seedDashboard(t, store)
	h := s.Handler()
	var before, after int64
	if err := store.DB().QueryRow("SELECT total_changes()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		accept string
		json   bool
	}{{"", false}, {"*/*", false}, {"text/html,application/xhtml+xml,*/*;q=0.8", false}, {"application/json", true}, {"text/html;q=0.5,application/json", true}, {"application/json;q=0.5,text/html", false}, {"application/json;q=0", false}, {"application/json;q=NaN", false}, {"text/html,application/json", true}} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept", tc.accept)
		h.ServeHTTP(w, r)
		if w.Code != 200 || json.Valid(w.Body.Bytes()) != tc.json || w.Header().Get("Vary") != "Accept" {
			t.Fatal(tc, w.Code, w.Body.String())
		}
		if !tc.json && !strings.Contains(w.Body.String(), "&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;") {
			t.Fatal("stored title not escaped", w.Body.String())
		}
	}
	for _, path := range []string{"/api/overview", "/?rank=growth", "/?issue=collection", "/?issue=stale", "/public/sections/creators?rank=growth", "/public/sections/updates?updates_page=2", "/public/sections/availability?issue=collection", "/view/creator/12345", "/view/video/BV17x411w7KC", "/api/detail/creator/12345/saved", "/api/detail/video/BV17x411w7KC/versions", "/api/detail/video/BV17x411w7KC/snapshot?seq=2"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
		if path == "/api/overview" {
			var response map[string]json.RawMessage
			if json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response) != 7 {
				t.Fatal(w.Body.String())
			}
			for _, key := range []string{"ok", "code", "summary", "creators", "videos", "updates", "fetched_at"} {
				if response[key] == nil {
					t.Fatal(key)
				}
			}
		}
	}
	if err := store.DB().QueryRow("SELECT total_changes()").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after || q.calls.Load() != 0 {
		t.Fatal("browse caused write/upstream query", before, after, q.calls.Load())
	}
	// 现有 JSON 申请仍保留，已存在的目标无需再次采集。
	r := httptest.NewRequest("POST", "/targets", strings.NewReader(`{"type":"creator","id":"12345"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"result":"existing"`) {
		t.Fatal("existing client submission changed", w.Code, w.Body.String())
	}
}

func TestOverviewAssetsDoNotConsumeDataQuota(t *testing.T) {
	s, _, _ := dashboardServer(t)
	s.config.RequestsPerSecond = 1
	h := s.Handler()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	paths := regexp.MustCompile(`/public-assets/[a-f0-9]+-(?:overview\.(?:css|js)|navigation\.js)`).FindAllString(w.Body.String(), -1)
	if len(paths) != 3 {
		t.Fatal(paths)
	}
	for _, path := range paths {
		for _, method := range []string{"GET", "HEAD"} {
			w = httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if w.Code != 200 || w.Header().Get("Cache-Control") == "" || (method == "HEAD" && w.Body.Len() != 0) {
				t.Fatal(path, method, w.Code)
			}
		}
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/overview", nil))
	if !strings.Contains(w.Body.String(), `"code":"RATE_LIMITED"`) {
		t.Fatal("data bypassed shared gate", w.Body.String())
	}
}
