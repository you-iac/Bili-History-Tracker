// public_overview_test.go 验证公开总览的异常筛选在 SQL 分页前生效，恢复不受历史原因干扰。
package storage

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestPublicOverviewIssueCategories(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	codes := []string{"not_found", "access_restricted", "rate_limited", "upstream_failure", "ok", "ok", "not_found", "not_found"}
	for i, code := range codes {
		id := fmt.Sprintf("BVfixture%03d", i)
		if i != 7 {
			v := testVideo(id, 1, now.Add(-24*time.Hour))
			v.ID = id
			fp, _ := VideoFingerprint(v.Raw)
			if _, err := s.SaveVideo(ctx, v, fp); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.AddTarget(ctx, "bilibili", "video", id, time.Hour, now); err != nil {
			t.Fatal(err)
		}
		target := Target{Platform: "bilibili", TargetType: "video", TargetID: id}
		at := now
		if i == 5 {
			at = now.Add(-24 * time.Hour)
		}
		if err := s.RecordTargetResult(ctx, target, code, at); err != nil {
			t.Fatal(err)
		}
		if i == 4 {
			if err := s.RecordTargetResult(ctx, target, "not_found", now); err != nil {
				t.Fatal(err)
			}
			if err := s.RecordTargetResult(ctx, target, "ok", now); err != nil {
				t.Fatal(err)
			}
		}
		if i == 6 {
			if _, err := s.DB().Exec("UPDATE tracking_targets SET enabled=0 WHERE target_id=?", id); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		state string
		ids   []string
	}{{"unavailable", []string{"BVfixture000", "BVfixture001"}}, {"query_errors", []string{"BVfixture002", "BVfixture003"}}, {"stale", []string{"BVfixture005"}}} {
		t.Run(tc.state, func(t *testing.T) {
			seen := map[string]bool{}
			for page := 1; page <= len(tc.ids); page++ {
				result, err := s.Catalog(ctx, "bilibili", CatalogFilter{Kind: "video", State: tc.state, Page: page, Limit: 1}, now)
				if err != nil || result.Total != len(tc.ids) || len(result.Items) != 1 {
					t.Fatalf("page %d: %+v %v", page, result, err)
				}
				if seen[result.Items[0].ID] {
					t.Fatal("duplicate pagination", result)
				}
				seen[result.Items[0].ID] = true
			}
			for _, id := range tc.ids {
				if !seen[id] {
					t.Fatal("missing", id)
				}
			}
			other, err := s.Catalog(ctx, "other", CatalogFilter{Kind: "video", State: tc.state}, now)
			if err != nil || other.Total != 0 {
				t.Fatal(other, err)
			}
		})
	}
	recovered, err := s.Catalog(ctx, "bilibili", CatalogFilter{ID: "BVfixture004"}, now)
	if err != nil || recovered.Items[0].LastResult != "ok" || recovered.Items[0].FailureReason != "not_found" {
		t.Fatal("fixture must retain historical failure", recovered, err)
	}
}
