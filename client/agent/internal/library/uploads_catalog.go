// uploads_catalog.go 只从同一 SQLite 快照读取发现结果、未关注计数和覆盖；浏览不请求平台。
package library

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
)

// FollowUpload 只在用户明确操作时关注；平台资料先入本地，远程失败也保留上下文。
func (s *Service) FollowUpload(ctx context.Context, id string) (Follow, error) {
	v, err := s.UploadContext(id)
	if err != nil {
		return Follow{}, err
	}
	f, err := s.Add("video", id)
	if err != nil {
		return f, err
	}
	s.mu.Lock()
	f.epoch = s.serverEpoch
	base := s.state.ServerURL
	s.mu.Unlock()
	f, err = s.update(f, base, func(current *Follow) { current.DiscoveryOwnerID = v.CreatorID; current.Discovery = &v.Video })
	if err != nil {
		return f, err
	}
	return s.followSaved(ctx, f)
}

type UploadVideo struct {
	bilibili.Video
	CreatorID   string `json:"creator_id"`
	CreatorName string `json:"creator_name"`
}

type UploadCoverage struct {
	Creators        int   `json:"creators"`
	Fresh           int   `json:"fresh"`
	Unchecked       int   `json:"unchecked"`
	Stale           int   `json:"stale"`
	Failed          int   `json:"failed"`
	OldestCompleted int64 `json:"oldest_completed_at"`
	Cooldown        int64 `json:"cooldown_until"`
}

type UploadsPage struct {
	Items []UploadVideo `json:"items"`
	Total int           `json:"total"`
	Page  int           `json:"page"`
	Limit int           `json:"limit"`
	UploadListState
}

// UploadListState 让视频明细与 UP 分组使用相同配置及覆盖口径。
type UploadListState struct {
	Coverage     UploadCoverage   `json:"coverage"`
	Config       BackgroundConfig `json:"config"`
	ConfigPath   string           `json:"config_path"`
	ConfigError  string           `json:"config_error,omitempty"`
	RuntimeError string           `json:"runtime_error,omitempty"`
	Busy         bool             `json:"busy"`
}

const uploadMembership = `EXISTS (SELECT 1 FROM creator_video_sources src JOIN follows f ON f.kind='creator' AND f.id=src.creator_id WHERE src.video_id=v.video_id AND (?='' OR src.creator_id=?))`

// NewUploads SQL 分页在去重、名单、发布时间及本地关注过滤后执行。
func (s *Service) NewUploads(q, owner string, page, limit int) (UploadsPage, error) {
	return s.newUploads(q, owner, page, pageLimit(limit), false)
}

func (s *Service) uploadListState() UploadListState {
	c, path, problem := s.reloadBackground()
	r := UploadListState{Config: c, ConfigPath: path, ConfigError: problem}
	s.uploads.mu.Lock()
	r.RuntimeError = s.uploads.runtimeError
	s.uploads.mu.Unlock()
	if s.uploads.run.TryLock() {
		s.uploads.run.Unlock()
	} else {
		r.Busy = true
	}
	return r
}

// NewUploadVideos 对一个 UP 的明细分页，允许少量行；匹配 UP 名称时仍展示其全部候选。
func (s *Service) NewUploadVideos(q, owner string, page, limit int) (UploadsPage, error) {
	id, err := Normalize("creator", owner)
	if err != nil {
		return UploadsPage{}, err
	}
	owner = id
	if limit <= 0 {
		limit = 5
	}
	return s.newUploads(q, owner, page, min(limit, 20), true)
}

func (s *Service) newUploads(q, owner string, page, limit int, searchCreators bool) (UploadsPage, error) {
	r := UploadsPage{Items: []UploadVideo{}, UploadListState: s.uploadListState(), Page: max(1, page), Limit: limit}
	c := r.Config
	if s.records == nil {
		return r, &Error{Message: "新投稿需要本地 SQLite。", Status: 503}
	}
	now := time.Now()
	q = strings.ToLower(strings.TrimSpace(q))
	where := `v.published>=? AND v.published<=? AND ` + uploadMembership + ` AND NOT EXISTS(SELECT 1 FROM follows fv WHERE fv.kind='video' AND fv.id=v.video_id) AND (?='' OR instr(lower(v.title||' '||v.video_id),?)>0)`
	args := []any{now.Add(-time.Duration(c.NewUploads.LookbackDays) * 24 * time.Hour).Unix(), now.Unix(), owner, owner, q, q}
	if searchCreators {
		where = `v.published>=? AND v.published<=? AND NOT EXISTS(SELECT 1 FROM follows fv WHERE fv.kind='video' AND fv.id=v.video_id) AND EXISTS(SELECT 1 FROM creator_video_sources src JOIN follows ON follows.kind='creator' AND follows.id=src.creator_id WHERE src.video_id=v.video_id AND (?='' OR src.creator_id=?) AND ` + uploadCreatorSearch + `)`
	}
	err := s.records.WithLibrary(func(db *sql.DB) error {
		tx, e := db.Begin()
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if e = tx.QueryRow("SELECT COUNT(*) FROM discovered_videos v WHERE "+where, args...).Scan(&r.Total); e != nil {
			return e
		}
		r.Page = min(r.Page, max(1, (r.Total+r.Limit-1)/r.Limit))
		rows, e := tx.Query(`SELECT v.video_id,v.title,v.published,v.cover,v.views,
(SELECT MIN(src.creator_id) FROM creator_video_sources src JOIN follows f ON f.kind='creator' AND f.id=src.creator_id WHERE src.video_id=v.video_id AND (?='' OR src.creator_id=?))
FROM discovered_videos v WHERE `+where+` ORDER BY v.published DESC,v.video_id LIMIT ? OFFSET ?`, append(append([]any{owner, owner}, args...), r.Limit, (r.Page-1)*r.Limit)...)
		if e != nil {
			return e
		}
		for rows.Next() {
			var v UploadVideo
			if e = rows.Scan(&v.ID, &v.Title, &v.PublishedAt, &v.Cover, &v.Views, &v.CreatorID); e != nil {
				rows.Close()
				return e
			}
			r.Items = append(r.Items, v)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		// 页面只解码当前页的显示名；follows.name 是已有轻量搜索投影。
		for i := range r.Items {
			if e = tx.QueryRow("SELECT name FROM follows WHERE kind='creator' AND id=?", r.Items[i].CreatorID).Scan(&r.Items[i].CreatorName); e != nil {
				return e
			}
		}
		return readUploadCoverage(tx, c, now, &r.Coverage)
	})
	return r, err
}

func readUploadCoverage(tx *sql.Tx, c BackgroundConfig, now time.Time, coverage *UploadCoverage) error {
	err := tx.QueryRow(`SELECT COUNT(*),COALESCE(SUM(c.checked>? AND c.completed_days>=?),0),COALESCE(SUM(COALESCE(c.checked,0)=0),0),COALESCE(SUM(c.checked>0 AND (c.checked<=? OR c.completed_days<?)),0),COALESCE(SUM(c.error<>''),0),COALESCE(MIN(NULLIF(c.checked,0)),0)
FROM follows f LEFT JOIN upload_checks c ON c.creator_id=f.id AND c.identity=f.identity WHERE f.kind='creator'`, now.Add(-time.Duration(c.NewUploads.CheckIntervalHours)*time.Hour).UnixMilli(), c.NewUploads.LookbackDays, now.Add(-time.Duration(c.NewUploads.CheckIntervalHours)*time.Hour).UnixMilli(), c.NewUploads.LookbackDays).Scan(&coverage.Creators, &coverage.Fresh, &coverage.Unchecked, &coverage.Stale, &coverage.Failed, &coverage.OldestCompleted)
	if err != nil {
		return err
	}
	return tx.QueryRow("SELECT cooldown FROM uploads_runtime WHERE id=1").Scan(&coverage.Cooldown)
}

// UploadContext 仅恢复当前本地关注 UP 的近期候选资料，不能接受浏览器自报元数据。
func (s *Service) UploadContext(id string) (UploadVideo, error) {
	var v UploadVideo
	if s.records == nil {
		return v, &Error{Message: "新投稿需要本地 SQLite。", Status: 503}
	}
	c, _, _ := s.reloadBackground()
	err := s.records.WithLibrary(func(db *sql.DB) error {
		now := time.Now()
		return db.QueryRow(`SELECT v.video_id,v.title,v.published,v.cover,v.views,MIN(src.creator_id) FROM discovered_videos v JOIN creator_video_sources src ON src.video_id=v.video_id JOIN follows f ON f.kind='creator' AND f.id=src.creator_id WHERE v.video_id=? AND v.published>=? AND v.published<=? GROUP BY v.video_id`, id, now.Add(-time.Duration(c.NewUploads.LookbackDays)*24*time.Hour).Unix(), now.Unix()).Scan(&v.ID, &v.Title, &v.PublishedAt, &v.Cover, &v.Views, &v.CreatorID)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return v, &Error{Message: "该视频已不在当前新投稿范围，请刷新列表。", Status: 404}
	}
	return v, err
}
