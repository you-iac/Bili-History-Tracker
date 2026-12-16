// uploads_test.go 从真实 SQLite/后台入口验证发现不关注、分页断点、公平、旧库升级及文件编辑。
package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/localstate"
	"bili-history-tracker/client/agent/internal/remote"
	"bili-history-tracker/client/agent/internal/scanner"
)

type uploadStub struct {
	calls []string
	fetch func(context.Context, string, int) (bilibili.Page, error)
}

func (f *uploadStub) SetUploadRequestInterval(time.Duration) {}
func (f *uploadStub) UploadPage(ctx context.Context, uid string, page int) (bilibili.Page, error) {
	f.calls = append(f.calls, uid)
	return f.fetch(ctx, uid, page)
}

func uploadID(n int) string {
	const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	id := []byte("BV1111111111")
	for i := len(id) - 1; n > 0 && i >= 2; i-- {
		id[i] = alphabet[n%len(alphabet)]
		n /= len(alphabet)
	}
	return string(id)
}

func uploadRows(count int) []bilibili.Video {
	rows := make([]bilibili.Video, count)
	for i := range rows {
		rows[i] = bilibili.Video{ID: uploadID(i + 1), Title: "近期投稿 " + uploadID(i+1), PublishedAt: time.Now().Add(-time.Duration(i) * time.Minute).Unix()}
	}
	return rows
}

func setUploadConfig(t *testing.T, store *localstate.Store, edit func(*BackgroundConfig)) {
	t.Helper()
	cfg := defaultBackgroundConfig()
	if edit != nil {
		edit(&cfg)
	}
	data, _ := json.MarshalIndent(cfg, "", "  ")
	if _, _, err := store.BackgroundConfig(data); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.DirectoryInfo().Directory, "config.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func uploadSQL(t *testing.T, store *localstate.Store, statement string, args ...any) {
	t.Helper()
	if err := store.WithLibrary(func(db *sql.DB) error { _, err := db.Exec(statement, args...); return err }); err != nil {
		t.Fatal(err)
	}
}

func runUploads(t *testing.T, s *Service) {
	t.Helper()
	if err := s.RunUploadsRound(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestUploadsRoundPersistsPartialAndExcludesLocalPending(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "123")
	rows := uploadRows(31)
	setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.MaxPagesPerRound = 1 })
	fake := &uploadStub{fetch: func(_ context.Context, _ string, pn int) (bilibili.Page, error) {
		start := (pn - 1) * 30
		return bilibili.Page{Total: len(rows), Videos: rows[start:min(start+30, len(rows))]}, nil
	}}
	s.SetUploadSource(fake)
	runUploads(t, s)
	checks, _, err := s.UploadChecks(1, 20)
	if err != nil || checks[0].Completed != 0 || checks[0].Page != 2 {
		t.Fatal(checks, err)
	}
	if s.List("video", "", 1).Total != 0 {
		t.Fatal("discovery followed videos")
	}
	// 重启服务对象后仍继续第 2 页；最后复查首页后才完整完成。
	restarted, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	restarted.SetUploadSource(fake)
	runUploads(t, restarted)
	checks, _, _ = restarted.UploadChecks(1, 20)
	if checks[0].Completed != 0 || checks[0].Page != 0 {
		t.Fatal(checks)
	}
	runUploads(t, restarted)
	checks, _, _ = restarted.UploadChecks(1, 20)
	if checks[0].Completed == 0 {
		t.Fatal("complete range not recorded")
	}
	page, err := restarted.NewUploads("", "", 2, 20)
	if err != nil || page.Total != 31 || len(page.Items) != 11 {
		t.Fatal(page, err)
	}
	_, _ = restarted.Add("video", rows[0].ID)
	page, err = restarted.NewUploads("", "", 1, 20)
	if err != nil || page.Total != 30 {
		t.Fatal(page, err)
	}
	for _, v := range page.Items {
		if v.ID == rows[0].ID {
			t.Fatal("pending follow remained")
		}
	}
	count := len(fake.calls)
	runUploads(t, restarted)
	if len(fake.calls) != count {
		t.Fatal("fresh UP queried before interval")
	}
	if err = restarted.Remove("video", rows[0].ID); err != nil {
		t.Fatal(err)
	}
	page, _ = restarted.NewUploads("", "", 1, 20)
	if page.Total != 31 {
		t.Fatal("unfollow did not reappear")
	}
}

func TestUploadsRecentWindowDoesNotIncludeFuturePublication(t *testing.T) {
	_, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	rows := uploadRows(3)
	rows[1].PublishedAt = time.Now().Add(-8 * 24 * time.Hour).Unix()
	rows[2].PublishedAt = time.Now().Add(time.Hour).Unix()
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		return bilibili.Page{Total: 3, Videos: rows}, nil
	}})
	runUploads(t, s)
	r, e := s.NewUploads("", "", 1, 20)
	if e != nil || r.Total != 1 || r.Items[0].ID != rows[0].ID {
		t.Fatal("recent window included old/future publication", r, e)
	}
	if _, e = s.UploadContext(rows[2].ID); e == nil {
		t.Fatal("future publication exposed as current candidate")
	}
}

func TestUploadsFairQueueSurvivesNewArrivalsAndFailures(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	_, _ = s.Add("creator", "2")
	setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.MaxPagesPerRound = 1 })
	fake := &uploadStub{fetch: func(_ context.Context, uid string, pn int) (bilibili.Page, error) {
		if uid == "1" {
			return bilibili.Page{}, errors.New("temporary")
		}
		return bilibili.Page{Total: 1, Videos: uploadRows(1)}, nil
	}}
	s.SetUploadSource(fake)
	runUploads(t, s)
	_, _ = s.Add("creator", "3")
	runUploads(t, s)
	if strings.Join(fake.calls, ",") != "1,2" {
		t.Fatal("new arrivals or failed UP starved existing target", fake.calls)
	}
	r, err := s.NewUploads("", "", 1, 20)
	if err != nil || r.Coverage.Failed != 1 || r.Coverage.Fresh != 1 {
		t.Fatal(r, err)
	}
}

func TestUploadsLateResultDoesNotResurrectRefollow(t *testing.T) {
	_, s := sqliteLibrary(t)
	first, _ := s.Add("creator", "123")
	fake := &uploadStub{fetch: func(_ context.Context, _ string, _ int) (bilibili.Page, error) {
		if err := s.Remove("creator", "123"); err != nil {
			t.Fatal(err)
		}
		f, e := s.Add("creator", "123")
		if e != nil || f.Identity == first.Identity {
			t.Fatal(f, e)
		}
		return bilibili.Page{Total: 1, Videos: uploadRows(1)}, nil
	}}
	s.SetUploadSource(fake)
	// 一轮预算限制，避免新加入的对象在本轮重新查询。
	s.reloadBackground()
	store := s.store.(*localstate.Store)
	setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.MaxPagesPerRound = 1 })
	runUploads(t, s)
	r, err := s.NewUploads("", "", 1, 20)
	if err != nil || r.Total != 0 || r.Coverage.Fresh != 0 {
		t.Fatal("late old identity applied", r, err)
	}
}

func TestUploadsFileEditsIntervalsWindowsAndInvalidConfig(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "123")
	fake := &uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		rows := uploadRows(2)
		rows[1].PublishedAt = time.Now().Add(-10 * 24 * time.Hour).Unix()
		return bilibili.Page{Total: 2, Videos: rows}, nil
	}}
	s.SetUploadSource(fake)
	runUploads(t, s)
	r, _ := s.NewUploads("", "", 1, 20)
	if r.Total != 1 {
		t.Fatal(r)
	}
	setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.LookbackDays = 14; c.NewUploads.CheckIntervalHours = 24 })
	runUploads(t, s)
	r, _ = s.NewUploads("", "", 1, 20)
	if r.Total != 2 {
		t.Fatal("expanded window was not backfilled", r)
	}
	uploadSQL(t, store, "UPDATE upload_checks SET checked=?", time.Now().Add(-13*time.Hour).UnixMilli())
	calls := len(fake.calls)
	runUploads(t, s)
	if len(fake.calls) != calls {
		t.Fatal("24h interval ignored")
	}
	setUploadConfig(t, store, nil)
	runUploads(t, s)
	if len(fake.calls) == calls {
		t.Fatal("12h interval did not recalculate due")
	}
	file := filepath.Join(store.DirectoryInfo().Directory, "config.json")
	if err := os.WriteFile(file, []byte(`{"version":1,"version":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	calls = len(fake.calls)
	if err := s.RunUploadsRound(context.Background()); err == nil {
		t.Fatal("invalid config accepted")
	}
	if len(fake.calls) != calls {
		t.Fatal("invalid config performed requests")
	}
	r, _ = s.NewUploads("", "", 1, 20)
	if r.ConfigError == "" || r.Config.NewUploads.Enabled {
		t.Fatal(r)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	_, _, problem := s.reloadBackground()
	if problem == "" {
		t.Fatal("missing edited file silently defaulted")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("missing file regenerated", err)
	}
	restarted, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, problem = restarted.reloadBackground(); problem == "" {
		t.Fatal("restart regenerated deleted configuration")
	}
}

func TestUploadsCooldownSurvivesRestartAndReadDoesNotQuery(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	_, _ = s.Add("creator", "2")
	fake := &uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		return bilibili.Page{}, &bilibili.Error{Code: "rate_limited", Message: "limit", RetryAfter: time.Minute}
	}}
	s.SetUploadSource(fake)
	runUploads(t, s)
	if len(fake.calls) != 1 {
		t.Fatal("shared cooldown ignored", fake.calls)
	}
	restarted, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	restarted.SetUploadSource(fake)
	runUploads(t, restarted)
	for i := 0; i < 3; i++ {
		if _, err = restarted.NewUploads("", "", 1, 20); err != nil {
			t.Fatal(err)
		}
	}
	if len(fake.calls) != 1 {
		t.Fatal("restart/read bypassed cooldown", fake.calls)
	}
}

func TestUploadsCancelledAttemptIsSavedAndNoCompleteIsInvented(t *testing.T) {
	_, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		checks, _, e := s.UploadChecks(1, 20)
		if e != nil || checks[0].Attempted == 0 {
			t.Fatal("in-flight attempt not visible", checks, e)
		}
		cancel()
		return bilibili.Page{Total: 1, Videos: uploadRows(1)}, nil
	}})
	if e := s.RunUploadsRound(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	r, e := s.NewUploads("", "", 1, 20)
	if e != nil || r.Total != 0 || r.Coverage.Fresh != 0 {
		t.Fatal("cancelled result saved", r, e)
	}
}

func TestUploadsValidCredentialsClearOnlyLoginBackoff(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		return bilibili.Page{}, &bilibili.Error{Code: "login_required", Message: "expired"}
	}})
	runUploads(t, s)
	if e := s.UploadsCredentialsChanged(); e != nil {
		t.Fatal(e)
	}
	var cooldown int64
	_ = store.WithLibrary(func(db *sql.DB) error { return db.QueryRow("SELECT cooldown FROM uploads_runtime").Scan(&cooldown) })
	if cooldown != 0 {
		t.Fatal("verified cookie left login backoff")
	}
	uploadSQL(t, store, "UPDATE uploads_runtime SET cooldown=?,cooldown_code='rate_limited'", time.Now().Add(time.Hour).UnixMilli())
	if e := s.UploadsCredentialsChanged(); e != nil {
		t.Fatal(e)
	}
	_ = store.WithLibrary(func(db *sql.DB) error { return db.QueryRow("SELECT cooldown FROM uploads_runtime").Scan(&cooldown) })
	if cooldown == 0 {
		t.Fatal("cookie edit bypassed rate limit")
	}
}

func TestUploadsHeadChangeKeepsPartialCoverage(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	rows := uploadRows(31)
	calls := 0
	setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.MaxPagesPerRound = 3 })
	fake := &uploadStub{fetch: func(_ context.Context, _ string, pn int) (bilibili.Page, error) {
		calls++
		if calls == 3 {
			changed := append([]bilibili.Video(nil), rows[:30]...)
			changed[0].ID = uploadID(999)
			return bilibili.Page{Total: 32, Videos: changed}, nil
		}
		start := (pn - 1) * 30
		return bilibili.Page{Total: 31, Videos: rows[start:min(start+30, 31)]}, nil
	}}
	s.SetUploadSource(fake)
	runUploads(t, s)
	checks, _, _ := s.UploadChecks(1, 20)
	if checks[0].Completed != 0 {
		t.Fatal("changed pagination marked complete", checks)
	}
	r, err := s.NewUploads("", "", 1, 20)
	if err != nil || r.Total != 31 {
		t.Fatal("partial cache lost", r, err)
	}
}

func TestUploadsSchemaOneUpgradeAndFailureRecovery(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "123")
	uploadSQL(t, store, "DROP TABLE creator_video_sources; DROP TABLE discovered_videos; DROP TABLE upload_checks; DROP TABLE uploads_runtime; PRAGMA user_version=1; CREATE TABLE discovered_videos(dummy INTEGER)")
	if _, err := New(store, remote.New(nil)); err == nil {
		t.Fatal("expected migration conflict")
	}
	var version, n int
	if err := store.WithLibrary(func(db *sql.DB) error {
		if e := db.QueryRow("PRAGMA user_version").Scan(&version); e != nil {
			return e
		}
		return db.QueryRow("SELECT COUNT(*) FROM follows").Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	if version != 1 || n != 1 {
		t.Fatal("migration did not roll back", version, n)
	}
	uploadSQL(t, store, "DROP TABLE discovered_videos")
	uploadSQL(t, store, "INSERT INTO caches(space,key,payload) VALUES('unknown','bad','{}')")
	if _, err := New(store, remote.New(nil)); err == nil {
		t.Fatal("invalid old data accepted")
	}
	_ = store.WithLibrary(func(db *sql.DB) error { return db.QueryRow("PRAGMA user_version").Scan(&version) })
	if version != 1 {
		t.Fatal("invalid legacy data was upgraded", version)
	}
	uploadSQL(t, store, "DELETE FROM caches WHERE space='unknown'")
	restarted, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	if restarted.List("creator", "", 1).Total != 1 {
		t.Fatal("old follows lost")
	}
	if err = store.WithLibrary(func(db *sql.DB) error { return db.QueryRow("PRAGMA user_version").Scan(&version) }); err != nil || version != 3 {
		t.Fatal(version, err)
	}
}

func TestUploadsDirectorySwitchKeepsConfigAndCheckpoint(t *testing.T) {
	store, s := sqliteLibrary(t)
	original := store.DirectoryInfo().Directory
	_, _ = s.Add("creator", "123")
	setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.LookbackDays = 14; c.NewUploads.MaxPagesPerRound = 1 })
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		return bilibili.Page{Total: 31, Videos: uploadRows(30)}, nil
	}})
	runUploads(t, s)
	target := t.TempDir()
	if e := store.SwitchDirectory(target); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(original, "config.json"), []byte("invalid original"), 0600); e != nil {
		t.Fatal(e)
	}
	c, path, problem := s.reloadBackground()
	if problem != "" || c.NewUploads.LookbackDays != 14 || !strings.HasPrefix(path, target) {
		t.Fatal(c, path, problem)
	}
	checks, _, e := s.UploadChecks(1, 20)
	if e != nil || checks[0].Page != 2 || checks[0].Completed != 0 {
		t.Fatal("checkpoint not copied", checks, e)
	}
	page, e := s.NewUploads("", "", 1, 20)
	if e != nil || page.Total != 30 {
		t.Fatal(page, e)
	}
}

func TestCombinedConfigUpgradeAndDeletion(t *testing.T) {
	store, s := sqliteLibrary(t)
	dir := store.DirectoryInfo().Directory
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	old := defaultBackgroundConfig()
	old.NewUploads.LookbackDays = 42
	b, _ := json.Marshal(old)
	original := filepath.Join(dir, "config", "client.json")
	if err := os.WriteFile(original, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.records.WithLibrary(func(db *sql.DB) error {
		_, err := db.Exec("UPDATE uploads_runtime SET config_seen=1 WHERE id=1")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	v, file, problem := s.reloadBackground()
	if problem != "" || v != old || file != filepath.Join(dir, "config.json") {
		t.Fatal(v, file, problem)
	}
	if previous, err := os.ReadFile(original); err != nil || string(previous) != string(b) {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, problem = restarted.reloadBackground(); problem == "" {
		t.Fatal("删除统一配置后不应恢复原配置")
	}
}

func TestBackgroundConfigStrictValidation(t *testing.T) {
	data, _ := json.Marshal(defaultBackgroundConfig())
	if _, e := parseBackgroundConfig(data); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{
		strings.Replace(string(data), `"version":1`, `"version":1,"extra":true`, 1),
		strings.Replace(string(data), `"enabled":true`, `"enabled":true,"enabled":false`, 1),
		strings.Replace(string(data), `"enabled":true`, `"enabled":null`, 1),
		strings.Replace(string(data), `"lookback_days":7`, `"lookback_days":0`, 1),
		strings.Replace(string(data), `"check_interval_hours":12`, `"check_interval_hours":721`, 1),
		string(data) + `{}`,
	} {
		if _, e := parseBackgroundConfig([]byte(bad)); e == nil {
			t.Fatal("accepted invalid configuration", bad)
		}
	}
}

func TestSavedUploadFollowDoesNotReAddAfterRemoval(t *testing.T) {
	_, s := sqliteLibrary(t)
	f, e := s.Add("video", uploadID(1))
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Remove("video", f.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.followSaved(context.Background(), f); e == nil {
		t.Fatal("removed follow confirmed")
	}
	if s.List("video", "", 1).Total != 0 {
		t.Fatal("confirmation re-added removed video")
	}
}

type blockingHistory struct{ started chan struct{} }

func (f blockingHistory) HistorySync(ctx context.Context) (scanner.HistorySyncResult, error) {
	close(f.started)
	<-ctx.Done()
	return scanner.HistorySyncResult{}, ctx.Err()
}
func (blockingHistory) CheckInteractions(context.Context, int) (scanner.InteractionResult, error) {
	return scanner.InteractionResult{}, nil
}
func (blockingHistory) HistoryVideosFiltered(int, int, int, func(string) bool) scanner.HistoryVideoPage {
	return scanner.HistoryVideoPage{}
}
func (blockingHistory) HistoryBusy() bool { return false }

func TestBackgroundHistoryDoesNotBlockUploadsAndCancels(t *testing.T) {
	_, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "123")
	history := blockingHistory{started: make(chan struct{})}
	s.interactions = history
	cfg := defaultInteractionConfig()
	cfg.Enabled = true
	if _, err := s.SetInteractionSettings(cfg); err != nil {
		t.Fatal(err)
	}
	called := make(chan struct{}, 1)
	var count atomic.Int32
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		count.Add(1)
		called <- struct{}{}
		return bilibili.Page{}, nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.RunBackground(ctx); close(done) }()
	defer cancel()
	select {
	case <-called:
	case <-time.After(3 * time.Second):
		t.Fatal("history blocked independent upload slot")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("background did not wait and cancel workers")
	}
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
}

// seedUploadCapacity 用真实 SQLite 一次性生成有来源的候选，不请求平台。
func seedUploadCapacity(t *testing.T, store *localstate.Store, count int) {
	t.Helper()
	now := time.Now()
	uploadSQL(t, store, `WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<?)
INSERT INTO discovered_videos SELECT printf('capacity-%06d', n), ?, '', '', NULL, ?, ? FROM seq`, count, now.Unix(), now.UnixMilli(), now.UnixMilli())
	uploadSQL(t, store, "INSERT INTO creator_video_sources SELECT '2',video_id,'seed' FROM discovered_videos")
}

func uploadCacheCount(t *testing.T, store *localstate.Store, statement string, args ...any) int {
	t.Helper()
	var count int
	if err := store.WithLibrary(func(db *sql.DB) error { return db.QueryRow(statement, args...).Scan(&count) }); err != nil {
		t.Fatal(err)
	}
	return count
}

func startCapacityUpload(t *testing.T, store *localstate.Store, s *Service, rows []bilibili.Video) {
	t.Helper()
	setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.MaxPagesPerRound = 1 })
	s.SetUploadSource(&uploadStub{fetch: func(_ context.Context, uid string, page int) (bilibili.Page, error) {
		if uid != "1" || page != 1 {
			t.Fatalf("unexpected target: %s page %d", uid, page)
		}
		return bilibili.Page{Total: len(rows), Videos: rows}, nil
	}})
	// 选择任务只考虑仍关注的 UP。让填充缓存的来源保持关注但尚未到期。
	if err := s.seedUploads(); err != nil {
		t.Fatal(err)
	}
	uploadSQL(t, store, "UPDATE upload_checks SET checked=?,completed_days=7 WHERE creator_id='2'", time.Now().UnixMilli())
	runUploads(t, s)
}

func TestUploadsCacheStartsExpiryAboveHighWater(t *testing.T) {
	for _, tc := range []struct {
		name          string
		initial, want int
		expired       int
	}{
		{"exactly 80 percent", 79999, 80000, 1},
		{"over 80 percent", 80000, 80000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, s := sqliteLibrary(t)
			_, _ = s.Add("creator", "1")
			_, _ = s.Add("creator", "2")
			seedUploadCapacity(t, store, tc.initial)
			uploadSQL(t, store, "UPDATE discovered_videos SET published=? WHERE video_id='capacity-000001'", time.Now().Add(-91*24*time.Hour).Unix())
			uploadSQL(t, store, "UPDATE creator_video_sources SET creator_id='9' WHERE video_id='capacity-000002'")
			startCapacityUpload(t, store, s, uploadRows(1))

			if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM discovered_videos"); n != tc.want {
				t.Fatalf("cache count %d, want %d", n, tc.want)
			}
			if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM discovered_videos WHERE video_id='capacity-000001'"); n != tc.expired {
				t.Fatalf("expired rows %d, want %d", n, tc.expired)
			}
			if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM discovered_videos WHERE video_id='capacity-000002'"); n != 1 {
				t.Fatal("unfollowed cache removed despite room for the page")
			}
		})
	}
}

func TestUploadsFullCacheReclaimsOnlyNeededUnfollowedRows(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	_, _ = s.Add("creator", "2")
	_, _ = s.Add("creator", "9")
	seedUploadCapacity(t, store, 100000)
	uploadSQL(t, store, "UPDATE discovered_videos SET published=? WHERE video_id='capacity-000001'", time.Now().Add(-91*24*time.Hour).Unix())
	uploadSQL(t, store, "UPDATE discovered_videos SET published=? WHERE video_id='capacity-000002'", time.Now().Add(-2*24*time.Hour).Unix())
	uploadSQL(t, store, "UPDATE creator_video_sources SET creator_id='9' WHERE video_id IN ('capacity-000002','capacity-000003')")
	uploadSQL(t, store, "INSERT INTO creator_video_sources VALUES ('9','capacity-000004','shared')")
	if err := s.Remove("creator", "9"); err != nil {
		t.Fatal(err)
	}
	if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM discovered_videos"); n != 100000 {
		t.Fatal("unfollow eagerly removed cached data")
	}

	rows := uploadRows(2)
	startCapacityUpload(t, store, s, rows)

	if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM discovered_videos"); n != 100000 {
		t.Fatalf("cache count %d", n)
	}
	for _, id := range []string{rows[0].ID, rows[1].ID, "capacity-000003", "capacity-000004"} {
		if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM discovered_videos WHERE video_id=?", id); n != 1 {
			t.Errorf("missing new, warm, or shared video %s", id)
		}
	}
	for _, id := range []string{"capacity-000001", "capacity-000002"} {
		if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM creator_video_sources WHERE video_id=?", id); n != 0 {
			t.Errorf("evicted video left source links: %s", id)
		}
	}
	if n := uploadCacheCount(t, store, "SELECT checked FROM upload_checks WHERE creator_id='1'"); n == 0 {
		t.Fatal("new page was not committed and marked complete")
	}
	if _, err := s.Add("creator", "9"); err != nil {
		t.Fatal(err)
	}
	if page, err := s.NewUploads("", "9", 1, 20); err != nil || page.Total != 2 {
		t.Fatalf("refollow did not recover remaining warm and shared videos: total %d, %v", page.Total, err)
	}
}

func TestUploadsFullActiveCacheKeepsPageIncomplete(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	_, _ = s.Add("creator", "2")
	seedUploadCapacity(t, store, 100000)
	rows := uploadRows(1)
	startCapacityUpload(t, store, s, rows)

	if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM discovered_videos"); n != 100000 {
		t.Fatalf("active cache changed: %d", n)
	}
	if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM discovered_videos WHERE video_id=?", rows[0].ID); n != 0 {
		t.Fatal("overflowing page was committed")
	}
	if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM upload_checks WHERE creator_id='1' AND checked=0 AND failures=1 AND error<>''"); n != 1 {
		t.Fatal("overflow should keep the page incomplete and register a failure")
	}
}

func TestUploadsSkipsUnfollowedDueTargetWithoutDeletingCache(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "9")
	rows := uploadRows(1)
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		return bilibili.Page{Total: 1, Videos: rows}, nil
	}})
	runUploads(t, s)
	uploadSQL(t, store, "UPDATE upload_checks SET checked=0 WHERE creator_id='9'")
	if err := s.Remove("creator", "9"); err != nil {
		t.Fatal(err)
	}
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		t.Fatal("unfollowed target was queried")
		return bilibili.Page{}, nil
	}})
	runUploads(t, s)

	if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM discovered_videos WHERE video_id=?", rows[0].ID); n != 1 {
		t.Fatal("unfollowed UP's cached video was eagerly deleted")
	}
}

func TestUploadsTotalChangeRestartsWithoutLosingOldSources(t *testing.T) {
	for _, changeAt := range []string{"third page", "first-page confirmation"} {
		t.Run(changeAt, func(t *testing.T) {
			store, s := sqliteLibrary(t)
			if _, err := s.Add("creator", "123"); err != nil {
				t.Fatal(err)
			}
			rows := uploadRows(91)
			// 上轮已缓存第 61 条；本轮读过第 2 页后，原第 40 条消失，首页不变。
			uploadSQL(t, store, "INSERT INTO discovered_videos VALUES(?,?,?,?,?,?,?)", rows[60].ID, rows[60].PublishedAt, "old candidate", "", nil, 0, 0)
			uploadSQL(t, store, "INSERT INTO creator_video_sources VALUES('123',?,'previous-scan')", rows[60].ID)
			shorter := append(append([]bilibili.Video(nil), rows[:39]...), rows[40:]...)
			setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.MaxPagesPerRound = 1 })
			var calls []int
			fake := &uploadStub{fetch: func(_ context.Context, _ string, page int) (bilibili.Page, error) {
				calls = append(calls, page)
				current := rows
				if len(calls) >= 5 || changeAt == "third page" && len(calls) >= 3 {
					current = shorter
				}
				start := (page - 1) * bilibili.PageSize
				return bilibili.Page{Total: len(current), Videos: current[start:min(start+bilibili.PageSize, len(current))]}, nil
			}}
			s.SetUploadSource(fake)
			runUploads(t, s)
			runUploads(t, s)
			// 总数基线需跨 Service 重建继续生效。
			restarted, err := New(store, remote.New(nil))
			if err != nil {
				t.Fatal(err)
			}
			s = restarted
			s.SetUploadSource(fake)
			runUploads(t, s)
			if changeAt == "first-page confirmation" {
				runUploads(t, s) // 原来有四页。
				runUploads(t, s)
			}
			checks, _, err := s.UploadChecks(1, 20)
			if err != nil || len(checks) != 1 || checks[0].Page != 1 || checks[0].Completed != 0 {
				t.Fatalf("unstable scan was not restarted: %+v, %v", checks, err)
			}
			if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM creator_video_sources WHERE creator_id='123' AND video_id=?", rows[60].ID); n != 1 {
				t.Fatal("unstable scan removed a previously cached source")
			}
			if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM creator_video_sources WHERE creator_id='123' AND video_id=?", rows[0].ID); n != 1 {
				t.Fatal("unstable scan removed a page already collected")
			}
			runUploads(t, s)
			if got := calls[len(calls)-1]; got != 1 {
				t.Fatalf("next round requested page %d, want page 1", got)
			}
			runUploads(t, s) // 第 2 页包含之前被跳过的第 61 条。
			runUploads(t, s) // 第 3 页。
			runUploads(t, s) // 首页复核。
			checks, _, err = s.UploadChecks(1, 20)
			if err != nil || len(checks) != 1 || checks[0].Completed == 0 {
				t.Fatalf("stable rescan did not complete: %+v, %v", checks, err)
			}
			if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM creator_video_sources WHERE creator_id='123' AND video_id=? AND scan_id<>'previous-scan'", rows[60].ID); n != 1 {
				t.Fatal("stable rescan did not recover the skipped video")
			}
		})
	}
}

func TestUploadsSchemaTwoUpgradeRestartsLegacyScanAndKeepsCache(t *testing.T) {
	store, s := sqliteLibrary(t)
	if _, err := s.Add("creator", "123"); err != nil {
		t.Fatal(err)
	}
	setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.MaxPagesPerRound = 1 })
	rows := uploadRows(31)
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		return bilibili.Page{Total: len(rows), Videos: rows[:30]}, nil
	}})
	runUploads(t, s)
	uploadSQL(t, store, "ALTER TABLE upload_checks DROP COLUMN scan_total; PRAGMA user_version=2")
	upgraded, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	if version := uploadCacheCount(t, store, "PRAGMA user_version"); version != 3 {
		t.Fatalf("schema version %d, want 3", version)
	}
	checks, _, err := upgraded.UploadChecks(1, 20)
	if err != nil || len(checks) != 1 || checks[0].Page != 1 || checks[0].Completed != 0 {
		t.Fatalf("old checkpoint was not reset: %+v, %v", checks, err)
	}
	if n := uploadCacheCount(t, store, "SELECT COUNT(*) FROM creator_video_sources WHERE creator_id='123'"); n != 30 {
		t.Fatalf("upgrade dropped cached sources: %d", n)
	}
	upgraded.SetUploadSource(&uploadStub{fetch: func(_ context.Context, _ string, page int) (bilibili.Page, error) {
		if page != 1 {
			t.Fatalf("requested legacy checkpoint page %d", page)
		}
		return bilibili.Page{Total: len(rows), Videos: rows[:30]}, nil
	}})
	runUploads(t, upgraded)
	if n := uploadCacheCount(t, store, "SELECT scan_total FROM upload_checks WHERE creator_id='123'"); n != len(rows) {
		t.Fatalf("missing fresh scan baseline: %d", n)
	}
}
