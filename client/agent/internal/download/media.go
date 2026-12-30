// 媒体在同卷暂存并校验。清单仅登记经校验的档案文件名，禁止网页提交命令或任意相对路径。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

var mediaName = regexp.MustCompile(`^(video|P[0-9]{3,}(-[0-9]+)?)\.mp4$`)
var bvName = regexp.MustCompile(`^BV[1-9A-HJ-NP-Za-km-z]{10}$`)

type Manifest struct {
	Version      int
	BV           string
	Aid          int64
	Parts        map[string]Part
	Updated      map[string]int64
	CommentScope string
	Targets      map[string]string          `json:",omitempty"`
	Subtitles    map[string][]SubtitleTrack `json:",omitempty"`
}

func safeDir(dir string) bool {
	if !filepath.IsAbs(dir) || !bvName.MatchString(filepath.Base(dir)) {
		return false
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return false
	}
	real, e := filepath.EvalSymlinks(dir)
	if e != nil || !strings.EqualFold(real, filepath.Clean(dir)) {
		return false
	}
	for _, f := range entries {
		if f.Type()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}
func manifest(dir string) (Manifest, error) {
	var m Manifest
	if !safeDir(dir) {
		return m, errors.New("无法确认投稿目录")
	}
	b, e := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if e != nil {
		return m, e
	}
	if json.Unmarshal(b, &m) != nil || m.Version != 1 || m.BV != filepath.Base(dir) || m.Parts == nil || m.Updated == nil {
		return m, errors.New("清单无效")
	}
	for cid, p := range m.Parts {
		if cid != number(p.CID) || p.CID <= 0 || p.File != "" && !validMediaName(p.File, m.BV) {
			return m, errors.New("媒体映射无效")
		}
	}
	for cid, name := range m.Targets {
		if m.Parts[cid].CID == 0 || !validMediaName(name, m.BV) || m.Parts[cid].File != "" && m.Parts[cid].File != name {
			return m, invalid
		}
	}
	for cid, list := range m.Subtitles {
		if m.name(cid) == "" {
			return m, invalid
		}
		for _, track := range list {
			if !langCode.MatchString(track.Key) {
				return m, invalid
			}
		}
	}
	return m, nil
}
func publish(dir, name string, v any) error {
	f, e := os.CreateTemp(dir, ".publish-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	encoder := json.NewEncoder(f)
	if name == "config.json" {
		encoder.SetIndent("", "  ")
	}
	e = encoder.Encode(v)
	if e == nil {
		e = f.Sync()
	}
	if err := f.Close(); err != nil {
		return err
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
func (s *Service) process(ctx context.Context, t *Task, i int, cookie string, k bilibili.Keys, tools string, guard func() error) error {
	if !bvName.MatchString(t.BV) || filepath.Base(t.Dir) != t.BV {
		return errors.New("稿件标识无效")
	}
	s.files.Lock()
	locked := true
	defer func() {
		if locked {
			s.files.Unlock()
		}
	}()
	if e := os.MkdirAll(t.Dir, 0700); e != nil {
		return e
	}
	m, e := manifest(t.Dir)
	if os.IsNotExist(e) {
		files, err := os.ReadDir(t.Dir)
		if err != nil || len(files) > 0 {
			return errors.New("同名目录已有内容，请检查后重试")
		}
		m = Manifest{Version: 1, BV: t.BV, Aid: t.Info.Aid, Parts: map[string]Part{}, Updated: map[string]int64{}}
		if e = publish(t.Dir, "manifest.json", m); e != nil {
			return e
		}
	} else if e != nil {
		return e
	}
	if m.Aid != t.Info.Aid {
		return errors.New("稿件身份冲突")
	}
	it := &t.Items[i]
	key := it.Kind
	if _, err := os.Stat(filepath.Join(t.Dir, "metadata.json")); os.IsNotExist(err) || it.Kind == "视频" {
		if e = publish(t.Dir, "metadata.json", t.Info); e != nil {
			return e
		}
	}
	var p Part
	if it.Page > 0 {
		p = t.Info.Pages[it.Page-1]
		cid := number(p.CID)
		key += cid
		p.File, p.Hash, p.Codec = "", "", ""
		p.Saved, p.Size, p.Requested, p.Height = 0, 0, 0, 0
		if (it.Kind == "字幕" || it.Kind == "视频") && m.name(cid) == "" {
			if m.Targets == nil {
				m.Targets = map[string]string{}
			}
			m.Targets[cid] = m.titleName(t.Info, p)
		}
		old := m.Parts[cid]
		if old.File != "" {
			old.Page = p.Page
			old.Part = p.Part
			m.Parts[cid] = old
		} else {
			m.Parts[cid] = p
		}
	}
	if e = publish(t.Dir, "manifest.json", m); e != nil {
		return e
	}
	locked = false
	s.files.Unlock()
	if it.Kind == "视频" {
		e = s.media(ctx, t, i, p, &m, cookie, tools, guard)
	} else if it.Kind == "字幕" {
		e = s.subtitles(ctx, t, it, p, cookie, k, guard)
	} else {
		e = s.collect(ctx, t, i, cookie, k, guard)
	}
	if e != nil {
		return e
	}
	if it.Outcome == "partial" && it.Count == 0 {
		// 本轮没有产出时，保留上一次归档的范围和更新时间。
		return nil
	}
	s.files.Lock()
	locked = true
	latest, e := manifest(t.Dir)
	if e != nil {
		return e
	}
	if it.Kind == "视频" {
		cid := number(p.CID)
		latest.Parts[cid] = m.Parts[cid]
	}
	if it.Kind == "评论" {
		r := t.rule()
		order := map[string]string{"recent": "最新", "hot": "热门", "full": "全量"}[r.Mode]
		replies := map[string]string{"none": "仅主楼", "preview": "含随附回复", "page": "每楼首屏回复", "all": "逐楼回复"}[r.ReplyMode]
		latest.CommentScope = fmt.Sprintf("%s主评论 %d 条，%s", order, it.Roots, replies)
		if it.Outcome == "empty" {
			latest.CommentScope = "本次未返回可见主评论"
		} else if it.Outcome == "filtered" {
			latest.CommentScope = fmt.Sprintf("本次读取 %d 条主评论，均不符合筛选条件", it.Scanned)
		} else if t.Full && it.Outcome != "partial" && it.Gaps == 0 {
			latest.CommentScope = "完整核对"
		}
		if it.Outcome == "partial" || it.Outcome == "smart_stop" {
			latest.CommentScope += "，" + it.Message
		}
	}
	latest.Updated[key] = time.Now().Unix()
	if e = publish(t.Dir, "manifest.json", latest); e == nil && it.Kind == "视频" {
		_ = os.Remove(filepath.Join(t.Dir, ".published-"+number(p.CID)+".json"))
	}
	return e
}
func digest(path string) (string, int64, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", 0, e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	return fmt.Sprintf("%x", h.Sum(nil)), n, e
}

// Windows 的 Lstat 可能直到 SameFile 才按路径查询文件 ID，届时路径可能已换成
// 另一个同大小、同时间的文件。提前通过打开的句柄固定原文件身份。
func fileSnapshot(path string) (os.FileInfo, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, os.ErrExist
	}
	if runtime.GOOS != "windows" {
		return st, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func unchangedFile(path string, previous os.FileInfo) bool {
	current, err := os.Lstat(path)
	return err == nil && current.Mode().IsRegular() && os.SameFile(previous, current) &&
		current.Size() == previous.Size() && current.ModTime().Equal(previous.ModTime())
}

// publishFile 只替换下载前就由清单登记且未变动的文件。新文件用硬链接独占目标名，
// 不支持硬链接的卷用独占创建占位文件再同卷替换。调用方负责清理临时文件。
func publishFile(temp, target string, previous os.FileInfo) error {
	if previous == nil {
		if err := os.Link(temp, target); err == nil || errors.Is(err, os.ErrExist) {
			return err
		}
		f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		previous, err = f.Stat()
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		defer func() {
			if st, e := os.Lstat(target); e == nil && previous != nil && os.SameFile(st, previous) && st.Size() == 0 {
				_ = os.Remove(target)
			}
		}()
		if err != nil {
			return err
		}
	}
	if !unchangedFile(target, previous) {
		return os.ErrExist
	}
	return os.Rename(temp, target)
}

func program(dir, name string) (string, error) {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if dir != "" {
		name = filepath.Join(dir, name)
	}
	p, e := exec.LookPath(name)
	if e != nil || !filepath.IsAbs(p) {
		return "", fmt.Errorf("未找到 %s，请检查工具目录", filepath.Base(name))
	}
	return p, nil
}
func (s *Service) media(ctx context.Context, t *Task, i int, p Part, m *Manifest, cookie, tools string, guard func() error) error {
	cid := number(p.CID)
	old := m.Parts[cid]
	it := &t.Items[i]
	if old.Duration == p.Duration && max(old.Height, old.Requested) >= t.Height && availableMedia(t.Dir, old) {
		h, n, e := digest(filepath.Join(t.Dir, old.File))
		if e == nil && n == old.Size && h == old.Hash {
			it.Status = "已复用"
			it.Bytes = n
			return nil
		}
	}
	name := m.name(cid)
	if name == "" {
		name = m.titleName(t.Info, p)
	}
	target := filepath.Join(t.Dir, name)
	// 发布和清单之间崩溃时，仅认领同一任务已经验证过的文件。
	marker := ".published-" + cid + ".json"
	var pending struct {
		Task string
		Part Part
	}
	if raw, err := os.ReadFile(filepath.Join(t.Dir, marker)); err == nil && json.Unmarshal(raw, &pending) == nil &&
		pending.Task == t.ID && pending.Part.File == name && pending.Part.CID == p.CID && availableMedia(t.Dir, pending.Part) {
		if h, n, err := digest(target); err == nil && h == pending.Part.Hash && n > 0 && n == pending.Part.Size {
			m.Parts[cid] = pending.Part
			it.Status = "已复用"
			it.Bytes = n
			return nil
		}
	}
	previous, statErr := fileSnapshot(target)
	if statErr != nil && !os.IsNotExist(statErr) || statErr == nil && old.File != name {
		return errors.New("同名媒体冲突，已保留原文件")
	}
	it.Stage = "检查工具"
	yt, e := program(tools, "yt-dlp")
	if e != nil {
		return it.recordIssue(toolFailure{"TOOL_MISSING", e.Error(), false}, -1)
	}
	ff, e := program(tools, "ffmpeg")
	if e != nil {
		return it.recordIssue(toolFailure{"TOOL_MISSING", e.Error(), false}, -1)
	}
	probe, e := program(tools, "ffprobe")
	if e != nil {
		return it.recordIssue(toolFailure{"TOOL_MISSING", e.Error(), false}, -1)
	}
	jar, e := os.CreateTemp("", "bht-cookie-*")
	if e != nil {
		return errors.New("无法创建临时会话")
	}
	defer os.Remove(jar.Name())
	_, e = fmt.Fprintln(jar, "# Netscape HTTP Cookie File")
	for _, pair := range strings.Split(cookie, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && e == nil {
			_, e = fmt.Fprintf(jar, ".bilibili.com\tTRUE\t/\tTRUE\t0\t%s\t%s\n", k, v)
		}
	}
	if err := jar.Close(); err != nil || e != nil {
		return errors.New("无法写入临时会话")
	}
	dest, e := s.downloadTracks(ctx, t, i, p, yt, ff, jar.Name(), guard)
	if e != nil {
		return e
	}
	defer os.RemoveAll(filepath.Dir(dest))
	if e = guard(); e != nil {
		return e
	}
	if e = s.mediaStage(t, i, stageVerify); e != nil {
		return e
	}
	if st, err := os.Lstat(dest); err != nil || !st.Mode().IsRegular() || st.Size() <= 0 {
		return it.recordIssue(toolFailure{"INVALID_MEDIA", "下载结果不是有效的非空媒体文件", false}, 0)
	}
	b, e := probeCommand(ctx, probe, dest).Output()
	var data struct {
		Streams []struct {
			Codec_type, Codec_name string
			Height                 int
		}
		Format struct{ Duration, Format_name string }
	}
	if e != nil || json.Unmarshal(b, &data) != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		code := -1
		var exit *exec.ExitError
		if errors.As(e, &exit) {
			code = exit.ExitCode()
		}
		return it.recordIssue(toolFailure{"PROBE", "ffprobe 无法读取下载结果，请检查媒体和工具版本", false}, code)
	}
	audio := false
	for _, st := range data.Streams {
		if st.Codec_type == "audio" {
			audio = true
		}
		if st.Codec_type == "video" {
			p.Height = st.Height
			p.Codec = st.Codec_name
		}
	}
	dur, e := strconv.ParseFloat(data.Format.Duration, 64)
	if e != nil || !audio || p.Height <= 0 || !slices.Contains(strings.Split(data.Format.Format_name, ","), "mp4") ||
		dur <= 0 || math.IsNaN(dur) || math.Abs(dur-float64(p.Duration)) > 3 {
		return it.recordIssue(toolFailure{"INVALID_MEDIA", "媒体缺少音视频轨道、格式不符或时长偏差超过 3 秒", false}, 0)
	}
	p.Hash, p.Size, e = digest(dest)
	if e != nil {
		return e
	}
	if p.Size == 0 {
		return it.recordIssue(toolFailure{"INVALID_MEDIA", "媒体文件为空", false}, 0)
	}
	if e = guard(); e != nil {
		return e
	}
	if e = s.mediaStage(t, i, stagePublish); e != nil {
		return e
	}
	p.Requested = t.Height
	p.File = name
	p.Saved = time.Now().Unix()
	pending.Task = t.ID
	pending.Part = p
	if e = publish(t.Dir, marker, pending); e != nil {
		return e
	}
	if e = publishFile(dest, target, previous); e != nil {
		_ = os.Remove(filepath.Join(t.Dir, marker))
		if errors.Is(e, os.ErrExist) {
			return it.recordIssue(toolFailure{"PUBLISH", "下载期间目标文件发生变化，已保留本地文件", false}, -1)
		}
		return it.recordIssue(toolFailure{"PUBLISH", "无法移动成品，请检查同名文件是否被占用或目录是否可写", false}, -1)
	}
	it.Bytes = p.Size
	it.Message = ""
	m.Parts[cid] = p
	return nil
}
