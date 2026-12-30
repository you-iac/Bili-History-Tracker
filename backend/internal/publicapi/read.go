// read.go 提供公共库、详情、指标和精确跟踪状态，只读取已有观测，不触发平台采集。
// 不返回管理日志或凭据。协议与采样边界见 docs/public-api.md、docs/client-library.md。
package publicapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"bili-history-tracker/backend/internal/storage"
)

// hasRecordedContent 将存储中的行存在与公共协议的成功资料区分。
// 视频引用产生的作者占位行没有完整资料版本（Seq=0），与是否跟踪无关。
// 列表、详情、指标和目标状态共用此规则；协议见 docs/public-response.md。
func hasRecordedContent(i storage.ContentItem) bool {
	return i.Recorded && (i.Kind != "creator" || i.Seq > 0)
}

func clientItem(i storage.ContentItem) map[string]any {
	i.Recorded = hasRecordedContent(i)
	item := map[string]any{"kind": i.Kind, "id": i.ID, "name": i.Name, "owner_id": i.OwnerID, "owner_name": i.OwnerName, "metric": i.Metric, "growth": i.Growth, "growth_from": i.GrowthFrom, "growth_to": i.GrowthTo, "seq": i.Seq, "observed_at": i.ObservedAt, "published_at": i.PublishedAt, "recorded": i.Recorded, "tracking": i.Following, "status": i.Status, "video_count": i.VideoCount, "video_views": i.VideoViews, "recent_videos": i.RecentVideos}
	if i.Kind == "video" {
		item["comment_count"] = i.CommentCount
	}
	return item
}

// clientOverview 只返回公开库统计和近期内容，不暴露日志、管理错误或私人数据。
func (s *Server) clientOverview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	now := time.Now()
	summary, err := s.reader.Summary(ctx, s.platform, now)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取公开信息总览。"})
		return
	}
	creators, err := s.reader.Catalog(ctx, s.platform, storage.CatalogFilter{Kind: "creator", Sort: "popular", Limit: 5, KnownOnly: true}, now)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取公开UP列表。"})
		return
	}
	videos, err := s.reader.Catalog(ctx, s.platform, storage.CatalogFilter{Kind: "video", Sort: "discovered", Limit: 5}, now)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取公开视频列表。"})
		return
	}
	versions, err := s.reader.Versions(ctx, s.platform, "", "", "", 7, 1, 8)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取公开动态。"})
		return
	}
	creatorItems, videoItems := []map[string]any{}, []map[string]any{}
	for _, item := range creators.Items {
		creatorItems = append(creatorItems, clientItem(item))
	}
	for _, item := range videos.Items {
		videoItems = append(videoItems, clientItem(item))
	}
	updates := []map[string]any{}
	for _, item := range versions.Items {
		updates = append(updates, map[string]any{"kind": item.Kind, "id": item.ID, "name": item.Name, "seq": item.Seq, "at": item.At})
	}
	writeJSON(w, 200, map[string]any{"summary": map[string]int64{"creators": summary.Creators, "videos": summary.Videos, "tracking": summary.Following, "updates": summary.Updates}, "creators": creatorItems, "videos": videoItems, "updates": updates, "fetched_at": now.UTC()})
}

func (s *Server) clientLibrary(w http.ResponseWriter, r *http.Request, kind string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	f := filter(r)
	f.Kind = kind
	f.ID = r.URL.Query().Get("id")
	f.OwnerID = r.URL.Query().Get("owner")
	var page storage.ContentPage
	var err error
	if r.URL.Query().Get("projection") == "identity" {
		page, err = s.reader.CatalogIdentity(ctx, s.platform, f, time.Now())
	} else {
		page, err = s.reader.Catalog(ctx, s.platform, f, time.Now())
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取服务器资料。"})
		return
	}
	items := make([]map[string]any, 0, len(page.Items))
	s.states(page.Items)
	for _, i := range page.Items {
		items = append(items, clientItem(i))
	}
	writeJSON(w, 200, map[string]any{"items": items, "page": page.Page, "limit": page.Limit, "total": page.Total})
}

func (s *Server) clientDetail(w http.ResponseWriter, r *http.Request, kind, id string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	i, err := s.reader.Content(ctx, s.platform, kind, id, time.Now())
	if errors.Is(err, sql.ErrNoRows) {
		s.missingDetail(ctx, w, kind, id, i)
		return
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取服务器详情。"})
		return
	}
	if !hasRecordedContent(i) {
		s.missingDetail(ctx, w, kind, id, i)
		return
	}
	days := 30
	if raw := r.URL.Query().Get("days"); raw != "" {
		days = rangeDays(raw, -1)
	}
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		page, err = strconv.Atoi(raw)
	}
	if days < 0 || err != nil || page < 1 || page > 100000 {
		writeJSON(w, 400, map[string]string{"error": "时间范围或页码无效。"})
		return
	}
	versions, err := s.reader.Versions(ctx, s.platform, kind, id, "", 0, page, 10)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取版本。"})
		return
	}
	series, err := s.reader.Metrics(ctx, s.platform, kind, id, days, time.Now())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取指标。"})
		return
	}
	entries := make([]map[string]any, 0, len(versions.Items))
	for _, v := range versions.Items {
		entries = append(entries, map[string]any{"seq": v.Seq, "at": v.At, "name": v.Name})
	}
	target, stateErr := s.targetStatusWithContent(ctx, kind, id, &i)
	if stateErr != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取目标状态。"})
		return
	}
	result := map[string]any{"item": clientItem(i), "target": target, "metrics": series, "versions": entries, "version_page": versions.Page, "version_total": versions.Total, "version_limit": versions.Limit}
	if raw := r.URL.Query().Get("seq"); raw != "" {
		seq, e := strconv.ParseInt(raw, 10, 64)
		if e != nil || seq < 1 {
			writeJSON(w, 400, map[string]string{"error": "版本号无效。"})
			return
		}
		if seq > i.Seq {
			business(w, "SNAPSHOT_NOT_FOUND", "没有该版本快照。", map[string]any{"target": target})
			return
		}
		snapshot, e := s.reader.ReadSnapshot(ctx, s.platform, kind, id, seq)
		if errors.Is(e, sql.ErrNoRows) {
			business(w, "SNAPSHOT_NOT_FOUND", "没有该版本快照。", map[string]any{"target": target})
			return
		}
		if e != nil {
			writeJSON(w, 500, map[string]string{"error": "无法读取版本快照。"})
			return
		}
		result["snapshot"] = json.RawMessage(snapshot.Payload)
		result["snapshot_seq"] = snapshot.Seq
	}
	writeJSON(w, 200, result)
}

func (s *Server) clientTargetStatus(w http.ResponseWriter, r *http.Request) {
	kind, id := r.URL.Query().Get("kind"), r.URL.Query().Get("id")
	if !validID(kind, id) {
		writeJSON(w, 400, map[string]string{"error": "目标标识无效。"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	state, err := s.targetStatus(ctx, kind, id)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取目标状态。"})
		return
	}
	writeJSON(w, 200, state)
}

// metrics 与详情共用成功资料判定和 UTC 日采样口径；无资料时不请求上游补齐。
// 完整资料存在但窗口内没有指标时返回空采样，不能把缺失指标补成零。
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	kind, id := r.PathValue("type"), r.PathValue("id")
	days := rangeDays(r.URL.Query().Get("days"), -1)
	if !validID(kind, id) || days < 0 {
		writeJSON(w, 400, map[string]string{"error": "目标或时间范围无效。"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	i, err := s.reader.Content(ctx, s.platform, kind, id, time.Now())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			s.missingDetail(ctx, w, kind, id, i)
		} else {
			writeJSON(w, 500, map[string]string{"error": "无法读取目标。"})
		}
		return
	}
	if !hasRecordedContent(i) {
		s.missingDetail(ctx, w, kind, id, i)
		return
	}
	series, err := s.reader.Metrics(ctx, s.platform, kind, id, days, time.Now())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取指标。"})
		return
	}
	writeJSON(w, 200, series)
}
