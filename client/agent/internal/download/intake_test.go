// 从真实路由验证内存受理不等待平台、队列交接和重启边界。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/taskqueue"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type intakeTransport func(*http.Request) (*http.Response, error)

func (f intakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func intakeService(t *testing.T, dir string, upstream http.RoundTripper) (*Service, *http.ServeMux) {
	t.Helper()
	s, e := New(func() string { return dir }, func() string { return "SESSDATA=private" }, bilibili.New(&http.Client{Transport: upstream}))
	if e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	return s, mux
}

func intakeRequest(t *testing.T, m *http.ServeMux, method, path, body string, want int) string {
	t.Helper()
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest(method, "/api/downloads"+path, strings.NewReader(body)))
	if w.Code != want {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	return w.Body.String()
}

const quickBody = `{"BV":"BV17x411w7KC"}`

func TestFormalControlSameSecondPriority(t *testing.T) {
	dir := configDir(t)
	s, mux := intakeService(t, dir, fakeAPI{})
	cfg := defaults()
	cfg.Root = dir
	if err := s.writeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	accept := func(priority bool) string {
		t.Helper()
		var msg submission
		if err := json.Unmarshal([]byte(intakeRequest(t, mux, "POST", "/quick", quickBody, 200)), &msg); err != nil {
			t.Fatal(err)
		}
		if priority {
			intakeRequest(t, mux, "POST", "/"+msg.ID+"/top", "{}", 200)
		}
		d, err := s.intake.q.Receive(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		d.Created = time.Unix(100, 0)
		if err := s.transferRequest(d); err != nil {
			t.Fatal(err)
		}
		return msg.ID
	}
	first := accept(false)
	intakeRequest(t, mux, "POST", "/"+first+"/cancel", "{}", 200)
	latest := accept(true)
	if len(s.state.Tasks) != 2 || s.state.Tasks[0].ID != latest || s.state.Tasks[0].Created != s.state.Tasks[1].Created {
		t.Fatal("未构造出同秒置顶")
	}
	intakeRequest(t, mux, "POST", "/"+latest+"/pause", "{}", 200)
	_, mux = intakeService(t, dir, fakeAPI{})
	intakeRequest(t, mux, "POST", "/"+latest+"/resume", "{}", 200)
	intakeRequest(t, mux, "POST", "/"+latest+"/cancel", "{}", 200)
	intakeRequest(t, mux, "POST", "/"+first+"/retry", "{}", 400)
	intakeRequest(t, mux, "POST", "/"+latest+"/retry", "{}", 200)
}

func TestFormalControlSaveFailureKeepsWorker(t *testing.T) {
	for _, action := range []string{"pause", "cancel"} {
		t.Run(action, func(t *testing.T) {
			dir := configDir(t)
			s, mux := intakeService(t, dir, fakeAPI{})
			s.state.Tasks = []Task{{ID: "run", Status: "运行中", Options: Options{BV: testBV}}}
			if err := s.save(); err != nil {
				t.Fatal(err)
			}
			worker, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.running, s.cancel = "run", cancel
			s.dir = func() string { return filepath.Join(dir, "config.json") }
			intakeRequest(t, mux, "POST", "/run/"+action, "{}", 400)
			if worker.Err() != nil || s.state.Tasks[0].Status != "运行中" {
				t.Fatal("回滚控制操作却中断了工作线程", worker.Err(), s.state.Tasks[0].Status)
			}
			s.dir = func() string { return dir }
			intakeRequest(t, mux, "POST", "/run/"+action, "{}", 200)
			if worker.Err() == nil {
				t.Fatal("已保存控制操作但工作线程未停止")
			}
			reopened, _ := intakeService(t, dir, fakeAPI{})
			if want := map[string]string{"pause": "已暂停", "cancel": "已取消"}[action]; reopened.state.Tasks[0].Status != want {
				t.Fatal(reopened.state.Tasks[0].Status)
			}
		})
	}
}

func TestLegacyPausedTaskKeepsPriorityOnRestart(t *testing.T) {
	dir := configDir(t)
	s, _ := intakeService(t, dir, fakeAPI{})
	s.state.Tasks = []Task{
		{ID: "latest", Status: "已暂停", Options: Options{BV: testBV}, Created: 5},
		{ID: "old", Status: "部分完成", Options: Options{BV: testBV}, Created: 5},
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	_, mux := intakeService(t, dir, fakeAPI{})
	intakeRequest(t, mux, "POST", "/latest/resume", "{}", 200)
	intakeRequest(t, mux, "POST", "/latest/cancel", "{}", 200)
	_, mux = intakeService(t, dir, fakeAPI{})
	intakeRequest(t, mux, "POST", "/old/retry", "{}", 400)
	intakeRequest(t, mux, "POST", "/latest/retry", "{}", 200)
}

func TestFormalControlRejectsStaleActions(t *testing.T) {
	dir := configDir(t)
	s, mux := intakeService(t, dir, fakeAPI{})
	s.state.Tasks = []Task{
		{ID: "old", Status: "已取消", Options: Options{BV: testBV}, Created: 1},
		{ID: "new", Status: "等待中", Options: Options{BV: testBV}, Created: 2},
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/old/pause", "/old/resume", "/new/retry", "/new/resume"} {
		intakeRequest(t, mux, "POST", path, "{}", 400)
	}
	if s.state.Tasks[0].Status != "已取消" || s.state.Tasks[1].Status != "等待中" {
		t.Fatal(s.state.Tasks)
	}
}

func TestFormalTaskPreventsArchiveRebinding(t *testing.T) {
	dir := configDir(t)
	s, mux := intakeService(t, dir, fakeAPI{})
	cfg := defaults()
	cfg.Root = t.TempDir()
	if err := s.writeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(cfg.Root, testBV)
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := publish(target, "manifest.json", Manifest{Version: 1, BV: testBV, Aid: 1, Parts: map[string]Part{}, Updated: map[string]int64{}}); err != nil {
		t.Fatal(err)
	}
	if err := publish(target, "metadata.json", Info{Bvid: testBV, Aid: 1}); err != nil {
		t.Fatal(err)
	}
	s.state.Tasks = []Task{{ID: "old", Dir: filepath.Join(dir, testBV), Status: "已暂停", Options: Options{BV: testBV}}}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	scan := func() {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/archives/scan", nil))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	scan()
	if _, ok := s.state.Archives[testBV]; ok {
		t.Error("暂停中的投稿被其他目录抢先登记")
	}
	intakeRequest(t, mux, "POST", "/old/cancel", "{}", 200)
	scan()
	if s.state.Archives[testBV].Dir != target {
		t.Fatal("取消任务后未恢复扫描")
	}
	intakeRequest(t, mux, "POST", "/old/retry", "{}", 400)
}

func TestSubmitWithoutNetwork(t *testing.T) {
	dir := configDir(t)
	var calls atomic.Int32
	_, mux := intakeService(t, dir, intakeTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		select {
		case <-time.After(250 * time.Millisecond):
		case <-r.Context().Done():
		}
		return nil, errors.New("offline")
	}))
	start := time.Now()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/downloads/quick", strings.NewReader(quickBody)))
	t.Logf("status=%d elapsed=%s requests=%d", w.Code, time.Since(start), calls.Load())
	var got struct {
		ID       string
		Volatile bool
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ID == "" || !got.Volatile || calls.Load() != 0 {
		t.Fatal(w.Body.String())
	}
	raw := intakeRequest(t, mux, "GET", "/"+got.ID, "", 200)
	if !strings.Contains(raw, "待转入") || strings.Contains(raw, "private") {
		t.Fatal(raw)
	}
	_, reopened := intakeService(t, dir, fakeAPI{})
	intakeRequest(t, reopened, "GET", "/"+got.ID, "", 400)
}

func startIntake(t *testing.T, s *Service) func() {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("shutdown blocked")
		}
	}
	t.Cleanup(stop)
	return stop
}

// 已构造投稿详情的子项测试仍使用真实的接管路径，不需要另起后台线程。
func (s *Service) enqueue(o Options, v Info, account string, quick bool) (submission, error) {
	o.BV = v.Bvid
	result, err := s.submit(o, quick, nil, "")
	if err != nil || result.Existing {
		return result, err
	}
	d, err := s.intake.q.Receive(context.Background())
	if err != nil {
		return submission{}, err
	}
	return result, s.accept(d, v, account)
}

func TestSubmissionIdentityAndControls(t *testing.T) {
	dir := configDir(t)
	s, mux := intakeService(t, dir, fakeAPI{})
	cfg := defaults()
	cfg.Root = dir
	cfg.Parts = "first"
	if err := s.writeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	send := func(body string, want int) submission {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/downloads/quick", strings.NewReader(body))
		r.Header.Set("Idempotency-Key", "lost-response")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var v submission
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return v
	}
	a := send(quickBody, 200)
	if a.ID == "" || !a.Volatile || a.Existing {
		t.Fatal(a)
	}
	if s.Switch(func() error { t.Fatal("moved with pending requests"); return nil }) == nil {
		t.Fatal("missing switch error")
	}
	if s.PrepareExit(true) != 1 {
		t.Fatal("missing warning")
	}
	intakeRequest(t, mux, "POST", "/quick", quickBody, 400)
	s.PrepareExit(false)
	cfg.Root = t.TempDir()
	cfg.Parts = "all"
	if err := s.writeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	if b := send(quickBody, 200); b.ID != a.ID || !b.Existing {
		t.Fatal(b)
	}
	send(strings.Replace(quickBody, testBV, "BV17x411w7KD", 1), 400)
	intakeRequest(t, mux, "POST", "/quick", quickBody, 400)
	q := s.intake.q
	d, e := q.Receive(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	if d.Payload.parts != "first" || d.Payload.dir != filepath.Join(dir, testBV) {
		t.Fatal("options changed")
	}
	if got := s.Stages([]string{testBV})[testBV]; got.Stage != "解析中" {
		t.Fatal(got)
	}
	info := Info{Bvid: testBV, Pages: []Part{{Page: 1, CID: 123}, {Page: 2, CID: 124}}}
	intakeRequest(t, mux, "POST", "/"+a.ID+"/pause", "{}", 200)
	if !errors.Is(s.accept(d, info, "1"), taskqueue.ErrStale) {
		t.Fatal("late result revived paused request")
	}
	intakeRequest(t, mux, "POST", "/"+a.ID+"/resume", "{}", 200)
	d, _ = q.Receive(t.Context())
	s.cookie = func() string { return "SESSDATA=another" }
	if s.accept(d, info, "2") == nil || len(s.state.Tasks) != 0 {
		t.Fatal("changed session")
	}
	intakeRequest(t, mux, "POST", "/"+a.ID+"/cancel", "{}", 200)
	if !errors.Is(s.accept(d, info, "1"), taskqueue.ErrStale) || len(q.List()) != 0 {
		t.Fatal("cancel")
	}
	intakeRequest(t, mux, "POST", "", `{"BV":"BV17x411w7KC","Pages":[1],"CIDs":[9],"Danmaku":true}`, 200)
	d, _ = q.Receive(t.Context())
	if err := s.accept(d, info, "2"); err == nil || !strings.Contains(err.Error(), "分 P") {
		t.Fatal(err)
	}
	if err := q.Fail(d.Token, "分 P 已变化"); err != nil {
		t.Fatal(err)
	}
	intakeRequest(t, mux, "POST", "/"+d.ID+"/cancel", "{}", 200)
	if err := s.Switch(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}

// 模拟已成功提交但确认暂时不可用的消息适配器。
type flakyAck struct {
	taskqueue.Queue[intent]
	missed bool
}

func (q *flakyAck) Ack(t taskqueue.Token) error {
	if !q.missed {
		q.missed = true
		return errors.New("ack unavailable")
	}
	return q.Queue.Ack(t)
}

func TestTransferFaultsAndRestart(t *testing.T) {
	dir := configDir(t)
	var calls int
	s, mux := intakeService(t, dir, intakeTransport(func(r *http.Request) (*http.Response, error) { calls++; return fakeAPI{}.RoundTrip(r) }))
	q := &flakyAck{Queue: s.intake.q}
	s.intake.q = q
	intakeRequest(t, mux, "POST", "/quick", quickBody, 200)
	d, _ := q.Receive(t.Context())
	orig := s.dir
	s.dir = func() string { return filepath.Join(dir, "config.json") }
	if err := s.transferRequest(d); err == nil || len(s.state.Tasks) != 0 || !q.Current(d.Token) {
		t.Fatal("save", err)
	}
	s.dir = orig
	if err := q.Fail(d.Token, "磁盘失败"); err != nil {
		t.Fatal(err)
	}
	intakeRequest(t, mux, "POST", "/"+d.ID+"/retry", "{}", 200)
	d, _ = q.Receive(t.Context())
	if err := s.transferRequest(d); err != nil || !q.missed || len(s.state.Tasks) != 1 {
		t.Fatal("commit", err)
	}
	if rows := s.rowsLocked(); len(rows) != 1 || rows[0].Volatile || rows[0].ID != d.ID {
		t.Fatal("dedup", len(rows))
	}
	if s.PrepareExit(true) != 0 {
		t.Fatal("committed item falsely counted")
	}
	s.PrepareExit(false)
	intakeRequest(t, mux, "POST", "/"+d.ID+"/pause", "{}", 200)
	if s.state.Tasks[0].Status != "已暂停" {
		t.Fatal("pause sent to wrong owner")
	}
	// 模拟保存后确认前重启，只恢复正式记录。
	restarted, _ := intakeService(t, dir, fakeAPI{})
	if len(restarted.state.Tasks) != 1 || restarted.state.Tasks[0].ID != d.ID || restarted.state.Tasks[0].Status != "已暂停" || len(restarted.intake.q.List()) != 0 {
		t.Fatal("restart")
	}
	count := calls
	next, err := q.Receive(t.Context())
	if err != nil || s.transferRequest(next) != nil || len(s.state.Tasks) != 1 || calls != count || len(q.List()) != 0 {
		t.Fatal("confirmation replay", err)
	}
}

func TestOldQueueCopy(t *testing.T) {
	dir := configDir(t)
	old := filepath.Join(t.TempDir(), "downloads.db")
	db, err := dbAt(old)
	if err != nil {
		t.Fatal(err)
	}
	legacy := `{"Tasks":[{"ID":"first","BV":"BV17x411w7KC","Status":"运行中","HotLimit":75},{"ID":"second","BV":"BV17x411w7KD","Status":"等待中"}],"Archives":{}}`
	if _, err = db.Exec("CREATE TABLE queue(id INTEGER PRIMARY KEY,data BLOB NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO queue VALUES(1,?)", []byte(legacy)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	b, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "downloads.db")
	if err = os.WriteFile(file, b, 0600); err != nil {
		t.Fatal(err)
	}
	s, mux := intakeService(t, dir, fakeAPI{})
	if s.state.Tasks[0].Status != "等待中" || s.state.Tasks[0].HotLimit != 75 {
		t.Fatal("legacy")
	}
	intakeRequest(t, mux, "POST", "/second/top", "{}", 200)
	intakeRequest(t, mux, "POST", "/quick", strings.Replace(quickBody, testBV, "BV17x411w7KE", 1), 200)
	intakeRequest(t, mux, "POST", "/first/pause", "{}", 200)
	db, err = dbAt(file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var schema, raw string
	if err = db.QueryRow("SELECT group_concat(sql) FROM sqlite_master WHERE type='table'").Scan(&schema); err != nil || schema != "CREATE TABLE queue(id INTEGER PRIMARY KEY,data BLOB NOT NULL)" {
		t.Fatal(schema, err)
	}
	if err = db.QueryRow("SELECT data FROM queue WHERE id=1").Scan(&raw); err != nil || strings.Contains(raw, "BV17x411w7KE") || strings.Contains(raw, "Volatile") || strings.Contains(raw, "private") {
		t.Fatal(err)
	}
	restart, _ := intakeService(t, dir, fakeAPI{})
	if len(restart.rowsLocked()) != 2 || restart.state.Tasks[0].ID != "second" || restart.state.Tasks[1].Status != "已暂停" {
		t.Fatal("restart changed order or leaked pending")
	}
}

func TestBlockedIntakeBudget(t *testing.T) {
	for _, ms := range []int{1000, 800} {
		t.Run(fmt.Sprint(ms), func(t *testing.T) {
			started := make(chan struct{})
			s, mux := intakeService(t, configDir(t), intakeTransport(func(r *http.Request) (*http.Response, error) {
				close(started)
				<-r.Context().Done()
				return nil, r.Context().Err()
			}))
			s.api.SetRequestInterval(time.Duration(ms) * time.Millisecond)
			stop := startIntake(t, s)
			intakeRequest(t, mux, "POST", "/quick", quickBody, 200)
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("consumer did not run")
			}
			// 用正式队列锁模拟正在提交数据库写入，受理不能依赖该锁。
			var times []time.Duration
			func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				for n := 1; n < inboxLimit; n++ {
					body := fmt.Sprintf(`{"BV":"BV1%09d"}`, 111111111+n/81*100+n/9%9*10+n%9)
					start := time.Now()
					intakeRequest(t, mux, "POST", "/quick", body, 200)
					times = append(times, time.Since(start))
				}
				got := intakeRequest(t, mux, "POST", "/quick", `{"BV":"BV17x411w7KD"}`, 429)
				if !strings.Contains(got, "queue_full") {
					t.Fatal(got)
				}
				intakeRequest(t, mux, "POST", "/quick", quickBody, 200)
			}()
			slices.Sort(times)
			p95 := times[len(times)*95/100]
			t.Logf("interval=%dms depth=%d rejected=1 p95=%s", ms, len(s.intake.q.List()), p95)
			if p95 > 100*time.Millisecond || len(s.intake.q.List()) != inboxLimit {
				t.Fatal("submission budget")
			}
			stop()
			if len(s.intake.q.List()) != 0 {
				t.Fatal("shutdown")
			}
		})
	}
}

func TestConsumerRetryAndRate(t *testing.T) {
	for _, ms := range []int{1000, 800} {
		t.Run(fmt.Sprint(ms), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var start time.Time
				var hits []time.Time
				s := &Service{cookie: func() string { return "SESSDATA=test" }}
				s.initIntake()
				s.api = bilibili.New(&http.Client{Transport: intakeTransport(func(r *http.Request) (*http.Response, error) {
					hits = append(hits, time.Now())
					if len(hits) <= 4 {
						return nil, errors.New("offline")
					}
					if len(hits) == 5 {
						v := response("")
						v.StatusCode = 429
						v.Header = http.Header{"Retry-After": {"90"}}
						return v, nil
					}
					return fakeAPI{}.RoundTrip(r)
				})})
				step := time.Duration(ms) * time.Millisecond
				s.api.SetRequestInterval(step)
				q := s.intake.q
				_, _, err := q.Publish(taskqueue.Message[intent]{Kind: enqueueKind, Version: 1, ID: "x", Key: testBV, Payload: intent{session: sha256.Sum256([]byte(s.cookie()))}})
				if err != nil {
					t.Fatal(err)
				}
				go s.consume(t.Context())
				synctest.Wait()
				for i, wait := range retryDelays {
					x, _ := q.Lookup("x")
					if x.Attempts != i+1 || x.Due.Sub(time.Now()) != wait {
						t.Fatal(x.Attempts, x.Due)
					}
					time.Sleep(wait)
					synctest.Wait()
				}
				if x, _ := q.Lookup("x"); x.State != taskqueue.Failed || len(hits) != 4 {
					t.Fatal("retry budget")
				}
				time.Sleep(step)
				if err = q.Control("x", "retry"); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if x, _ := q.Lookup("x"); x.Attempts != 0 || x.Due.Sub(time.Now()) != 90*time.Second {
					t.Fatal("cooldown", x.Due.Sub(time.Now()))
				}
				q.Close()
				time.Sleep(90 * time.Second)
				// 相同凭据解析 6 次，只发 1 次 nav 和 6 次 view。
				start = time.Now()
				for range 6 {
					if _, _, err := s.preview(t.Context(), testBV); err != nil {
						t.Fatal(err)
					}
				}
				if len(hits) != 12 || time.Since(start) != 6*step {
					t.Fatal(len(hits), time.Since(start))
				}
				for i := 6; i < len(hits); i++ {
					if hits[i].Sub(hits[i-1]) != step {
						t.Fatal("request interval")
					}
				}
				t.Logf("6/6 previews, 7 requests, 1 prior cooldown, 4 network failures, gate wait=%s", time.Since(start))
			})
		})
	}
}
