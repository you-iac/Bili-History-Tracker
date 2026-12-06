// uploads_test.go 从认证 HTTP 入口验证本地发现不提交服务器、分页读取及手动关注资料保存。
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/remote"
)

type recentPlatform struct {
	platformStub
	calls atomic.Int32
}

func (p *recentPlatform) Videos(context.Context, string, string, int, bilibili.Keys) (bilibili.Page, error) {
	p.calls.Add(1)
	return bilibili.Page{Total: 2, Videos: []bilibili.Video{{ID: "BV17x411w7KC", Title: "新投稿 <script>", PublishedAt: time.Now().Unix()}, {ID: "BV1xx411c7mD", Title: "第二条", PublishedAt: time.Now().Unix()}}}, nil
}

func TestUploadsHTTPReadOnlyDiscoveryAndExplicitFollow(t *testing.T) {
	platform := &recentPlatform{}
	h := setupWithPlatform(t, platform)
	var requests atomic.Int32
	remoteServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		json.NewEncoder(w).Encode(remote.Status{Kind: "video", ID: r.URL.Query().Get("id"), Tracking: true, TrackingState: "active", Recorded: true})
	}))
	defer remoteServer.Close()
	if err := h.s.library.Configure(remoteServer.URL); err != nil {
		t.Fatal(err)
	}
	_, _ = h.s.library.Add("creator", "123")
	if err := h.s.library.RunUploadsRound(context.Background()); err != nil {
		t.Fatal(err)
	}
	if platform.calls.Load() != 0 {
		t.Fatal("missing Cookie still queried platform")
	}
	if r := h.call("PUT", "/api/config/cookie", `{"cookie":"SESSDATA=test"}`); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	_, _ = h.s.library.Add("creator", "123")
	_, _ = h.s.library.Add("creator", "456")
	for _, path := range []string{"/api/new-uploads", "/api/new-uploads/checks", "/api/new-uploads/schema"} {
		if r := h.call("GET", path, ""); r.Code != 200 {
			t.Fatal(path, r.Code, r.Body.String())
		}
	}
	if platform.calls.Load() != 0 || requests.Load() != 0 {
		t.Fatal("list read contacted upstream")
	}
	if err := h.s.library.RunUploadsRound(context.Background()); err != nil {
		t.Fatal(err)
	}
	r := h.call("GET", "/api/new-uploads", "")
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	var data struct {
		Catalog struct {
			Total int `json:"total"`
		} `json:"catalog"`
	}
	_ = json.Unmarshal(r.Body.Bytes(), &data)
	if data.Catalog.Total != 2 || platform.calls.Load() != 2 || requests.Load() != 0 || h.s.library.List("video", "", 1).Total != 0 {
		t.Fatal("discovery submitted or duplicated", r.Body.String(), requests.Load())
	}
	grouped := h.call("GET", "/api/new-uploads/creators", "")
	var groups struct {
		Catalog struct {
			Total      int    `json:"total"`
			VideoTotal int    `json:"video_total"`
			Sort       string `json:"sort"`
			Items      []struct {
				NewCount int `json:"new_count"`
			} `json:"items"`
		} `json:"catalog"`
	}
	_ = json.Unmarshal(grouped.Body.Bytes(), &groups)
	if grouped.Code != 200 || groups.Catalog.Total != 2 || groups.Catalog.VideoTotal != 2 || groups.Catalog.Items[0].NewCount != 2 || groups.Catalog.Sort != "published" {
		t.Fatal("group API mismatch", grouped.Code, grouped.Body.String())
	}
	for _, order := range []string{"published", "count", "popular", "title"} {
		response := h.call("GET", "/api/new-uploads/creators?sort="+order, "")
		if err := json.Unmarshal(response.Body.Bytes(), &groups); err != nil || response.Code != 200 || groups.Catalog.Sort != order || groups.Catalog.VideoTotal != 2 {
			t.Fatal("sort API mismatch", order, response.Code, response.Body.String(), err)
		}
	}
	child := h.call("GET", "/api/new-uploads/creators/123/videos?limit=1", "")
	var detail struct {
		Total int               `json:"total"`
		Items []json.RawMessage `json:"items"`
	}
	_ = json.Unmarshal(child.Body.Bytes(), &detail)
	if child.Code != 200 || detail.Total != 2 || len(detail.Items) != 1 {
		t.Fatal("small preview pagination failed", child.Code, child.Body.String())
	}
	for _, path := range []string{"/api/new-uploads/creators/123/videos?limit=0", "/api/new-uploads/creators/123/videos?limit=21", "/api/new-uploads/creators/nope/videos", "/api/new-uploads/creators?page=0", "/api/new-uploads/creators?sort=unknown", "/api/new-uploads/creators?sort=published%3BDROP%20TABLE%20follows"} {
		if w := h.call("GET", path, ""); w.Code != 400 {
			t.Fatal(path, w.Code)
		}
	}
	if platform.calls.Load() != 2 || requests.Load() != 0 {
		t.Fatal("group expansion contacted upstream")
	}
	r = h.call("POST", "/api/new-uploads/BV17x411w7KC/follow", "{}")
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	f := h.s.library.List("video", "", 1).Items[0]
	if f.Discovery == nil || f.Discovery.Title != "新投稿 <script>" || f.DiscoveryOwnerID == "" || requests.Load() == 0 {
		t.Fatal("manual follow lost context", f, requests.Load())
	}
	r = h.call("GET", "/api/new-uploads", "")
	_ = json.Unmarshal(r.Body.Bytes(), &data)
	if data.Catalog.Total != 1 {
		t.Fatal(r.Body.String())
	}
	bad := h.request("POST", "/api/new-uploads/check", "{}")
	bad.Header.Set("X-CSRF-Token", "wrong")
	w := httptest.NewRecorder()
	h.s.ServeHTTP(w, bad)
	if w.Code != 403 {
		t.Fatal("new write bypassed CSRF", w.Code)
	}
}
