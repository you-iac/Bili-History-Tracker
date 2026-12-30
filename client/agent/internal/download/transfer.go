// 媒体工具的阶段识别、脱敏故障记录和有界重试。协议与范围见 docs/client-local-download.md。
package download

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	stageResolve = "解析视频"
	stageVideo   = "下载视频"
	stageAudio   = "下载音频"
	stageMerge   = "合并音视频"
	stageVerify  = "校验媒体"
	stagePublish = "保存文件"
	maxAttempts  = 3
)

// MediaIssue 只含受控枚举、数值和固定中文说明，随队列保存，不留存工具原始输出。
type MediaIssue struct {
	At                  int64
	Attempt             int
	Stage, Code, Reason string
	Exit                int
}

type toolFailure struct {
	code, reason string
	retry        bool
}

var httpStatus = regexp.MustCompile(`(?i)\bhttp(?: error| status(?: code)?|/\d(?:\.\d)?)?[: ]+([45][0-9]{2})\b`)

// 只允许识别过的错误类型进入任务。原文可能含临时 URL、命令行、凭据或本机路径。
func classify(line string) toolFailure {
	line = strings.ToLower(line)
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(line, part) {
				return true
			}
		}
		return false
	}
	if m := httpStatus.FindStringSubmatch(line); m != nil {
		f := toolFailure{code: "HTTP " + m[1], reason: "服务器拒绝或无法完成请求"}
		switch m[1] {
		case "401", "403":
			f.reason = "访问被拒绝，请确认登录状态和播放权限"
		case "412", "429":
			f.reason = "平台限制访问，请稍后再试"
		case "404", "410":
			f.reason = "资源不存在或下载地址已失效"
		case "408", "500", "502", "503", "504":
			f.reason = "请求超时或服务器暂时不可用"
			f.retry = true
		}
		return f
	}
	switch {
	case has("no space left", "disk full", "not enough space", "errno 28", "winerror 112"):
		return toolFailure{"DISK_FULL", "临时目录或保存目录空间不足", false}
	case has("permission denied", "access is denied", "winerror 5]", "winerror 32]", "errno 13"):
		return toolFailure{"FILE_ACCESS", "文件被占用或没有写入权限", false}
	case has("requested format is not available", "no video formats", "no suitable formats"):
		return toolFailure{"FORMAT", "没有符合当前画质与编码要求的 MP4，请检查账号权限或调整画质", false}
	case has("login required", "log in", "sign in", "not logged in", "会员", "premium", "-101:"):
		return toolFailure{"LOGIN", "当前会话无播放权限，请检查登录状态", false}
	case has("cookies file", "cookie file", "netscape format"):
		return toolFailure{"COOKIE_FILE", "下载器无法读取临时会话", false}
	case has("too many requests", "rate limit", "-352:", "-412:", "风控"):
		return toolFailure{"RESTRICTED", "平台限制访问，请稍后再试", false}
	case has("certificate_verify_failed", "certificate verify failed", "sslcertverificationerror"):
		return toolFailure{"CERTIFICATE", "安全连接证书校验失败，请检查系统时间与网络", false}
	case has("timed out", "timeout", "超时"):
		return toolFailure{"TIMEOUT", "连接或读取超时", true}
	case has("getaddrinfo failed", "temporary failure in name resolution", "name or service not known"):
		return toolFailure{"DNS", "暂时无法解析服务器地址", true}
	case has("connection reset", "connection aborted", "remote end closed", "connection broken", "incompleteread", "bytes read,", "content too short", "winerror 10054", "unexpected eof"):
		return toolFailure{"INTERRUPTED", "网络中断或接收数据不完整", true}
	case has("ffmpeg not found", "ffmpeg is not installed", "ffmpeg-location"):
		return toolFailure{"FFMPEG", "请检查 FFmpeg 是否完整且可以运行", false}
	case has("postprocessing:", "conversion failed"):
		return toolFailure{"MERGE", "FFmpeg 处理失败，请检查音视频轨道和工具版本", false}
	case has("unsupported url", "unable to extract", "no such option", "unrecognized arguments", "extractorerror"):
		return toolFailure{"EXTRACTOR", "下载器无法解析投稿或参数，请核对 yt-dlp 版本", false}
	}
	return toolFailure{}
}

// 同一个 writer 接收 stdout 和 stderr，os/exec 串行调用 Write。
// 分块到达的行可能包含任意用户文本，限制单行内存，截断部分只丢弃。
type toolOutput struct {
	line      []byte
	truncated bool
	stage     string
	failure   toolFailure
	events    chan string
}

func (o *toolOutput) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexAny(p, "\r\n")
		size := len(p)
		if i >= 0 {
			size = i
		}
		if !o.truncated {
			take := min(8192-len(o.line), size)
			o.line = append(o.line, p[:take]...)
			o.truncated = take < size
		}
		if i < 0 {
			break
		}
		o.flush()
		p = p[i+1:]
	}
	return n, nil
}

func (o *toolOutput) flush() {
	line := strings.TrimSpace(string(o.line))
	o.line = o.line[:0]
	o.truncated = false
	stage := o.stage
	switch {
	case strings.HasPrefix(line, "[Merger]"), strings.HasPrefix(line, "ERROR: Postprocessing:"):
		stage = stageMerge
	case strings.HasPrefix(line, "[download] Destination:"):
		if strings.HasSuffix(strings.ToLower(line), ".m4a") {
			stage = stageAudio
		} else {
			stage = stageVideo
		}
	case strings.HasPrefix(line, "BHT_TRACK "):
		// 第二轨可能在出现 Destination 前即遇到 HTTP 错误。
		if strings.HasPrefix(line, "BHT_TRACK none ") || strings.HasSuffix(line, " none finished") {
			stage = stageAudio
		} else {
			stage = stageVideo
		}
	case strings.HasPrefix(line, "[info]") && strings.Contains(line, "Downloading ") && strings.Contains(line, "format(s)"):
		stage = stageVideo
	}
	if stage != o.stage {
		o.stage = stage
		select {
		case o.events <- stage:
		default:
		}
	}
	if strings.HasPrefix(line, "ERROR:") || strings.HasPrefix(line, "WARNING:") || strings.HasPrefix(line, "[download] Got error:") {
		f := classify(line)
		if f.code != "" && (strings.HasPrefix(line, "ERROR:") || o.failure.code == "") {
			o.failure = f
		}
	}
}

func (it *Item) recordIssue(f toolFailure, exit int) error {
	d := MediaIssue{At: time.Now().Unix(), Attempt: it.Attempt, Stage: it.Stage, Code: f.code, Reason: f.reason, Exit: exit}
	// progress 会浅复制 Item，必须以新切片发布，防止读队列时并发修改。
	prev := it.Diagnostics
	if len(prev) > 7 {
		prev = prev[len(prev)-7:]
	}
	it.Diagnostics = append(prev[:len(prev):len(prev)], d)
	return fmt.Errorf("%s失败 · %s · %s", it.Stage, f.code, f.reason)
}

func (s *Service) mediaStage(t *Task, i int, stage string) error {
	it := &t.Items[i]
	it.Stage, it.Message = stage, ""
	return s.progress(t, i)
}

func ytCommand(ctx context.Context, yt, ff, jar, dest string, t *Task, p Part) *exec.Cmd {
	filter := "[height<=?" + strconv.Itoa(t.Height) + "]"
	cmd := mediaCommand(ctx, yt, "--ignore-config", "--no-plugin-dirs", "--no-playlist", "--no-cache-dir",
		"--cookies", jar, "--ffmpeg-location", ff, "--merge-output-format", "mp4",
		"--socket-timeout", "20", "--retries", "0", "--fragment-retries", "0", "--extractor-retries", "0", "--abort-on-unavailable-fragments",
		"--newline", "--no-color", "--progress-template", "download:BHT_TRACK %(info.vcodec)s %(info.acodec)s %(progress.status)s",
		"-f", "bv[ext=mp4][vcodec^=avc]"+filter+"+ba[ext=m4a]/b[ext=mp4]"+filter, "-o", dest,
		"https://www.bilibili.com/video/"+t.BV+"?p="+strconv.Itoa(p.Page))
	cmd.Dir = filepath.Dir(dest)
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func probeCommand(ctx context.Context, probe, dest string) *exec.Cmd {
	return mediaCommand(ctx, probe, "-v", "error", "-show_entries", "stream=codec_type,codec_name,height:format=duration,format_name", "-of", "json", dest)
}

func (s *Service) transfer(ctx context.Context, t *Task, i int, cmd *exec.Cmd) (bool, error) {
	it := &t.Items[i]
	o := &toolOutput{stage: stageResolve, events: make(chan string, 8)}
	cmd.Stdout, cmd.Stderr = o, o
	release, err := startTransfer(cmd)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, it.recordIssue(toolFailure{"START", "无法启动 yt-dlp，请检查工具目录及执行权限", false}, -1)
	}
	defer release()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	start := time.Now()
	defer func() {
		elapsed := time.Since(start)
		s.intake.mu.Lock()
		s.intake.stats.LastTransferMs = elapsed.Milliseconds()
		s.intake.mu.Unlock()
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		var err error
		select {
		case e := <-done:
			o.flush()
			it.Stage = o.stage
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if e == nil {
				return false, nil
			}
			f := o.failure
			if f.code == "" {
				f = toolFailure{"YTDLP", "下载器异常退出，请检查工具版本和网络", false}
			}
			if (f.code == "HTTP 404" || f.code == "HTTP 410") && (it.Stage == stageAudio || it.Stage == stageVideo) && it.Attempt == 1 {
				f.retry = true
			}
			return f.retry && it.Stage != stageMerge, it.recordIssue(f, cmd.ProcessState.ExitCode())
		case stage := <-o.events:
			err = s.mediaStage(t, i, stage)
		case <-tick.C:
			files, _ := os.ReadDir(cmd.Dir)
			it.Bytes = 0
			for _, f := range files {
				if st, e := f.Info(); e == nil {
					it.Bytes += st.Size()
				}
			}
			if it.Stage == stageVideo || it.Stage == stageAudio {
				it.Message = fmt.Sprintf("平均 %.1f MiB/s", float64(it.Bytes)/time.Since(start).Seconds()/1048576)
				err = s.progress(t, i)
			}
		}
		if err != nil {
			// 进度无法落盘时也必须走平台的整组取消逻辑。
			_ = cmd.Cancel()
			<-done
			return false, err
		}
	}
}

// 每次都重新解析原投稿，使用同卷的独立临时目录。成功时交给 media 在校验和发布后清理。
func (s *Service) downloadTracks(ctx context.Context, t *Task, i int, p Part, yt, ff, jar string, guard func() error) (string, error) {
	it := &t.Items[i]
	for n := 1; n <= maxAttempts; n++ {
		if err := guard(); err != nil {
			return "", err
		}
		it.Attempt, it.Bytes = n, 0
		if err := s.mediaStage(t, i, stageResolve); err != nil {
			return "", err
		}
		dir, err := os.MkdirTemp(t.Dir, ".media-*")
		if err != nil {
			return "", it.recordIssue(toolFailure{"TEMP_DIR", "无法创建临时媒体目录，请检查保存位置和可用空间", false}, -1)
		}
		dest := filepath.Join(dir, "video.mp4")
		retry, err := s.transfer(ctx, t, i, ytCommand(ctx, yt, ff, jar, dest, t, p))
		if err == nil {
			return dest, nil
		}
		cleanupErr := os.RemoveAll(dir)
		if !retry || n == maxAttempts {
			return "", err
		}
		if err = guard(); err != nil {
			return "", err
		}
		if cleanupErr != nil {
			return "", errors.New("清理本次临时媒体失败")
		}
		it.Bytes = 0
		delay := time.Duration(2*n) * time.Second
		it.Stage = "等待重试"
		it.Message = fmt.Sprintf("%s，%d 秒后重新解析", it.Diagnostics[len(it.Diagnostics)-1].Reason, 2*n)
		if err = s.progress(t, i); err != nil {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(delay):
		}
	}
	return "", errors.New("已达到重试上限")
}
