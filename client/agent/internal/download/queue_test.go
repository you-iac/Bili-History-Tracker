// 通过本地 HTTP 入口和受控上游验证入队、内容核对、复用与播放。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testBV = "BV17x411w7KC"

type fakeAPI struct{}

func (fakeAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	var data string
	switch r.URL.Path {
	case "/x/web-interface/nav":
		data = `{"isLogin":true,"mid":1,"uname":"用户","wbi_img":{"img_url":"https://i/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png","sub_url":"https://i/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png"}}`
	case "/x/web-interface/view":
		data = `{"aid":1,"title":"测试投稿","bvid":"BV17x411w7KC","pages":[{"page":1,"cid":123,"duration":12,"part":"第一集"}]}`
	case "/x/v2/reply/wbi/main":
		data = `{"cursor":{"is_end":true},"replies":[{"rpid":9007199254740993,"rcount":1,"content":{"message":"本地评论"}}]}`
	case "/x/v2/reply/reply":
		data = `{"page":{"count":1},"replies":[{"rpid":44,"root":9007199254740993,"content":{"message":"楼中楼"}}]}`
	case "/x/v2/dm/web/seg.so":
		return response(string([]byte{10, 6, 8, 42, 58, 2, 104, 105})), nil
	default:
		return nil, fmt.Errorf("unexpected request")
	}
	return response(`{"code":0,"data":` + data + "}"), nil
}
func response(s string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(s))}
}
func TestQueuePlayback(t *testing.T) {
	d := configDir(t)
	api := bilibili.New(&http.Client{Transport: fakeAPI{}})
	open := func() *Service {
		s, e := New(func() string { return d }, func() string { return "SESSDATA=local-test" }, api)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	mux := http.NewServeMux()
	s.Routes(mux)
	call := func(method, path, body string) string {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "http://localhost/api/"+path, strings.NewReader(body)))
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	b, _ := json.Marshal(map[string]string{"Root": d})
	call("PUT", "downloads/settings", string(b))
	add := `{"BV":"BV17x411w7KC","Pages":[1],"Comments":true,"Danmaku":true,"Full":true}`
	id := call("POST", "downloads", add)
	if !strings.Contains(call("POST", "downloads", add), `"existing":true`) {
		t.Fatal("duplicate")
	}
	var receipt submission
	if e := json.Unmarshal([]byte(id), &receipt); e != nil || !receipt.Volatile {
		t.Fatal(id, e)
	}
	key := receipt.ID
	call("POST", "downloads/"+key+"/pause", "{}")
	if !strings.Contains(call("GET", "downloads/"+key, ""), "已暂停") {
		t.Fatal("lost pause")
	}
	call("POST", "downloads/"+key+"/resume", "{}")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for n := 0; ; n++ {
		body := call("GET", "downloads", "")
		var state State
		_ = json.Unmarshal([]byte(body), &state)
		if state.Tasks[0].Status == "完成" {
			break
		}
		if n > 200 {
			t.Fatal(body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	for endpoint, want := range map[string]string{"comments": "本地评论", "replies/9007199254740993": "楼中楼", "danmaku/123": "hi", "changes": "新增"} {
		if got := call("GET", "archives/"+testBV+"/"+endpoint, ""); !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	dir := filepath.Join(d, testBV)
	m, e := manifest(dir)
	if e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(dir, "video.mp4")
	if e = os.WriteFile(file, []byte("123456"), 0600); e != nil {
		t.Fatal(e)
	}
	p := m.Parts["123"]
	p.File = "video.mp4"
	p.Height = 1080
	p.Hash, p.Size, _ = digest(file)
	m.Parts["123"] = p
	if e = publish(dir, "manifest.json", m); e != nil {
		t.Fatal(e)
	}
	task := Task{Options: Options{Height: 1080}, Dir: dir, Items: []Item{{}}}
	if e = s.media(ctx, &task, 0, p, &m, "", "missing", nil); e != nil || task.Items[0].Status != "已复用" {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/archives/"+testBV+"/media/123", nil)
	r.Header.Set("Range", "bytes=1-3")
	mux.ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "234" {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := s.Switch(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	p.File = "../downloads.db"
	m.Parts["123"] = p
	_ = publish(dir, "manifest.json", m)
	if _, e = manifest(dir); e == nil {
		t.Fatal("unsafe file accepted")
	}
	raw, _ := os.ReadFile(filepath.Join(d, "downloads.db"))
	if bytes.Contains(raw, []byte("SESSDATA")) {
		t.Fatal("cookie persisted")
	}
}
func TestVisibility(t *testing.T) {
	db, e := dbAt(filepath.Join(t.TempDir(), "content.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec(schema); e != nil {
		t.Fatal(e)
	}
	for i, test := range []struct {
		seen, full bool
		status     string
	}{{true, true, "正常"}, {false, false, "正常"}, {false, true, "疑似消失"}, {false, true, "已消失"}, {true, true, "正常"}} {
		run := fmt.Sprint(i)
		var rows []Record
		if test.seen {
			rows = []Record{{ID: "1", Text: "留存"}}
		}
		for j := 0; j < 2; j++ {
			if e = merge(db, run, "评论", rows); e != nil {
				t.Fatal(e)
			}
			if e = finish(db, run, "评论", "1", test.full); e != nil {
				t.Fatal(e)
			}
		}
		var status string
		if e = db.QueryRow("SELECT status FROM records").Scan(&status); e != nil || status != test.status {
			t.Fatal(i, status, e)
		}
	}
	var n int
	_ = db.QueryRow("SELECT count(*) FROM change_events").Scan(&n)
	if n != 4 {
		t.Fatal(n)
	}
	if _, e = decode([]byte{10, 255}); e == nil {
		t.Fatal("truncated segment accepted")
	}
}
