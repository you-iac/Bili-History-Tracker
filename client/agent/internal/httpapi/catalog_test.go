// catalog_test.go 覆盖详情投稿只读、UP 隔离、链接搜索及模块 MIME 的 Windows 回归。
package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/download"
)

// 从本机重扫登记成品，不创建下载任务。两个列表只返回当前页仍有媒体的 BV。
func TestCreatorVideoDownloads(t *testing.T) {
	h := setupWithPlatform(t, uploadsBrowserPlatform{published: time.Now().Unix()})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := h.service.Configure(t.Context(), "SESSDATA=test-only")
	must(err)
	must(h.service.Start("123", false))
	for deadline := time.Now().Add(3 * time.Second); h.service.Result(0, 1).Job.State == "running" && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	videos := h.service.Result(0, 40).Videos
	if len(videos) < 26 {
		t.Fatal("需要三页投稿", len(videos))
	}
	_, err = h.s.library.Add("video", videos[0].ID)
	must(err)
	_, err = h.s.library.RememberDiscovery(videos[0].ID, "123", videos[0])
	must(err)
	dir, root := t.TempDir(), t.TempDir()
	write := func(path string, obj any) {
		t.Helper()
		raw, err := json.Marshal(obj)
		must(err)
		must(os.WriteFile(path, raw, 0600))
	}
	write(filepath.Join(dir, "config.json"), map[string]any{"downloads": map[string]string{"root": root}})
	d, err := download.New(func() string { return dir }, h.service.DownloadCookie, nil)
	must(err)
	h.s.Downloads(d)
	for _, i := range []int{0, 1, 2, 25} {
		id := videos[i].ID
		folder := filepath.Join(root, id)
		must(os.Mkdir(folder, 0700))
		part := download.Part{CID: 8, Page: 1}
		if i != 2 { // 第三条只保存评论和弹幕。
			b := []byte("video")
			part.File, part.Size, part.Hash = "video.mp4", int64(len(b)), fmt.Sprintf("%x", sha256.Sum256(b))
			must(os.WriteFile(filepath.Join(folder, part.File), b, 0600))
		}
		write(filepath.Join(folder, "metadata.json"), download.Info{Bvid: id, Aid: 1})
		write(filepath.Join(folder, "manifest.json"), download.Manifest{Version: 1, BV: id, Aid: 1, Parts: map[string]download.Part{"8": part}, Updated: map[string]int64{"评论": 10, "弹幕8": 10}})
	}
	if w := h.call("POST", "/api/archives/scan", "{}"); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	check := func(query string, want ...string) {
		t.Helper()
		w := h.call("GET", "/api/creator-videos/123?sort=published&limit=12&scope="+query, "")
		var result struct{ Downloaded []string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !slices.Equal(result.Downloaded, want) || strings.Contains(w.Body.String(), "video.mp4") {
			t.Fatalf("%s: status=%d downloaded=%v want=%v", query, w.Code, result.Downloaded, want)
		}
	}
	check("followed", videos[0].ID)
	check("discovered", videos[1].ID)
	check("discovered&page=3", videos[25].ID)
	must(os.Remove(filepath.Join(root, videos[0].ID, "video.mp4")))
	must(os.Truncate(filepath.Join(root, videos[1].ID, "video.mp4"), 1))
	check("followed")
	check("discovered")
}

func TestCreatorVideoCatalogDoesNotStartScanAndIsolatesCreator(t *testing.T) {
	h := setup(t)
	if r := h.call("GET", "/api/creator-videos/123?scope=discovered&sort=published", ""); r.Code != 200 || h.service.Result(0, 1).Job != nil {
		t.Fatal("read started job", r.Code, r.Body.String())
	}
	if r := h.call("PUT", "/api/config/cookie", `{"cookie":"SESSDATA=test-only"}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := h.call("POST", "/api/scan", `{"creator_id":"123"}`); r.Code != 202 {
		t.Fatal(r.Body.String())
	}
	deadline := time.Now().Add(3 * time.Second)
	for h.service.Result(0, 1).Job.State == "running" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	for _, tc := range []struct {
		uid   string
		total int
	}{{"123", 135}, {"456", 0}} {
		r := h.call("GET", "/api/creator-videos/"+tc.uid+"?scope=discovered&sort=published&page=2", "")
		var data struct {
			Catalog struct {
				Total int
				Items []any
			}
			Job json.RawMessage
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &data) != nil || data.Catalog.Total != tc.total {
			t.Fatal(r.Code, r.Body.String())
		}
		if tc.uid == "456" && string(data.Job) != "null" {
			t.Fatal("another UP scan leaked", r.Body.String())
		}
	}
	for _, path := range []string{"/api/creator-videos/123?scope=bad", "/api/creator-videos/123?scope=followed&sort=sql", "/api/follows?kind=creator&q=https://evil.com/123", "/api/remote/catalog?kind=creator&sort=sql"} {
		if r := h.call("GET", path, ""); r.Code != 400 {
			t.Fatal(path, r.Code, r.Body.String())
		}
	}
	if _, err := h.s.library.Add("creator", "72541187"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"72541187", "https://space.bilibili.com/72541187", "https://space.bilibili.com/72541187?spm_id_from=abc"} {
		r := h.call("GET", "/api/follows?kind=creator&q="+q, "")
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"total":1`) {
			t.Fatal(q, r.Code, r.Body.String())
		}
	}
}

func TestModuleMIMEOverridesMachineMapping(t *testing.T) {
	original := mime.TypeByExtension(".mjs")
	if original == "" {
		original = "text/javascript"
	}
	defer mime.AddExtensionType(".mjs", original)
	_ = mime.AddExtensionType(".mjs", "text/plain")
	h := setup(t)
	for _, asset := range []string{"app.js", "navigation.js", "library.js", "follow-search.js", "history.js", "view.mjs", "trend.mjs", "cards.js", "detail.js", "detail-sources.mjs", "creator-videos.js", "images.js"} {
		for _, method := range []string{"GET", "HEAD"} {
			r := h.call(method, "/"+asset, "")
			if r.Code != 200 || !strings.HasPrefix(r.Header().Get("Content-Type"), "text/javascript") || r.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal(asset, method, r.Code, r.Header())
			}
		}
	}
}

func TestCatalogLimitBounds(t *testing.T) {
	h := setup(t)
	for _, path := range []string{
		"/api/creator-videos/123?scope=discovered&limit=30",
		"/api/follows?kind=video&limit=30",
	} {
		if r := h.call("GET", path, ""); r.Code != 200 {
			t.Fatal(path, r.Code, r.Body.String())
		}
	}
	for _, path := range []string{
		"/api/creator-videos/123?scope=discovered&limit=0",
		"/api/creator-videos/123?scope=discovered&limit=100",
		"/api/creator-videos/123?scope=discovered&limit=abc",
		"/api/follows?limit=0",
		"/api/follows?limit=100",
	} {
		if r := h.call("GET", path, ""); r.Code != 400 {
			t.Fatal(path, r.Code, r.Body.String())
		}
	}
}

func TestRecordedSearchRequiresQueryAndDoesNotFollow(t *testing.T) {
	h := setup(t)
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.URL.Path != "/creators" || r.Header.Get("Cookie") != "" ||
			(r.URL.Query().Get("q") != "keyword" && r.URL.Query().Get("id") != "123") {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"page":1,"limit":18,"total":2,"items":[{"kind":"creator","id":"123","name":"已关注"},{"kind":"creator","id":"456","name":"候选"}]}`))
	}))
	defer upstream.Close()
	if err := h.s.library.Configure(upstream.URL); err != nil {
		t.Fatal(err)
	}
	if _, err := h.s.library.Add("creator", "123"); err != nil {
		t.Fatal(err)
	}
	base := "/api/remote/search?kind=creator"
	for _, suffix := range []string{"", "&q=++", "&q=https://invalid.example/123", "&q=keyword&page=0"} {
		if r := h.call("GET", base+suffix, ""); r.Code != 400 {
			t.Fatal(suffix, r.Code, r.Body.String())
		}
	}
	if requests.Load() != 0 {
		t.Fatal("invalid search reached server")
	}
	for _, q := range []string{"keyword", "https://space.bilibili.com/123"} {
		r := h.call("GET", base+"&q="+q, "")
		var data struct {
			Items []struct {
				ID       string `json:"id"`
				Followed bool   `json:"followed"`
			}
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &data) != nil || len(data.Items) != 2 ||
			data.Items[0].ID != "123" || !data.Items[0].Followed || data.Items[1].Followed {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	if requests.Load() != 2 || h.s.library.List("creator", "", 1).Total != 1 {
		t.Fatal("search made extra requests or changed local follows")
	}
}
