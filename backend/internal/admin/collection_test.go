// collection_test.go 验证采集记录页和后台统计接口的真实入口。
package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bili-history-tracker/backend/internal/storage"
)

func TestCollectionActivityRoutes(t *testing.T) {
	server, store, provider := dashboardServer(t)
	t.Cleanup(server.Close)
	handler := server.Handler()
	at := time.Now().Truncate(30 * time.Minute).Add(-30 * time.Minute).UnixMilli()
	err := store.SaveCollectionWindow(context.Background(), "bilibili", "test", storage.CollectionWindow{
		StartAt: at, Success: 42, SuccessDurationMS: 42000, Failure: 3, ObservedMS: 1800000,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, want string
		status     int
	}{
		{"/logs", "采集调度统计", http.StatusOK},
		{"/logs", "平均成功耗时", http.StatusOK},
		{"/logs/collection?range=live", `"bucket_ms":30000`, http.StatusOK},
		{"/logs/collection?range=24h", `"bucket_ms":1800000`, http.StatusOK},
		{"/logs/collection?range=7d", `"success":42`, http.StatusOK},
		{"/logs/collection?range=7d", `"success_duration_ms":42000`, http.StatusOK},
		{"/logs/collection?range=30d", `"failure":3`, http.StatusOK},
		{"/logs/collection?range=all", `"error":`, http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("%s returned %d, missing %q", tc.path, w.Code, tc.want)
		}
		if tc.path != "/logs" && (!json.Valid(w.Body.Bytes()) || w.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("%s must send JSON with no-store", tc.path)
		}
	}
	if provider.calls.Load() != 0 {
		t.Fatal("reading collection data triggered an upstream call")
	}
}
