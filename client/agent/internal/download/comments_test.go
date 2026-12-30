// 用模拟分页和真实队列、内容库验证评论规则、未完成回复和互动采集断点。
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
	"time"
)

type commentAPI struct {
	calls         []string
	pages         []string
	failAt        string
	failReplyPage string
	gap           bool
	filled        bool
	fixedOffset   bool
	duplicates    int
	offsets       []string
}

func (a *commentAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	q := r.URL.Query()
	var data string
	switch r.URL.Path {
	case "/x/v2/reply/wbi/main":
		a.calls = append(a.calls, "main"+q.Get("mode"))
		var page struct{ Offset string }
		_ = json.Unmarshal([]byte(q.Get("pagination_str")), &page)
		a.offsets = append(a.offsets, page.Offset)
		index := 0
		if a.fixedOffset {
			index = len(a.offsets) - 1
		} else if page.Offset != "" {
			fmt.Sscan(page.Offset, &index)
		}
		if a.failAt == "main" && index == 1 {
			return response(`{"code":-400}`), nil
		}
		if index >= len(a.pages) {
			return nil, fmt.Errorf("不应请求第 %d 页", index+1)
		}
		next, end, rows := index+1, index+1 == len(a.pages), a.pages[index]
		if a.fixedOffset {
			next = 1
		}
		if a.duplicates > 0 && index == 2 {
			// 平台给出新游标，但内容仍是上一页。
			a.duplicates--
			rows, end = a.pages[index-1], false
		}
		data = fmt.Sprintf(`{"cursor":{"is_end":%t,"pagination_reply":{"next_offset":"%d"}},"replies":%s}`, end, next, rows)
	case "/x/v2/reply/reply":
		root := q.Get("root")
		a.calls = append(a.calls, root)
		if a.failAt == root && (a.failReplyPage == "" || a.failReplyPage == q.Get("pn")) {
			return response(`{"code":-400}`), nil
		}
		data = fmt.Sprintf(`{"page":{"count":1},"replies":[{"rpid":%s0,"root":%s}]}`, root, root)
		if a.gap && root == "1" {
			data = `{"page":{"count":8},"replies":[]}`
			if a.filled && q.Get("pn") == "2" {
				data = `{"page":{"count":8},"replies":[{"rpid":18,"root":1}]}`
			}
			if q.Get("pn") == "1" {
				data = `{"page":{"count":8},"replies":[{"rpid":11,"root":1},{"rpid":12,"root":1},{"rpid":13,"root":1},{"rpid":14,"root":1},{"rpid":15,"root":1},{"rpid":16,"root":1},{"rpid":17,"root":1}]}`
			}
		}
	default:
		return fakeAPI{}.RoundTrip(r)
	}
	return response(`{"code":0,"data":` + data + `}`), nil
}

func queuedComment(t *testing.T, a *commentAPI, r CommentRule) *Service {
	t.Helper()
	path := configDir(t)
	cookie := "SESSDATA=test"
	api := bilibili.New(&http.Client{Transport: a})
	s, err := New(func() string { return path }, func() string { return cookie }, api)
	if err != nil {
		t.Fatal(err)
	}
	v := defaults()
	v.Subtitles = false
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
	return s
}

func commentTask(t *testing.T, a *commentAPI, r CommentRule) (*Task, func() error) {
	t.Helper()
	s := queuedComment(t, a, r)
	cookie := s.cookie()
	task := s.state.Tasks[0]
	task.Items = append([]Item(nil), task.Items...)
	if err := os.MkdirAll(task.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	_, keys, err := s.api.Login(t.Context(), cookie)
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

func TestCommentSmartStop(t *testing.T) {
	for _, tc := range []struct {
		config, want string
		calls        int
	}{
		{`"smart_stop":true,"limit_mode":"all"`, "2", 5},
		{`"smart_stop":true,"empty_page_limit":2`, "2", 4},
		{`"smart_stop":false,"limit_mode":"all"`, "2,6", 6},
		{`"smart_stop":true,"limit_mode":"percent","percent":100`, "2,6", 6},
		{`"smart_stop":true,"comment_mode":"full"`, "1,2,3,4,5,6", 6},
	} {
		t.Run(tc.config, func(t *testing.T) {
			v, err := decodeSettings([]byte("{" + tc.config + "}"))
			if err != nil {
				t.Fatal(err)
			}
			a := &commentAPI{fixedOffset: true, pages: []string{`[{"rpid":1,"like":9}]`, `[{"rpid":2,"like":10}]`, `[{"rpid":3},{"rpid":2,"like":10}]`, `[{"rpid":4}]`, `[{"rpid":5}]`, `[{"rpid":6,"like":90}]`}}
			task, run := commentTask(t, a, v.CommentRule)
			if err := run(); err != nil {
				t.Fatal(err)
			}
			if len(a.calls) != tc.calls {
				t.Fatal("主评论请求次数", a.calls)
			}
			complete := 0
			if task.Full {
				complete = 1
			}
			assertComments(t, task, tc.want, complete)
			if tc.calls < 6 && (!task.Items[0].RootsDone || !strings.Contains(task.Items[0].Message, "连续")) {
				t.Fatal(task.Items)
			}
		})
	}
}

func TestCommentSameOffsetNewContent(t *testing.T) {
	a := &commentAPI{fixedOffset: true}
	for page := 0; page < 7; page++ {
		var rows []reply
		for n := 1; n <= 20; n++ {
			rows = append(rows, reply{Rpid: int64(page*20 + n), Like: int64(n % 2), Rcount: 1})
		}
		b, err := json.Marshal(rows)
		if err != nil {
			t.Fatal(err)
		}
		a.pages = append(a.pages, string(b))
	}
	r := defaultRule()
	r.LimitMode, r.MinLikes, r.ReplyFilter, r.SmartStop = "all", 1, "with", true
	task, run := commentTask(t, a, r)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	it := task.Items[0]
	if !it.RootsDone || it.Outcome != "" || it.Scanned != 140 || it.Matched != 70 || it.Roots != 70 || strings.Join(a.offsets, ",") != ",1,1,1,1,1,1" {
		t.Fatal(it, a.offsets)
	}
}

func TestCommentRepeatedContent(t *testing.T) {
	a := &commentAPI{duplicates: 4, pages: []string{`[{"rpid":1,"like":10}]`, `[{"rpid":2,"like":20}]`, `[{"rpid":3,"like":30}]`}}
	task, run := commentTask(t, a, defaultRule())
	if err := run(); err != nil || strings.Join(a.offsets, ",") != ",1,2,2,2,2" {
		t.Fatal(err, a.offsets)
	}
	it := task.Items[0]
	if it.RootsDone || it.Outcome != "partial" || it.Scanned != 2 || it.Matched != 2 || it.Count != 2 || !strings.Contains(it.Message, "重复") {
		t.Fatal(it)
	}
	assertComments(t, task, "1,2", 0)
	if err := run(); err != nil || task.Items[0].Roots != 3 || strings.Join(a.offsets, ",") != ",1,2,2,2,2,,1,2" {
		t.Fatal(err, a.calls, task.Items)
	}
	assertComments(t, task, "1,2,3", 0)
}

func TestCommentRepeatedIDs(t *testing.T) {
	// 顺序、点赞数变化不能把旧 ID 变成新评论。明确的末页允许与前页重叠。
	const first = `[{"rpid":1,"like":15},{"rpid":2,"like":20}]`
	const reordered = `[{"rpid":2,"like":21},{"rpid":1,"like":16}]`
	for _, tc := range []struct {
		name, page, outcome string
		calls               int
	}{
		{"reordered", reordered, "partial", 5},
		{"empty", `[]`, "partial", 5},
		{"end", reordered, "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &commentAPI{fixedOffset: true, pages: []string{first, tc.page}}
			if tc.outcome == "partial" {
				a.pages = append(a.pages, tc.page, tc.page, tc.page, `[{"rpid":3,"like":30}]`)
			}
			r := defaultRule()
			r.SmartStop, r.EmptyPageLimit = true, 1
			task, run := commentTask(t, a, r)
			if err := run(); err != nil {
				t.Fatal(err)
			}
			it := task.Items[0]
			if it.Outcome != tc.outcome || it.Scanned != 2 || it.Matched != 2 || it.EmptyPages != 0 || len(a.calls) != tc.calls {
				t.Fatal(it, a.calls)
			}
			assertComments(t, task, "1,2", 0)
		})
	}
}

func TestCommentPageRecovers(t *testing.T) {
	a := &commentAPI{duplicates: 3, pages: []string{`[{"rpid":1,"like":15}]`, `[{"rpid":2}]`, `[{"rpid":3,"like":20}]`}}
	v, err := decodeSettings([]byte(`{"smart_stop":true,"empty_page_limit":2}`))
	if err != nil {
		t.Fatal(err)
	}
	task, run := commentTask(t, a, v.CommentRule)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if it := task.Items[0]; it.Outcome != "" || it.Scanned != 3 || it.Matched != 2 || strings.Join(a.offsets, ",") != ",1,2,2,2,2" {
		t.Fatal(it, a.offsets)
	}
	assertComments(t, task, "1,3", 0)
}

func TestCommentRootPriorityAndGap(t *testing.T) {
	for _, first := range []bool{true, false} {
		// 主楼只报 1 条，回复页报 8 条。重试时仍须检查尚未补齐的第 8 条。
		a := &commentAPI{gap: true, pages: []string{`[{"rpid":1,"rcount":1}]`, `[{"rpid":2,"rcount":1}]`}}
		r := defaultRule()
		r.Mode, r.RootsFirst = "full", first
		task, run := commentTask(t, a, r)
		if err := run(); err != nil {
			t.Fatal(err)
		}
		want := "main2,1,1,1,1,1,main2,2"
		if first {
			want = "main2,main2,1,1,1,1,1,2"
		}
		it := task.Items[0]
		if strings.Join(a.calls, ",") != want || it.Gaps != 1 || it.Roots != 2 || it.Count != 10 || it.Message == "" {
			t.Fatal(it, a.calls)
		}
		assertComments(t, task, "1,2", 0)
		if it.Outcome != "partial" || strings.Join(it.ReplyGaps, ",") != "1" {
			t.Fatal(it)
		}
		a.filled, a.calls = true, nil
		if err := run(); err != nil || strings.Join(a.calls, ",") != "1,1" || task.Items[0].Outcome != "" || task.Items[0].Count != 11 || len(task.Items[0].ReplyGaps) != 0 {
			t.Fatal(err, a.calls, task.Items)
		}
		assertComments(t, task, "1,2", 1)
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

// 模拟重启，既不复用内存中的任务，也不借助上一次执行的临时表或网络状态。
func retryDownloadQueue(t *testing.T, s *Service, id string) Task {
	t.Helper()
	reopened, err := New(s.dir, s.cookie, s.api)
	if err != nil {
		t.Fatal(err)
	}
	if err = reopened.control(id, "retry"); err != nil {
		t.Fatal(err)
	}
	return runDownloadQueue(t, reopened, "完成")
}

func TestRestartMissingCommentDatabase(t *testing.T) {
	a := &commentAPI{failAt: "2", pages: []string{`[{"rpid":1,"rcount":1},{"rpid":2,"rcount":1}]`}}
	r := defaultRule()
	r.Mode = "full"
	s := queuedComment(t, a, r)
	task := runDownloadQueue(t, s, "失败")
	if it := task.Items[0]; !it.RootsDone || it.Count != 3 {
		t.Fatal(it, a.calls)
	}
	path := filepath.Join(task.Dir, "content.db")
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	a.failAt, a.calls = "", nil
	task = retryDownloadQueue(t, s, task.ID)
	if it := task.Items[0]; strings.Join(a.calls, ",") != "main2,1,2" || it.Count != 4 || it.Added != 4 {
		t.Fatal("重建内容库后仍跳过已丢失的主楼或回复", it, a.calls)
	}
	assertComments(t, &task, "1,2", 1)
}

type checkpointSegmentAPI struct {
	calls       []string
	failAt      string
	emptySecond bool
}

func (a *checkpointSegmentAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/x/v2/dm/web/seg.so" {
		return fakeAPI{}.RoundTrip(r)
	}
	n := r.URL.Query().Get("segment_index")
	if n == "" {
		return nil, fmt.Errorf("分段请求缺少段号")
	}
	a.calls = append(a.calls, n)
	if n == a.failAt {
		return nil, fmt.Errorf("中断弹幕分段")
	}
	if n == "2" && a.emptySecond {
		return response(""), nil
	}
	return response(string([]byte{10, 6, 8, n[0], 58, 2, 104, 105})), nil
}

func TestRestartOlderSegmentDatabase(t *testing.T) {
	for _, scenario := range []string{"empty", "nonempty", "legacy"} {
		t.Run(scenario, func(t *testing.T) {
			d := configDir(t)
			a := &checkpointSegmentAPI{failAt: "2", emptySecond: scenario == "empty"}
			s, err := New(func() string { return d }, func() string { return "SESSDATA=test" }, bilibili.New(&http.Client{Transport: a}))
			if err != nil {
				t.Fatal(err)
			}
			cfg := defaults()
			cfg.Root = d
			if err = s.writeSettings(cfg); err != nil {
				t.Fatal(err)
			}
			info, account, err := s.preview(t.Context(), testBV)
			if err != nil {
				t.Fatal(err)
			}
			info.Pages[0].Duration = 800
			if _, err = s.enqueue(Options{BV: testBV, Danmaku: true, Full: true, Pages: []int{1}}, info, account, false); err != nil {
				t.Fatal(err)
			}
			first := runDownloadQueue(t, s, "失败")
			path := filepath.Join(first.Dir, "content.db")
			backup, err := os.ReadFile(path)
			if err != nil || len(backup) == 0 || first.Items[0].Segments != 1 {
				t.Fatal(err, first.Items)
			}
			reopened, err := New(s.dir, s.cookie, s.api)
			if err != nil {
				t.Fatal(err)
			}
			if err = reopened.control(first.ID, "retry"); err != nil {
				t.Fatal(err)
			}
			a.calls, a.failAt = nil, "3"
			second := runDownloadQueue(t, reopened, "失败")
			if strings.Join(a.calls, ",") != "2,3" || second.Items[0].Segments != 2 {
				t.Fatal(a.calls, second.Items)
			}
			// 恢复只含首段的旧库，队列仍然记着前两段已提交。空段不能靠记录数判断。
			if err = os.WriteFile(path, backup, 0600); err != nil {
				t.Fatal(err)
			}
			calls := "2,3"
			if scenario == "legacy" {
				db, err := dbAt(path)
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.Exec("DROP TABLE segment_progress")
				if closeErr := db.Close(); err != nil || closeErr != nil {
					t.Fatal(err, closeErr)
				}
				calls = "1,2,3"
			}
			a.calls, a.failAt = nil, ""
			last := retryDownloadQueue(t, reopened, first.ID)
			want := 3
			if a.emptySecond {
				want--
			}
			if it := last.Items[0]; strings.Join(a.calls, ",") != calls || it.Count != want || it.Segments != 3 || it.Added != want {
				t.Fatal("恢复后遗漏未提交的弹幕段", a.calls, it)
			}
			db, err := dbAt(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var segment, complete, events int
			if err := db.QueryRow(`SELECT segment,complete,(SELECT count(*) FROM change_events WHERE run=p.run AND scope=p.scope)
FROM segment_progress p JOIN sync_runs USING(run,scope) WHERE p.run=? AND p.scope='123'`, first.ID).Scan(&segment, &complete, &events); err != nil || segment != 3 || complete != 1 || events != want {
				t.Fatal("断点或事件错误", err, segment, complete, events)
			}
		})
	}
}

func TestSegmentCheckpointRollback(t *testing.T) {
	db, err := dbAt(filepath.Join(t.TempDir(), "content.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	item := Item{Kind: "弹幕", Page: 1}
	if err := mergeBatch(db, "run", "123", nil, &item, nil); err != nil {
		t.Fatal(err)
	}
	item.Segments = 1
	if _, err := db.Exec(`CREATE TRIGGER fail_progress BEFORE UPDATE ON sync_runs BEGIN SELECT RAISE(ABORT,'failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := mergeBatch(db, "run", "123", []Record{{ID: "23", Text: "新弹幕"}}, &item, nil); err == nil {
		t.Fatal("模拟写入失败未生效")
	}
	var segment, records, events int
	if err := db.QueryRow(`SELECT segment,(SELECT count(*) FROM records),(SELECT count(*) FROM change_events)
FROM segment_progress WHERE scope='123' AND run='run'`).Scan(&segment, &records, &events); err != nil || segment != 1 || records != 0 || events != 0 || item.Count != 0 {
		t.Fatal("失败后数据库或内存进度被推进", segment, records, events, item, err)
	}
}

func TestCommentRestartDuringUnderreportedThread(t *testing.T) {
	a := &commentAPI{gap: true, failAt: "1", failReplyPage: "2", pages: []string{
		`[{"rpid":2,"rcount":1},{"rpid":1,"rcount":1}]`,
	}}
	r := defaultRule()
	r.Mode = "full"
	s := queuedComment(t, a, r)
	task := runDownloadQueue(t, s, "失败")
	if it := task.Items[0]; !it.RootsDone || it.Count != 10 || it.Gaps != 0 {
		t.Fatal(it, a.calls)
	}
	assertComments(t, &task, "2,1", 0)
	a.failAt, a.filled, a.calls = "", true, nil
	task = retryDownloadQueue(t, s, task.ID)
	if it := task.Items[0]; strings.Join(a.calls, ",") != "1,1" || it.Count != 11 || it.Added != 11 {
		t.Fatal("应跳过已完成的楼层并补齐第八条回复", it, a.calls)
	}
	assertComments(t, &task, "2,1", 1)
}

func TestCommentRestartDuringInlineReplies(t *testing.T) {
	a := &commentAPI{failAt: "2", pages: []string{
		`[{"rpid":1,"rcount":1}]`, `[{"rpid":2,"rcount":1}]`, `[{"rpid":3,"rcount":1}]`,
	}}
	r := defaultRule()
	r.Mode, r.RootsFirst = "full", false
	s := queuedComment(t, a, r)
	task := runDownloadQueue(t, s, "失败")
	assertComments(t, &task, "1,2", 0)
	a.failAt, a.calls = "", nil
	task = retryDownloadQueue(t, s, task.ID)
	it := task.Items[0]
	if !it.RootsDone || it.Count != 6 || it.Scanned != 3 || it.Matched != 3 || strings.Join(a.calls, ",") != "2,main2,3" {
		t.Fatal(it, a.calls, a.offsets)
	}
	assertComments(t, &task, "1,2,3", 1)
}

func TestCommentRestartLegacyCheckpoint(t *testing.T) {
	a := &commentAPI{failAt: "2", pages: []string{
		`[{"rpid":1,"rcount":1}]`, `[{"rpid":2,"rcount":1}]`, `[{"rpid":3,"rcount":1}]`,
	}}
	r := defaultRule()
	r.Mode, r.RootsFirst = "full", false
	s := queuedComment(t, a, r)
	task := runDownloadQueue(t, s, "失败")
	// 旧版已保存第二页，队列仍指向第二页，内容库没有楼层进度表。
	db, err := dbAt(filepath.Join(task.Dir, "content.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DROP TABLE reply_progress"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s.state.Tasks[0].Items[0].CursorRoots = 0
	s.state.Cursors[task.ID] = "1"
	if err = s.save(); err != nil {
		t.Fatal(err)
	}
	a.failAt, a.calls, a.offsets = "", nil, nil
	task = retryDownloadQueue(t, s, task.ID)
	it := task.Items[0]
	if it.Count != 6 || it.Added != 6 || it.Matched != 3 || it.Scanned != 3 || strings.Join(a.offsets, ",") != ",1,2" {
		t.Fatal(it, a.calls, a.offsets)
	}
	assertComments(t, &task, "1,2,3", 1)
}

func TestCommentRestartAfterInterruptedPageRetry(t *testing.T) {
	a := &commentAPI{failAt: "main", pages: []string{
		`[{"rpid":1}]`, `[{"rpid":2}]`, `[{"rpid":3}]`,
	}}
	r := defaultRule()
	r.Mode = "full"
	s := queuedComment(t, a, r)
	// 第二页首次缺游标，原位重试时网络中断。尚未提交的第二页不应计入队列。
	s.api = bilibili.New(&http.Client{Transport: intakeTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/x/v2/reply/wbi/main" && len(a.offsets) == 1 {
			a.offsets = append(a.offsets, "1")
			return response(`{"code":0,"data":{"cursor":{"is_end":false},"replies":[{"rpid":2}]}}`), nil
		}
		return a.RoundTrip(req)
	})})
	task := runDownloadQueue(t, s, "失败")
	if it := task.Items[0]; it.Scanned != 1 || it.Matched != 1 || it.Roots != 1 {
		t.Errorf("未提交的页面被计数: %+v", it)
	}
	a.failAt = ""
	task = retryDownloadQueue(t, s, task.ID)
	if it := task.Items[0]; it.Scanned != 3 || it.Matched != 3 || it.Roots != 3 {
		t.Fatal(it, a.offsets)
	}
	assertComments(t, &task, "1,2,3", 1)
}

func runDownloadQueue(t *testing.T, s *Service, status string) Task {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(12 * time.Second)
	for {
		s.mu.Lock()
		task := s.state.Tasks[0]
		s.mu.Unlock()
		if task.Status != "运行中" && task.Status != "等待中" {
			if task.Status != status || task.Items[0].Status != status {
				t.Fatal(task)
			}
			return task
		}
		if time.Now().After(deadline) {
			t.Fatal("队列未完成")
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestCommentSmartStopRestart(t *testing.T) {
	r := defaultRule()
	r.SmartStop, r.EmptyPageLimit = true, 2
	a := &commentAPI{failAt: "main", pages: []string{`[{"rpid":1}]`, `[{"rpid":2}]`, `[{"rpid":3,"like":20}]`}}
	s := queuedComment(t, a, r)
	task := runDownloadQueue(t, s, "失败")
	s, err := New(s.dir, s.cookie, s.api)
	if err != nil {
		t.Fatal(err)
	}
	if s.commentCursor(task.ID) != "1" || s.state.Tasks[0].Items[0].EmptyPages != 1 {
		t.Fatal(s.state.Tasks[0])
	}
	a.failAt = ""
	if err = s.control(task.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	task = runDownloadQueue(t, s, "完成")
	if it := task.Items[0]; it.Outcome != "smart_stop" || it.Scanned != 2 || it.Roots != 0 || strings.Join(a.offsets, ",") != ",1,1" {
		t.Fatal(it, a.offsets)
	}
}

func TestCommentPartialQueueRetry(t *testing.T) {
	a := &commentAPI{duplicates: 4, pages: []string{`[{"rpid":1}]`, `[{"rpid":2}]`, `[{"rpid":3}]`}}
	r := defaultRule()
	r.Mode = "full"
	s := queuedComment(t, a, r)
	task := runDownloadQueue(t, s, "部分完成")
	if it := task.Items[0]; it.RootsDone || it.Count != 2 || !strings.Contains(it.Message, "重试 3 次") {
		t.Fatal(it)
	}
	assertComments(t, &task, "1,2", 0)
	if m, err := manifest(task.Dir); err != nil || !strings.Contains(m.CommentScope, "未核对消失") {
		t.Fatal(err, m.CommentScope)
	}
	s, err := New(s.dir, s.cookie, s.api)
	if err != nil {
		t.Fatal(err)
	}
	if s.state.Tasks[0].Status != "部分完成" || s.commentCursor(task.ID) != "" {
		t.Fatal(s.state.Tasks[0])
	}
	if err := s.control(task.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	task = runDownloadQueue(t, s, "完成")
	assertComments(t, &task, "1,2,3", 1)
	if m, err := manifest(task.Dir); err != nil || m.CommentScope != "完整核对" {
		t.Fatal(err, m.CommentScope)
	}
}

func TestCommentPartialPercent(t *testing.T) {
	a := &commentAPI{duplicates: 4, pages: []string{`[{"rpid":1,"like":10},{"rpid":2,"like":18}]`, `[{"rpid":3,"like":20}]`, `[{"rpid":4,"like":24},{"rpid":5,"like":32}]`}}
	r := defaultRule()
	r.LimitMode, r.Percent = "percent", 50
	task, run := commentTask(t, a, r)
	if err := run(); err != nil || task.Items[0].Outcome != "partial" {
		t.Fatal(err, task.Items)
	}
	assertComments(t, task, "1,2", 0)
	if err := run(); err != nil || task.Items[0].Outcome != "" {
		t.Fatal(err, task.Items)
	}
	assertComments(t, task, "1,2,3", 0)
}

func TestCommentRetryBoundaries(t *testing.T) {
	for _, code := range []string{"restricted", "login_required", "rate_limited", "upstream"} {
		calls := 0
		want := &bilibili.Error{Code: code}
		err := retryCommentPage(t.Context(), func() error { calls++; return want })
		if err != want || calls != 1 {
			t.Fatal(err, calls)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	err := retryCommentPage(ctx, func() error { calls++; cancel(); return pageIssue("分页内容重复") })
	if err != context.Canceled || calls != 1 {
		t.Fatal(err, calls)
	}
}
