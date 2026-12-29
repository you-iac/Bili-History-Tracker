// 字幕单独按分 P 获取。仅保存选中的平台轨道，不做语音识别，不记录带签名的下载地址。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
)

type SubtitleOptions struct {
	Human     bool   `json:"human"`
	AI        bool   `json:"ai"`
	Languages string `json:"languages"`
	SRT       bool   `json:"srt"`
	Database  bool   `json:"database"`
	Raw       bool   `json:"raw"`
}

func defaultSubtitleOptions() SubtitleOptions {
	return SubtitleOptions{Human: true, AI: true, Languages: "all", SRT: true, Database: true}
}

var langCode = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]{0,31}$`)

func (o SubtitleOptions) validate() error {
	if !o.Human && !o.AI {
		return errors.New("请选择字幕来源")
	}
	if !o.SRT && !o.Database && !o.Raw {
		return errors.New("请选择字幕保存格式")
	}
	for _, v := range strings.Split(o.Languages, ",") {
		if len(o.Languages) > 256 || !langCode.MatchString(strings.TrimSpace(v)) {
			return errors.New("字幕语言请填写 all、zh 或逗号分隔的语言代码")
		}
	}
	return nil
}

type SubtitleTrack struct {
	Key, Language, Label, Source string
	Database, SRT, Raw           bool
	// 独立记录曾经发布的外挂。更改格式后只回放本轮输出，仍能整理或再次更新旧外挂。
	HasSRT, HasRaw bool
}
type subtitleEntry struct {
	Lan, Lan_doc, Subtitle_url string
	Ai_type                    int
}

func (o SubtitleOptions) selectTrack(v subtitleEntry) (SubtitleTrack, bool) {
	code := strings.ReplaceAll(v.Lan, "_", "-")
	ai := v.Ai_type > 0 || strings.HasPrefix(strings.ToLower(code), "ai-") || strings.Contains(v.Lan_doc, "自动生成")
	if ai && !o.AI || !ai && !o.Human || code == "danmaku" {
		return SubtitleTrack{}, false
	}
	if strings.HasPrefix(strings.ToLower(code), "ai-") {
		code = code[3:]
	}
	tr := SubtitleTrack{Key: code, Language: code, Label: v.Lan_doc, Source: "人工", Database: o.Database, SRT: o.SRT, Raw: o.Raw}
	if ai {
		tr.Key = "ai-" + code
		tr.Source = "AI"
	}
	if tr.Label == "" {
		tr.Label = code
	}
	for _, raw := range strings.Split(o.Languages, ",") {
		rule := strings.ToLower(strings.TrimSpace(raw))
		if rule == "all" || strings.EqualFold(rule, tr.Key) || strings.EqualFold(rule, code) || strings.HasPrefix(strings.ToLower(code), rule+"-") {
			return tr, true
		}
	}
	return tr, false
}

type cue struct {
	Start, End int64
	Content    string
}

func decodeCues(raw []byte) ([]cue, error) {
	var doc struct {
		Body []struct {
			From, To *float64
			Content  string
		}
	}
	if json.Unmarshal(raw, &doc) != nil || len(doc.Body) == 0 || len(doc.Body) > 50000 {
		return nil, invalid
	}
	rows := make([]cue, 0, len(doc.Body))
	for _, v := range doc.Body {
		if v.From == nil || v.To == nil || *v.From < 0 || *v.To > 360000 || *v.To <= *v.From {
			return nil, invalid
		}
		text := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(v.Content, "\r\n", "\n"), "\r", "\n"))
		if text == "" {
			continue
		}
		start, end := int64(math.Round(*v.From*1000)), int64(math.Round(*v.To*1000))
		rows = append(rows, cue{start, max(start+1, end), text})
	}
	if len(rows) == 0 {
		return nil, invalid
	}
	return rows, nil
}

func (s *Service) subtitles(ctx context.Context, t *Task, it *Item, p Part, cookie string, k bilibili.Keys, guard func() error) error {
	cid := number(p.CID)
	q := url.Values{"aid": {number(t.Info.Aid)}, "cid": {cid}}
	var data struct {
		Aid, Cid            int64
		Need_login_subtitle bool
		Subtitle            *struct{ Subtitles []subtitleEntry }
	}
	it.Count, it.Gaps = 0, 0
	if err := s.api.DownloadJSON(ctx, "/x/player/wbi/v2", q, cookie, k, &data); err != nil {
		return err
	}
	if data.Aid != 0 && data.Aid != t.Info.Aid || data.Cid != 0 && data.Cid != p.CID {
		return errors.New("字幕分 P 不匹配")
	}
	if data.Need_login_subtitle {
		return errors.New("平台要求登录后查看字幕，请检查本机登录状态")
	}
	if data.Subtitle == nil {
		return errors.New("平台未返回字幕清单，请重试")
	}
	list := data.Subtitle.Subtitles
	if len(list) == 0 {
		it.Outcome = "empty"
		it.Message = "暂无可用字幕"
		return nil
	}
	seen := map[string]bool{}
	var last error
	for _, entry := range list {
		tr, ok := t.Subtitle.selectTrack(entry)
		key := strings.ToLower(tr.Key)
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		if err := guard(); err != nil {
			return err
		}
		err := s.saveTrack(ctx, t.Dir, cid, tr, entry.Subtitle_url, guard)
		if err != nil {
			last = err
			it.Gaps++
			var apiError *bilibili.Error
			if errors.As(err, &apiError) {
				break
			}
			continue
		}
		it.Count++
	}
	if last != nil {
		if it.Count == 0 {
			return last
		}
		it.Outcome = "partial"
		it.Message = fmt.Sprintf("已保留 %d 条字幕轨道，部分未保存。%s", it.Count, last)
	} else if it.Count == 0 {
		it.Outcome = "filtered"
		it.Message = "没有符合设置的字幕"
	}
	return nil
}

func (s *Service) saveTrack(ctx context.Context, dir, cid string, tr SubtitleTrack, address string, guard func() error) error {
	if !langCode.MatchString(tr.Key) || !langCode.MatchString(tr.Language) {
		return errors.New("无效的字幕语言代码")
	}
	raw, err := s.api.Subtitle(ctx, address)
	if err != nil {
		return err
	}
	rows, err := decodeCues(raw)
	if err != nil {
		return errors.New("字幕时间轴为空或格式无效")
	}
	if err = guard(); err != nil {
		return err
	}
	// 与并行视频、弹幕的清单发布串行，网络请求不占用文件锁。
	s.files.Lock()
	defer s.files.Unlock()
	if err = guard(); err != nil {
		return err
	}
	m, err := manifest(dir)
	if err != nil || m.name(cid) == "" {
		return invalid
	}
	if m.Subtitles == nil {
		m.Subtitles = map[string][]SubtitleTrack{}
	}
	list := m.Subtitles[cid]
	idx := len(list)
	var old SubtitleTrack
	for i, existing := range list {
		if strings.EqualFold(existing.Key, tr.Key) {
			idx = i
			old = existing
			tr.Key = old.Key
			break
		}
	}
	tr.HasSRT = tr.SRT || old.SRT || old.HasSRT
	tr.HasRaw = tr.Raw || old.Raw || old.HasRaw
	if idx == len(list) {
		list = append(list, tr)
	} else {
		list[idx] = tr
	}
	m.Subtitles[cid] = list
	if err = writeTrack(ctx, dir, cid, m, tr, old, rows, raw, guard); err != nil {
		if errors.Is(err, errSubtitleRestore) {
			return err
		}
		if changed := guard(); changed != nil {
			return changed
		}
		return errors.New("保存字幕失败，请检查同名文件、磁盘和目录权限")
	}
	return nil
}
