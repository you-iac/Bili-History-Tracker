// 下载请求先在进程内受理，解析后由正式队列按同一 ID 接管。见 docs/client-download-intake.md。
package download

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/taskqueue"
)

// download_inbox 只持有本次选择，不把未交接的请求或凭据写入 State。
type intent struct {
	options    Options
	parts, dir string
	cids       []int64
	session    [32]byte
}
type message = taskqueue.Entry[intent]
type delivery = taskqueue.Delivery[intent]

type submission struct {
	ID       string `json:"id"`
	Existing bool   `json:"existing"`
	Status   string `json:"status"`
	Stage    string `json:"stage,omitempty"`
	Volatile bool   `json:"volatile,omitempty"`
	Message  string `json:"message,omitempty"`
}

type receipt struct {
	key, id string
	digest  [32]byte
}

// 已提交任务的只读索引使网页提交不必等待正在写入的 SQLite 事务。
// 如需两把锁，先 Service.mu 后 intake.mu。发布方仅持后者，不调用正式队列。
type intakeState struct {
	stats            intakeStats
	mu               sync.Mutex
	q                taskqueue.Queue[intent]
	blocked, exiting bool
	active           map[string]Task
	dirs             map[string]string
	receipts         []receipt
	session          [32]byte
	account          bilibili.Account
	keys             bilibili.Keys
	validUntil       time.Time
}

// 进程内诊断只报告数量及最近一次各阶段耗时，绝不保存请求内容。
type intakeStats struct {
	Name                                                                          string
	Depth, Capacity, Accepted, Rejected, Retries, Cooldowns                       int
	LastSubmitUs, LastQueueMs, LastGateMs, LastHTTPMs, LastSaveMs, LastTransferMs int64
	LastRequests                                                                  int
}

func (s *Service) stats() intakeStats {
	in := &s.intake
	in.mu.Lock()
	defer in.mu.Unlock()
	v := in.stats
	v.Name, v.Depth, v.Capacity = inboxName, len(in.q.List()), inboxLimit
	return v
}

const (
	inboxLimit  = 256
	inboxName   = "download_inbox"
	enqueueKind = "download.enqueue"
)

var conflict = errors.New("同一投稿已有不同账号或选项的任务，请等待结束或先取消")

func (s *Service) initIntake() {
	s.intake.q = taskqueue.NewMemory[intent](inboxLimit, func(m taskqueue.Message[intent]) bool {
		// 使用展开前的选项，拒绝超过提交接口上限的单条载荷。
		b, err := json.Marshal([]any{m.Payload.options, m.Payload.cids, m.Payload.dir, m.Payload.parts})
		return err == nil && m.Kind == enqueueKind && m.Version == 1 && len(b) <= 64<<10
	})
}

func (s *Service) refreshIndex() {
	active := make(map[string]Task)
	for _, t := range s.state.Tasks {
		switch t.Status {
		case "等待中", "运行中", "已暂停":
			t.Items = nil
			active[t.BV] = t
		}
	}
	dirs := make(map[string]string, len(s.state.Archives))
	for bv, a := range s.state.Archives {
		dirs[bv] = a.Dir
	}
	s.intake.mu.Lock()
	s.intake.active, s.intake.dirs = active, dirs
	s.intake.mu.Unlock()
}

// 登录材料只在当前凭据下短时复用，避免解析紧接执行时重复请求 nav。
func (s *Service) login(ctx context.Context, cookie string) (bilibili.Account, bilibili.Keys, error) {
	if cookie == "" {
		return bilibili.Account{}, bilibili.Keys{}, errors.New("请先设置本机 Cookie")
	}
	session := sha256.Sum256([]byte(cookie))
	in := &s.intake
	in.mu.Lock()
	if in.session == session && time.Now().Before(in.validUntil) {
		a, k := in.account, in.keys
		in.mu.Unlock()
		return a, k, ctx.Err()
	}
	in.mu.Unlock()
	a, k, err := s.api.Login(ctx, cookie)
	if err == nil && ctx.Err() == nil && s.cookie() == cookie {
		in.mu.Lock()
		in.session, in.account, in.keys, in.validUntil = session, a, k, time.Now().Add(30*time.Second)
		in.mu.Unlock()
	}
	return a, k, err
}

func freeze(o Options, quick bool, cids []int64, cfg Settings, dir string) (intent, error) {
	var parts string
	if quick {
		o = cfg.options(Info{Bvid: o.BV})
		if o.Video || o.Danmaku || o.Subtitles {
			parts = cfg.Parts
		}
	}
	if err := validateOptions(&o, cfg, parts); err != nil {
		return intent{}, err
	}
	if len(cids) > 0 && (len(cids) != len(o.Pages) || slices.ContainsFunc(cids, func(cid int64) bool { return cid <= 0 })) {
		return intent{}, invalid
	}
	if dir == "" {
		dir = filepath.Join(cfg.Root, o.BV)
	}
	if !filepath.IsAbs(dir) {
		return intent{}, errors.New("请先设置视频目录")
	}
	return intent{options: o, parts: parts, dir: dir, cids: cids}, nil
}

func (i intent) expand(v Info) Options {
	o := i.options
	if i.parts != "" {
		for _, p := range v.Pages {
			o.Pages = append(o.Pages, p.Page)
			if i.parts == "first" {
				break
			}
		}
	}
	return o
}

func sameOptions(a, b Options) bool {
	return a.BV == b.BV && a.Video == b.Video && a.Comments == b.Comments && a.Subtitles == b.Subtitles &&
		a.Danmaku == b.Danmaku && a.Subtitle == b.Subtitle && a.Height == b.Height && a.rule() == b.rule() && slices.Equal(a.Pages, b.Pages)
}

func (s *Service) submit(o Options, quick bool, cids []int64, key string) (out submission, err error) {
	start := time.Now()
	in := &s.intake
	in.mu.Lock()
	defer func() {
		in.stats.LastSubmitUs = time.Since(start).Microseconds()
		if err != nil {
			in.stats.Rejected++
		} else if !out.Existing {
			in.stats.Accepted++
		}
		in.mu.Unlock()
	}()
	if len(key) > 128 {
		return submission{}, invalid
	}
	if in.blocked || in.exiting {
		return submission{}, errors.New("下载队列暂停受理，请稍后重试")
	}
	cookie := s.cookie()
	if cookie == "" {
		return submission{}, errors.New("请先设置本机 Cookie")
	}
	session := sha256.Sum256([]byte(cookie))
	var digest [32]byte
	if key != "" {
		raw, _ := json.Marshal([]any{quick, o, cids, session})
		digest = sha256.Sum256(raw)
		for _, r := range in.receipts {
			if r.key != key {
				continue
			}
			if r.digest != digest {
				return submission{}, errors.New("重复提交的请求参数已改变")
			}
			if t, ok := in.active[o.BV]; ok && t.ID == r.id {
				return submission{ID: r.id, Existing: true, Status: t.Status}, nil
			}
			if e, ok := in.q.Lookup(r.id); ok {
				return pendingResult(e, true), nil
			}
			return submission{ID: r.id, Existing: true, Status: "已处理"}, nil
		}
	}
	cfg, err := s.readSettings()
	if err != nil {
		return submission{}, err
	}
	i, err := freeze(o, quick, cids, cfg, in.dirs[o.BV])
	if err != nil {
		return submission{}, err
	}
	i.session = session
	var result submission
	if t, ok := in.active[o.BV]; ok {
		if in.session != session || in.account.ID != t.Account || t.Dir != i.dir || !sameOptions(t.Options, i.expand(t.Info)) || !i.matchesCIDs(t.Info) {
			return submission{}, conflict
		}
		result = submission{ID: t.ID, Existing: true, Status: t.Status}
	} else {
		e, dup, err := in.q.Publish(taskqueue.Message[intent]{ID: fmt.Sprintf("%x", rand.Text()), Kind: enqueueKind, Version: 1, Key: o.BV, Payload: i})
		if err != nil {
			return submission{}, err
		}
		old := e.Payload
		if dup && (old.session != session || old.dir != i.dir || old.parts != i.parts || !slices.Equal(old.cids, cids) || !sameOptions(old.options, i.options)) {
			return submission{}, conflict
		}
		result = pendingResult(e, dup)
	}
	if key != "" {
		if len(in.receipts) >= inboxLimit {
			in.receipts = in.receipts[1:]
		}
		in.receipts = append(in.receipts, receipt{key, result.ID, digest})
	}
	return result, nil
}

func (i intent) matchesCIDs(v Info) bool {
	for n, cid := range i.cids {
		p := i.options.Pages[n]
		if p < 1 || p > len(v.Pages) || v.Pages[p-1].CID != cid {
			return false
		}
	}
	return true
}

func pendingResult(e message, dup bool) submission {
	stage := "待转入"
	switch e.State {
	case taskqueue.Running:
		stage = "解析中"
	case taskqueue.Paused:
		stage = "已暂停"
	case taskqueue.Failed:
		stage = "转入失败"
	case taskqueue.Pending:
		if !e.Due.IsZero() {
			stage = "等待重试"
		}
	}
	return submission{ID: e.ID, Existing: dup, Status: string(e.State), Stage: stage, Volatile: true}
}

// row 只用于 HTTP 响应。内存中的临时行不能进入正式队列或档案索引。
type row struct {
	Task
	Volatile      bool   `json:",omitempty"`
	Stage         string `json:",omitempty"`
	Message       string `json:",omitempty"`
	NextAttemptAt int64  `json:",omitempty"`
}

func temporary(e message) row {
	t := Task{Options: e.Payload.options, ID: e.ID, Dir: e.Payload.dir, Status: string(e.State), Created: e.Created.Unix(), Info: Info{Bvid: e.Key, Pages: []Part{}}, Items: []Item{}}
	r := row{Task: t, Volatile: true, Stage: pendingResult(e, false).Stage, Message: e.Reason}
	if !e.Due.IsZero() {
		r.NextAttemptAt = e.Due.Unix()
	}
	return r
}

func (s *Service) rowsLocked() []row {
	rows := make([]row, 0, len(s.state.Tasks))
	ids := make(map[string]bool, len(s.state.Tasks))
	for _, t := range s.state.Tasks {
		rows = append(rows, row{Task: t})
		ids[t.ID] = true
	}
	for _, e := range s.intake.q.List() {
		if !ids[e.ID] {
			rows = append(rows, temporary(e))
		}
	}
	return rows
}

func (s *Service) pendingBV(bv string) bool {
	for _, e := range s.intake.q.List() {
		if e.Key == bv && !s.accepted(e.ID) {
			return true
		}
	}
	return false
}

// PrepareExit 在退出确认期间先停收。取消退出时解除停收，不打断正在交接的请求。
func (s *Service) PrepareExit(exiting bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.intake.mu.Lock()
	defer s.intake.mu.Unlock()
	s.intake.exiting = exiting
	n := 0
	for _, e := range s.intake.q.List() {
		if !s.accepted(e.ID) {
			n++
		}
	}
	return n
}

// Stages 供 UP 投稿页批量查询进行中的请求，不检查磁盘、不读取平台。
func (s *Service) Stages(ids []string) map[string]submission {
	in := &s.intake
	in.mu.Lock()
	defer in.mu.Unlock()
	out := make(map[string]submission)
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
		if t, ok := in.active[id]; ok {
			out[id] = submission{ID: t.ID, Status: t.Status}
		}
	}
	for _, e := range in.q.List() {
		if wanted[e.Key] && out[e.Key].ID == "" {
			r := pendingResult(e, true)
			r.Message = e.Reason
			out[e.Key] = r
		}
	}
	return out
}
