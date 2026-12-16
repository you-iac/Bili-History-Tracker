// 用旧目录结构通过真实归档路由验证卡片、楼中楼和旧客户端读取。
package download

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalVideoBrowse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), testBV)
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	m := Manifest{Version: 1, BV: testBV, Aid: 1, Parts: map[string]Part{"8": {CID: 8, Page: 1, File: "video.mp4", Duration: 97}}, Updated: map[string]int64{"评论": 4, "弹幕8": 5}}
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
