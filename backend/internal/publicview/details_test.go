// details_test.go 验证只读详情外壳、返回地址和Agent资源白名单，模板不暴露管理入口。
package publicview

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"

	"bili-history-tracker/client/frontend"
)

func TestDetailShellAndSharedReadOnlyAssets(t *testing.T) {
	r := &readerStub{}
	s := newTestServer(t, r)
	req := httptest.NewRequest("GET", "/view/creator/123?from=%2F%3Frank%3Dgrowth%23creators", nil)
	req.SetPathValue("type", "creator")
	req.SetPathValue("id", "123")
	w := httptest.NewRecorder()
	s.ServeDetail(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `data-detail-id="123"`) || !strings.Contains(w.Body.String(), `href="/?rank=growth#creators"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, bad := range []string{"关注并跟踪", "视频发现", "/manage", "creator-videos.js", "detail-follow"} {
		if strings.Contains(w.Body.String(), bad) {
			t.Fatal("private control", bad)
		}
	}
	if r.calls.Load() != 0 || r.catalogCalls.Load() != 0 {
		t.Fatal("HTML shell queried catalog")
	}
	for _, name := range []string{"view.mjs", "trend.mjs"} {
		original, err := frontend.ReadOnlyFiles.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for path, a := range s.assets {
			if strings.HasSuffix(path, "/"+name) {
				found = bytes.Equal(original, a.data)
			}
		}
		if !found {
			t.Fatal("shared source drift", name)
		}
	}
	if s.IsAsset("/public-assets/detail.js") || s.IsAsset("/app.js") || s.IsAsset("/creator-videos.js") {
		t.Fatal("private assets exposed")
	}
	if !strings.Contains(string(s.assets[s.detailJS].data), "from './view.mjs'") {
		t.Fatal("shared module import not rewritten")
	}
}

func TestReturnURLAndOverviewDetailLinks(t *testing.T) {
	for _, raw := range []string{"https://evil.example/", "//evil.example/", "/manage", "/?rank=invalid"} {
		if returnURL(raw) != "/" {
			t.Fatal(raw)
		}
	}
	q := query{Rank: "growth", Issue: "collection", CreatorsPage: 2, UpdatesPage: 3, IssuesPage: 1}
	data := decorate(pageData{Creators: []creator{{ID: "123"}}, Updates: []update{{Kind: "video", ID: "BV17x411w7KC"}}, Issues: []issue{{ID: "BV17x411w7KC"}}}, q)
	if !strings.HasPrefix(data.Creators[0].URL, "/view/creator/123?") || !strings.Contains(data.Creators[0].URL, "updates_page%3D3") {
		t.Fatal(data.Creators[0].URL)
	}
	if !strings.HasPrefix(data.Updates[0].URL, "/view/video/") || !strings.HasPrefix(data.Issues[0].URL, "/view/video/") {
		t.Fatal("external default link")
	}
}
