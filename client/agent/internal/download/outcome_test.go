// 检查内容为空、筛选无命中和接口缺失字段时的实际落库与结算结果。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

type resultAPI struct{ comments, dm string }

func (a resultAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Path {
	case "/x/v2/reply/wbi/main":
		return response(`{"code":0,"data":` + a.comments + `}`), nil
	case "/x/v2/dm/web/seg.so":
		return response(a.dm), nil
	}
	return fakeAPI{}.RoundTrip(r)
}

func TestEmptyOutcomes(t *testing.T) {
	for _, tc := range []struct{ name, kind, data, want string }{
		{"no_comments", "评论", `{"cursor":{"is_end":true},"replies":null}`, "empty"},
		{"filter", "评论", `{"cursor":{"is_end":true},"replies":[{"rpid":7,"like":2}]}`, "filtered"},
		{"missing_list", "评论", `{"cursor":{"is_end":true}}`, "partial"},
		{"inconsistent", "评论", `{"cursor":{"is_end":true,"all_count":6},"replies":[]}`, "partial"},
		{"no_dm", "弹幕", "", "empty"},
		{"invalid_dm", "弹幕", `{"code":-400}`, "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := configDir(t)
			cookie := "SESSDATA=test"
			api := bilibili.New(&http.Client{Transport: resultAPI{tc.data, tc.data}})
			s, err := New(func() string { return dir }, func() string { return cookie }, api)
			if err != nil {
				t.Fatal(err)
			}
			// 临时工作目录不会改变默认视频目录，内容库也要单独隔离。
			cfg := defaults()
			cfg.Root = t.TempDir()
			if err = s.writeSettings(cfg); err != nil {
				t.Fatal(err)
			}
			rule := defaultRule()
			if tc.want != "filtered" {
				rule.Mode = "full"
			}
			info, account, err := s.preview(t.Context(), testBV)
			if err != nil {
				t.Fatal(err)
			}
			info.Pages[0].Duration = 1599
			o := Options{BV: testBV, Comments: true, Rule: &rule}
			scope := "评论"
			if tc.kind == "弹幕" {
				o = Options{BV: testBV, Danmaku: true, Full: true, Pages: []int{1}}
				scope = "123"
			}
			if _, err = s.enqueue(o, info, account, false); err != nil {
				t.Fatal(err)
			}
			task := s.state.Tasks[0]
			task.Items = append([]Item(nil), task.Items...)
			if err = os.MkdirAll(task.Dir, 0700); err != nil {
				t.Fatal(err)
			}
			db, err := dbAt(filepath.Join(task.Dir, "content.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err = db.Exec(schema); err != nil {
				t.Fatal(err)
			}
			if err = merge(db, "prior", scope, []Record{{ID: "99", Root: "0", Text: "原记录"}}); err != nil {
				t.Fatal(err)
			}
			if err = finish(db, "prior", scope, account, true); err != nil {
				t.Fatal(err)
			}
			_, k, err := api.Login(t.Context(), cookie)
			if err != nil {
				t.Fatal(err)
			}
			err = s.collect(t.Context(), &task, 0, cookie, k, db.Ping)
			item := task.Items[0]
			if tc.want == "error" {
				if err == nil || item.Outcome != "" {
					t.Fatal("接口错误被当作成功", item, err)
				}
			} else if err != nil || item.Outcome != tc.want || item.Count != 0 || (tc.kind == "弹幕" && item.Segments != 5) || (tc.want == "filtered" && item.Scanned != 1) || (tc.want == "partial" && (item.RootsDone || item.Message == "")) {
				t.Fatal(item, err)
			}
			var missing, visible int
			if err = db.QueryRow("SELECT missing,visible FROM records WHERE id='99'").Scan(&missing, &visible); err != nil || missing != 0 || visible != 1 {
				t.Fatal("空结果破坏上次可见记录", missing, visible, err)
			}
		})
	}
}
