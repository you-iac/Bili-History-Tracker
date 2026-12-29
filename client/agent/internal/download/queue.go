// Package download 管理内存受理、正式下载队列、可迁移投稿与只读播放。
// 见 docs/client-local-download.md 和 docs/client-download-intake.md。
// 队列连接只在持锁期间打开，切换工作目录与写入串行，媒体留在创建任务时的目录。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	_ "modernc.org/sqlite"
	"net/url"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

type Part struct {
	CID               int64
	Page, Duration    int
	Part              string
	File, Hash, Codec string
	Height, Requested int
	Size, Saved       int64
}
type Info struct {
	Bvid, Title, Desc, Pic string
	Aid                    int64
	Pubdate                int64
	Owner                  struct {
		Name, Face string
		Mid        int64
	}
	Pages []Part
}
type Options struct {
	BV                                        string
	Video, Comments, Danmaku, Subtitles, Full bool
	Subtitle                                  SubtitleOptions
	Pages                                     []int
	Height, HotLimit                          int
	Rule                                      *CommentRule `json:",omitempty"`
}
type Item struct {
	Kind                                      string
	Page                                      int
	Status, Message                           string
	Count, Added, Missing, Restored, Segments int
	Roots, Scanned, Matched, Gaps             int
	RootsDone                                 bool     `json:",omitempty"`
	CursorRoots                               int      `json:",omitempty"`
	EmptyPages                                int      `json:",omitempty"`
	ReplyGaps                                 []string `json:",omitempty"`
	Bytes                                     int64
	Stage                                     string       `json:",omitempty"`
	Attempt                                   int          `json:",omitempty"`
	Diagnostics                               []MediaIssue `json:",omitempty"`
	Outcome                                   string       `json:",omitempty"`
}
type Task struct {
	Options
	ID, Dir, Account, Status string
	Created                  int64
	Sequence                 int `json:",omitempty"`
	Info                     Info
	Items                    []Item
}

func (t Task) active() bool {
	return t.Status == "等待中" || t.Status == "运行中" || t.Status == "已暂停"
}

// 同 BV 的接管顺序不受置顶和系统时间调整影响。仅旧记录没有序号，按原时间和位置比较。
func (t Task) newerThan(other Task, index, otherIndex int) bool {
	if t.Sequence != other.Sequence {
		return t.Sequence > other.Sequence
	}
	return t.Created > other.Created || t.Created == other.Created && index > otherIndex
}

type Archive struct {
	BV, Title, Dir string
	Updated        int64
}
type State struct {
	Tasks    []Task
	Archives map[string]Archive
	Cursors  map[string]string
}
type Service struct {
	intake    intakeState
	moving    bool
	mu, files sync.Mutex
	state     State
	dir       func() string
	cookie    func() string
	api       *bilibili.Client
	running   string
	cancel    context.CancelFunc
	wake      chan struct{}
	fault     error
}

func dbAt(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	if filepath.VolumeName(path) != "" {
		u.Path = "/" + u.Path
	}
	db, e := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(5000)&_pragma=trusted_schema(OFF)")
	if e == nil {
		db.SetMaxOpenConns(1)
	}
	return db, e
}

// New 恢复中断任务，保留暂停和取消状态。调用方应先准备工作目录中的 config.json。
func New(dir, cookie func() string, api *bilibili.Client) (*Service, error) {
	s := &Service{dir: dir, cookie: cookie, api: api, wake: make(chan struct{}, 1)}
	s.initIntake()
	s.state.Archives = map[string]Archive{}
	db, e := dbAt(filepath.Join(dir(), "downloads.db"))
	if e != nil {
		return nil, e
	}
	defer db.Close()
	if _, e = db.Exec("CREATE TABLE IF NOT EXISTS queue(id INTEGER PRIMARY KEY,data BLOB NOT NULL)"); e != nil {
		return nil, e
	}
	var b []byte
	e = db.QueryRow("SELECT data FROM queue WHERE id=1").Scan(&b)
	if errors.Is(e, sql.ErrNoRows) {
		return s, s.initSettings(nil)
	}
	if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(b, &s.state); e != nil {
		return nil, e
	}
	for i, t := range s.state.Tasks {
		if t.Status == "运行中" {
			s.state.Tasks[i].Status = "等待中"
		}
		// 旧库每个 BV 至多有一条活动任务。即使它被置顶，也应排在同秒的历史记录之后。
		if t.Sequence == 0 && t.active() {
			s.state.Tasks[i].Sequence = 1
		}
	}
	if s.state.Archives == nil {
		s.state.Archives = map[string]Archive{}
	}
	s.refreshIndex()
	return s, s.initSettings(b)
}
func (s *Service) save() error {
	b, e := json.Marshal(s.state)
	if e != nil {
		return e
	}
	db, e := dbAt(filepath.Join(s.dir(), "downloads.db"))
	if e != nil {
		return e
	}
	defer db.Close()
	_, e = db.Exec("INSERT OR REPLACE INTO queue VALUES(1,?)", b)
	if e != nil {
		// 写入结果不明时用同一条单行记录核对全部提交字节，禁止凭旧内存覆盖已提交结果。
		var saved []byte
		if db.QueryRow("SELECT data FROM queue WHERE id=1").Scan(&saved) == nil && bytes.Equal(saved, b) {
			e = nil
		}
	}
	s.fault = e
	if e == nil {
		s.refreshIndex()
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return e
}
func (s *Service) mutate(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(fn)
}
func (s *Service) mutateLocked(fn func() error) error {
	old, _ := json.Marshal(s.state)
	if e := fn(); e != nil {
		return e
	}
	if e := s.save(); e != nil {
		s.state = State{}
		_ = json.Unmarshal(old, &s.state)
		return errors.New("无法保存下载队列")
	}
	return nil
}

// Switch 暂停领取，当前子项停止并落盘后再复制队列。
func (s *Service) Switch(fn func() error) error {
	s.mu.Lock()
	if s.moving {
		s.mu.Unlock()
		return errors.New("正在切换工作目录")
	}
	s.intake.mu.Lock()
	if len(s.intake.q.List()) != 0 {
		s.intake.mu.Unlock()
		s.mu.Unlock()
		return errors.New("请先等待待转入的下载请求处理完成，或取消后再切换工作目录")
	}
	s.intake.blocked = true
	s.intake.mu.Unlock()
	s.moving = true
	defer func() {
		s.moving = false
		s.intake.mu.Lock()
		s.intake.blocked = false
		s.intake.mu.Unlock()
		select {
		case s.wake <- struct{}{}:
		default:
		}
		s.mu.Unlock()
	}()
	if s.running != "" {
		id := s.running
		s.cancel()
		deadline := time.Now().Add(10 * time.Second)
		for s.running != "" {
			s.mu.Unlock()
			time.Sleep(25 * time.Millisecond)
			s.mu.Lock()
			if time.Now().After(deadline) {
				return errors.New("下载尚未停止，工作目录未切换")
			}
		}
		for i, t := range s.state.Tasks {
			if t.ID == id && t.Status == "运行中" {
				s.state.Tasks[i].Status = "等待中"
			}
		}
	}
	if err := s.save(); err != nil {
		return err
	}
	return fn()
}
func (s *Service) preview(ctx context.Context, bv string) (Info, string, error) {
	return s.previewWith(ctx, bv, s.cookie())
}
func (s *Service) previewWith(ctx context.Context, bv, cookie string) (Info, string, error) {
	var v Info
	if cookie == "" {
		return v, "", errors.New("请先设置本机 Cookie")
	}
	a, k, e := s.login(ctx, cookie)
	if e != nil {
		return v, "", e
	}
	e = s.api.DownloadJSON(ctx, "/x/web-interface/view", url.Values{"bvid": {bv}}, cookie, k, &v)
	if e != nil {
		return v, "", e
	}
	if v.Bvid != bv || v.Aid <= 0 || len(v.Pages) == 0 || cookie != s.cookie() {
		return v, "", errors.New("稿件或会话无效")
	}
	for i, p := range v.Pages {
		if p.CID <= 0 || p.Page != i+1 || p.Duration <= 0 {
			return v, "", errors.New("分 P 信息缺失")
		}
	}
	return v, a.ID, nil
}

// validateOptions 只验证本地输入，分 P 上界在取得详情后检查。
func validateOptions(o *Options, settings Settings, parts string) error {
	if o.Subtitles {
		if o.Subtitle == (SubtitleOptions{}) {
			o.Subtitle = settings.Subtitle
		}
		if e := o.Subtitle.validate(); e != nil {
			return e
		}
	} else {
		o.Subtitle = SubtitleOptions{}
	}
	if o.Rule != nil {
		if !o.Comments {
			return errors.New("请启用评论下载")
		}
		// 旧版单次下载请求没有智能停止选项。
		if !o.Rule.SmartStop && o.Rule.EmptyPageLimit == 0 {
			o.Rule.EmptyPageLimit = defaultEmptyPageLimit
		}
		if e := o.Rule.validate(); e != nil {
			return e
		}
		o.applyRule()
	}
	if o.HotLimit < 0 || o.HotLimit > 1000 || o.HotLimit > 0 && o.Full {
		return errors.New("热门评论数量或模式无效")
	}
	if o.Height == 0 {
		o.Height = 1080
	}
	if o.Height < 144 || o.Height > 4320 {
		return errors.New("清晰度无效")
	}

	if !o.Comments && !o.Video && !o.Danmaku && !o.Subtitles || parts == "" && len(o.Pages) == 0 && (o.Video || o.Danmaku || o.Subtitles) {
		return errors.New("请勾选下载内容和对应分 P")
	}
	seen := map[int]bool{}
	for _, p := range o.Pages {
		if p < 1 || seen[p] {
			return errors.New("分 P 无效")
		}
		seen[p] = true
	}
	return nil
}

func buildItems(t *Task) error {
	o, v := t.Options, t.Info
	add := func(kind string, page int) {
		t.Items = append(t.Items, Item{Kind: kind, Page: page, Status: "等待中"})
	}
	if o.Comments {
		add("评论", 0)
	}

	for _, p := range o.Pages {
		if p < 1 || p > len(v.Pages) {
			return errors.New("分 P 无效")
		}

		if o.Subtitles {
			add("字幕", p)
		}
		if o.Danmaku {
			add("弹幕", p)
		}
		if o.Video {
			add("视频", p)
		}
	}
	if len(t.Items) == 0 || len(o.Pages) == 0 && (o.Video || o.Danmaku || o.Subtitles) {
		return errors.New("请勾选下载内容和对应分 P")
	}

	return nil
}
func (s *Service) control(id, action string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.intake.q.Lookup(id); ok && !s.accepted(id) {
		return s.intake.q.Control(id, action)
	}
	err := s.mutateLocked(func() error {
		for i := range s.state.Tasks {
			t := &s.state.Tasks[i]
			if t.ID != id {
				continue
			}
			switch action {
			case "top":
				if t.Status != "等待中" {
					break
				}
				copyTask := *t
				copy(s.state.Tasks[1:i+1], s.state.Tasks[:i])
				s.state.Tasks[0] = copyTask
				return nil
			case "pause", "cancel":
				if !t.active() || action == "pause" && t.Status == "已暂停" {
					break
				}
				if action == "pause" {
					t.Status = "已暂停"
				} else {
					t.Status = "已取消"
				}
				return nil
			case "resume", "retry":
				if action == "resume" && t.Status != "已暂停" ||
					action == "retry" && t.Status != "已取消" && t.Status != "失败" && t.Status != "部分完成" {
					break
				}
				if s.pendingBV(t.BV) {
					return errors.New("已有同一投稿的待转入请求")
				}
				if a, ok := s.state.Archives[t.BV]; ok && a.Dir != t.Dir {
					return errors.New("投稿目录已变更，请从本地视频库重新更新")
				}
				for j, other := range s.state.Tasks {
					if other.BV == t.BV && j != i && (other.active() || other.newerThan(*t, j, i)) {
						return errors.New("已有同稿件的新任务，请从本地视频库重新更新")
					}
				}
				t.Status = "等待中"
				return nil
			}
			break
		}
		return errors.New("任务状态不允许此操作")
	})
	// 落库失败可以回滚状态，但无法撤回已发送的取消信号。持锁直至通知原执行线程。
	if err == nil && s.running == id && (action == "pause" || action == "cancel") {
		s.cancel()
	}
	return err
}

func (s *Service) commentCursor(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Cursors[id]
}

// 连续空页数与下次请求的游标一起持久化，防止暂停后重复计入上一页。
func (s *Service) checkpoint(t *Task, i int, next string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if next == "" {
		delete(s.state.Cursors, t.ID)
		t.Items[i].CursorRoots = 0
	} else {
		if s.state.Cursors == nil {
			s.state.Cursors = map[string]string{}
		}
		s.state.Cursors[t.ID] = next
		t.Items[i].CursorRoots = t.Items[i].Roots
	}
	return s.progressLocked(t, i)
}

// Run 在 Agent 生命周期内领取任务，分页事务和已完成子项可跨重启复用。
func (s *Service) Run(ctx context.Context) {
	done := make(chan struct{})
	go func() { defer close(done); s.consume(ctx) }()
	defer func() { <-done; s.intake.q.Close() }()
	for ctx.Err() == nil {
		s.mu.Lock()
		var t Task
		if s.fault == nil && !s.moving {
			for i := range s.state.Tasks {
				p := &s.state.Tasks[i]
				if p.Status == "等待中" {
					p.Status = "运行中"
					t = *p
					t.Items = append([]Item(nil), p.Items...)
					break
				}
			}
		}
		if t.ID == "" {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			}
			continue
		}
		work, cancel := context.WithCancel(ctx)
		s.running = t.ID
		s.cancel = cancel
		settings, configErr := s.readSettings()
		s.mu.Unlock()
		s.execute(work, &t, settings.Tools, configErr)
		cancel()
		s.mu.Lock()
		for i := range s.state.Tasks {
			p := &s.state.Tasks[i]
			if p.ID == t.ID && p.Status == "运行中" {
				p.Status = t.Status
				if ctx.Err() != nil || s.moving {
					p.Status = "等待中"
				}
			}
		}
		s.running = ""
		_ = s.save()
		s.mu.Unlock()
	}
}
func (s *Service) progress(t *Task, i int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progressLocked(t, i)
}
func (s *Service) progressLocked(t *Task, i int) error {
	for j := range s.state.Tasks {
		p := &s.state.Tasks[j]
		if p.ID == t.ID {
			p.Items[i] = t.Items[i]
			if p.Items[i].Roots > 0 || p.Items[i].Kind == "字幕" && p.Items[i].Count > 0 || p.Items[i].Status == "完成" || p.Items[i].Status == "已复用" {
				s.state.Archives[t.BV] = Archive{t.BV, t.Info.Title, t.Dir, time.Now().Unix()}
			}
			return s.save()
		}
	}
	return errors.New("任务不存在")
}
func number(i int64) string { return strconv.FormatInt(i, 10) }
func (s *Service) execute(ctx context.Context, t *Task, tools string, configErr error) {
	cookie := s.cookie()
	a, k, login := s.login(ctx, cookie)
	if login == nil && (cookie == "" || a.ID != t.Account) {
		login = errors.New("请恢复原下载账号")
	}
	guard := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cookie != s.cookie() {
			return errors.New("会话已变更")
		}
		return login
	}
	watch, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		for {
			select {
			case <-watch.Done():
				return
			case <-time.After(time.Second):
				if guard() != nil {
					stop()
					return
				}
			}
		}
	}()
	// 四种内容各占一个槽位，只有清单发布和队列持久化需要互斥。
	var wg sync.WaitGroup
	for _, kind := range []string{"视频", "弹幕", "评论", "字幕"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range t.Items {
				item := &t.Items[i]
				if item.Kind != kind {
					continue
				}
				if item.Status == "完成" || item.Status == "已复用" {
					continue
				}
				if ctx.Err() != nil {
					return
				}
				item.Status = "运行中"
				item.Message, item.Stage, item.Attempt, item.Outcome = "", "", 0, ""
				if item.Kind == "视频" {
					item.Stage = "检查文件与工具"
					item.Bytes = 0
				}
				if s.progress(t, i) != nil {
					stop()
					return
				}
				e := guard()
				if item.Kind == "视频" && configErr != nil {
					e = configErr
				}
				if e == nil {
					e = s.process(watch, t, i, cookie, k, tools, guard)
				}
				if ctx.Err() != nil {
					return
				}
				if e != nil {
					item.Status = "失败"
					item.Message = e.Error()
				} else if item.Outcome == "partial" {
					item.Status = "部分完成"
				} else if item.Status != "已复用" {
					item.Status = "完成"
				}
				if s.progress(t, i) != nil {
					stop()
					return
				}
			}
		}()
	}
	wg.Wait()
	ok, partial := 0, false
	for _, item := range t.Items {
		if item.Status == "完成" || item.Status == "已复用" {
			ok++
		} else if item.Status == "部分完成" {
			partial = true
		}
	}
	t.Status = "部分完成"
	if ok == len(t.Items) {
		t.Status = "完成"
	} else if ok == 0 && !partial {
		t.Status = "失败"
	}
}
