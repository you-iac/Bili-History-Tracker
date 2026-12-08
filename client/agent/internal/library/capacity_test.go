// capacity_test.go 在隔离库验证一万至十万项的实际分页、启动与按项写入，禁止请求上游。
package library

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/localstate"
	"bili-history-tracker/client/agent/internal/remote"
)

func capacityVideoID(n int) string {
	const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	value := []byte("BV1111111111")
	for i := len(value) - 1; n > 0 && i >= 2; i-- {
		value[i] = alphabet[n%len(alphabet)]
		n /= len(alphabet)
	}
	return string(value)
}

func seedCapacity(t *testing.T, s *Service, count int) {
	t.Helper()
	next := s.copyState()
	at := time.Now().Add(-24 * time.Hour).UTC()
	for n := range count {
		kind, id := "video", capacityVideoID(n+1)
		if n%10 == 0 {
			kind, id = "creator", fmt.Sprint(n+1)
		}
		metric := int64(n)
		item := remote.Item{Kind: kind, ID: id, Name: fmt.Sprintf("容量资料 %06d", n), Metric: &metric, OwnerID: "1", PublishedAt: at.UnixMilli() + int64(n), ObservedAt: at.UnixMilli()}
		next.Follows = append(next.Follows, Follow{Kind: kind, ID: id, Identity: fmt.Sprint(n), AddedAt: at.Add(time.Duration(n) * time.Millisecond), Pending: true, Summary: &item})
	}
	if err := s.save(next); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteCapacity(t *testing.T) {
	if testing.Short() {
		t.Skip("capacity scenarios require the full test run")
	}
	for _, count := range []int{10000, 50000, 100000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			store, s := sqliteLibrary(t)
			seedStart := time.Now()
			seedCapacity(t, s, count)
			seedTime := time.Since(seedStart)
			dir := store.DirectoryInfo().Directory
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			runtime.GC()
			var before runtime.MemStats
			runtime.ReadMemStats(&before)
			var peak atomic.Uint64
			peak.Store(before.HeapAlloc)
			done, stopped := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(stopped)
				timer := time.NewTicker(5 * time.Millisecond)
				defer timer.Stop()
				for {
					select {
					case <-done:
						return
					case <-timer.C:
						var sample runtime.MemStats
						runtime.ReadMemStats(&sample)
						if sample.HeapAlloc > peak.Load() {
							peak.Store(sample.HeapAlloc)
						}
					}
				}
			}()
			start := time.Now()
			reopened, err := localstate.Open(dir)
			if err != nil {
				close(done)
				<-stopped
				t.Fatal(err)
			}
			defer reopened.Close()
			s, err = New(reopened, remote.New(nil))
			startup := time.Since(start)
			if err != nil {
				close(done)
				<-stopped
				t.Fatal(err)
			}
			if len(s.state.Follows) != 0 {
				t.Fatal("loaded all follows into state")
			}
			d := s.Dashboard()
			if d.Error != "" || d.Creators+d.Videos != count {
				t.Fatal(d)
			}
			samples := []time.Duration{}
			for _, order := range []string{"added", "popular", "title", "published"} {
				for page := 1; page <= 5; page++ {
					start = time.Now()
					data := s.ListCatalog("video", "", page, 48, false, order, "")
					samples = append(samples, time.Since(start))
					if data.Error != "" || data.Total != count-count/10 || len(data.Items) != 48 || data.Page != page {
						t.Fatal(order, data.Error, data.Total, len(data.Items), data.Page)
					}
				}
			}
			slices.Sort(samples)
			p95 := samples[(len(samples)-1)*95/100]
			start = time.Now()
			searched := s.ListCatalog("video", "容量资料 000001", 1, 48, false, "title", "")
			searchTime := time.Since(start)
			if searched.Error != "" || searched.Total != 1 || searched.Items[0].ID != capacityVideoID(2) {
				t.Fatal(searched)
			}
			f, base, err := s.find("video", capacityVideoID(2))
			if err != nil {
				t.Fatal(err)
			}
			var changesBefore, changesAfter int
			if err = reopened.WithLibrary(func(db *sql.DB) error { return db.QueryRow("SELECT total_changes()").Scan(&changesBefore) }); err != nil {
				t.Fatal(err)
			}
			bytesBefore := processWriteBytes(t)
			start = time.Now()
			_, err = s.update(f, base, func(f *Follow) { f.LastError = "capacity update" })
			updateTime := time.Since(start)
			bytesAfter := processWriteBytes(t)
			if err != nil {
				t.Fatal(err)
			}
			if err = reopened.WithLibrary(func(db *sql.DB) error { return db.QueryRow("SELECT total_changes()").Scan(&changesAfter) }); err != nil {
				t.Fatal(err)
			}
			if changesAfter-changesBefore != 1 {
				t.Fatal("single update changed unrelated rows", changesAfter-changesBefore)
			}
			close(done)
			<-stopped
			info, err := os.Stat(filepath.Join(dir, "library.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("count=%d seed=%s cold_start=%s list_p95=%s search=%s single_update=%s update_rows=%d process_write_bytes=%d sampled_heap_growth=%d db_bytes=%d", count, seedTime, startup, p95, searchTime, updateTime, changesAfter-changesBefore, bytesAfter-bytesBefore, peak.Load()-before.HeapAlloc, info.Size())
			if count == maxFollows {
				if _, err = s.Add("creator", "100001"); err == nil {
					t.Fatal("new-follow limit missing")
				}
				if err = s.Remove("video", capacityVideoID(2)); err != nil {
					t.Fatal(err)
				}
				if _, err = s.Add("creator", "100001"); err != nil {
					t.Fatal("capacity not reclaimed", err)
				}
				next := s.copyState()
				next.Follows = []Follow{{Kind: "creator", ID: "100002", Identity: "over-limit", AddedAt: time.Now(), Pending: true}}
				if err = s.save(next); err != nil {
					t.Fatal(err)
				}
				s, err = New(reopened, remote.New(nil))
				if err != nil || s.Dashboard().Creators+s.Dashboard().Videos != maxFollows+1 {
					t.Fatal("existing over-limit library could not be read", err)
				}
				if _, err = s.Add("creator", "100003"); err == nil {
					t.Fatal("over-limit library accepted another new follow")
				}
				if err = s.Remove("creator", "100002"); err != nil {
					t.Fatal("over-limit library could not remove a follow", err)
				}
			}
		})
	}
}
