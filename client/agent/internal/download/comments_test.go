// 用模拟分页和真实队列、内容库验证评论规则、断点及不完整回复。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type commentAPI struct {
	calls  []string
	pages  []string
	failAt string
	gap    bool
	loop   bool
}

func (a *commentAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	q := r.URL.Query()
	var data string
	switch r.URL.Path {
	case "/x/v2/reply/wbi/main":
		a.calls = append(a.calls, "main"+q.Get("mode"))
		var page struct{ Offset string }
		_ = json.Unmarshal([]byte(q.Get("pagination_str")), &page)
		index := 0
		if page.Offset != "" {
			fmt.Sscan(page.Offset, &index)
		}
		if index >= len(a.pages) {
			return nil, fmt.Errorf("不应请求第 %d 页", index+1)
		}
		data = fmt.Sprintf(`{"cursor":{"is_end":%t,"pagination_reply":{"next_offset":"%d"}},"replies":%s}`, index+1 == len(a.pages), index+1, a.pages[index])
		if a.loop && index == 1 {
			data = `{"cursor":{"is_end":false,"pagination_reply":{"next_offset":"1"}},"replies":[]}`
		}
	case "/x/v2/reply/reply":
		root := q.Get("root")
		a.calls = append(a.calls, root)
		if a.failAt == root {
			return response(`{"code":-400}`), nil
		}
		data = fmt.Sprintf(`{"page":{"count":1},"replies":[{"rpid":%s0,"root":%s}]}`, root, root)
		if a.gap && root == "1" {
			data = `{"page":{"count":8},"replies":[]}`
			if q.Get("pn") == "1" {
				data = `{"page":{"count":8},"replies":[{"rpid":11,"root":1},{"rpid":12,"root":1},{"rpid":13,"root":1},{"rpid":14,"root":1},{"rpid":15,"root":1},{"rpid":16,"root":1},{"rpid":17,"root":1}]}`
			}
		}
	default:
		return fakeAPI{}.RoundTrip(r)
	}
	return response(`{"code":0,"data":` + data + `}`), nil
}

func commentTask(t *testing.T, a *commentAPI, r CommentRule) (*Task, func() error) {
	t.Helper()
	path := configDir(t)
	cookie := "SESSDATA=test"
	api := bilibili.New(&http.Client{Transport: a})
	s, err := New(func() string { return path }, func() string { return cookie }, api)
	if err != nil {
		t.Fatal(err)
	}
	v := defaults()
	v.Root, v.Video, v.Danmaku, v.CommentRule = path, false, false, r
	if err = s.writeSettings(v); err != nil {
		t.Fatal(err)
	}
	info, account, err := s.preview(t.Context(), testBV)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.enqueue(Options{BV: testBV}, info, account, true); err != nil {
		t.Fatal(err)
	}
	task := s.state.Tasks[0]
	task.Items = append([]Item(nil), task.Items...)
	if err = os.MkdirAll(task.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	_, keys, err := api.Login(t.Context(), cookie)
	if err != nil {
		t.Fatal(err)
	}
	return &task, func() error {
		return s.collect(context.Background(), &task, 0, cookie, keys, func() error { return nil })
	}
}

func assertComments(t *testing.T, task *Task, want string, complete int) {
	t.Helper()
	db, e := dbAt(filepath.Join(task.Dir, "content.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var got string
	if e = db.QueryRow("SELECT coalesce(group_concat(id,',' ORDER BY rowid),'') FROM records WHERE root='0' AND seen=?", task.ID).Scan(&got); e != nil || got != want {
		t.Fatal("主楼", got, want, e)
	}
	var flag int
	if e = db.QueryRow("SELECT complete FROM sync_runs WHERE run=?", task.ID).Scan(&flag); e != nil || flag != complete {
		t.Fatal("结算", flag, complete, e)
	}
}

func TestCommentSelection(t *testing.T) {
	for _, tc := range []struct {
		mode, filter string
		n            int
		want, calls  string
	}{
		{"count", "with", 1, "3", "main3,main3,3"},
		{"percent", "with", 50, "3,4", "main3,main3,main3,3,4"},
		{"percent", "with", 30, "3", "main3,main3,main3,3"},
		{"percent", "with", 100, "3,4,5", "main3,main3,main3,3,4,5"},
		{"all", "without", 0, "2", "main3,main3,main3"},
		{"page", "with", 0, "", "main3"},
		{"all", "any", 0, "2,3,4,5", "main3,main3,main3,3,4,5"},
	} {
		t.Run(fmt.Sprint(tc.mode, tc.filter, tc.n), func(t *testing.T) {
			a := &commentAPI{pages: []string{`[{"rpid":1,"like":9,"rcount":1},{"rpid":2,"like":10}]`, `[{"rpid":3,"like":10,"rcount":1},{"rpid":4,"like":50,"rcount":1}]`, `[{"rpid":3,"like":10,"rcount":1},{"rpid":5,"like":90,"rcount":1}]`}}
			r := defaultRule()
			r.LimitMode, r.ReplyFilter, r.ReplyMode = tc.mode, tc.filter, "all"
			if tc.mode == "count" {
				r.Limit = tc.n
			}
			if tc.mode == "percent" {
				r.Percent = tc.n
			}
			task, run := commentTask(t, a, r)
			if e := run(); e != nil {
				t.Fatal(e)
			}
			assertComments(t, task, tc.want, 0)
			if got := strings.Join(a.calls, ","); got != tc.calls {
				t.Fatalf("请求 %s, want %s", got, tc.calls)
			}
			it := task.Items[0]
			if tc.mode == "percent" && (it.Scanned != 5 || it.Matched != 3) {
				t.Fatal(it)
			}
		})
	}
}

func TestCommentPercentAfterFiltering(t *testing.T) {
	// 1000 条主评论中 200 条有回复，其中 120 条至少 10 赞。
	a := &commentAPI{}
	for n := 0; n < 50; n++ {
		var rows []reply
		for j := 1; j <= 20; j++ {
			id := int64(n*20 + j)
			row := reply{Rpid: id, Like: 9}
			if id%5 == 0 {
				row.Rcount = 1
			}
			if id <= 600 {
				row.Like = 10
			}
			rows = append(rows, row)
		}
		b, _ := json.Marshal(rows)
		a.pages = append(a.pages, string(b))
	}
	r := defaultRule()
	r.LimitMode, r.ReplyFilter, r.ReplyMode = "percent", "with", "none"
	task, run := commentTask(t, a, r)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	it := task.Items[0]
	if it.Scanned != 1000 || it.Matched != 120 || it.Roots != 36 || it.Count != 36 || len(a.calls) != 50 {
		t.Fatal(it, len(a.calls))
	}
}

func TestCommentStalledCursor(t *testing.T) {
	a := &commentAPI{loop: true, pages: []string{`[{"rpid":1,"like":10}]`, `[{"rpid":2,"like":20}]`}}
	task, run := commentTask(t, a, defaultRule())
	if err := run(); err != incomplete || len(a.calls) != 2 {
		t.Fatal(err, a.calls)
	}
	assertComments(t, task, "1", 0)
	a.loop = false
	if err := run(); err != nil || task.Items[0].Roots != 2 || len(a.calls) != 4 {
		t.Fatal(err, a.calls, task.Items)
	}
	assertComments(t, task, "1,2", 0)
}

func TestCommentRootPriorityAndGap(t *testing.T) {
	for _, first := range []bool{true, false} {
		a := &commentAPI{gap: true, pages: []string{`[{"rpid":1,"rcount":8}]`, `[{"rpid":2,"rcount":1}]`}}
		r := defaultRule()
		r.Mode, r.RootsFirst = "full", first
		task, run := commentTask(t, a, r)
		if err := run(); err != nil {
			t.Fatal(err)
		}
		want := "main2,1,1,main2,2"
		if first {
			want = "main2,main2,1,1,2"
		}
		it := task.Items[0]
		if strings.Join(a.calls, ",") != want || it.Gaps != 1 || it.Roots != 2 || it.Count != 10 || it.Message == "" {
			t.Fatal(it, a.calls)
		}
		assertComments(t, task, "1,2", 0)
	}
}

func TestCommentRetryAfterRoots(t *testing.T) {
	a := &commentAPI{failAt: "2", pages: []string{`[{"rpid":1,"rcount":1}]`, `[{"rpid":2,"rcount":1}]`}}
	r := defaultRule()
	r.Mode = "full"
	task, run := commentTask(t, a, r)
	if err := run(); err == nil || !task.Items[0].RootsDone {
		t.Fatal("回复失败应保留主楼", err)
	}
	assertComments(t, task, "1,2", 0)
	a.failAt = ""
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(a.calls, ",") != "main2,main2,1,2,2" {
		t.Fatal(a.calls)
	}
	assertComments(t, task, "1,2", 1)
}
