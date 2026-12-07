// scheduler_test.go 从真实后台路由验证配置、版本冲突、同源限制与写入失败。
package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"bili-history-tracker/backend/internal/tracker"
)

func TestSchedulerControlRoutes(t *testing.T) {
	s, store, provider := dashboardServer(t)
	defer s.Close()
	handler := s.Handler()
	type payload struct {
		Snapshot tracker.QuotaSnapshot       `json:"snapshot"`
		History  []tracker.SchedulerDecision `json:"history"`
	}
	read := func() payload {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/manage/scheduler", nil))
		if w.Code != 200 {
			t.Fatalf("GET %d %s", w.Code, w.Body.String())
		}
		var data payload
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	data := read()
	if data.Snapshot.Config.DecisionSeconds != 300 || data.Snapshot.State.Quota != 20 {
		t.Fatalf("defaults=%+v", data)
	}
	post := func(version int64, cfg tracker.SchedulerConfig, origin string) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"version": version, "config": cfg})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "http://example.com/manage/scheduler", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	cfg := data.Snapshot.Config
	cfg.Mode = "manual"
	cfg.Quota = 37
	cfg.DecisionSeconds = 30
	cfg.DefaultSeconds = 7200
	if w := post(1, cfg, "http://evil.invalid"); w.Code != 403 {
		t.Fatalf("cross-origin=%d", w.Code)
	}
	if w := post(1, cfg, ""); w.Code != 200 {
		t.Fatalf("save=%d %s", w.Code, w.Body.String())
	}
	data = read()
	if data.Snapshot.State.Quota != 37 || data.Snapshot.Version != 2 || len(data.History) != 1 {
		t.Fatalf("saved=%+v", data)
	}
	if w := post(1, cfg, ""); w.Code != 409 {
		t.Fatalf("stale config=%d", w.Code)
	}
	cfg.DecisionSeconds = 29
	if w := post(2, cfg, ""); w.Code != 400 {
		t.Fatalf("invalid interval=%d", w.Code)
	}
	cfg.DecisionSeconds = 60
	cfg.Mode = "auto"
	cfg.Quota = 20
	if w := post(2, cfg, ""); w.Code != 200 {
		t.Fatalf("auto mode=%d %s", w.Code, w.Body.String())
	}
	if got := read().Snapshot; got.State.Quota != 37 || got.Config.Mode != "auto" || got.Config.DecisionSeconds != 60 {
		t.Fatalf("switching to auto jumped quota: %+v", got)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/manage", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `value="2"`) {
		t.Fatal("new-target form ignored configured default")
	}
	var schema int
	if err := store.DB().QueryRow("PRAGMA user_version").Scan(&schema); err != nil || schema != 5 {
		t.Fatalf("unexpected schema: %d %v", schema, err)
	}
	cfg.DecisionSeconds = 20
	if w := post(3, cfg, ""); w.Code != 400 {
		t.Fatalf("invalid settings=%d", w.Code)
	}
	if got := read().Snapshot.Version; got != 3 {
		t.Fatal("rejected update advanced version")
	}

	if provider.calls.Load() != 0 {
		t.Fatal("control route triggered upstream queries")
	}
}
