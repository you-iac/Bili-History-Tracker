// interval_test.go 验证管理表单的周期选择往返与旧记录的精度保护。
package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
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
