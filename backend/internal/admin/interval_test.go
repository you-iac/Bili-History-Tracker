// interval_test.go 验证管理表单的周期选择往返与旧记录的精度保护。
package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestManageTargetIntervalUnits(t *testing.T) {
	server, store, _ := dashboardServer(t)
	t.Cleanup(func() {
		server.Close()
		server.tracker.Stop()
		server.tracker.Wait()
	})
	handler := server.Handler()
	ctx := context.Background()
	const id = "12345"
	post := func(path, value, unit string, wantStatus int) {
		t.Helper()
		form := url.Values{"type": {"creator"}, "id": {id}, "interval_value": {value}, "interval_unit": {unit}}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != wantStatus {
			t.Fatalf("%s interval %s %s returned %d: %s", path, value, unit, res.Code, res.Body.String())
		}
	}
	stored := func(want int64) {
		t.Helper()
		target, exists, err := store.TrackingTarget(ctx, "bilibili", "creator", id)
		if err != nil || !exists || target.IntervalSeconds != want {
			t.Fatalf("stored interval=%d, want %d, exists=%v, err=%v", target.IntervalSeconds, want, exists, err)
		}
	}
	manage := func(want ...string) {
		t.Helper()
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/manage", nil))
		if res.Code != http.StatusOK {
			t.Fatalf("manage status=%d", res.Code)
		}
		for _, text := range want {
			if !strings.Contains(res.Body.String(), text) {
				t.Fatalf("manage page missing %q", text)
			}
		}
	}

	post("/targets", "15", "minutes", http.StatusAccepted)
	stored(900)
	manage(`name="interval_value" value="15"`, `<option value="minutes" selected>分钟</option>`)
	post("/targets/interval", "15", "minutes", http.StatusAccepted)
	stored(900)
	post("/targets/interval", "1", "minutes", http.StatusAccepted)
	stored(60)
	post("/targets/interval", "2", "hours", http.StatusAccepted)
	stored(7200)
	post("/targets/interval", "30", "days", http.StatusAccepted)
	stored(2592000)
	manage(`name="interval_value" value="30"`, `<option value="days" selected>天</option>`)

	for _, tc := range [][2]string{{"0", "minutes"}, {"-1", "minutes"}, {"1.5", "hours"}, {"1", "seconds"}, {"31", "days"}, {"18446744073709551616", "days"}} {
		post("/targets/interval", tc[0], tc[1], http.StatusBadRequest)
	}
	post("/targets", "1.5", "hours", http.StatusBadRequest)
	stored(2592000)

	if err := store.SetTargetInterval(ctx, "bilibili", "creator", id, 65*time.Second); err != nil {
		t.Fatal(err)
	}
	manage(`<summary>1m5s</summary>`, `name="interval_value" value=""`)
	post("/targets/interval", "", "minutes", http.StatusBadRequest)
	stored(65)
}

func TestFollowFormsUseConfiguredDefaultInterval(t *testing.T) {
	server, store, _ := dashboardServer(t)
	t.Cleanup(func() {
		server.Close()
		server.tracker.Stop()
		server.tracker.Wait()
	})
	seedDashboard(t, store)
	ctx := context.Background()
	control, err := server.tracker.SchedulerControl()
	if err != nil {
		t.Fatal(err)
	}
	snapshot := control.Snapshot()
	const intervalSeconds = 25 * 60
	snapshot.Config.DefaultSeconds = intervalSeconds
	if err := control.Update(ctx, snapshot.Version, snapshot.Config, time.Now()); err != nil {
		t.Fatal(err)
	}

	handler := server.Handler()
	followForm := regexp.MustCompile(`<form method="post" action="/targets" data-async>(.*?)</form>`)
	hiddenInput := regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)
	for _, tc := range []struct{ route, button, kind, id string }{
		{"/detail/video/BV17x411w7KC", "开始关注", "video", "BV17x411w7KC"},
		{"/manage?creator=12345", "仅关注作者资料", "creator", "12345"},
	} {
		t.Run(tc.button, func(t *testing.T) {
			if err := store.RemoveTarget(ctx, "bilibili", tc.kind, tc.id); err != nil {
				t.Fatal(err)
			}
			page := httptest.NewRecorder()
			handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, tc.route, nil))
			values := make(url.Values)
			for _, match := range followForm.FindAllStringSubmatch(page.Body.String(), -1) {
				if strings.Contains(match[1], tc.button) {
					for _, field := range hiddenInput.FindAllStringSubmatch(match[1], -1) {
						values.Set(field[1], field[2])
					}
					break
				}
			}
			if page.Code != http.StatusOK || values.Get("type") != tc.kind || values.Get("id") != tc.id {
				t.Fatalf("follow form for %s was not rendered: status=%d, fields=%v", tc.route, page.Code, values)
			}
			post := httptest.NewRequest(http.MethodPost, "/targets", strings.NewReader(values.Encode()))
			post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, post)
			target, exists, err := store.TrackingTarget(ctx, "bilibili", tc.kind, tc.id)
			if response.Code != http.StatusSeeOther || err != nil || !exists || target.IntervalSeconds != intervalSeconds {
				t.Fatalf("status=%d, stored interval=%d, want %d, exists=%v, err=%v", response.Code, target.IntervalSeconds, intervalSeconds, exists, err)
			}
		})
	}
}
