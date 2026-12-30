// 从队列入口验证字幕、可直接读取的 SQLite 视图、旧文件整理和下载边界。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type captionPlatform struct {
	t    *testing.T
	list string
}

const listing = `{"subtitle":{"subtitles":[{"lan":"zh-CN","lan_doc":"中文","subtitle_url":"//aisubtitle.hdslb.com/zh"},{"lan":"ai-en","ai_type":1,"subtitle_url":"https://aisubtitle.hdslb.com/en"}]}}`

func (h captionPlatform) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Path {
	case "/x/player/wbi/v2":
		q := r.URL.Query()
		if q.Get("w_rid") == "" || q.Get("aid") != "1" || q.Get("cid") != "123" || r.Header.Get("Cookie") == "" {
			h.t.Error("字幕清单缺少身份或分 P")
		}
		return response(`{"code":0,"data":` + h.list + "}"), nil
	case "/zh", "/en":
		if r.Header.Get("Cookie") != "" || r.URL.Scheme != "https" || r.URL.Host != "aisubtitle.hdslb.com" {
			h.t.Error("字幕请求越界")
		}
		return response(`{"body":[{"from":0.234,"to":1.1,"content":"第一句"},{"from":1.1,"to":3.888,"content":"下一句"}]}`), nil
	}
	return fakeAPI{}.RoundTrip(r)
}

func subtitleTask(t *testing.T, list string, cfg SubtitleOptions, interactions bool) (*Service, Task) {
	t.Helper()
	d := configDir(t)
	s, err := New(func() string { return d }, func() string { return "SESSDATA=test" }, bilibili.New(&http.Client{Transport: captionPlatform{t, list}}))
	if err != nil {
		t.Fatal(err)
	}
	v := defaults()
	v.Root, v.Video, v.Subtitle = d, false, cfg
	v.Danmaku, v.Comments = interactions, interactions
	v.CommentRule.Mode = "full"
	if err = s.writeSettings(v); err != nil {
		t.Fatal(err)
	}
	info, account, err := s.preview(t.Context(), testBV)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.enqueue(Options{}, info, account, true); err != nil {
		t.Fatal(err)
	}
	task := s.state.Tasks[0]
	task.Items = slices.Clone(task.Items)
	s.execute(t.Context(), &task, "", nil)
	s.state.Tasks[0].Status = task.Status
	return s, task
}

func TestSubtitlePlaybackAndViews(t *testing.T) {
	s, task := subtitleTask(t, listing, defaultSubtitleOptions(), true)
	if task.Status != "完成" {
		t.Fatal(task.Items)
	}
	m, e := manifest(task.Dir)
	if e != nil || len(m.Subtitles["123"]) != 2 || m.name("123") != "测试投稿 ["+testBV+"].mp4" || m.Parts["123"].File != "" {
		t.Fatal(m, e)
	}
	b, e := os.ReadFile(filepath.Join(task.Dir, "测试投稿 ["+testBV+"].zh-CN.srt"))
	if e != nil || !strings.Contains(string(b), "00:00:00,234 --> 00:00:01,100") {
		t.Fatal(e, string(b))
	}
	db, e := dbAt(filepath.Join(task.Dir, "content.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for query, want := range map[string]string{
		"SELECT content FROM comments":                                      "本地评论",
		"SELECT content FROM replies WHERE root_id='9007199254740993'":      "楼中楼",
		"SELECT content FROM danmaku WHERE cid='123'":                       "hi",
		"SELECT count(*) FROM changes":                                      "3",
		"SELECT count(*) FROM schema_info":                                  "5",
		"SELECT count(*) FROM subtitles":                                    "4",
		"SELECT content FROM subtitles WHERE source='AI' AND start_ms=1100": "下一句",
	} {
		var got string
		if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q %v", query, got, err)
		}
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	for key, status := range map[string]int{"ai-en": 200, "../../metadata": 400, "en": 400} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/archives/"+testBV+"/subtitles/123?track="+key, nil))
		if w.Code != status || w.Code == 200 && !strings.Contains(w.Body.String(), "第一句") {
			t.Error(w.Code, w.Body.String())
		}
	}
}

func TestSubtitleFailurePreservesPlayback(t *testing.T) {
	for _, failure := range []string{"conflict", "database", "session"} {
		t.Run(failure, func(t *testing.T) {
			s, task := subtitleTask(t, listing, SubtitleOptions{Human: true, Languages: "zh", Raw: true}, false)
			m, err := manifest(task.Dir)
			if err != nil || len(m.Subtitles["123"]) != 1 {
				t.Fatal(err, task.Items)
			}
			old := m.Subtitles["123"][0]
			path := sidecar(task.Dir, m.name("123"), old.Key)
			const original = `{"body":[{"from":0,"to":3,"content":"旧字幕"}]}`
			if err := os.WriteFile(path+".json", []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			tr := old
			tr.SRT, tr.Database = true, failure == "database"
			db := filepath.Join(task.Dir, "content.db")
			switch failure {
			case "conflict":
				err = os.WriteFile(path+".srt", []byte("外部字幕"), 0600)
			case "database":
				err = os.Mkdir(db, 0700)
			}
			if err != nil {
				t.Fatal(err)
			}
			const url = "https://aisubtitle.hdslb.com/zh"
			guard := func() error {
				if failure == "session" {
					// 模拟读取网络结果后，等待清单锁期间登录状态发生变化。
					if !s.files.TryLock() {
						return invalid
					}
					s.files.Unlock()
				}
				return nil
			}
			if err := s.saveTrack(t.Context(), task.Dir, "123", tr, url, guard); err == nil {
				t.Fatal("故障情况下仍然发布了字幕")
			}
			m, err = manifest(task.Dir)
			if err != nil || !slices.Equal(m.Subtitles["123"], []SubtitleTrack{old}) {
				t.Fatal("失败改动了原清单", err, m.Subtitles)
			}
			if rows, err := readSubtitles(task.Dir, m, "123", old.Key); err != nil || len(rows) != 1 || rows[0].Content != "旧字幕" {
				t.Errorf("原字幕回放被改写: %v %v", rows, err)
			}
			data, err := os.ReadFile(path + ".srt")
			if failure == "conflict" {
				if err != nil || string(data) != "外部字幕" {
					t.Fatal("外部字幕被改写", err)
				}
				if err = os.Remove(path + ".srt"); err != nil {
					t.Fatal(err)
				}
			} else if !os.IsNotExist(err) {
				t.Errorf("失败遗留未登记的 SRT: %v", err)
			}
			if failure == "database" {
				if err = os.Remove(db); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.saveTrack(t.Context(), task.Dir, "123", tr, url, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			m, err = manifest(task.Dir)
			if err != nil || len(m.Subtitles["123"]) != 1 || !m.Subtitles["123"][0].HasSRT {
				t.Fatal("重试未登记外挂", err, m.Subtitles)
			}
			if rows, err := readSubtitles(task.Dir, m, "123", old.Key); err != nil || len(rows) != 2 || rows[0].Content != "第一句" {
				t.Fatal("重试后新字幕不可读", err, rows)
			}
			if files, _ := filepath.Glob(filepath.Join(task.Dir, ".subtitle-*")); len(files) != 0 {
				t.Fatal("字幕临时文件未清理", files)
			}
		})
	}
}

func TestSubtitleRollbackAfterPublish(t *testing.T) {
	for _, conflict := range []string{"srt", "manifest"} {
		t.Run(conflict, func(t *testing.T) {
			_, task := subtitleTask(t, listing, SubtitleOptions{Human: true, Languages: "zh", Raw: true, Database: true}, false)
			m, err := manifest(task.Dir)
			if err != nil || len(m.Subtitles["123"]) != 1 {
				t.Fatal(err, task.Items)
			}
			old := m.Subtitles["123"][0]
			tr := old
			tr.SRT, tr.HasSRT = true, true
			m.Subtitles["123"][0] = tr
			path := sidecar(task.Dir, m.name("123"), tr.Key)
			raw := []byte(`{"body":[{"from":0,"to":2,"content":"不应发布"}]}`)
			rows, err := decodeCues(raw)
			if err != nil {
				t.Fatal(err)
			}
			// 文件和数据库均准备好后才制造冲突，确保至少需要撤回第一个输出。
			guard := func() error {
				if conflict == "srt" {
					return os.WriteFile(path+".srt", []byte("外部文件"), 0600)
				}
				x, err := manifest(task.Dir)
				if err != nil {
					t.Fatal(err)
				}
				x.Updated["评论"] = 1234
				return publish(task.Dir, "manifest.json", x)
			}
			if err = writeTrack(t.Context(), task.Dir, "123", m, tr, old, rows, raw, guard); !os.IsExist(err) {
				t.Fatalf("未报告目标冲突: %v", err)
			}
			current, err := manifest(task.Dir)
			if err != nil || !slices.Equal(current.Subtitles["123"], []SubtitleTrack{old}) {
				t.Fatal("轨道变动", err, current.Subtitles)
			}
			if b, err := os.ReadFile(path + ".json"); err != nil || !strings.Contains(string(b), "第一句") {
				t.Fatal("未恢复 JSON", err, string(b))
			}
			if rows, err := readTimeline(task.Dir, "123", tr.Key); err != nil || len(rows) != 2 || rows[0].Content != "第一句" {
				t.Fatal("数据库未回滚", err, rows)
			}
			b, err := os.ReadFile(path + ".srt")
			if conflict == "srt" {
				if err != nil || string(b) != "外部文件" {
					t.Fatal("错误清理外部文件", err, string(b))
				}
			} else if !os.IsNotExist(err) || current.Updated["评论"] != 1234 {
				t.Fatal("未正确撤回 SRT 或覆盖了新清单", err, current.Updated)
			}
		})
	}
}

func TestSubtitleResults(t *testing.T) {
	for _, tc := range []struct{ list, status, outcome string }{
		{`{"subtitle":{"subtitles":[]}}`, "完成", "empty"},
		{`{"need_login_subtitle":true}`, "失败", ""},
		{strings.Replace(listing, "aisubtitle.hdslb.com/en", "localhost/en", 1), "部分完成", "partial"},
	} {
		s, task := subtitleTask(t, tc.list, defaultSubtitleOptions(), false)
		if task.Status != tc.status || task.Items[0].Outcome != tc.outcome {
			t.Fatal(task.Items)
		}
		if tc.outcome == "partial" && s.state.Archives[testBV].Dir == "" {
			t.Error("部分字幕无法回放")
		}
	}
	for _, raw := range []bool{false, true} {
		cfg := SubtitleOptions{Human: true, Languages: "zh", Raw: raw, SRT: !raw}
		_, task := subtitleTask(t, listing, cfg, false)
		m, err := manifest(task.Dir)
		if err != nil || task.Items[0].Count != 1 {
			t.Fatal(task.Items, err)
		}
		rows, err := readSubtitles(task.Dir, m, "123", "zh-CN")
		if err != nil || len(rows) != 2 || rows[1].End != 3888 {
			t.Fatal(rows, err)
		}
		if _, e := os.Stat(filepath.Join(task.Dir, "content.db")); !os.IsNotExist(e) {
			t.Fatal("不应生成内容库")
		}
	}
}

func TestOrganizeLegacyArchive(t *testing.T) {
	s, task := subtitleTask(t, listing, defaultSubtitleOptions(), false)
	m, err := manifest(task.Dir)
	if err != nil {
		t.Fatal(err)
	}
	name := m.name("123")
	for _, tr := range m.Subtitles["123"] {
		if err = os.Rename(sidecar(task.Dir, name, tr.Key)+".srt", sidecar(task.Dir, "video.mp4", tr.Key)+".srt"); err != nil {
			t.Fatal(err)
		}
	}
	p := m.Parts["123"]
	p.File = "video.mp4"
	src, dst := filepath.Join(task.Dir, p.File), filepath.Join(task.Dir, name)
	if os.WriteFile(src, []byte("media"), 0600) != nil || os.WriteFile(dst, []byte("other"), 0600) != nil {
		t.Fatal("fixture")
	}
	p.Hash, p.Size, _ = digest(src)
	m.Targets = nil
	m.Parts["123"] = p
	if publish(task.Dir, "manifest.json", m) != nil {
		t.Fatal("manifest")
	}
	if s.organize(testBV) == nil {
		t.Fatal("覆盖冲突")
	}
	if b, _ := os.ReadFile(dst); string(b) != "other" {
		t.Fatal("文件被改写")
	}
	if err = os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err = s.organize(testBV); err != nil {
		t.Fatal(err)
	}
	if _, err = s.register(task.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("旧文件未移除")
	}
	if _, err = os.Stat(sidecar(task.Dir, name, "zh-CN") + ".srt"); err != nil {
		t.Fatal(err)
	}
}

func TestSubtitleAndMediaShareName(t *testing.T) {
	s, task, _, tools := mediaFixture(t, "retry")
	if err := os.WriteFile(filepath.Join(tools, "attempts"), []byte("+"), 0600); err != nil {
		t.Fatal(err)
	}
	s.api = bilibili.New(&http.Client{Transport: captionPlatform{t, listing}})
	s.cookie = func() string { return "SESSDATA=test" }
	task.Account = "1"
	task.Info.Bvid, task.Info.Title, task.Info.Aid = testBV, "测试/投稿", 1
	task.Info.Pages[0].CID = 123
	task.Subtitles, task.Subtitle = true, defaultSubtitleOptions()
	task.Items = append(task.Items, Item{Kind: "字幕", Page: 1})
	s.state.Tasks[0] = *task
	task.Items = slices.Clone(task.Items)
	s.execute(t.Context(), task, tools, nil)
	m, err := manifest(task.Dir)
	name := "测试／投稿 [" + testBV + "].mp4"
	if task.Status != "完成" || err != nil || m.Parts["123"].File != name || len(m.Subtitles["123"]) != 2 {
		t.Fatal(m, task.Items, err)
	}
	if _, err = os.Stat(sidecar(task.Dir, name, "zh-CN") + ".srt"); err != nil {
		t.Fatal(err)
	}
	task.Items[0].Status = "等待中"
	task.Info.Title = "平台已改名"
	s.execute(t.Context(), task, tools, nil)
	if task.Items[0].Status != "已复用" {
		t.Fatal(task.Items)
	}
	changed := task.Info.Pages[0]
	changed.CID = 456
	if m.titleName(Info{Title: "测试/投稿"}, changed) == name {
		t.Fatal("新 CID 不能覆盖旧视频")
	}
}

func TestSubtitleCompatibility(t *testing.T) {
	cfg := defaults()
	cfg.Root = t.TempDir()
	b, _ := json.Marshal(map[string]any{"root": cfg.Root, "video": false})
	v, e := decodeSettings(b)
	if e != nil || v.Subtitles {
		t.Fatal(e, v)
	}
	m := Manifest{BV: testBV}
	name := m.titleName(Info{Title: strings.Repeat("测试/?:", 80), Pages: make([]Part, 3)}, Part{Page: 3, Part: "章节|二"})
	if !validMediaName(name, testBV) || len(name) > 200 || !strings.HasSuffix(name, " ["+testBV+"] P003 - 章节｜二.mp4") {
		t.Error(name)
	}
	for _, bad := range []string{"../" + name, "a:" + name, "x.mp4", "file [" + testBV + "].mp4.exe"} {
		if validMediaName(bad, testBV) {
			t.Error(bad)
		}
	}
}
