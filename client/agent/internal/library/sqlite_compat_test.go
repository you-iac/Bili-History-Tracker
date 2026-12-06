// sqlite_compat_test.go 用相同旧档案核对分页/缓存语义，覆盖超限旧库与不可读新库的恢复边界。
package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/localstate"
	"bili-history-tracker/client/agent/internal/remote"
)

func TestSQLiteCatalogMatchesLegacy(t *testing.T) {
	store, err := localstate.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	v := state{Version: 1, Follows: []Follow{}, Current: map[string]CurrentView{}}
	at := time.Now().Add(-time.Hour).UTC()
	for n := range 35 {
		kind, id := "video", capacityVideoID(n+1)
		if n%3 == 0 {
			kind, id = "creator", fmt.Sprint(n+1)
		}
		metric := int64(n)
		views := int64(100 - n)
		item := remote.Item{Kind: kind, ID: id, Name: fmt.Sprintf("资料 %02d", n), OwnerID: "1", OwnerName: "UP", Metric: &metric, VideoViews: &views, PublishedAt: int64(n), ObservedAt: int64(n)}
		if n%5 == 0 {
			item.Metric = nil
			item.VideoViews = nil
			item.PublishedAt = 0
		}
		v.Follows = append(v.Follows, Follow{Kind: kind, ID: id, Identity: fmt.Sprint(n), AddedAt: at.Add(time.Duration(n) * time.Millisecond), Pending: n%2 == 0, Summary: &item})
	}
	v.Follows = append(v.Follows, Follow{Kind: "video", ID: "BV17x411w7KC", Identity: "scan", AddedAt: at})
	if err = store.SaveLibrary(v); err != nil {
		t.Fatal(err)
	}
	modern, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	memory := &currentStore{}
	if err = memory.SaveLibrary(v); err != nil {
		t.Fatal(err)
	}
	legacy, err := New(memory, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"", "creator", "video"} {
		for _, order := range []string{"added", "popular", "views", "hot", "published", "observed", "title"} {
			for _, q := range []string{"", "资料 0", "1"} {
				a, b := legacy.ListCatalog(kind, q, 2, 12, false, order, ""), modern.ListCatalog(kind, q, 2, 12, false, order, "")
				if !reflect.DeepEqual(a, b) {
					ids := func(p Page) []string {
						result := []string{}
						for _, f := range p.Items {
							result = append(result, f.ID)
						}
						return result
					}
					t.Fatalf("catalog mismatch kind=%s order=%s q=%s old=%v new=%v totals=%d/%d", kind, order, q, ids(a), ids(b), a.Total, b.Total)
				}
			}
		}
	}
	metric := int64(777)
	scanned := []bilibili.Video{{ID: "BV17x411w7KC", Title: "扫描上下文", Views: &metric, PublishedAt: 99}}
	for _, q := range []string{"", "扫描"} {
		a, b := legacy.ListCatalog("video", q, 1, 12, false, "views", "123", scanned), modern.ListCatalog("video", q, 1, 12, false, "views", "123", scanned)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("scan context mismatch: %+v %+v", a, b)
		}
	}
	source := currentFunc(func(context.Context, string, string) (bilibili.Metadata, error) {
		t.Fatal("list requested platform")
		return bilibili.Metadata{}, nil
	})
	legacy.current, modern.current = source, source
	for _, kind := range []string{"", "creator", "video"} {
		for _, order := range []string{"views", "published"} {
			a, b := legacy.ListCatalog(kind, "", 1, 12, false, order, ""), modern.ListCatalog(kind, "", 1, 12, false, order, "")
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("local stats mismatch kind=%s sort=%s old=%+v new=%+v", kind, order, a, b)
			}
		}
	}
}

func TestSQLiteCreatorTotalsPreserveIntegerPrecisionAndUnknown(t *testing.T) {
	_, s := sqliteLibrary(t)
	s.current = currentFunc(func(context.Context, string, string) (bilibili.Metadata, error) {
		t.Fatal("unexpected platform")
		return bilibili.Metadata{}, nil
	})
	next := s.copyState()
	at := time.Now()
	for _, id := range []string{"1", "2", "3", "4"} {
		next.Follows = append(next.Follows, Follow{Kind: "creator", ID: id, Identity: id, AddedAt: at})
	}
	values := []int64{math.MaxInt64, 1, math.MaxInt64, 10000000000000001, 10000000000000000}
	owners := []string{"1", "1", "2", "3", "4"}
	for i, value := range values {
		id := capacityVideoID(i + 1)
		metric := value
		next.Follows = append(next.Follows, Follow{Kind: "video", ID: id, Identity: id, AddedAt: at, Summary: &remote.Item{Kind: "video", ID: id, OwnerID: owners[i], Metric: &metric}})
	}
	if err := s.save(next); err != nil {
		t.Fatal(err)
	}
	data := s.ListCatalog("creator", "", 1, 12, false, "views", "")
	if data.Error != "" || len(data.Items) != 4 {
		t.Fatal(data)
	}
	for index, id := range []string{"2", "3", "4", "1"} {
		if data.Items[index].ID != id {
			t.Fatalf("incorrect exact/unknown order: %+v", data.Items)
		}
	}
	if data.Items[3].Summary.VideoViews != nil {
		t.Fatal("overflow became a real value")
	}
}

func TestSQLiteCacheProjectionPreservesConfirmationGeneration(t *testing.T) {
	store, s := sqliteLibrary(t)
	if _, err := s.Add("creator", "1"); err != nil {
		t.Fatal(err)
	}
	f, base, err := s.find("creator", "1")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	if _, err = s.update(f, base, func(f *Follow) { f.CheckedAt = &at; f.Pending = false; f.Status = &remote.Status{Tracking: true} }); err != nil {
		t.Fatal(err)
	}
	for _, restart := range []bool{false, true} {
		if restart {
			s, err = New(store, remote.New(nil))
			if err != nil {
				t.Fatal(err)
			}
		}
		next := s.copyState()
		next.Current = map[string]CurrentView{"creator:1": {Available: true, Source: "platform", Item: remote.Item{Kind: "creator", ID: "1", Name: "缓存资料", ObservedAt: time.Now().UnixMilli()}}}
		if err = s.save(next); err != nil {
			t.Fatal(err)
		}
		f, _, err = s.find("creator", "1")
		if err != nil {
			t.Fatal(err)
		}
		if (f.CheckedAt == nil) != restart {
			t.Fatal("cache write changed confirmation generation", restart, f)
		}
		if p := s.List("creator", "缓存", 1); p.Error != "" || p.Total != 1 {
			t.Fatal(p)
		}
	}
}

func TestSQLiteLegacyOverTenThousandAndNewLimit(t *testing.T) {
	store, err := localstate.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	v := state{Version: 1}
	for n := range 10001 {
		v.Follows = append(v.Follows, Follow{Kind: "creator", ID: fmt.Sprint(n + 1), AddedAt: time.Now(), Pending: true})
	}
	if err = store.SaveLibrary(v); err != nil {
		t.Fatal(err)
	}
	s, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	if s.Dashboard().Creators != 10001 {
		t.Fatal("ten-thousand limit retained")
	}
	if _, err = s.Add("creator", "10002"); err != nil {
		t.Fatal("could not add beyond old limit", err)
	}
}

func TestSQLiteCorruptionDoesNotRestoreStaleJSON(t *testing.T) {
	dir := t.TempDir()
	store, err := localstate.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SaveLibrary(state{Version: 1}); err != nil {
		t.Fatal(err)
	}
	s, err := New(store, remote.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Add("creator", "1"); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "library.db"), []byte("broken database"), 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := localstate.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err = New(reopened, remote.New(nil)); err == nil {
		t.Fatal("silently restored stale JSON")
	}
}

func TestSQLiteDirectoryCommitFailureLeavesOldLibraryActive(t *testing.T) {
	store, s := sqliteLibrary(t)
	anchor := store.DirectoryInfo().Directory
	if _, err := s.Add("creator", "1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(anchor, "location.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.SwitchDirectory(filepath.Join(t.TempDir(), "target")); err == nil {
		t.Fatal("pointer failure ignored")
	}
	if store.DirectoryInfo().Directory != anchor {
		t.Fatal("failure switched directory")
	}
	if _, err := s.Add("creator", "2"); err != nil {
		t.Fatal("old database no longer writable", err)
	}
	if s.Dashboard().Creators != 2 {
		t.Fatal(s.Dashboard())
	}
}

func TestSQLiteUnreadableLibraryIsNotAnEmptySuccess(t *testing.T) {
	store, s := sqliteLibrary(t)
	if err := store.WithLibrary(func(db *sql.DB) error { _, err := db.Exec("ALTER TABLE follows RENAME TO inaccessible"); return err }); err != nil {
		t.Fatal(err)
	}
	if data := s.List("video", "", 1); data.Error == "" {
		t.Fatal("read failure reported an empty list")
	}
	if _, err := s.Add("creator", "1"); err == nil {
		t.Fatal("write after failed count reported success")
	}
	if _, err := s.CurrentCache("creator", "1"); err == nil {
		t.Fatal("failed lookup reported not followed")
	}
}

func TestSQLiteBatchReadFailureDoesNotContactServer(t *testing.T) {
	store, s := sqliteLibrary(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		writeBatchConfirmation(w, []remote.BatchTarget{{Kind: "video", ID: "BV17x411w7KC"}}, "", 1)
	}))
	defer server.Close()
	if err := s.Configure(server.URL); err != nil {
		t.Fatal(err)
	}
	if err := store.WithLibrary(func(db *sql.DB) error { _, err := db.Exec("DROP TABLE follow_details"); return err }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FollowBatch(context.Background(), []string{"BV17x411w7KC"}, "", nil); err == nil {
		t.Fatal("broken local lookup was accepted")
	}
	if requests.Load() != 0 {
		t.Fatal("local read failure still sent server requests", requests.Load())
	}
}

func TestSQLiteSummaryReadFailureIsReported(t *testing.T) {
	for _, local := range []bool{false, true} {
		t.Run(fmt.Sprint(local), func(t *testing.T) {
			store, s := sqliteLibrary(t)
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(500) }))
			defer server.Close()
			if err := s.Configure(server.URL); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Add("creator", "1"); err != nil {
				t.Fatal(err)
			}
			if local {
				s.current = currentFunc(func(context.Context, string, string) (bilibili.Metadata, error) {
					requests.Add(1)
					return bilibili.Metadata{}, fmt.Errorf("unexpected platform request")
				})
			}
			if err := store.WithLibrary(func(db *sql.DB) error { _, err := db.Exec("DROP TABLE follow_details"); return err }); err != nil {
				t.Fatal(err)
			}
			for _, ids := range [][]string{nil, {"1"}} {
				count, err := s.SyncSummaries(context.Background(), "creator", ids...)
				if err == nil || count != 0 {
					t.Fatalf("local read failure reported success: count=%d err=%v", count, err)
				}
			}
			if requests.Load() != 0 {
				t.Fatal("local read failure still performed network requests", requests.Load())
			}
		})
	}
}

func TestSQLiteSummaryLookupFailureAfterNetworkIsReported(t *testing.T) {
	for _, local := range []bool{false, true} {
		t.Run(fmt.Sprint(local), func(t *testing.T) {
			store, s := sqliteLibrary(t)
			breakReads := func() {
				t.Helper()
				if err := store.WithLibrary(func(db *sql.DB) error { _, err := db.Exec("DROP TABLE follow_details"); return err }); err != nil {
					t.Error(err)
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/targets/status":
					json.NewEncoder(w).Encode(remote.Status{Kind: "creator", ID: "1", Tracking: true, TrackingState: "active"})
				case "/creators":
					breakReads()
					json.NewEncoder(w).Encode(remote.Catalog{Page: 1, Limit: 18, Total: 1, Items: []remote.Item{{Kind: "creator", ID: "1", Name: "returned metadata"}}})
				default:
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			if !local {
				if err := s.Configure(server.URL); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.Add("creator", "1"); err != nil {
				t.Fatal(err)
			}
			if local {
				s.current = currentFunc(func(context.Context, string, string) (bilibili.Metadata, error) {
					breakReads()
					return currentData("creator", "1"), nil
				})
			}
			count, err := s.SyncSummaries(context.Background(), "creator", "1")
			var failure *Error
			if count != 0 || !errors.As(err, &failure) || failure.Status != 500 {
				t.Fatalf("lookup failure after network was hidden: count=%d err=%v", count, err)
			}
		})
	}
}
