// sqlite_browser_test.go 以真实网页验证 JSON 升级后的关注、分页与目录切换；上游全部使用本机桩。
// 外部浏览器驱动避免 Windows 作业对子进程浏览器的限制，未显式设置时保持可选。
package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/library"
	"bili-history-tracker/client/agent/internal/localstate"
	"bili-history-tracker/client/agent/internal/remote"
	"bili-history-tracker/client/agent/internal/scanner"
)

func TestBrowserSQLiteMigration(t *testing.T) {
	readyPath := os.Getenv("BHT_SQLITE_BROWSER_URL_FILE")
	if readyPath == "" {
		t.Skip("explicit isolated SQLite browser integration")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/targets/status":
			json.NewEncoder(w).Encode(remote.Status{Kind: r.URL.Query().Get("kind"), ID: r.URL.Query().Get("id"), Tracking: true, TrackingState: "active", Recorded: true})
		case "/api/metrics/batch":
			var request struct {
				Kind string
				IDs  []string
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				w.WriteHeader(400)
				return
			}
			items := []remote.BatchMetric{}
			for _, id := range request.IDs {
				items = append(items, remote.BatchMetric{Kind: request.Kind, ID: id, Points: []remote.Point{}})
			}
			json.NewEncoder(w).Encode(map[string]any{"items": items})
		case "/creators", "/videos":
			json.NewEncoder(w).Encode(remote.Catalog{Items: []remote.Item{}, Page: 1, Limit: 18})
		default:
			w.WriteHeader(503)
			w.Write([]byte(`{"error":"isolated upstream fixture"}`))
		}
	}))
	defer upstream.Close()
	anchor := t.TempDir()
	target := filepath.Join(t.TempDir(), "moved")
	store, err := localstate.Open(anchor)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	follows := []library.Follow{}
	at := time.Now().Add(-time.Hour).UTC()
	for n := 1; n <= 40; n++ {
		id := fmt.Sprint(n)
		follows = append(follows, library.Follow{Identity: "legacy-" + id, Kind: "creator", ID: id, AddedAt: at.Add(time.Duration(n) * time.Second), Status: &remote.Status{Kind: "creator", ID: id, Tracking: true, TrackingState: "active"}, Summary: &remote.Item{Kind: "creator", ID: id, Name: "Legacy " + id}})
	}
	if err = store.SaveLibrary(map[string]any{"version": 1, "server_url": upstream.URL, "follows": follows}); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join(anchor, "library.json"))
	if err != nil {
		t.Fatal(err)
	}
	scan, err := scanner.New(platformStub{}, store, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer scan.Close()
	var mode atomic.Int32
	collection, err := library.New(store, remote.New(nil), browserMetadata{&mode})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	agent, err := New(scan, server.Listener.Addr().String(), collection, store)
	if err != nil {
		t.Fatal(err)
	}
	resultReady := make(chan struct {
		OK    bool
		Error string
	}, 1)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sqlite-browser-result" {
			var result struct {
				OK    bool
				Error string
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&result); err != nil {
				w.WriteHeader(400)
				return
			}
			select {
			case resultReady <- result:
			default:
			}
			w.WriteHeader(204)
			return
		}
		agent.ServeHTTP(w, r)
	})
	server.Start()
	defer server.Close()
	ready, _ := json.Marshal(map[string]string{"url": server.URL + "/#token=" + agent.BootstrapToken(), "target": target})
	if err = os.WriteFile(readyPath, ready, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-resultReady:
		if !result.OK {
			t.Fatal(result.Error)
		}
	case <-time.After(90 * time.Second):
		t.Fatal("SQLite browser driver timed out")
	}
	if collection.Dashboard().Creators != 41 {
		t.Fatal("browser did not persist expected follows", collection.Dashboard())
	}
	if store.DirectoryInfo().Directory != target {
		t.Fatal("browser did not switch directory")
	}
	kept, err := os.ReadFile(filepath.Join(anchor, "library.json"))
	if err != nil || !bytes.Equal(kept, original) {
		t.Fatal("upgrade modified legacy JSON", err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := localstate.Open(anchor)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restarted, err := library.New(reopened, remote.New(nil))
	if err != nil || restarted.Dashboard().Creators != 41 {
		t.Fatal("restart lost migrated writes", err)
	}
	t.Log("real browser: legacy migration, pagination/search, add/remove, directory switch, post-switch write, restart and original JSON preservation passed")
}
