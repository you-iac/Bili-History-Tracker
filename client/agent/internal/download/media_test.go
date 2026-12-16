// 用测试进程扮演本机媒体工具，验证真实子进程参数、诊断、重试与发布。不访问平台。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if mode := os.Getenv("BHT_MEDIA_FIXTURE"); mode != "" && (name == "yt-dlp" || name == "ffprobe") {
		os.Exit(fakeTool(name, mode))
	}
	os.Exit(m.Run())
}

func fakeTool(name, mode string) int {
	if name == "ffprobe" {
		fmt.Println(`{"streams":[{"codec_type":"video","height":1080},{"codec_type":"audio"}],"format":{"duration":"12","format_name":"mp4"}}`)
		return 0
	}
	marker := filepath.Join(filepath.Dir(os.Args[0]), "attempts")
	b, _ := os.ReadFile(marker)
	if err := os.WriteFile(marker, append(b, '+'), 0600); err != nil {
		return 7
	}
	fmt.Println("[download] Destination: video.f30080.mp4")
	fmt.Println("[download] Destination: video.f30280.m4a")
	switch mode {
	case "retry":
		if len(b) > 0 {
			fmt.Println("[Merger] Merging formats into video.mp4")
			out := os.Args[slices.Index(os.Args, "-o")+1]
			if err := os.WriteFile(out, []byte("checked"), 0600); err != nil {
				return 8
			}
			return 0
		}
		fallthrough
	case "timeout":
		fmt.Fprintln(os.Stderr, "ERROR: unable to download video data: The read operation timed out")
	case "expired":
		fmt.Fprintln(os.Stderr, "ERROR: unable to download video data: HTTP Error 404: Not Found")
	case "merge":
		fmt.Println("[Merger] Merging formats into video.mp4")
		fmt.Fprintln(os.Stderr, "ERROR: Postprocessing: No space left on device")
	default:
		fmt.Fprintln(os.Stderr, "ERROR: unable to download video data: HTTP Error 403: Forbidden https://example.invalid/file?sign=private-token Cookie: SESSDATA=private-cookie")
	}
	return 1
}

func mediaFixture(t *testing.T, mode string) (*Service, *Task, *Manifest, string) {
	t.Helper()
	dir := configDir(t)
	tools := t.TempDir()
	t.Setenv("BHT_MEDIA_FIXTURE", mode)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		dest := filepath.Join(tools, name)
		if os.Link(exe, dest) == nil {
			continue
		}
		in, e := os.Open(exe)
		if e != nil {
			t.Fatal(e)
		}
		out, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if e != nil {
			t.Fatal(e)
		}
		_, e = io.Copy(out, in)
		in.Close()
		if err = out.Close(); err != nil || e != nil {
			t.Fatal(err, e)
		}
	}
	s, err := New(func() string { return dir }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := Part{Page: 1, CID: 12, Duration: 12}
	task := Task{ID: "test-run", Options: Options{BV: testBV, Video: true, Height: 1080}, Dir: filepath.Join(dir, testBV), Info: Info{Pages: []Part{p}}, Items: []Item{{Kind: "视频", Page: 1, Status: "运行中"}}}
	if err = os.MkdirAll(task.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	s.state.Tasks = []Task{task}
	task.Items = slices.Clone(task.Items)
	return s, &task, &Manifest{Parts: map[string]Part{"12": p}}, tools
}

func runFixture(ctx context.Context, s *Service, task *Task, m *Manifest, tools string) error {
	return s.media(ctx, task, 0, task.Info.Pages[0], m, "SESSDATA=private-cookie", tools, ctx.Err)
}

func TestMediaDiagnosticsThroughQueue(t *testing.T) {
	s, task, _, tools := mediaFixture(t, "forbidden")
	s.api = bilibili.New(&http.Client{Transport: fakeAPI{}})
	s.cookie = func() string { return "SESSDATA=private-cookie" }
	task.Account = "1"
	s.execute(t.Context(), task, tools, nil)
	if task.Status != "失败" {
		t.Fatal(task.Status)
	}
	reopened, err := New(s.dir, s.cookie, s.api)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	reopened.Routes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/downloads", nil))
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "HTTP 403") || !strings.Contains(body, "下载音频") || !strings.Contains(body, `"Exit":1`) || strings.Contains(body, "private-") || strings.Contains(body, "example.invalid") {
		t.Fatal("脱敏错误未通过队列恢复", task.Items[0].Status)
	}
}

// 已成功的空评论和弹幕不应因媒体失败被重新采集。模拟接口若被调用，会返回非空记录。
func TestRetryOnlyFailedTrack(t *testing.T) {
	s, task, _, tools := mediaFixture(t, "forbidden")
	s.api = bilibili.New(&http.Client{Transport: fakeAPI{}})
	s.cookie = func() string { return "SESSDATA=private-cookie" }
	task.Account, task.Comments, task.Danmaku = "1", true, true
	task.Items = append(task.Items,
		Item{Kind: "评论", Status: "完成", RootsDone: true, Outcome: "empty"},
		Item{Kind: "弹幕", Page: 1, Status: "完成", Segments: 5, Outcome: "empty"})
	s.state.Tasks[0] = *task
	s.state.Tasks[0].Items = slices.Clone(task.Items)
	s.execute(t.Context(), task, tools, nil)
	if task.Status != "部分完成" || len(task.Items[0].Diagnostics) != 1 {
		t.Fatal(task)
	}
	s.state.Tasks[0].Status = task.Status
	if err := s.control(task.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BHT_MEDIA_FIXTURE", "retry")
	s.execute(t.Context(), task, tools, nil)
	if task.Status != "完成" || task.Items[0].Bytes != 7 || len(task.Items[0].Diagnostics) != 1 {
		t.Fatal(task)
	}
	for _, it := range task.Items[1:] {
		if it.Outcome != "empty" || it.Count != 0 || it.Status != "完成" {
			t.Fatal(it)
		}
	}
	if tmp, _ := filepath.Glob(filepath.Join(task.Dir, ".media-*")); len(tmp) > 0 {
		t.Fatal("发布后未清除临时目录")
	}
}

func TestMediaFailureDetails(t *testing.T) {
	s, task, m, tools := mediaFixture(t, "forbidden")
	err := runFixture(t.Context(), s, task, m, tools)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "音频") {
		t.Fatalf("无法定位音轨和 HTTP 错误: %v", err)
	}
	data, _ := json.Marshal(task)
	if strings.Contains(err.Error()+string(data), "private-") || strings.Contains(string(data), "example.invalid") {
		t.Fatal("诊断泄露外部输出")
	}
	if b, _ := os.ReadFile(filepath.Join(tools, "attempts")); string(b) != "+" {
		t.Fatal("权限错误不应重试")
	}
}

func TestMediaRetry(t *testing.T) {
	s, task, m, tools := mediaFixture(t, "retry")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := runFixture(ctx, s, task, m, tools); err != nil {
		t.Fatal(err)
	}
	if task.Items[0].Attempt != 2 || len(task.Items[0].Diagnostics) != 1 || task.Items[0].Diagnostics[0].Code != "TIMEOUT" {
		t.Fatal(task.Items[0])
	}
	if b, _ := os.ReadFile(filepath.Join(tools, "attempts")); string(b) != "++" || m.Parts["12"].Size != 7 {
		t.Fatal("未重试或发布", string(b), m)
	}
}

func TestExpiredMediaURLRefresh(t *testing.T) {
	s, task, m, tools := mediaFixture(t, "expired")
	err := runFixture(t.Context(), s, task, m, tools)
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") || len(task.Items[0].Diagnostics) != 2 {
		t.Fatal(err, task.Items)
	}
	if b, _ := os.ReadFile(filepath.Join(tools, "attempts")); string(b) != "++" {
		t.Fatal("失效媒体地址只允许重新解析一次", string(b))
	}
}

func TestMediaRetryLimit(t *testing.T) {
	s, task, m, tools := mediaFixture(t, "timeout")
	if err := runFixture(t.Context(), s, task, m, tools); err == nil {
		t.Fatal("重试耗尽后应报错")
	}
	if b, _ := os.ReadFile(filepath.Join(tools, "attempts")); string(b) != "+++" || len(task.Items[0].Diagnostics) != 3 {
		t.Fatal(string(b), task.Items[0])
	}
}

func TestMediaCancelAndMerge(t *testing.T) {
	s, task, m, tools := mediaFixture(t, "timeout")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runFixture(ctx, s, task, m, tools) }()
	defer cancel()
	deadline := time.After(5 * time.Second)
	for {
		s.mu.Lock()
		waiting := s.state.Tasks[0].Items[0].Stage == "等待重试"
		s.mu.Unlock()
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatal("未进入重试", err)
		case <-deadline:
			t.Fatal("未见重试状态")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(tools, "attempts")); string(b) != "+" {
		t.Fatal("取消后仍重试")
	}
	if tmp, _ := filepath.Glob(filepath.Join(task.Dir, ".media-*")); len(tmp) > 0 {
		t.Fatal("临时目录未回收")
	}
	s, task, m, tools = mediaFixture(t, "merge")
	if err := runFixture(t.Context(), s, task, m, tools); err == nil || !strings.Contains(err.Error(), "空间不足") || task.Items[0].Stage != stageMerge {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(tools, "attempts")); string(b) != "+" {
		t.Fatal("合并错误不能重下")
	}
}

func TestMediaToolOutput(t *testing.T) {
	out := toolOutput{stage: stageResolve}
	for _, chunk := range []string{"BHT_TRACK avc1 none fini", "shed\r\nERROR: HTTP Err", "or 502: Bad gateway https://secret.invalid/?cookie=", strings.Repeat("x", 65536)} {
		fmt.Fprint(&out, chunk)
	}
	if len(out.line) > 8192 {
		t.Fatal("诊断行过长")
	}
	out.flush()
	if f := out.failure; f.code != "HTTP 502" || !f.retry || out.stage != stageAudio {
		t.Fatal(f, out.stage)
	}
	for _, line := range []string{"ERROR: HTTP Error 412", "HTTP Error 429", "Requested format is not available", "Permission denied", "unrecognized user content"} {
		if classify(line).retry {
			t.Fatal(line)
		}
	}
	var it Item
	for n := 0; n < 10; n++ {
		it.recordIssue(classify("HTTP Error 403"), 1)
	}
	if len(it.Diagnostics) != 8 {
		t.Fatal("应只保留最近八条诊断")
	}
}
