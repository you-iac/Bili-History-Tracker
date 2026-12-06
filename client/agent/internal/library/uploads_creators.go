// uploads_creators.go 按当前关注 UP 聚合未关注新投稿，再在 SQLite 中分页；展开独立读取少量明细。
// 资料复用关注库的缓存优先展示逻辑，不为列表查询请求平台。见 docs/client-new-uploads.md。
package library

import (
	"database/sql"
	"strings"
	"time"

	"bili-history-tracker/client/agent/internal/remote"
)

// UploadCreator 的 NewCount 是当前筛选后的未关注数量；LatestPublished 取该 UP 窗口内
// 全部已发现投稿（含已关注），避免关注最新视频时改变 UP 的排序位置。
type UploadCreator struct {
	Item            remote.Item `json:"item"`
	NewCount        int         `json:"new_count"`
	LatestPublished int64       `json:"latest_published_at"`
}

// UploadCreatorsPage.Total 按 UP 计数；VideoTotal 按不同 BV 号计数。
type UploadCreatorsPage struct {
	Items      []UploadCreator `json:"items"`
	Total      int             `json:"total"`
	VideoTotal int             `json:"video_total"`
	Page       int             `json:"page"`
	Limit      int             `json:"limit"`
	Sort       string          `json:"sort"`
	UploadListState
}

const uploadCreatorSearch = `(?='' OR instr(lower(v.title||' '||v.video_id||' '||follows.id||' '||follows.name),?)>0)`

// NewUploadCreators 全部候选先聚合再分页，避免先取一页视频导致 UP 数量和计数被截断。
// 合作视频在各来源 UP 下各计一次，VideoTotal 按 BV 号去重。
// order 支持 published（默认）、count、popular（粉丝数）、title；非法值返回 400，不请求平台。
func (s *Service) NewUploadCreators(q, order string, page, limit int) (UploadCreatorsPage, error) {
	if order == "" {
		order = "published"
	}
	r := UploadCreatorsPage{Items: []UploadCreator{}, Page: max(1, page), Limit: pageLimit(limit), Sort: order, UploadListState: s.uploadListState()}
	// ORDER BY 只取固定表达式，不能拼接外部输入；同值以 UID 保持确定次序。
	var orderBy string
	switch order {
	case "published":
		orderBy = "latest DESC,follows.id"
	case "count":
		orderBy = "g.new_count DESC,latest DESC,follows.id"
	case "popular":
		// 复用 UP 库的粉丝数投影；SQLite 降序将 NULL 放最后，零是有效粉丝数。
		orderBy = "CASE WHEN follows.metric>=0 THEN follows.metric END DESC,follows.id"
	case "title":
		orderBy = "COALESCE(NULLIF(follows.name,''),follows.id) COLLATE NOCASE,follows.id"
	default:
		return r, &Error{Message: "新投稿 UP 排序方式无效。", Status: 400}
	}
	if s.records == nil {
		return r, &Error{Message: "新投稿需要本地 SQLite。", Status: 503}
	}
	now := time.Now()
	q = strings.ToLower(strings.TrimSpace(q))
	cfg := r.Config
	from := ` FROM creator_video_sources src JOIN follows ON follows.kind='creator' AND follows.id=src.creator_id JOIN discovered_videos v ON v.video_id=src.video_id
WHERE v.published>=? AND v.published<=? AND NOT EXISTS(SELECT 1 FROM follows fv WHERE fv.kind='video' AND fv.id=v.video_id) AND ` + uploadCreatorSearch
	args := []any{now.Add(-time.Duration(cfg.NewUploads.LookbackDays) * 24 * time.Hour).Unix(), now.Unix(), q, q}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.records.WithLibrary(func(db *sql.DB) error {
		tx, e := db.Begin()
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if e = tx.QueryRow("SELECT COUNT(DISTINCT src.creator_id),COUNT(DISTINCT v.video_id)"+from, args...).Scan(&r.Total, &r.VideoTotal); e != nil {
			return e
		}
		r.Page = min(r.Page, max(1, (r.Total+r.Limit-1)/r.Limit))
		// 排序时间独立于未关注/搜索过滤；数量变化不把尚有候选的 UP 移到其他页。
		query := `WITH grouped AS (SELECT src.creator_id,COUNT(*) new_count` + from + ` GROUP BY src.creator_id)
SELECT follows.payload,` + followContentSQL + `,g.new_count,
(SELECT MAX(recent.published) FROM creator_video_sources all_sources JOIN discovered_videos recent ON recent.video_id=all_sources.video_id
 WHERE all_sources.creator_id=g.creator_id AND recent.published>=? AND recent.published<=?) latest
FROM grouped g JOIN follows ON follows.kind='creator' AND follows.id=g.creator_id ORDER BY ` + orderBy + ` LIMIT ? OFFSET ?`
		rows, e := tx.Query(query, append(args, args[0], args[1], r.Limit, (r.Page-1)*r.Limit)...)
		if e != nil {
			return e
		}
		for rows.Next() {
			var core, content []byte
			var group UploadCreator
			if e = rows.Scan(&core, &content, &group.NewCount, &group.LatestPublished); e != nil {
				rows.Close()
				return e
			}
			f, decodeErr := decodeFollow(core, content)
			if decodeErr != nil {
				rows.Close()
				return decodeErr
			}
			group.Item = followItem(displayFollow(f, s.state))
			group.Item.Kind, group.Item.ID = "creator", f.ID
			r.Items = append(r.Items, group)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		return readUploadCoverage(tx, cfg, now, &r.Coverage)
	})
	return r, err
}
