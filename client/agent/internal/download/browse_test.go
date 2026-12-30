// 用旧目录结构通过真实归档路由验证卡片、楼中楼和旧客户端读取。
package download

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type archiveWriter struct {
	*httptest.ResponseRecorder
	service *Service
	locked  bool
}

func (w *archiveWriter) Write(b []byte) (int, error) {
	if w.service.mu.TryLock() {
		w.service.mu.Unlock()
	} else {
		w.locked = true
	}
	return w.ResponseRecorder.Write(b)
}

func TestArchiveListRespondsWithoutQueueLock(t *testing.T) {
	s := &Service{state: State{Archives: map[string]Archive{testBV: {BV: testBV, Dir: "local"}}}}
	mux := http.NewServeMux()
	s.Routes(mux)
	w := &archiveWriter{ResponseRecorder: httptest.NewRecorder(), service: s}
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/archives", nil))
	var got map[string]Archive
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got[testBV].Dir != "local" || w.locked {
		t.Fatalf("旧索引响应阻塞队列=%t status=%d body=%s", w.locked, w.Code, w.Body)
	}
}

func TestLocalVideoBrowse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), testBV)
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if err := os.WriteFile(filepath.Join(dir, "video.mp4"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	m := Manifest{Version: 1, BV: testBV, Aid: 1, Parts: map[string]Part{"8": {CID: 8, Page: 1, File: "video.mp4", Size: 4, Duration: 97}}, Updated: map[string]int64{"评论": 4, "弹幕8": 5}}
	if e := publish(dir, "manifest.json", m); e != nil {
		t.Fatal(e)
	}
	v := Info{Bvid: testBV, Aid: 1, Title: "本机测试", Pic: "https://i0.hdslb.com/example.jpg"}
	v.Owner.Name = "测试作者"
	if e := publish(dir, "metadata.json", v); e != nil {
		t.Fatal(e)
	}
	lost := "BV17x411w7KD"
	s := &Service{state: State{Archives: map[string]Archive{testBV: {testBV, v.Title, dir, 10}, lost: {lost, "旧投稿", dir + "D", 1}}}}
	mux := http.NewServeMux()
	s.Routes(mux)
	get := func(path string, dst any) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/archives"+path, nil))
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), dst) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	var legacy map[string]Archive
	get("", &legacy)
	if legacy[testBV].Dir != dir {
		t.Fatal("旧索引丢失")
	}
	var cards struct {
		Items       []archiveCard
		Page, Total int
	}
	get("?view=cards", &cards)
	if cards.Total != 2 || len(cards.Items) != 2 || !cards.Items[1].Unavailable {
		t.Fatal(cards)
	}
	get("?view=cards&q=bv17x411w7kc&page=99", &cards)
	if cards.Total != 1 || cards.Page != 1 || len(cards.Items) != 1 {
		t.Fatal(cards)
	}
	if c := cards.Items[0]; c.Creator != v.Owner.Name || c.Duration != 97 || c.Pic != v.Pic || c.Videos != 1 || !c.Comments || !c.Danmaku {
		t.Fatal(c)
	}
	for i := 0; i < 23; i++ {
		key := fmt.Sprintf("BV17x411w7%02d", i)
		s.state.Archives[key] = Archive{key, "其他投稿", dir + "-missing", 2}
	}
	get("?view=cards&page=2", &cards)
	if cards.Page != 2 || cards.Total != 25 || len(cards.Items) != 1 || cards.Items[0].BV != lost {
		t.Fatal(cards)
	}
	m.Parts = map[string]Part{}
	if e := publish(dir, "manifest.json", m); e != nil {
		t.Fatal(e)
	}
	if item, e := s.register(dir); e != nil || item.Updated != 5 {
		t.Fatal("扫描时间覆盖了内容时间", item, e)
	}
	base := "/" + testBV
	var page threadPage
	get(base+"/comments?threads=1", &page)
	if page.Total != 0 || page.Items == nil {
		t.Fatal(page)
	}
	db, e := dbAt(filepath.Join(dir, "content.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec(schema); e != nil {
		t.Fatal(e)
	}
	const id = "9007199254740993"
	records := []Record{{ID: id, Root: "0", Likes: 42, Replies: 1234}, {ID: "5", Root: "0", MS: 3}}
	for i := 51; i > 0; i-- {
		records = append(records, Record{ID: fmt.Sprint(10 + i), MS: int64(i), Root: id})
	}
	if e = merge(db, "first", "评论", records); e != nil {
		t.Fatal(e)
	}
	get(base+"/comments?threads=1&order=likes", &page)
	if page.Total != 2 || page.More || len(page.Items) != 2 {
		t.Fatal(page)
	}
	if first := page.Items[0]; first.ID != id || first.LocalReplies != 51 || len(first.Preview) != 2 || first.Preview[0].ID != "11" {
		t.Fatal(first)
	}
	get(base+"/replies/"+id+"?threads=1", &page)
	if len(page.Items) != 50 || !page.More || page.Total != 51 {
		t.Fatal(page)
	}
	get(base+"/replies/"+id+"?threads=1&page=2", &page)
	if len(page.Items) != 1 || page.More || page.Items[0].ID != "61" {
		t.Fatal(page)
	}
	var old []localRecord
	get(base+"/comments?order=time", &old)
	if len(old) != 2 || old[0].ID != "5" || old[1].Preview != nil {
		t.Fatal(old)
	}
}

func TestDanmakuPlaybackWindow(t *testing.T) {
	dir := filepath.Join(t.TempDir(), testBV)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m := Manifest{Version: 1, BV: testBV, Aid: 1, Parts: map[string]Part{"8": {CID: 8, Page: 1, Duration: 122}}, Updated: map[string]int64{}}
	if err := publish(dir, "manifest.json", m); err != nil {
		t.Fatal(err)
	}
	s := &Service{state: State{Archives: map[string]Archive{testBV: {testBV, "弹幕", dir, 1}}}}
	mux := http.NewServeMux()
	s.Routes(mux)
	get := func(query string, dst any) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/archives/"+testBV+"/danmaku/8?"+query, nil))
		if dst == nil {
			if w.Code != 400 {
				t.Fatal(query, w.Code)
			}
			return
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), dst) != nil {
			t.Fatal(query, w.Code, w.Body.Len())
		}
	}
	var page struct {
		Items []struct {
			ID, Text string
			MS       int64
		}
		More, HasFull bool
	}
	const query = "window=1&start=60000"
	get(query+"&filter=visible", &page)
	if page.HasFull || page.Items == nil || page.More {
		t.Fatal(page)
	}
	for _, start := range []string{"-1", "x", "9223372036854775807"} {
		get("window=1&start="+start, nil)
	}
	if _, err := os.Stat(filepath.Join(dir, "content.db")); !os.IsNotExist(err) {
		t.Fatal("只读回放不应创建内容库", err)
	}
	db, err := dbAt(filepath.Join(dir, "content.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<5007)
INSERT INTO records(scope,id,root,ms,likes,data,first,last,seen)
SELECT '8',CAST(9007199254740992+n AS TEXT),'',60000,0,json_object('ID',CAST(9007199254740992+n AS TEXT),'MS',60000,'Text','同一毫秒'),1,1,'one' FROM seq`); err != nil {
		t.Fatal(err)
	}
	if err = merge(db, "one", "8", []Record{{ID: "1", MS: 52999}, {ID: "2", MS: 53000}, {ID: "3", MS: 119999}, {ID: "4", MS: 120000}}); err != nil {
		t.Fatal(err)
	}
	get(query+"&filter=visible", &page)
	if page.HasFull || len(page.Items) != 0 {
		t.Fatal(page.HasFull, len(page.Items))
	}
	if err = finish(db, "one", "8", "account", true); err != nil {
		t.Fatal(err)
	}
	var old []localRecord
	get("start=60000", &old)
	if len(old) != 5000 || old[0].MS != 60000 {
		t.Fatal("原数组接口不兼容", len(old))
	}
	cursor := ""
	ids := []string{}
	for {
		get(query+"&filter=visible"+cursor, &page)
		if !page.HasFull || len(page.Items) == 0 || len(page.Items) > 1000 {
			t.Fatal(page.HasFull, len(page.Items))
		}
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
		if !page.More {
			break
		}
		if len(ids) > 5009 {
			t.Fatal("游标没有前进")
		}
		last := page.Items[len(page.Items)-1]
		cursor = fmt.Sprintf("&after_ms=%d&after_id=%s", last.MS, last.ID)
	}
	if len(ids) != 5009 || ids[0] != "2" || ids[len(ids)-1] != "3" {
		t.Fatal("窗口边界", len(ids))
	}
	for i, id := range ids[1 : len(ids)-1] {
		if id != fmt.Sprint(int64(9007199254740993)+int64(i)) {
			t.Fatal(i, id)
		}
	}
	get(query+"&filter=new", &page)
	if len(page.Items) != 2 || page.Items[0].ID != "2" || page.Items[1].ID != "3" {
		t.Fatal("新增弹幕", len(page.Items))
	}
	for _, bad := range []string{"&after_ms=61000", "&after_id=5", "&after_ms=x&after_id=5", "&after_ms=120000&after_id=3"} {
		get(query+bad, nil)
	}
}

func TestArchivePlaybackAvailability(t *testing.T) {
	dir := filepath.Join(t.TempDir(), testBV)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m := Manifest{Version: 1, BV: testBV, Aid: 1, Updated: map[string]int64{"评论": 1}, Parts: map[string]Part{
		"11": {CID: 11, Page: 1, File: "P001.mp4", Size: 4, Duration: 60},
		"12": {CID: 12, Page: 2, File: "P002.mp4", Size: 5, Duration: 30},
		"13": {CID: 13, Page: 3, Duration: 20},
		"14": {CID: 14, Page: 4, File: "P004.mp4"},
	}}
	if err := publish(dir, "manifest.json", m); err != nil {
		t.Fatal(err)
	}
	if err := publish(dir, "metadata.json", Info{Bvid: testBV, Aid: 1}); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("P002.mp4", "valid")
	write("P004.mp4", "")
	s := &Service{state: State{Archives: map[string]Archive{testBV: {BV: testBV, Dir: dir}}}}
	mux := http.NewServeMux()
	s.Routes(mux)
	get := func(path string, code int, dst any) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/archives"+path, nil))
		if w.Code != code || dst != nil && json.Unmarshal(w.Body.Bytes(), dst) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	check := func(count, duration int, missing ...string) {
		t.Helper()
		var cards struct {
			Items []struct {
				Videos, Duration, UnavailableVideos int
				Comments                            bool
			}
		}
		get("?view=cards", 200, &cards)
		if len(cards.Items) != 1 || cards.Items[0].Videos != count || cards.Items[0].Duration != duration ||
			cards.Items[0].UnavailableVideos != len(missing) || !cards.Items[0].Comments {
			t.Errorf("卡片与本地文件不符: %+v", cards)
		}
		var detail struct {
			Manifest
			UnavailableMedia map[string]bool
		}
		get("/"+testBV, 200, &detail)
		if len(detail.UnavailableMedia) != len(missing) || len(detail.Parts) != len(m.Parts) {
			t.Errorf("详情不可用分 P: %v", detail.UnavailableMedia)
		}
		for key, part := range m.Parts {
			lost := slices.Contains(missing, key)
			if detail.UnavailableMedia[key] != lost || (detail.Parts[key].File != "") != (part.File != "" && !lost) {
				t.Errorf("播放入口 %s 不符: %+v", key, detail.Parts[key])
			}
			want := 200
			if part.File == "" || lost {
				want = 400
			}
			get("/"+testBV+"/media/"+key, want, nil)
		}
		if got := s.DownloadedVideos(t.Context(), []string{testBV}); (len(got) != 0) != (count > 0) {
			t.Errorf("UP 回放入口不符: %v", got)
		}
	}
	check(1, 30, "11", "14")
	write("P002.mp4", "x")
	check(0, 0, "11", "12", "14")
	// 读取不能改写清单，文件放回后无需重新登记。
	write("P001.mp4", "good")
	write("P002.mp4", "valid")
	check(2, 90, "14")
}
