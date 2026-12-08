// batch_test.go 验证受保护批量入口、真实本地持久化及投稿来源不上传。
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/library"
	"bili-history-tracker/client/agent/internal/remote"
)

type batchPlatform struct{ platformStub }

func (batchPlatform) Videos(context.Context, string, string, int, bilibili.Keys) (bilibili.Page, error) {
	return bilibili.Page{Total: 2, Videos: []bilibili.Video{{ID: "BV17x411w7KC", Title: "原扫描标题"}, {ID: "BV1oa41137pj", Title: "失败项目"}}}, nil
}

func TestBatchFollowHTTPConfirmationAndUnfollowedRetry(t *testing.T) {
	h := setupWithPlatform(t, batchPlatform{})
	var posts atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/targets" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected request", r.URL)
		}
		posts.Add(1)
		var input struct {
			Targets []remote.BatchTarget `json:"targets"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil {
			t.Error("private fields forwarded")
		}
		entries := []map[string]any{}
		for i, target := range input.Targets {
			entry := map[string]any{"index": i, "kind": target.Kind, "id": target.ID, "ok": true, "code": "OK", "outcome": "confirmed", "target": remote.Status{Kind: target.Kind, ID: target.ID, Tracking: true, TrackingState: "active"}}
			if target.ID == "BV1oa41137pj" && fail.Load() {
				entry["ok"], entry["code"], entry["outcome"], entry["error"] = false, "TARGET_PAUSED", "confirmed", "已暂停"
				entry["target"] = remote.Status{Kind: target.Kind, ID: target.ID, TrackingState: "paused"}
			}
			entries = append(entries, entry)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"received": len(entries), "processed": len(entries), "ignored": 0, "results": entries})
	}))
	defer upstream.Close()
	if err := h.s.library.Configure(upstream.URL); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ method, path, body string }{{"PUT", "/api/config/cookie", `{"cookie":"SESSDATA=test-only"}`}, {"POST", "/api/scan", `{"creator_id":"123"}`}} {
		if r := h.call(step.method, step.path, step.body); r.Code >= 300 {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for h.service.Result(0, 1).Job.State == "running" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	body := `{"ids":["BV17x411w7KC","BV1oa41137pj"],"creator_id":"123"}`
	r := h.call("POST", "/api/follows/batch", body)
	var reply library.BatchFollowReply
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &reply) != nil || !reply.Results[0].OK || reply.Results[1].OK || reply.Results[1].Error == "" {
		t.Fatal(r.Code, r.Body.String())
	}
	unfollowed := h.call("GET", "/api/creator-videos/123?scope=discovered", "")
	if strings.Contains(unfollowed.Body.String(), "BV17x411w7KC") || !strings.Contains(unfollowed.Body.String(), "BV1oa41137pj") {
		t.Fatal(unfollowed.Body.String())
	}
	// 重新读取同一本地目录，确认成功项真实持久化且保留捕获的原扫描资料。
	reloaded, err := library.New(h.s.store, remote.New(nil))
	if err != nil || reloaded.List("video", "", 1).Total != 1 {
		t.Fatal(err)
	}
	f := reloaded.List("video", "", 1).Items[0]
	if f.DiscoveryOwnerID != "123" || f.Discovery == nil || f.Discovery.Title != "原扫描标题" || f.Pending {
		t.Fatal(f)
	}
	fail.Store(false)
	r = h.call("POST", "/api/follows/batch", `{"ids":["BV1oa41137pj"],"creator_id":"123"}`)
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"ok":true`) || posts.Load() != 2 {
		t.Fatal(r.Code, r.Body.String())
	}
	if h.s.library.List("video", "", 1).Total != 2 {
		t.Fatal("retry did not add follow")
	}
	for _, invalid := range []string{`{"ids":[]}`, `{"ids":["bad"]}`, `{"ids":["BV17x411w7KC","BV17x411w7KC"]}`, `{"ids":["BV17x411w7KC"],"snapshot":{}}`} {
		if result := h.call("POST", "/api/follows/batch", invalid); result.Code != 400 {
			t.Fatal(result.Code, result.Body.String())
		}
	}
	if result := h.call("POST", "/api/follows/batch", `{"ids":["BV17x411w7KC"],"creator_id":"456"}`); result.Code != 409 {
		t.Fatal(result.Code)
	}
	request := h.request("POST", "/api/follows/batch", body)
	request.Header.Del("X-CSRF-Token")
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, request)
	if w.Code != 403 || posts.Load() != 2 {
		t.Fatal("unprotected batch", w.Code, posts.Load())
	}
}
