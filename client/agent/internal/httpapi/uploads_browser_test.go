// uploads_browser_test.go 提供显式启用的隔离浏览器验收夹具，不使用真实 Cookie 或平台。
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/library"
	"bili-history-tracker/client/agent/internal/localstate"
	"bili-history-tracker/client/agent/internal/remote"
	"bili-history-tracker/client/agent/internal/scanner"
)

type uploadsBrowserPlatform struct {
	platformStub
	published int64
}

func (p uploadsBrowserPlatform) Videos(_ context.Context, _, uid string, _ int, _ bilibili.Keys) (bilibili.Page, error) {
	if uid != "123" {
		n, _ := strconv.Atoi(uid)
		const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
		// 其他 UP 位于 123 的第一、第二条投稿之间，关注第一条即可暴露跨页跳动。
		return bilibili.Page{Total: 1, Videos: []bilibili.Video{{ID: "BV1xx411c7m" + string(alphabet[(n-1000)%len(alphabet)]), Title: "图像札记 " + uid, PublishedAt: p.published - 30, Cover: "https://i0.hdslb.com/archive/" + uid + ".jpg"}}}, nil
	}
	rows := []bilibili.Video{}
	for i, c := range "123456789ABCDEFGHJKLMNPQRSTU" {
		views := int64(10000 + i*1280)
		rows = append(rows, bilibili.Video{ID: "BV17x411w7K" + string(c), Title: "新投稿 " + string(c), PublishedAt: p.published - int64(i)*60, Cover: "https://i0.hdslb.com/archive/" + string(c) + ".jpg", Views: &views})
	}
	rows[0].Title = "新投稿 <script>alert(1)</script>"
	rows[0].Cover = ""
	return bilibili.Page{Total: len(rows), Videos: rows}, nil
}

func (uploadsBrowserPlatform) CurrentWithCookie(_ context.Context, _, kind, id string) (bilibili.Metadata, error) {
	metric := int64(520000)
	if id == "1022" {
		metric = 10000000
	}
	name := "创作手记 " + id
	if id == "123" {
		name = "影像研究所"
	}
	if kind == "video" {
		name = "平台封面资料"
	}
	return bilibili.Metadata{Kind: kind, ID: id, Name: name, Cover: "https://i0.hdslb.com/" + kind + "/" + id + ".jpg", Metric: &metric, ObservedAt: time.Now().UnixMilli()}, nil
}

func TestBrowserNewUploads(t *testing.T) {
	manifest := os.Getenv("BHT_UPLOADS_BROWSER_FILE")
	if manifest == "" {
		t.Skip("explicit isolated browser integration")
	}
	store, e := localstate.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	scan, e := scanner.New(uploadsBrowserPlatform{published: time.Now().Unix()}, store, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer scan.Close()
	if _, e = scan.Configure(context.Background(), "SESSDATA=isolated-fixture"); e != nil {
		t.Fatal(e)
	}
	collection, e := library.New(store, remote.New(nil), scan)
	if e != nil {
		t.Fatal(e)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/targets/status" {
			_ = json.NewEncoder(w).Encode(remote.Status{Kind: "video", ID: r.URL.Query().Get("id"), Tracking: true, TrackingState: "active", Recorded: true})
		} else {
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer upstream.Close()
	if e = collection.Configure(upstream.URL); e != nil {
		t.Fatal(e)
	}
	if _, e = collection.Add("creator", "123"); e != nil {
		t.Fatal(e)
	}
	if _, e = collection.Current(context.Background(), "creator", "123", false); e != nil {
		t.Fatal(e)
	}
	for i := 1001; i <= 1022; i++ {
		id := strconv.Itoa(i)
		if _, e = collection.Add("creator", id); e != nil {
			t.Fatal(e)
		}
		if i != 1001 {
			if _, e = collection.Current(context.Background(), "creator", id, false); e != nil {
				t.Fatal(e)
			}
		}
	}
	server := httptest.NewUnstartedServer(nil)
	agent, e := New(scan, server.Listener.Addr().String(), collection, store)
	if e != nil {
		t.Fatal(e)
	}
	if e = collection.RunUploadsRound(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e = collection.RunUploadsRound(context.Background()); e != nil {
		t.Fatal(e)
	}
	completed := make(chan struct {
		OK    bool
		Error string
	}, 1)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/uploads-browser-result":
			var result struct {
				OK    bool
				Error string
			}
			_ = json.NewDecoder(r.Body).Decode(&result)
			select {
			case completed <- result:
			default:
			}
			w.WriteHeader(204)
		case "/uploads-browser-reconfigure":
			file := filepath.Join(store.DirectoryInfo().Directory, "config", "client.json")
			data, err := os.ReadFile(file)
			if r.URL.Query().Get("invalid") == "1" {
				data = []byte(`{"unknown":true}`)
			} else {
				var cfg library.BackgroundConfig
				_ = json.Unmarshal(data, &cfg)
				cfg.NewUploads.LookbackDays = 14
				cfg.NewUploads.CheckIntervalHours = 24
				cfg.NewUploads.Enabled = false
				data, _ = json.Marshal(cfg)
			}
			if err == nil {
				err = os.WriteFile(file, data, 0600)
			}
			if err != nil {
				http.Error(w, err.Error(), 500)
			} else {
				w.WriteHeader(204)
			}
		default:
			agent.ServeHTTP(w, r)
		}
	})
	server.Start()
	defer server.Close()
	data, _ := json.Marshal(map[string]string{"url": server.URL + "/#token=" + agent.BootstrapToken()})
	if e = os.WriteFile(manifest, data, 0600); e != nil {
		t.Fatal(e)
	}
	select {
	case result := <-completed:
		if !result.OK {
			t.Fatal(result.Error)
		}
	case <-time.After(180 * time.Second):
		t.Fatal("browser driver timed out")
	}
	if got := collection.List("video", "", 1).Total; got != 2 {
		t.Fatalf("two explicit browser follows were not persisted: got %d", got)
	}
}
