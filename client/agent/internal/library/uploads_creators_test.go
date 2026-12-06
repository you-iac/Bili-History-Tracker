// uploads_creators_test.go 验证先按 UP 聚合再分页、合作投稿计数、当前关注过滤和展开搜索一致。
package library

import (
	"context"
	"database/sql"
	"strconv"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/remote"
)

func TestUploadCreatorGroupingCountsBeforePagination(t *testing.T) {
	store, s := sqliteLibrary(t)
	for i := 1; i <= 23; i++ {
		f, e := s.Add("creator", strconv.Itoa(i))
		if e != nil {
			t.Fatal(e)
		}
		if i == 1 {
			_, e = s.update(f, s.Connection(), func(f *Follow) {
				f.Summary = &remote.Item{Kind: "creator", ID: f.ID, Name: "MixedCaseUP", Cover: "https://i0.hdslb.com/avatar.png"}
			})
			if e != nil {
				t.Fatal(e)
			}
		}
	}
	setUploadConfig(t, store, func(c *BackgroundConfig) { c.NewUploads.MaxPagesPerRound = 100 })
	now := time.Now().Unix()
	source := &uploadStub{fetch: func(_ context.Context, uid string, pn int) (bilibili.Page, error) {
		n, _ := strconv.Atoi(uid)
		rows := uploadRows(1)
		rows[0].ID = uploadID(100 + n)
		rows[0].PublishedAt = now - int64(n)
		if uid == "1" {
			rows = uploadRows(31)
			for i := range rows {
				rows[i].PublishedAt = now - int64(i)*60
			}
			start := (pn - 1) * 30
			return bilibili.Page{Total: 31, Videos: rows[start:min(start+30, 31)]}, nil
		}
		return bilibili.Page{Total: 1, Videos: rows}, nil
	}}
	s.SetUploadSource(source)
	runUploads(t, s)
	before := len(source.calls)
	r, e := s.NewUploadCreators("", "", 1, 12)
	if e != nil || r.Total != 23 || r.VideoTotal != 53 || len(r.Items) != 12 {
		t.Fatal(r, e)
	}
	if r.Items[0].Item.ID != "1" || r.Items[0].NewCount != 31 || r.Items[0].Item.Name != "MixedCaseUP" || r.Items[0].Item.Cover == "" {
		t.Fatal("group lost full count or cached UP display", r.Items[0])
	}
	second, e := s.NewUploadCreators("", "", 2, 12)
	if e != nil || len(second.Items) != 11 || second.Total != 23 {
		t.Fatal(second, e)
	}
	seen := map[string]bool{}
	for _, g := range append(r.Items, second.Items...) {
		if seen[g.Item.ID] {
			t.Fatal("group split across pages", g)
		}
		seen[g.Item.ID] = true
	}
	byCount, e := s.NewUploadCreators("", "count", 1, 12)
	if e != nil || byCount.Sort != "count" || byCount.Total != 23 || byCount.Items[0].Item.ID != "1" || byCount.Items[0].NewCount != 31 {
		t.Fatal("count sort was not applied before pagination", byCount, e)
	}
	byName, e := s.NewUploadCreators("", "title", 1, 12)
	if e != nil {
		t.Fatal(e)
	}
	byNameSecond, e := s.NewUploadCreators("", "title", 2, 12)
	if e != nil {
		t.Fatal(e)
	}
	wantNames := []string{"10", "11", "12", "13", "14", "15", "16", "17", "18", "19", "2", "20", "21", "22", "23", "3", "4", "5", "6", "7", "8", "9", "1"}
	allByName := append(byName.Items, byNameSecond.Items...)
	if len(allByName) != len(wantNames) || byName.Sort != "title" {
		t.Fatal("name sort lost creators", byName, byNameSecond)
	}
	for i, g := range allByName {
		if g.Item.ID != wantNames[i] {
			t.Fatalf("name sort at %d: got %s, want %s", i, g.Item.ID, wantNames[i])
		}
	}
	if _, e = s.NewUploadCreators("", "published; DROP TABLE follows", 1, 12); e == nil {
		t.Fatal("invalid sort was accepted")
	}
	filtered, e := s.NewUploadCreators("MixedCase", "", 1, 20)
	if e != nil || filtered.Total != 1 || filtered.Items[0].NewCount != 31 {
		t.Fatal(filtered, e)
	}
	videos, e := s.NewUploadVideos("MixedCase", "1", 1, 5)
	if e != nil || videos.Total != 31 || len(videos.Items) != 5 {
		t.Fatal("UP-name match changed detail search", videos, e)
	}
	if len(source.calls) != before {
		t.Fatal("group browsing fetched upstream")
	}
	if _, e = s.Add("video", uploadID(1)); e != nil {
		t.Fatal(e)
	}
	filtered, e = s.NewUploadCreators("MixedCase", "", 1, 20)
	if e != nil || filtered.Items[0].NewCount != 30 {
		t.Fatal("pending video not excluded", filtered, e)
	}
	after, e := s.NewUploadCreators("", "", 1, 12)
	if e != nil || len(after.Items) == 0 || after.Items[0].Item.ID != "1" || after.Items[0].LatestPublished != now || after.Items[0].NewCount != 30 {
		t.Fatal("following the newest video moved its creator off the first page", after, e)
	}
	searched, e := s.NewUploadCreators(uploadID(2), "published", 1, 12)
	if e != nil || len(searched.Items) != 1 || searched.Items[0].LatestPublished != now || searched.Items[0].NewCount != 1 {
		t.Fatal("search changed the creator's latest known publication", searched, e)
	}
	if e = s.Remove("creator", "1"); e != nil {
		t.Fatal(e)
	}
	filtered, e = s.NewUploadCreators("MixedCase", "", 1, 20)
	if e != nil || filtered.Total != 0 {
		t.Fatal("removed creator still grouped", filtered, e)
	}
}

func TestUploadCreatorFansSortBeforePagination(t *testing.T) {
	_, s := sqliteLibrary(t)
	for n := 1; n <= 15; n++ {
		id := strconv.Itoa(n)
		f, err := s.Add("creator", id)
		if err != nil {
			t.Fatal(err)
		}
		metric := int64(n * 100)
		switch n {
		case 2:
			metric = 0
		case 4, 5:
			metric = 100
		case 14, 15:
			metric = 9007199254740992 + int64(n-14)
		}
		var fans *int64
		if n != 1 && n != 3 {
			fans = &metric
		}
		if _, err = s.update(f, s.Connection(), func(f *Follow) {
			f.Summary = &remote.Item{Kind: "creator", ID: id, Name: "Fans " + id, Metric: fans}
		}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Unix()
	source := &uploadStub{fetch: func(_ context.Context, uid string, _ int) (bilibili.Page, error) {
		n, _ := strconv.Atoi(uid)
		rows := uploadRows(1)
		rows[0].ID, rows[0].PublishedAt = uploadID(200+n), now-int64(n)
		return bilibili.Page{Total: 1, Videos: rows}, nil
	}}
	s.SetUploadSource(source)
	runUploads(t, s)
	before := len(source.calls)
	var all []UploadCreator
	for page := 1; page <= 2; page++ {
		got, err := s.NewUploadCreators("", "popular", page, 12)
		if err != nil || got.Total != 15 || got.Sort != "popular" || got.Page != page {
			t.Fatal(got, err)
		}
		all = append(all, got.Items...)
	}
	want := []string{"15", "14", "13", "12", "11", "10", "9", "8", "7", "6", "4", "5", "2", "1", "3"}
	if len(all) != len(want) {
		t.Fatal("fan sort lost creators", all)
	}
	for i, id := range want {
		if all[i].Item.ID != id {
			t.Fatalf("fans sort at %d: got %s, want %s", i, all[i].Item.ID, id)
		}
	}
	if all[12].Item.Metric == nil || *all[12].Item.Metric != 0 || all[13].Item.Metric != nil || all[14].Item.Metric != nil || len(source.calls) != before {
		t.Fatal("zero/unknown fans changed or sorting fetched upstream", all)
	}
}

func TestUploadCreatorCooperationAndWindowBoundaries(t *testing.T) {
	_, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	_, _ = s.Add("creator", "2")
	rows := uploadRows(3)
	rows[1].PublishedAt = time.Now().Add(-8 * 24 * time.Hour).Unix()
	rows[2].PublishedAt = time.Now().Add(time.Hour).Unix()
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		return bilibili.Page{Total: 3, Videos: rows}, nil
	}})
	runUploads(t, s)
	r, e := s.NewUploadCreators("", "", 1, 20)
	if e != nil || r.Total != 2 || r.VideoTotal != 1 || r.Items[0].NewCount != 1 || r.Items[1].NewCount != 1 {
		t.Fatal("cooperation/window count mismatch", r, e)
	}
	_, _ = s.Add("video", rows[0].ID)
	r, e = s.NewUploadCreators("", "", 1, 20)
	if e != nil || r.Total != 0 || r.VideoTotal != 0 {
		t.Fatal("shared follow was not excluded from both creators", r, e)
	}
}

func TestUploadCreatorReadFailureIsNotEmptySuccess(t *testing.T) {
	store, s := sqliteLibrary(t)
	_, _ = s.Add("creator", "1")
	s.SetUploadSource(&uploadStub{fetch: func(context.Context, string, int) (bilibili.Page, error) {
		return bilibili.Page{Total: 1, Videos: uploadRows(1)}, nil
	}})
	runUploads(t, s)
	if e := store.WithLibrary(func(db *sql.DB) error { _, e := db.Exec("DROP TABLE follow_details"); return e }); e != nil {
		t.Fatal(e)
	}
	if _, e := s.NewUploadCreators("", "", 1, 20); e == nil {
		t.Fatal("missing creator metadata table returned empty success")
	}
}
