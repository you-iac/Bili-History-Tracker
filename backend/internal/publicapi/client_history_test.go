// client_history_test.go 验证批量历史仅为失败ID兜底，历史读取不进入目录/Content。
package publicapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bili-history-tracker/backend/internal/storage"
)

type narrowHistory struct {
	historyReader
	t         *testing.T
	fallbacks int
}

func (r *narrowHistory) Content(context.Context, string, string, string, time.Time) (storage.ContentItem, error) {
	r.t.Fatal("history entered Content")
	return storage.ContentItem{}, nil
}
func (r *narrowHistory) Catalog(context.Context, string, storage.CatalogFilter, time.Time) (storage.ContentPage, error) {
	r.t.Fatal("history entered Catalog")
	return storage.ContentPage{}, nil
}
func (r *narrowHistory) MetadataBatch(ctx context.Context, p, k string, ids []string) (map[string]storage.ContentItem, error) {
	r.fallbacks++
	return r.historyReader.MetadataBatch(ctx, p, k, ids)
}

func TestBatchHistoryUsesOnlyRequestedFallbacks(t *testing.T) {
	s, store, q := dashboardServer(t)
	seedDashboard(t, store)
	reader := &narrowHistory{historyReader: s.reader, t: t}
	s.reader = reader
	for _, fallback := range []bool{false, true} {
		body := `{"kind":"creator","ids":["12345","987"],"days":7}`
		if fallback {
			body = `{"kind":"creator","ids":["12345","987"],"days":7,"fallback_ids":["12345"]}`
		}
		w := postPath(t, s, "/api/metrics/batch", body)
		var reply struct {
			OK    bool
			Items []struct {
				ID       string
				Points   []storage.MetricPoint
				Fallback *struct {
					ID         string
					VideoViews *int64 `json:"video_views"`
				}
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || !reply.OK || len(reply.Items) != 2 || reply.Items[1].Points == nil || reply.Items[1].Fallback != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		if (reply.Items[0].Fallback != nil) != fallback || reader.fallbacks != map[bool]int{false: 0, true: 1}[fallback] {
			t.Fatal(w.Body.String(), reader.fallbacks)
		}
	}
	if q.calls.Load() != 0 {
		t.Fatal("read called platform")
	}
}

func postPath(t *testing.T, s *Server, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestBatchHistoryRejectsInvalidInput(t *testing.T) {
	s, _, _ := dashboardServer(t)
	for _, body := range []string{`{"kind":"creator","ids":[]}`, `{"kind":"creator","ids":["1","1"]}`, `{"kind":"creator","ids":["1"],"fallback_ids":["2"]}`, `{"kind":"creator","ids":["1"],"days":30}`, `{"kind":"video","ids":["bad"]}`} {
		if w := postPath(t, s, "/api/metrics/batch", body); w.Code != 400 {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
}

func TestVideoCommentMetrics(t *testing.T) {
	s, store, q := dashboardServer(t)
	seedDashboard(t, store)
	const id = "BV17x411w7KC"
	get := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if !strings.Contains(get("/api/metadata/video/"+id), `"comment_count":null`) {
		t.Error("旧视频缺少未知评论数字段")
	}
	if _, err := store.DB().Exec("UPDATE videos SET comment_count=0 WHERE video_id=?", id); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/videos", "/api/metadata/video/" + id, "/api/detail/video/" + id + "/saved", "/detail/video/" + id} {
		body := get(path)
		if !strings.Contains(body, `"comment_count":0`) || !strings.Contains(body, `"metric":100`) {
			t.Errorf("%s 未同时返回播放数和零评论", path)
		}
	}
	for n, v := range []int64{9, 0} {
		if err := store.RecordMetric(t.Context(), "bilibili", "video", id, "comment", time.Now().UTC().AddDate(0, 0, 2*n-2).Truncate(24*time.Hour), v); err != nil {
			t.Fatal(err)
		}
	}
	type series struct {
		Points   []storage.MetricPoint
		Comments *storage.MetricSeries
	}
	check := func(path string, v series) {
		t.Helper()
		if len(v.Points) == 0 || v.Comments == nil || v.Comments.Truncated || len(v.Comments.Points) != 2 || v.Comments.Points[0].Value != 9 || v.Comments.Points[1].Value != 0 {
			t.Errorf("%s 缺少独立序列 %+v", path, v)
		}
	}
	for _, path := range []string{"/api/metrics/video/" + id, "/detail/video/" + id, "/api/history/video/" + id, "/api/detail/video/" + id} {
		var data struct {
			series
			Metrics series
		}
		if err := json.Unmarshal([]byte(get(path+"?days=7")), &data); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(path, "/api/metrics") {
			check(path, data.series)
		} else {
			check(path, data.Metrics)
		}
	}
	w := postPath(t, s, "/api/metrics/batch", `{"kind":"video","ids":["BV17x411w7KC"],"days":7,"fallback_ids":["BV17x411w7KC"]}`)
	var res struct{ Items []series }
	if json.Unmarshal(w.Body.Bytes(), &res) != nil || len(res.Items) != 1 || !strings.Contains(w.Body.String(), `"comment_count":0`) {
		t.Error("批量兜底缺少评论数", w.Body.String())
	} else {
		check("batch", res.Items[0])
	}
	if strings.Contains(get("/api/metrics/creator/12345?days=7"), `"comments"`) || q.calls.Load() != 0 {
		t.Fatal("污染作者或调用上游")
	}
}

func TestNarrowHistoryAndSnapshot(t *testing.T) {
	s, store, q := dashboardServer(t)
	seedDashboard(t, store)
	s.reader = &narrowHistory{historyReader: s.reader, t: t}
	for _, path := range []string{"/api/history/creator/12345?days=7", "/api/history/video/BV17x411w7KC?seq=1", "/api/history/creator/987", "/api/metadata/video/BV17x411w7KC"} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	if q.calls.Load() != 0 {
		t.Fatal("read called platform")
	}
}
