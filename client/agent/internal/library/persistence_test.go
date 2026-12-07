// persistence_test.go 验证真实 SQLite 的导入、单项事务、失败恢复和目录快照，不调用上游。
package library

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/localstate"
	"bili-history-tracker/client/agent/internal/remote"
)

func sqliteLibrary(t *testing.T) (*localstate.Store, *Service) {
	t.Helper()
	store, err := localstate.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	return store, s
}

func TestSQLiteLegacyImportAndAuthoritativeRestart(t *testing.T) {
	dir := t.TempDir()
	store, err := localstate.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	oldAt := time.Now().Add(-time.Hour).UTC()
	nextAt := time.Now().Add(time.Hour).UTC()
	v := state{Version: 1, ServerURL: "http://127.0.0.1:8181", Follows: []Follow{{Identity: "old-identity", Kind: "creator", ID: "123", AddedAt: oldAt, Pending: true, Attempts: 3, NextAttempt: &nextAt, NeedsAttention: true, LastCode: "RATE_LIMITED", LastError: "backoff"}}, Images: map[string]ImageRecord{}, Current: map[string]CurrentView{}}
	data, _ := json.Marshal(v)
	if err = store.SaveLibrary(v); err != nil {
		t.Fatal(err)
	}
	s, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	f, _, err := s.find("creator", "123")
	if err != nil || f.Identity != "old-identity" || !f.AddedAt.Equal(oldAt) || f.Attempts != 3 || !f.NeedsAttention || !f.NextAttempt.Equal(nextAt) {
		t.Fatal(f, err)
	}
	kept, err := os.ReadFile(filepath.Join(dir, "library.json"))
	if err != nil || !bytes.Equal(kept, data) {
		t.Fatal("original JSON changed", err)
	}
	if _, err = s.Add("creator", "456"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "library.json"), []byte("invalid old JSON"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = localstate.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err = New(store, remote.New(nil))
	if err != nil || s.Dashboard().Creators != 2 {
		t.Fatal("restart reimported old JSON", err)
	}
	if len(s.state.Follows) != 0 {
		t.Fatal("SQLite retained full follows in memory")
	}
}

func TestSQLiteImportFailureDoesNotPublishEmptyDatabase(t *testing.T) {
	dir := t.TempDir()
	store, err := localstate.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.SaveLibrary(map[string]any{"version": 1, "follows": []any{map[string]any{"kind": "creator", "id": "bad"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err = New(store, remote.New(nil)); err == nil {
		t.Fatal("invalid legacy imported")
	}
	if _, err = os.Stat(filepath.Join(dir, "library.db")); !os.IsNotExist(err) {
		t.Fatal("failed import published database", err)
	}
	if err = store.SaveLibrary(state{Version: 1, Follows: []Follow{{Kind: "creator", ID: "1", AddedAt: time.Now()}}}); err != nil {
		t.Fatal(err)
	}
	s, err := New(store, remote.New(nil))
	if err != nil || s.Dashboard().Creators != 1 {
		t.Fatal("retry failed", err)
	}
}

func TestSQLiteWritesOnlyChangedFollowAndRollsBack(t *testing.T) {
	store, s := sqliteLibrary(t)
	for _, id := range []string{"1", "2", "3"} {
		if _, err := s.Add("creator", id); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.WithLibrary(func(db *sql.DB) error {
		_, err := db.Exec(`CREATE TABLE audit(id TEXT); CREATE TRIGGER audit_follow AFTER UPDATE ON follows BEGIN INSERT INTO audit VALUES(new.id); END;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f, base, err := s.find("creator", "2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.update(f, base, func(v *Follow) { v.LastError = "changed" }); err != nil {
		t.Fatal(err)
	}
	if err = store.WithLibrary(func(db *sql.DB) error {
		var n int
		var id string
		if err := db.QueryRow("SELECT count(*),min(id) FROM audit").Scan(&n, &id); err != nil {
			return err
		}
		if n != 1 || id != "2" {
			t.Fatalf("updated unrelated follows: %d %s", n, id)
		}
		_, err := db.Exec(`CREATE TRIGGER fail_follow BEFORE UPDATE ON follows BEGIN SELECT RAISE(ABORT,'disk failure'); END;`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.update(f, base, func(v *Follow) { v.LastError = "must not persist" }); err == nil {
		t.Fatal("write failure hidden")
	}
	got, _, err := s.find("creator", "2")
	if err != nil || got.LastError != "changed" {
		t.Fatal(got, err)
	}
	if err = store.WithLibrary(func(db *sql.DB) error { _, err := db.Exec("DROP TRIGGER fail_follow"); return err }); err != nil {
		t.Fatal(err)
	}
	if err = s.Remove("creator", "2"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Add("creator", "2"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.update(f, base, func(v *Follow) { v.LastError = "stale" }); err == nil {
		t.Fatal("stale identity accepted")
	}
	if s.Dashboard().Creators != 3 {
		t.Fatal(s.Dashboard())
	}
}

func TestSQLiteDirectorySnapshotAndRestart(t *testing.T) {
	store, s := sqliteLibrary(t)
	anchor := store.DirectoryInfo().Directory
	// 显式覆盖 WAL 中仍有提交记录的情况，防止将来把快照退化成主文件复制。
	if err := store.WithLibrary(func(db *sql.DB) error { _, err := db.Exec("PRAGMA journal_mode=WAL"); return err }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("creator", "123"); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory(map[string]int{"history": 7}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveScan(map[string]int{"scan": 9}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCookie("SESSDATA=sqlite-directory-test"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := store.SwitchDirectory(target); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("creator", "456"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := localstate.Open(anchor)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	s, err = New(reopened, remote.New(nil))
	if err != nil || s.Dashboard().Creators != 2 {
		t.Fatal("switched database not authoritative", err)
	}
	if reopened.DirectoryInfo().Directory != target {
		t.Fatal(reopened.DirectoryInfo())
	}
	var history, scan map[string]int
	if err = reopened.LoadHistory(&history); err != nil || history["history"] != 7 {
		t.Fatal(history, err)
	}
	if err = reopened.LoadScan(&scan); err != nil || scan["scan"] != 9 {
		t.Fatal(scan, err)
	}
	if reopened.PersistentCookie() {
		cookie, err := reopened.LoadCookie()
		if err != nil || cookie != "SESSDATA=sqlite-directory-test" {
			t.Fatal("cookie lost", err)
		}
	}
	old, err := localstate.New(anchor)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	// 原主文件保留，目录指向使正常启动继续使用新库。
	if _, err = os.Stat(filepath.Join(anchor, "library.db")); err != nil {
		t.Fatal(err)
	}
}

func TestPendingFairnessAcrossMultipleCycles(t *testing.T) {
	for _, count := range []int{120, 1000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s, _ := New(&failingStore{}, remote.New(nil))
			s.state.ServerURL = "http://127.0.0.1:8181"
			now := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
			for n := range count {
				s.state.Follows = append(s.state.Follows, Follow{Kind: "creator", ID: fmt.Sprint(n + 1), Identity: fmt.Sprint(n + 1), AddedAt: now.Add(time.Duration(n) * time.Millisecond), Pending: n%2 == 0})
			}
			visited := map[string]bool{}
			for round := 0; round < count*2; round++ {
				for _, f := range s.pendingCandidatesLocked(now) {
					visited[f.ID] = true
					for i := range s.state.Follows {
						if s.state.Follows[i].ID == f.ID {
							checked := now
							s.state.Follows[i].CheckedAt = &checked
							s.state.Follows[i].Pending = false
							break
						}
					}
				}
				now = now.Add(30 * time.Second)
			}
			if len(visited) != count {
				t.Fatalf("queue starved: visited %d/%d", len(visited), count)
			}
		})
	}
}

func TestSQLitePendingFairnessWithContinuousArrivalsAndSkips(t *testing.T) {
	_, s := sqliteLibrary(t)
	if err := s.Configure("http://127.0.0.1:8181"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.Add(-time.Hour)
	later := now.Add(48 * time.Hour)
	next := s.copyState()
	for n := range 123 {
		id := fmt.Sprint(n + 1)
		f := Follow{Kind: "creator", ID: id, Identity: id, AddedAt: old.Add(time.Duration(n) * time.Millisecond), Pending: n%2 == 0, CheckedAt: &old, Status: &remote.Status{Tracking: n%2 != 0}}
		if n == 120 {
			f.NextAttempt = &later
		}
		if n == 121 {
			f.NeedsAttention = true
		}
		next.Follows = append(next.Follows, f)
	}
	if err := s.save(next); err != nil {
		t.Fatal(err)
	}
	s.inFlight["creator:123"] = true
	visited := map[string]bool{}
	for round := range 120 {
		if _, err := s.Add("creator", fmt.Sprint(10000+round)); err != nil {
			t.Fatal(err)
		}
		selected := s.pendingCandidatesLocked(now)
		if len(selected) > 3 {
			t.Fatal("batch grew")
		}
		next = s.copyState()
		for _, f := range selected {
			visited[f.ID] = true
			checked := now
			f.CheckedAt = &checked
			f.Pending = false
			f.Status = &remote.Status{Tracking: true}
			next.Follows = append(next.Follows, f)
		}
		if err := s.save(next); err != nil {
			t.Fatal(err)
		}
		now = now.Add(30 * time.Second)
	}
	for n := range 120 {
		if !visited[fmt.Sprint(n+1)] {
			t.Fatal("eligible original follow starved", n+1)
		}
	}
	for _, id := range []string{"121", "122", "123"} {
		if visited[id] {
			t.Fatal("ineligible follow consumed slot", id)
		}
	}
	delete(s.inFlight, "creator:123")
	selected := s.pendingCandidatesLocked(now)
	found := false
	for _, f := range selected {
		found = found || f.ID == "123"
	}
	if !found {
		t.Fatal("released follow did not rejoin", selected)
	}
}

func TestSQLiteBusyWriteIsRecoverable(t *testing.T) {
	store, s := sqliteLibrary(t)
	if err := store.WithLibrary(func(db *sql.DB) error { _, err := db.Exec("PRAGMA busy_timeout=1"); return err }); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", filepath.Join(store.DirectoryInfo().Directory, "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.SetMaxOpenConns(1)
	if _, err = other.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Add("creator", "1"); err == nil {
		t.Fatal("busy write reported success")
	}
	if _, err = other.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if s.Dashboard().Creators != 0 {
		t.Fatal("failed write became visible")
	}
	if _, err = s.Add("creator", "1"); err != nil {
		t.Fatal("write did not recover", err)
	}
}
