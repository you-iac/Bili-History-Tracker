// 回归本地配置迁移、详情一键下载和热门评论的请求上限。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 与 app.Start 一样先准备统一文件，再由下载模块写入自己的配置段。
func configDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"version":1,"scheduler":{"tick_seconds":60,"min_request_interval_ms":1000},"new_uploads":{"enabled":false,"lookback_days":7,"check_interval_hours":12,"max_pages_per_round":20},"_comment":"我的配置"}`), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

type hotPlatform struct{ main, children atomic.Int32 }

func (h *hotPlatform) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Path {
	case "/x/v2/reply/reply":
		h.children.Add(1)
	case "/x/v2/reply/wbi/main":
		n := h.main.Add(1)
		if r.URL.Query().Get("mode") != "3" {
			return response(`{"code":-400}`), nil
		}
		rows := `[{"rpid":1,"rcount":5000,"content":{"message":"热评一"},"replies":[{"rpid":70,"root":1,"content":{"message":"内嵌回复"}}]},{"rpid":2,"content":{"message":"热评二"}}]`
		if n == 2 && strings.Contains(r.URL.Query().Get("pagination_str"), "more") {
			rows = `[{"rpid":2},{"rpid":3},{"rpid":4}]`
		}
		return response(`{"code":0,"data":{"top":{"upper":{"rpid":99}},"cursor":{"is_end":false,"pagination_reply":{"next_offset":"more"}},"replies":` + rows + `}}`), nil
	}
	return fakeAPI{}.RoundTrip(r)
}

func TestQuickHotBudget(t *testing.T) {
	dir := configDir(t)
	h := &hotPlatform{}
	s, e := New(func() string { return dir }, func() string { return "SESSDATA=test" }, bilibili.New(&http.Client{Transport: h}))
	if e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	call := func(method, path, payload string, status int) string {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/"+path, strings.NewReader(payload)))
		if w.Code != status {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	cfg := defaults()
	cfg.Root = dir
	cfg.Limit = 3
	cfg.MinLikes = 0
	cfg.Video = false
	cfg.Subtitles = false
	cfg.Danmaku = false
	body, _ := json.Marshal(cfg)
	call("PUT", "downloads/settings", string(body), 200)
	call("PUT", "downloads/settings", `{"hot_limit":0}`, 400)
	call("PUT", "downloads/settings", `{"smart_stop":true,"empty_page_limit":4}`, 200)
	call("PUT", "downloads/settings", `{"empty_page_limit":0}`, 400)
	call("POST", "downloads/quick", `{"BV":"BV17x411w7KC"}`, 200)
	pending := s.rowsLocked()
	if len(pending) != 1 || pending[0].HotLimit != 3 || !pending[0].Volatile || len(s.state.Tasks) != 0 {
		t.Fatal(pending)
	}
	call("PUT", "downloads/settings", `{"hot_limit":1,"smart_stop":false}`, 200)
	if rule := pending[0].rule(); !rule.SmartStop || rule.EmptyPageLimit != 4 {
		t.Fatal("入队规则没有冻结", rule)
	}
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() { defer close(stopped); s.Run(ctx) }()
	defer func() { cancel(); <-stopped }()
	for i := 0; ; i++ {
		var state State
		raw := call("GET", "downloads", "", 200)
		if e = json.Unmarshal([]byte(raw), &state); e != nil {
			t.Fatal(e)
		}
		if len(state.Tasks[0].Items) == 0 {
			if i > 200 || state.Tasks[0].Status == "失败" {
				t.Fatal(raw)
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		it := state.Tasks[0].Items[0]
		if state.Tasks[0].Status == "完成" {
			if it.Roots != 3 || it.Count != 4 {
				t.Fatal(it)
			}
			break
		}
		if i > 200 || it.Status == "失败" {
			t.Fatal(raw)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if h.main.Load() != 2 || h.children.Load() != 0 {
		t.Fatal("请求总数", h.main.Load(), h.children.Load())
	}
	if !strings.Contains(call("GET", "archives/"+testBV+"/replies/1", "", 200), "内嵌回复") {
		t.Fatal("回复预览未保存")
	}
	db, e := dbAt(filepath.Join(dir, testBV, "content.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var count int
	if e = db.QueryRow("SELECT count(*) FROM sync_runs WHERE complete=1").Scan(&count); e != nil || count != 0 {
		t.Fatal("热门不应结算为完整", e, count)
	}
}

func TestCombinedDownloadSettings(t *testing.T) {
	dir := configDir(t)
	if err := os.Mkdir(filepath.Join(dir, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config", "downloads.json")
	old := []byte(`{"comment_mode":"recent","hot_limit":70,"height":720}`)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(func() string { return dir }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	v, e := s.readSettings()
	if e != nil || v.Mode != "recent" || v.LimitMode != "page" || v.ReplyMode != "page" || v.Height != 720 || v.MinLikes != 10 {
		t.Fatal(v, e)
	}
	v.MinLikes = 0
	v.ReplyMode = "none"
	if v.SmartStop || v.EmptyPageLimit != 3 {
		t.Fatal("旧配置应默认关闭智能停止，页数为 3", v)
	}
	v.SmartStop, v.EmptyPageLimit = true, 8
	if err = s.writeSettings(v); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "config.json")
	root, e := readDocument(file)
	if !strings.Contains(string(root["_help"]), "smart_stop") {
		t.Fatal("缺少智能停止说明")
	}
	if e != nil || !strings.Contains(string(root["new_uploads"]), "false") || !strings.Contains(string(root["_help"]), "min_likes") || string(root["_comment"]) != `"我的配置"` {
		t.Fatal(e)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(old) {
		t.Fatal(err)
	}
	if got, err := s.readSettings(); err != nil || got != v {
		t.Fatal(got, err)
	}
	for _, bad := range []string{`{"empty_page_limit":0}`, `{"empty_page_limit":1001}`, `{"empty_page_limit":1.5}`, `{"smart_stop":"yes"}`, `{"percent":0}`, `{"min_likes":null}`, `{"percent":101}`, `{"min_likes":-1}`, `{"reply_mode":"bad"}`, `{"reply_filter":"yes"}`, `{"limit_mode":"other"}`, `{"min_likes":0,"min_likes":10}`, `{"min_like":3}`} {
		if _, err := decodeSettings([]byte(bad)); err == nil {
			t.Fatal(bad)
		}
	}
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err = New(func() string { return dir }, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("不应恢复删除的配置")
	}
}

func TestSettingsMigrate(t *testing.T) {
	dir := configDir(t)
	db, e := dbAt(filepath.Join(dir, "downloads.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	old := map[string]any{"Root": filepath.Join(dir, "video"), "Tools": filepath.Join(dir, "yt"), "Tasks": []Task{{ID: "old", Status: "已暂停"}}}
	raw, _ := json.Marshal(old)
	if _, e = db.Exec("CREATE TABLE queue(id INTEGER PRIMARY KEY,data BLOB NOT NULL);INSERT INTO queue VALUES(1,?)", raw); e != nil {
		t.Fatal(e)
	}
	open := func() *Service {
		s, err := New(func() string { return dir }, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	cfg, e := s.readSettings()
	if e != nil || cfg.Tools != old["Tools"] || cfg.Root != old["Root"] || cfg.Mode != "hot" || cfg.Limit != 100 {
		t.Fatal(cfg, e)
	}
	if e = db.QueryRow("SELECT data FROM queue WHERE id=1").Scan(&raw); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(raw), "Tools") || strings.Contains(string(raw), `"Root"`) || !strings.Contains(string(raw), "old") {
		t.Fatal(string(raw))
	}
	cfg.Parts = "first"
	cfg.Mode = "recent"
	cfg.Height = 720
	if e = s.writeSettings(cfg); e != nil {
		t.Fatal(e)
	}
	s = open()
	stored, e := s.readSettings()
	if e != nil || stored != cfg || len(s.state.Tasks) != 1 {
		t.Fatal(stored, e)
	}
	o := stored.options(Info{Pages: []Part{{Page: 1}, {Page: 2}}})
	if len(o.Pages) != 1 || o.Pages[0] != 1 || o.Height != 720 || o.Full || o.HotLimit != 0 {
		t.Fatal(o)
	}
	file := filepath.Join(dir, "config.json")
	if e = os.WriteFile(file, []byte("{"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = s.readSettings(); e == nil {
		t.Fatal("接受了无效配置")
	}
	if b, _ := os.ReadFile(file); string(b) != "{" {
		t.Fatal("错误配置被覆盖")
	}
}
