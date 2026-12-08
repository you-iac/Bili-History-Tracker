// preview_test.go 按环境变量显式启动隔离样本供本机浏览器验收，普通测试不监听预览端口。
package publicapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"bili-history-tracker/backend/internal/source"
	"bili-history-tracker/backend/internal/storage"
)

func TestPublicOverviewPreview(t *testing.T) {
	output := os.Getenv("BHT_PUBLIC_PREVIEW_FILE")
	if output == "" {
		t.Skip("set BHT_PUBLIC_PREVIEW_FILE for isolated browser QA")
	}
	s, store, q := dashboardServer(t)
	empty, _, _ := dashboardServer(t)
	ctx := context.Background()
	now := time.Now().UTC()
	day := now.Truncate(24 * time.Hour)
	names := []string{"DeepSeekHarness", "汤山老王", "沙荣之狐", "摩的司机徐师傅", "老更夫讲卷宗", "观测日记", "城市漫游", "视频中发现的作者"}
	for i, name := range names {
		id := fmt.Sprint(10001 + i)
		followers := int64(1300000 - i*140000)
		if i < 7 {
			raw, _ := json.Marshal(map[string]any{"card": map[string]any{"mid": id, "name": name, "sign": "记录时间里的变化"}})
			profile := source.CreatorProfile{Platform: "bilibili", ID: id, Name: name, FollowerCount: &followers, ObservedAt: now.Add(-time.Hour), Raw: raw}
			fp, _ := storage.CreatorFingerprint(raw)
			if _, err := store.SaveCreator(ctx, profile, fp); err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				for seq := 1; seq < 14; seq++ {
					profile.Description = fmt.Sprintf("第%d次签名记录", seq)
					profile.Raw, _ = json.Marshal(map[string]any{"card": map[string]any{"mid": id, "name": name, "sign": profile.Description}})
					profile.ObservedAt = now.Add(-time.Duration(60-seq) * time.Minute)
					fp, _ = storage.CreatorFingerprint(profile.Raw)
					if _, err := store.SaveCreator(ctx, profile, fp); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, at := range []time.Time{day.AddDate(0, 0, -6), day} {
				value := followers
				if at.Before(day) {
					value -= int64(32000 - i*4000)
				}
				if err := store.RecordMetric(ctx, "bilibili", "creator", id, "follower", at, value); err != nil {
					t.Fatal(err)
				}
			}
		}
		for j := 0; j < 3; j++ {
			vid := previewVideoID(i*3 + j)
			title := fmt.Sprintf("%s：这一周，我们记录了什么？ %d", name, j+1)
			versionCount := 2
			if i == 0 && j == 0 {
				versionCount = 14
			}
			for seq := 0; seq < versionCount; seq++ {
				at := day.AddDate(0, 0, -13+i+j)
				if seq > 0 {
					at = now.Add(-time.Duration(i*3+j) * time.Hour)
					if versionCount > 2 {
						at = now.Add(-time.Duration(versionCount-seq) * time.Minute)
					}
					title += "（更新）"
				}
				raw, _ := json.Marshal(map[string]any{"bvid": vid, "title": title, "owner": map[string]any{"mid": id, "name": name}})
				v := source.Video{Platform: "bilibili", ID: vid, Title: title, Creator: source.Creator{ID: id, Name: name}, ObservedAt: at, Raw: raw}
				fp, _ := storage.VideoFingerprint(raw)
				if _, err := store.SaveVideo(ctx, v, fp); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.AddTarget(ctx, "bilibili", "video", vid, time.Hour, now); err != nil {
				t.Fatal(err)
			}
			target := storage.Target{Platform: "bilibili", TargetType: "video", TargetID: vid}
			at := now
			code := "not_found"
			switch i % 4 {
			case 1:
				code = "access_restricted"
			case 2:
				code = "rate_limited"
			case 3:
				code = "ok"
				at = now.Add(-48 * time.Hour)
			}
			if err := store.RecordTargetResult(ctx, target, "ok", at.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			if err := store.RecordTargetResult(ctx, target, code, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	var before, after int64
	if err := store.DB().QueryRow("SELECT total_changes()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var once sync.Once
	handler := s.Handler()
	emptyHandler := empty.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__qa/stop" && r.Method == "POST" {
			w.WriteHeader(204)
			once.Do(func() { close(done) })
			return
		}
		if r.URL.Path == "/__qa/empty" {
			r.URL.Path = "/"
			emptyHandler.ServeHTTP(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	encoded, _ := json.Marshal(map[string]string{"url": server.URL})
	if err := os.WriteFile(output, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	t.Log(server.URL)
	select {
	case <-done:
	case <-time.After(10 * time.Minute):
		t.Error("preview exceeded 10 minutes")
	}
	if err := store.DB().QueryRow("SELECT total_changes()").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before != after || q.calls.Load() != 0 {
		t.Fatal("preview changed database or called upstream", before, after, q.calls.Load())
	}
}

func previewVideoID(index int) string {
	const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"
	tail := []byte("1111111111")
	index++
	for at := len(tail) - 1; index > 0; at-- {
		tail[at] = alphabet[index%len(alphabet)]
		index /= len(alphabet)
	}
	return "BV" + string(tail)
}
