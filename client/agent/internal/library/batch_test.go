// batch_test.go 验证确认后保存、失败保留未关注、未知结果核对和在途写回隔离。
package library

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/remote"
)

var batchVideoIDs = []string{"BV17x411w7KC", "BV1oa41137pj", "BV1xx411c7mD"}

func writeBatchConfirmation(w http.ResponseWriter, targets []remote.BatchTarget, fail string, limit int) {
	results := []map[string]any{}
	for i, target := range targets[:min(len(targets), limit)] {
		entry := map[string]any{"index": i, "kind": target.Kind, "id": target.ID, "ok": true, "code": "OK", "stage": "confirm", "outcome": "confirmed", "target": remote.Status{Kind: target.Kind, ID: target.ID, Tracking: true, TrackingState: "active", Recorded: true}}
		if target.ID == fail {
			entry["ok"], entry["code"], entry["error"], entry["outcome"] = false, "TARGET_BUSY", "稍后重试", "not_applied"
			delete(entry, "target")
		}
		results = append(results, entry)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"received": len(targets), "processed": len(results), "ignored": len(targets) - len(results), "results": results})
}

func TestBatchFollowOnlySavesConfirmedAndKeepsIgnored(t *testing.T) {
	var requests atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/targets" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected request", r.URL)
		}
		requests.Add(1)
		var input struct{ Targets []remote.BatchTarget }
		json.NewDecoder(r.Body).Decode(&input)
		id := ""
		if fail.Load() {
			id = batchVideoIDs[1]
		}
		writeBatchConfirmation(w, input.Targets, id, 2)
	}))
	defer server.Close()
	store := &failingStore{}
	s, _ := New(store, remote.New(nil))
	s.Configure(server.URL)
	videos := map[string]bilibili.Video{batchVideoIDs[0]: {ID: batchVideoIDs[0], Title: "扫描资料"}}
	reply, err := s.FollowBatch(context.Background(), batchVideoIDs, "123", videos)
	if err != nil || !reply.Results[0].OK || reply.Results[1].OK || reply.Results[1].Error == "" || !reply.Results[2].Ignored || s.List("video", "", 1).Total != 1 || requests.Load() != 1 {
		t.Fatal(reply, err)
	}
	f, _, _ := s.find("video", batchVideoIDs[0])
	if f.Pending || f.Status == nil || !f.Status.Tracking || f.DiscoveryOwnerID != "123" || f.Discovery.Title != "扫描资料" {
		t.Fatal(f)
	}
	fail.Store(false)
	reply, err = s.FollowBatch(context.Background(), batchVideoIDs[1:], "123", nil)
	if err != nil || !reply.Results[0].OK || !reply.Results[1].OK || s.List("video", "", 1).Total != 3 || requests.Load() != 2 {
		t.Fatal(reply, err)
	}
	// 已关注项不再发出服务器请求；非法/重复ID整批不产生副作用。
	s.FollowBatch(context.Background(), batchVideoIDs, "", nil)
	for _, ids := range [][]string{nil, {batchVideoIDs[0], batchVideoIDs[0]}, {"invalid"}, make([]string, 11)} {
		if _, err := s.FollowBatch(context.Background(), ids, "", nil); err == nil {
			t.Fatal("accepted invalid input", ids)
		}
	}
	if requests.Load() != 2 {
		t.Fatal(requests.Load())
	}
}

func TestBatchFollowUnknownAndLocalFailureRetryChecksBeforePosting(t *testing.T) {
	for _, mode := range []string{"unknown", "local_failure"} {
		t.Run(mode, func(t *testing.T) {
			var posts, checks atomic.Int32
			store := &failingStore{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == "GET" {
					checks.Add(1)
					json.NewEncoder(w).Encode(remote.Status{Kind: "video", ID: batchVideoIDs[0], Tracking: true, TrackingState: "active"})
					return
				}
				posts.Add(1)
				if mode == "unknown" {
					json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "REQUEST_TIMEOUT", "outcome": "unknown", "error": "结果未知"})
					return
				}
				var input struct{ Targets []remote.BatchTarget }
				json.NewDecoder(r.Body).Decode(&input)
				writeBatchConfirmation(w, input.Targets, "", 10)
			}))
			defer server.Close()
			s, _ := New(store, remote.New(nil))
			s.Configure(server.URL)
			store.fail = mode == "local_failure"
			reply, err := s.FollowBatch(context.Background(), batchVideoIDs[:1], "", nil)
			if err != nil || reply.Results[0].OK || reply.Results[0].Error == "" || s.List("video", "", 1).Total != 0 {
				t.Fatal(reply, err)
			}
			store.fail = false
			reply, err = s.FollowBatch(context.Background(), batchVideoIDs[:1], "", nil)
			if err != nil || !reply.Results[0].OK || posts.Load() != 1 || checks.Load() != 1 {
				t.Fatal(reply, err, posts.Load(), checks.Load())
			}
		})
	}
}

func TestBatchFollowRejectsStaleResponsesAndConcurrentChanges(t *testing.T) {
	for _, mode := range []string{"server", "remove", "add"} {
		t.Run(mode, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-release
				var input struct{ Targets []remote.BatchTarget }
				json.NewDecoder(r.Body).Decode(&input)
				writeBatchConfirmation(w, input.Targets, "", 10)
			}))
			defer server.Close()
			s, _ := New(&failingStore{}, remote.New(nil))
			s.Configure(server.URL)
			done := make(chan BatchFollowReply, 1)
			go func() { reply, _ := s.FollowBatch(context.Background(), batchVideoIDs[:1], "", nil); done <- reply }()
			<-entered
			duplicate, _ := s.FollowBatch(context.Background(), batchVideoIDs[:1], "", nil)
			if duplicate.Results[0].OK || duplicate.Results[0].Error == "" {
				t.Fatal(duplicate)
			}
			switch mode {
			case "server":
				s.Configure("http://127.0.0.1:1")
			case "remove":
				s.Remove("video", batchVideoIDs[0])
			case "add":
				s.Add("video", batchVideoIDs[0])
			}
			close(release)
			reply := <-done
			if reply.Results[0].OK || reply.Results[0].Error == "" {
				t.Fatal(reply)
			}
			expected := 0
			if mode == "add" {
				expected = 1
			}
			if s.List("video", "", 1).Total != expected {
				t.Fatal("stale response wrote follow")
			}
		})
	}
}
