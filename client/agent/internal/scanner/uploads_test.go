// uploads_test.go 验证独立分页不会覆盖手动任务，并隔离 Cookie 变更和关闭后的结果。
package scanner

import (
	"context"
	"testing"

	"bili-history-tracker/client/agent/internal/bilibili"
)

func TestUploadPageDoesNotTouchManualJobAndRejectsChangedCookie(t *testing.T) {
	store := &memoryStore{cookie: "SESSDATA=test"}
	api := &fakeAPI{}
	s, err := New(api, store, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.job = &Job{CreatorID: "456", State: "complete", CountChanged: true}
	api.page = func(context.Context, int) (bilibili.Page, error) {
		return bilibili.Page{Total: 1, Videos: []bilibili.Video{{ID: "BV17x411w7KC"}}}, nil
	}
	if _, err = s.UploadPage(context.Background(), "123", 1); err != nil {
		t.Fatal(err)
	}
	if s.job.CreatorID != "456" || s.job.State != "complete" || len(store.scan) != 0 {
		t.Fatal("background overwrote manual scan")
	}
	api.page = func(context.Context, int) (bilibili.Page, error) {
		if e := s.ClearCookie(); e != nil {
			t.Fatal(e)
		}
		return bilibili.Page{}, nil
	}
	if _, err = s.UploadPage(context.Background(), "123", 1); err == nil {
		t.Fatal("old credential result accepted")
	}
}
