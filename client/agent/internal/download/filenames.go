// 为每个 CID 固定 Windows 可用的成品名，旧档案仅在显式整理时改名。
package download

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const unsafeChars = "<>:\"/\\|?*"

func validMediaName(name, bv string) bool {
	if mediaName.MatchString(name) {
		return true
	}
	if !filepath.IsLocal(name) || strings.ContainsAny(name, unsafeChars) || strings.IndexFunc(name, unicode.IsControl) >= 0 || !strings.HasSuffix(name, ".mp4") {
		return false
	}
	token := " [" + bv + "]"
	return strings.HasSuffix(name, token+".mp4") || strings.Contains(name, token+" P")
}

func titleComponent(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		if strings.ContainsRune(unsafeChars, r) {
			return r + 0xfee0
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	for i, r := range s {
		if i+len(string(r)) > limit {
			s = s[:i]
			break
		}
	}
	return strings.Trim(s, " .")
}

func (m Manifest) name(cid string) string {
	if file := m.Parts[cid].File; file != "" {
		return file
	}
	return m.Targets[cid]
}

func (m Manifest) titleName(v Info, p Part) string {
	multi := len(v.Pages) > 1
	title := titleComponent(v.Title, 145)
	if multi {
		title = titleComponent(v.Title, 90)
	}
	if title == "" {
		title = "投稿"
	}
	base := title + " [" + m.BV + "]"
	if multi {
		base += fmt.Sprintf(" P%03d", p.Page)
		if suffix := titleComponent(p.Part, 55); suffix != "" {
			base += " - " + suffix
		}
	}
	if !filepath.IsLocal(base + ".mp4") {
		base = "_" + base
	}
	// 平台替换分 P 时页码可能不变。保留旧 CID 的媒体和外挂字幕。
	for key := range m.Parts {
		if key != number(p.CID) && strings.EqualFold(m.name(key), base+".mp4") {
			return fmt.Sprintf("%s P%03d-%d.mp4", base, p.Page, p.CID)
		}
	}
	return base + ".mp4"
}

// 先用同目录硬链接建立新名字，清单成功发布后才移除旧名字。
// 不支持硬链接或目标已存在时保留旧映射，不复制大文件。
func (s *Service) organize(bv string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.state.Archives[bv]
	if !ok || s.moving || s.pendingBV(bv) {
		return invalid
	}
	for _, t := range s.state.Tasks {
		if t.BV == bv && (s.running == t.ID || t.Status == "运行中" || t.Status == "等待中" || t.Status == "已暂停") {
			return errors.New("请等待此投稿的下载任务结束")
		}
	}
	s.files.Lock()
	defer s.files.Unlock()
	m, v, err := readArchive(a)
	if err != nil {
		return invalid
	}
	path := filepath.Join(a.Dir, "content.db")
	if _, e := os.Stat(path); e == nil {
		db, e := dbAt(path)
		if e != nil {
			return invalid
		}
		defer db.Close()
		if _, e = db.Exec(schema); e != nil {
			return errors.New("无法更新内容库视图")
		}
	} else if !os.IsNotExist(e) {
		return invalid
	}
	links := map[string]string{}
	committed := false
	defer func() {
		if !committed {
			for dst := range links {
				_ = os.Remove(dst)
			}
		}
	}()
	for cid, p := range m.Parts {
		old := m.name(cid)
		if !mediaName.MatchString(old) {
			continue
		}
		name := m.titleName(v, p)
		if !validMediaName(name, bv) {
			return invalid
		}
		var suffixes []string
		if p.File != "" {
			suffixes = append(suffixes, ".mp4")
			p.File = name
			m.Parts[cid] = p
		}
		if m.Targets[cid] != "" {
			m.Targets[cid] = name
		}
		for _, tr := range m.Subtitles[cid] {
			if tr.SRT || tr.HasSRT {
				suffixes = append(suffixes, "."+tr.Key+".srt")
			}
			if tr.Raw || tr.HasRaw {
				suffixes = append(suffixes, "."+tr.Key+".json")
			}
		}
		for _, suffix := range suffixes {
			src := filepath.Join(a.Dir, strings.TrimSuffix(old, ".mp4")+suffix)
			dst := filepath.Join(a.Dir, strings.TrimSuffix(name, ".mp4")+suffix)
			if os.Link(src, dst) != nil {
				return errors.New("请检查源文件、同名冲突及磁盘硬链接支持，原文件已保留")
			}
			links[dst] = src
		}
	}
	if publish(a.Dir, "manifest.json", m) != nil {
		return invalid
	}
	committed = true
	for dst, src := range links {
		before, e1 := os.Stat(src)
		after, e2 := os.Stat(dst)
		if e1 != nil || e2 != nil || !os.SameFile(before, after) || os.Remove(src) != nil {
			return errors.New("已更新清单，部分旧文件名仍被占用")
		}
	}
	return nil
}
