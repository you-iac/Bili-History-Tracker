// catalog_sqlite.go 通过列表投影分页，只有当前页才解码关注详情；UP 汇总只读取轻量指标列。
package library

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/remote"
)

// 以高低32位分别累加，先检查上界，再合并为 int64；避免浮点排序丢失个位或 SUM 溢出。
const creatorTotalsSQL = `WITH owner_sums AS (
 SELECT owner, max(metric IS NULL OR metric<0) missing,
 sum(CASE WHEN metric>=0 THEN metric/4294967296 ELSE 0 END) hi,
 sum(CASE WHEN metric>=0 THEN metric%4294967296 ELSE 0 END) lo,
 max(published) published FROM follows WHERE kind='video' AND owner<>'' GROUP BY owner
),creator_totals AS (
 SELECT owner, CASE WHEN missing=0 AND hi+lo/4294967296<=2147483647
 THEN (hi+lo/4294967296)*4294967296+lo%4294967296 END views,published FROM owner_sums
) `

func (s *Service) dashboardRecordsLocked(d Dashboard) Dashboard {
	err := s.records.WithLibrary(func(db *sql.DB) error {
		return db.QueryRow("SELECT COALESCE(sum(kind='creator'),0),COALESCE(sum(kind='video'),0),COALESCE(sum(pending),0) FROM follows").Scan(&d.Creators, &d.Videos, &d.Pending)
	})
	if err != nil {
		d.Error = "本地关注库读取失败：" + err.Error()
	}
	return d
}

func (s *Service) creatorStatsLocked(now time.Time, owners ...string) map[string]creatorStats {
	if s.records == nil {
		return localCreatorStats(s.state.Follows, now)
	}
	result := map[string]creatorStats{}
	since := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -6).UnixMilli()
	err := s.records.WithLibrary(func(db *sql.DB) error {
		query, args := "SELECT owner,metric,published FROM follows WHERE kind='video' AND owner<>''", []any{}
		if len(owners) > 0 {
			marks := make([]string, len(owners))
			for i, owner := range owners {
				marks[i] = "?"
				args = append(args, owner)
			}
			query += " AND owner IN (" + strings.Join(marks, ",") + ")"
		}
		rows, err := db.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var owner string
			var metric, published sql.NullInt64
			if err = rows.Scan(&owner, &metric, &published); err != nil {
				return err
			}
			v := result[owner]
			v.count++
			if !metric.Valid || metric.Int64 < 0 || metric.Int64 > math.MaxInt64-v.views {
				v.unknownViews = true
			} else {
				v.views += metric.Int64
			}
			if !published.Valid {
				v.unknownPublished = true
			} else {
				if published.Int64 >= since && published.Int64 <= now.UnixMilli() {
					v.recent++
				}
				v.published = max(v.published, published.Int64)
			}
			result[owner] = v
		}
		return rows.Err()
	})
	if err != nil {
		s.dbReadErr = err
	}
	return result
}

func (s *Service) catalogRecordsLocked(kind, q string, page, limit int, pendingOnly bool, order, owner string, scanned ...[]bilibili.Video) Page {
	result := Page{Items: []Follow{}, Limit: limit, Page: 1}
	d := s.dashboardRecordsLocked(Dashboard{})
	result.Creators, result.Videos = d.Creators, d.Videos
	if d.Error != "" {
		result.Error = d.Error
		return result
	}
	if owner != "" && len(scanned) > 0 && len(scanned[0]) > 0 {
		return s.scannedRecordsLocked(result, q, page, limit, pendingOnly, order, owner, scanned[0])
	}
	exact, _ := Normalize(kind, q)
	if normalized, err := SearchQuery(kind, q); err == nil {
		q = normalized
	}
	q = strings.ToLower(strings.TrimSpace(q))
	where, args := "1", []any{}
	if kind != "" {
		where += " AND kind=?"
		args = append(args, kind)
	}
	if pendingOnly {
		where += " AND pending=1"
	}
	if owner != "" {
		where += " AND kind='video' AND (owner=? OR discovery_owner=?)"
		args = append(args, owner, owner)
	}
	if exact != "" {
		where += " AND id=?"
		args = append(args, exact)
	} else if q != "" {
		inner := "instr(search_text,?)>0"
		if kind != "" {
			inner = "kind=? AND " + inner
			args = append(args, kind)
		}
		where += " AND id IN (SELECT id FROM follows INDEXED BY follows_search WHERE " + inner + ")"
		args = append(args, q)
	}
	// UP 投稿扫描上下文已由关注时 RememberDiscovery 保存；当前页仍覆盖扫描可见字段。
	sortBy := "added DESC,id"
	prefix := ""
	if s.current != nil && kind != "video" && (order == "views" || order == "published") {
		prefix = creatorTotalsSQL
	}
	switch order {
	case "popular":
		sortBy = "metric DESC,id"
	case "views":
		if kind == "video" {
			sortBy = "metric DESC,id"
		} else if s.current != nil {
			missing := "EXISTS(SELECT 1 FROM creator_totals c WHERE c.owner=follows.id AND c.views IS NULL)"
			value := "COALESCE((SELECT views FROM creator_totals c WHERE c.owner=follows.id),0)"
			if kind == "" {
				missing = "CASE WHEN kind='creator' THEN " + missing + " ELSE metric IS NULL END"
				value = "CASE WHEN kind='creator' THEN " + value + " ELSE metric END"
			}
			sortBy = "(" + missing + "),(" + value + ") DESC,id"
		} else {
			sortBy = "(CASE WHEN kind='creator' THEN video_views ELSE metric END) IS NULL,(CASE WHEN kind='creator' THEN video_views ELSE metric END) DESC,id"
		}
	case "hot":
		sortBy = "growth DESC,id"
	case "published":
		if s.current != nil && kind != "video" {
			value := "COALESCE((SELECT published FROM creator_totals c WHERE c.owner=follows.id),0)"
			if kind == "" {
				value = "CASE WHEN kind='creator' THEN " + value + " ELSE COALESCE(published,0) END"
			}
			sortBy = "(CASE WHEN (" + value + ")<=0 THEN NULL WHEN (" + value + ")<1000000000000 THEN (" + value + ")*1000 ELSE (" + value + ") END) DESC,id"
		} else {
			sortBy = "(CASE WHEN published<1000000000000 THEN published*1000 ELSE published END) DESC,id"
		}
	case "observed":
		sortBy = "observed DESC,id"
	case "title":
		sortBy = "name,id"
	}
	err := s.records.WithLibrary(func(db *sql.DB) error {
		return db.QueryRow("SELECT count(*) FROM follows WHERE "+where, args...).Scan(&result.Total)
	})
	if err != nil {
		result.Error = "本地关注库读取失败：" + err.Error()
		return result
	}
	result.Page = min(max(1, page), max(1, (result.Total+limit-1)/limit))
	items := s.selectFollowsWithPrefixLocked(prefix, where, args, fmt.Sprintf("ORDER BY %s LIMIT %d OFFSET %d", sortBy, limit, (result.Page-1)*limit))
	stats := map[string]creatorStats{}
	if s.current != nil && kind != "video" {
		owners := []string{}
		for _, f := range items {
			if f.Kind == "creator" {
				owners = append(owners, f.ID)
			}
		}
		if len(owners) > 0 {
			stats = s.creatorStatsLocked(time.Now(), owners...)
		}
	}
	known := map[string]bilibili.Video{}
	if len(scanned) > 0 {
		for _, v := range scanned[0] {
			known[v.ID] = v
		}
	}
	for _, f := range items {
		f = displayFollow(f, s.state)
		i := followItem(f)
		if s.current != nil && f.Kind == "creator" {
			i = applyLocalStats(i, stats)
			f.Summary = &i
		}
		if v, ok := known[f.ID]; ok && f.Kind == "video" {
			if f.Data == nil && f.Summary == nil && f.Current == nil {
				i = remote.Item{Kind: "video", ID: f.ID, Name: v.Title, PublishedAt: v.PublishedAt, Metric: v.Views, Cover: v.Cover}
			}
			i.OwnerID = owner
			f.Data = &remote.Detail{Item: i}
		}
		if f.Data == nil && f.Discovery != nil {
			f.Data = &remote.Detail{Item: i}
		}
		result.Items = append(result.Items, f)
	}
	if err = s.readErrorLocked(); err != nil {
		result.Error = err.Error()
	}
	return result
}

// 扫描是临时展示上下文：只读匹配关注的轻量投影来排序，当前页才加载详情，不在浏览时落盘。
func (s *Service) scannedRecordsLocked(result Page, q string, page, limit int, pendingOnly bool, order, owner string, videos []bilibili.Video) Page {
	known, ids := map[string]bilibili.Video{}, []string{}
	for _, v := range videos {
		known[v.ID] = v
		ids = append(ids, v.ID)
	}
	encoded, _ := json.Marshal(ids)
	exact, _ := Normalize("video", q)
	if normalized, err := SearchQuery("video", q); err == nil {
		q = normalized
	}
	q = strings.ToLower(strings.TrimSpace(q))
	items := []Follow{}
	err := s.records.WithLibrary(func(db *sql.DB) error {
		rows, err := db.Query("SELECT id,added,pending,owner,discovery_owner,name,search_text,metric,growth,published,observed,has_content FROM follows WHERE kind='video' AND (owner=? OR discovery_owner=? OR id IN (SELECT value FROM json_each(?)))", owner, owner, string(encoded))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, own, discovery, name, search string
			var added, observed int64
			var pending, has bool
			var metric, growth, published sql.NullInt64
			if err = rows.Scan(&id, &added, &pending, &own, &discovery, &name, &search, &metric, &growth, &published, &observed, &has); err != nil {
				return err
			}
			i := remote.Item{Kind: "video", ID: id, Name: name, OwnerID: own, PublishedAt: published.Int64, ObservedAt: observed}
			if metric.Valid {
				x := metric.Int64
				i.Metric = &x
			}
			if growth.Valid {
				x := growth.Int64
				i.Growth = &x
			}
			if v, ok := known[id]; ok {
				if !has {
					i.Name, i.PublishedAt, i.Metric = v.Title, v.PublishedAt, v.Views
					search = strings.ToLower(id + " " + v.Title)
				}
				i.OwnerID = owner
			}
			matches := q == "" || strings.Contains(search, q)
			if exact != "" {
				matches = id == exact
			}
			if matches && (!pendingOnly || pending) {
				items = append(items, Follow{Kind: "video", ID: id, AddedAt: time.Unix(0, added), Summary: &i, DiscoveryOwnerID: discovery})
			}
		}
		return rows.Err()
	})
	if err != nil {
		result.Error = "本地关注库读取失败：" + err.Error()
		return result
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if order == "" || order == "added" {
			if !a.AddedAt.Equal(b.AddedAt) {
				return a.AddedAt.After(b.AddedAt)
			}
		} else if cmp := compareItems(followItem(a), followItem(b), order); cmp != 0 {
			return cmp < 0
		}
		return a.ID < b.ID
	})
	result.Total = len(items)
	result.Page = min(max(1, page), max(1, (len(items)+limit-1)/limit))
	start := (result.Page - 1) * limit
	for _, row := range items[start:min(start+limit, len(items))] {
		for _, f := range s.followSliceLocked("video", row.ID) {
			f = displayFollow(f, s.state)
			i := followItem(f)
			if v, ok := known[f.ID]; ok {
				if f.Data == nil && f.Summary == nil && f.Current == nil {
					i = remote.Item{Kind: "video", ID: f.ID, Name: v.Title, PublishedAt: v.PublishedAt, Metric: v.Views, Cover: v.Cover}
				}
				i.OwnerID = owner
				f.Data = &remote.Detail{Item: i}
			}
			if f.Data == nil && f.Discovery != nil {
				f.Data = &remote.Detail{Item: i}
			}
			result.Items = append(result.Items, f)
		}
	}
	if err = s.readErrorLocked(); err != nil {
		result.Error = err.Error()
	}
	return result
}
