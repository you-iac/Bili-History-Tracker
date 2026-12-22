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
