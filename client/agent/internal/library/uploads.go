// uploads.go 按本地关注 UP 公平查询近期投稿，逐页保存资料、来源和断点。
// 完整周期与成功页分开；发现不调用 Follow 或服务器。见 docs/client-new-uploads.md。
package library

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
)

// UploadSource 不接收私人关注写操作；实现须遵守取消，并与手动扫描状态隔离。
type UploadSource interface {
	UploadPage(context.Context, string, int) (bilibili.Page, error)
	SetUploadRequestInterval(time.Duration)
}

// SetUploadSource 供 app/httpapi 注入共享 scanner，不启动独立循环。
func (s *Service) SetUploadSource(source UploadSource) {
	s.mu.Lock()
	s.uploadSource = source
	s.mu.Unlock()
}

// RequestUploadsCheck 仅唤醒到期检查，不在网页请求内遍历 UP，也不绕过预算和退避。
func (s *Service) RequestUploadsCheck() {
	select {
	case s.uploads.wake <- struct{}{}:
	default:
	}
}

type uploadJob struct {
	uid, identity, scanID, head, previous string
	page, days, total                     int
	cutoff                                int64
}

func (s *Service) seedUploads() error {
	return s.records.WithLibrary(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.Exec(`DELETE FROM upload_checks WHERE NOT EXISTS (SELECT 1 FROM follows f WHERE f.kind='creator' AND f.id=creator_id AND f.identity=upload_checks.identity)`); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO upload_checks(creator_id,identity,turn)
SELECT f.id,f.identity,(SELECT COALESCE(MAX(turn),0) FROM upload_checks)+ROW_NUMBER() OVER(ORDER BY f.added,f.id)
FROM follows f WHERE f.kind='creator' AND NOT EXISTS (SELECT 1 FROM upload_checks c WHERE c.creator_id=f.id)`)
		if err != nil {
			return err
		}
		return tx.Commit()
	})
}

func (s *Service) nextUpload(c BackgroundConfig, now time.Time) (uploadJob, error) {
	var j uploadJob
	err := s.records.WithLibrary(func(db *sql.DB) error {
		return db.QueryRow(`SELECT c.creator_id,c.identity,c.page,c.scan_id,c.cutoff,c.scan_days,c.head,c.previous,c.scan_total
FROM upload_checks c JOIN follows f ON f.kind='creator' AND f.id=c.creator_id AND f.identity=c.identity
WHERE c.next_attempt<=? AND (SELECT cooldown FROM uploads_runtime WHERE id=1)<=?
AND (c.scan_id<>'' OR c.checked=0 OR c.checked<=? OR c.completed_days<?)
ORDER BY c.turn,c.creator_id LIMIT 1`, now.UnixMilli(), now.UnixMilli(), now.Add(-time.Duration(c.NewUploads.CheckIntervalHours)*time.Hour).UnixMilli(), c.NewUploads.LookbackDays).
			Scan(&j.uid, &j.identity, &j.page, &j.scanID, &j.cutoff, &j.days, &j.head, &j.previous, &j.total)
	})
	return j, err
}

func pageFingerprint(videos []bilibili.Video) string {
	ids := make([]string, 0, len(videos))
	for _, v := range videos {
		ids = append(ids, v.ID)
	}
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return hex.EncodeToString(sum[:])
}

// RunUploadsRound 从真实后台入口执行有界工作；同一实例禁止并行轮次，重启从库中续查。
func (s *Service) RunUploadsRound(ctx context.Context) error {
	if !s.uploads.run.TryLock() {
		return &Error{Message: "新投稿检查正在进行。", Status: 409}
	}
	defer s.uploads.run.Unlock()
	c, _, configErr := s.reloadBackground()
	if configErr != "" {
		return errors.New(configErr)
	}
	if !c.NewUploads.Enabled {
		return nil
	}
	s.mu.Lock()
	source := s.uploadSource
	s.mu.Unlock()
	if source == nil {
		return &Error{Message: "投稿查询源未接入。", Status: 503}
	}
	if ready, ok := source.(interface{ UploadsConfigured() bool }); ok && !ready.UploadsConfigured() {
		return nil
	}
	source.SetUploadRequestInterval(time.Duration(c.Scheduler.MinRequestIntervalMS) * time.Millisecond)
	if err := s.seedUploads(); err != nil {
		return err
	}
	budget := c.NewUploads.MaxPagesPerRound
	for used := 0; used < budget; used++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		c, _, configErr = s.reloadBackground()
		if configErr != "" {
			return errors.New(configErr)
		}
		if !c.NewUploads.Enabled {
			return nil
		}
		if used >= c.NewUploads.MaxPagesPerRound {
			return nil
		}
		j, err := s.nextUpload(c, time.Now())
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if j.scanID == "" || j.days < c.NewUploads.LookbackDays {
			j.scanID, j.page, j.days, j.cutoff, j.head, j.previous, j.total = rand.Text(), 1, c.NewUploads.LookbackDays, time.Now().Add(-time.Duration(c.NewUploads.LookbackDays)*24*time.Hour).Unix(), "", "", -1
		}
		active, err := s.beginUpload(j, time.Now())
		if err != nil {
			return err
		}
		if !active {
			continue
		}
		pn := j.page
		if pn == 0 {
			pn = 1
		}
		result, err := source.UploadPage(ctx, j.uid, pn)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if e := s.failUpload(j, err, time.Now()); e != nil {
				return e
			}
			continue
		}
		latest, _, problem := s.reloadBackground()
		if problem != "" {
			return errors.New(problem)
		}
		if !latest.NewUploads.Enabled {
			return nil
		}
		// 窗口扩大后本页不能证明新范围完整，下轮从首页重新开始。
		if latest.NewUploads.LookbackDays > j.days {
			return nil
		}
		if err = s.saveUploadPage(j, result, time.Now()); err != nil {
			var e *bilibili.Error
			if errors.As(err, &e) {
				if err = s.failUpload(j, err, time.Now()); err != nil {
					return err
				}
				continue
			}
			return err
		}
	}
	return nil
}

func (s *Service) beginUpload(j uploadJob, now time.Time) (bool, error) {
	active := false
	err := s.records.WithLibrary(func(db *sql.DB) error {
		r, e := db.Exec(`UPDATE upload_checks SET attempted=?,scan_id=?,cutoff=?,scan_days=?,page=?,head=?,previous=?,scan_total=?,turn=(SELECT MAX(turn)+1 FROM upload_checks) WHERE creator_id=? AND identity=? AND EXISTS(SELECT 1 FROM follows f WHERE f.kind='creator' AND f.id=creator_id AND f.identity=upload_checks.identity)`, now.UnixMilli(), j.scanID, j.cutoff, j.days, j.page, j.head, j.previous, j.total, j.uid, j.identity)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		active = n > 0
		return e
	})
	return active, err
}

func (s *Service) failUpload(j uploadJob, failure error, now time.Time) error {
	return s.records.WithLibrary(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var count int
		if err = tx.QueryRow("SELECT failures FROM upload_checks WHERE creator_id=? AND identity=?", j.uid, j.identity).Scan(&count); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		delay := time.Minute * time.Duration(1<<min(count, 6))
		var upstream *bilibili.Error
		if errors.As(failure, &upstream) {
			delay = max(delay, upstream.RetryAfter)
			if upstream.Code == "restricted" || upstream.Code == "login_required" {
				delay = max(delay, 15*time.Minute)
			}
			if upstream.Code == "rate_limited" || upstream.Code == "restricted" || upstream.Code == "login_required" {
				if _, err = tx.Exec("UPDATE uploads_runtime SET cooldown=MAX(cooldown,?),cooldown_code=? WHERE id=1", now.Add(delay).UnixMilli(), upstream.Code); err != nil {
					return err
				}
			}
		}
		message := failure.Error()
		if len(message) > 1000 {
			message = message[:1000]
		}
		_, err = tx.Exec(`UPDATE upload_checks SET attempted=?,failures=failures+1,next_attempt=?,error=?,turn=(SELECT MAX(turn)+1 FROM upload_checks) WHERE creator_id=? AND identity=?`, now.UnixMilli(), now.Add(delay).UnixMilli(), message, j.uid, j.identity)
		if err != nil {
			return err
		}
		return tx.Commit()
	})
}

// UploadsCredentialsChanged 在凭据验证成功后解除登录失效退避；仍保留平台限流冷却。
func (s *Service) UploadsCredentialsChanged() error {
	if s.records == nil {
		return nil
	}
	err := s.records.WithLibrary(func(db *sql.DB) error {
		tx, e := db.Begin()
		if e != nil {
			return e
		}
		defer tx.Rollback()
		var code string
		if e = tx.QueryRow("SELECT cooldown_code FROM uploads_runtime WHERE id=1").Scan(&code); e != nil {
			return e
		}
		if code == "login_required" {
			if _, e = tx.Exec("UPDATE uploads_runtime SET cooldown=0,cooldown_code='' WHERE id=1"); e != nil {
				return e
			}
			if _, e = tx.Exec("UPDATE upload_checks SET next_attempt=0 WHERE error<>''"); e != nil {
				return e
			}
		}
		return tx.Commit()
	})
	if err == nil {
		s.RequestUploadsCheck()
	}
	return err
}

func (s *Service) saveUploadPage(j uploadJob, result bilibili.Page, now time.Time) error {
	invalid := &bilibili.Error{Code: "invalid_response", Message: "投稿分页为空、重复或无效，保留已有结果等待重试。"}
	if result.Total < 0 || len(result.Videos) > bilibili.PageSize {
		return invalid
	}
	fingerprint := pageFingerprint(result.Videos)
	for _, v := range result.Videos {
		if id, e := Normalize("video", v.ID); e != nil || id != v.ID || v.PublishedAt < 0 {
			return invalid
		}
	}
	return s.records.WithLibrary(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var exists int
		if err = tx.QueryRow("SELECT COUNT(*) FROM follows WHERE kind='creator' AND id=? AND identity=?", j.uid, j.identity).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return nil
		}
		// 总数变化会导致后续页的偏移；保留旧来源和已写入页，只重置进度。
		totalChanged := j.page != 1 && (j.total < 0 || result.Total != j.total)
		if totalChanged || j.page == 0 && fingerprint != j.head {
			_, err = tx.Exec(`UPDATE upload_checks SET page=1,scan_id='',scan_total=-1,attempted=?,succeeded=?,turn=(SELECT MAX(turn)+1 FROM upload_checks),error='投稿列表变化，等待从首页重新检查' WHERE creator_id=? AND identity=?`, now.UnixMilli(), now.UnixMilli(), j.uid, j.identity)
			if err != nil {
				return err
			}
			return tx.Commit()
		}
		if j.page > 1 && fingerprint == j.previous ||
			len(result.Videos) == 0 && result.Total > 0 && j.page != 0 && j.page <= (result.Total+bilibili.PageSize-1)/bilibili.PageSize {
			return invalid
		}
		complete := j.page == 0
		if !complete {
			if j.page == 1 {
				j.head, j.total = fingerprint, result.Total
			}
			allOld := len(result.Videos) > 0
			for _, v := range result.Videos {
				if v.PublishedAt == 0 || v.PublishedAt >= j.cutoff {
					allOld = false
				}
			}
			complete = len(result.Videos) == 0 || allOld || j.page*bilibili.PageSize >= result.Total
			// 仅候选资料写入发现库；发布时间未知的视频不混进近期范围。
			for _, v := range result.Videos {
				if v.PublishedAt < j.cutoff || v.PublishedAt > now.Add(24*time.Hour).Unix() {
					continue
				}
				_, err = tx.Exec(`INSERT INTO discovered_videos VALUES(?,?,?,?,?,?,?) ON CONFLICT(video_id) DO UPDATE SET published=excluded.published,title=excluded.title,cover=excluded.cover,views=excluded.views,last_seen=excluded.last_seen`, v.ID, v.PublishedAt, v.Title, v.Cover, v.Views, now.UnixMilli(), now.UnixMilli())
				if err != nil {
					return err
				}
				_, err = tx.Exec(`INSERT INTO creator_video_sources VALUES(?,?,?) ON CONFLICT(creator_id,video_id) DO UPDATE SET scan_id=excluded.scan_id`, j.uid, v.ID, j.scanID)
				if err != nil {
					return err
				}
			}
			// 多页扫描最后复查首页，页位移时保留缓存并重新覆盖，不冒充完整快照。
			if complete && j.page > 1 {
				complete = false
				j.page = -1
			}
		}
		if complete {
			if _, err = tx.Exec("DELETE FROM creator_video_sources WHERE creator_id=? AND scan_id<>?", j.uid, j.scanID); err != nil {
				return err
			}
			_, err = tx.Exec(`UPDATE upload_checks SET checked=?,completed_days=?,attempted=?,succeeded=?,page=1,scan_id='',scan_total=-1,failures=0,next_attempt=0,error='',successes=successes+1,turn=(SELECT MAX(turn)+1 FROM upload_checks) WHERE creator_id=? AND identity=?`, now.UnixMilli(), j.days, now.UnixMilli(), now.UnixMilli(), j.uid, j.identity)
		} else {
			_, err = tx.Exec(`UPDATE upload_checks SET attempted=?,succeeded=?,page=?,scan_id=?,cutoff=?,scan_days=?,head=?,previous=?,scan_total=?,failures=0,next_attempt=0,error='',successes=successes+1,turn=(SELECT MAX(turn)+1 FROM upload_checks) WHERE creator_id=? AND identity=?`, now.UnixMilli(), now.UnixMilli(), j.page+1, j.scanID, j.cutoff, j.days, j.head, fingerprint, j.total, j.uid, j.identity)
		}
		if err != nil {
			return err
		}
		if err = pruneUploadCache(tx, now); err != nil {
			return err
		}
		return tx.Commit()
	})
}

// UploadCheck 是可查询的 UP 任务事实；毫秒时间戳为零表示尚无相应记录。
const (
	uploadCacheLimit     = 100000
	uploadCacheHighWater = uploadCacheLimit * 4 / 5
	uploadCacheMaxAge    = 90 * 24 * time.Hour
)

// pruneUploadCache 与新页保存在同一事务。先清孤儿，超过高水位再清过期候选，
// 仍超过容量才按需回收已取关 UP 的独有缓存；任何当前关注来源都会保护未过期视频。
func pruneUploadCache(tx *sql.Tx, now time.Time) error {
	if _, err := tx.Exec(`DELETE FROM discovered_videos
WHERE NOT EXISTS(SELECT 1 FROM creator_video_sources s WHERE s.video_id=discovered_videos.video_id)`); err != nil {
		return err
	}
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM discovered_videos").Scan(&count); err != nil || count <= uploadCacheHighWater {
		return err
	}
	expired, err := tx.Exec("DELETE FROM discovered_videos WHERE published<?", now.Add(-uploadCacheMaxAge).Unix())
	if err != nil {
		return err
	}
	removed, err := expired.RowsAffected()
	if err != nil {
		return err
	}
	excess := count - int(removed) - uploadCacheLimit
	if excess <= 0 {
		return nil
	}
	// 按发布日期从旧到新回收，保留其余可供重新关注复用的缓存。
	evicted, err := tx.Exec(`DELETE FROM discovered_videos WHERE video_id IN (
 SELECT v.video_id FROM discovered_videos v
 WHERE NOT EXISTS (
  SELECT 1 FROM creator_video_sources s
  JOIN follows f ON f.kind='creator' AND f.id=s.creator_id
  WHERE s.video_id=v.video_id
 )
 ORDER BY v.published ASC,v.video_id ASC LIMIT ?
)`, excess)
	if err != nil {
		return err
	}
	removed, err = evicted.RowsAffected()
	if err != nil {
		return err
	}
	if removed < int64(excess) {
		return &bilibili.Error{Code: "capacity", Message: "新投稿缓存达到 100000 条，已无足够可回收的候选；本轮未标记完成。"}
	}
	return nil
}

type UploadCheck struct {
	CreatorID   string `json:"creator_id"`
	Name        string `json:"name"`
	Attempted   int64  `json:"last_attempt_at"`
	Succeeded   int64  `json:"last_page_success_at"`
	Completed   int64  `json:"last_completed_at"`
	NextAttempt int64  `json:"next_attempt_at"`
	Failures    int    `json:"failures"`
	Page        int    `json:"next_page"`
	Error       string `json:"error"`
}

func (s *Service) UploadChecks(page, limit int) ([]UploadCheck, int, error) {
	if s.records == nil {
		return nil, 0, fmt.Errorf("新投稿需要本地 SQLite")
	}
	limit = pageLimit(limit)
	page = max(1, page)
	items := []UploadCheck{}
	total := 0
	err := s.records.WithLibrary(func(db *sql.DB) error {
		tx, e := db.Begin()
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if e = tx.QueryRow("SELECT COUNT(*) FROM follows WHERE kind='creator'").Scan(&total); e != nil {
			return e
		}
		rows, e := tx.Query(`SELECT f.id,f.name,COALESCE(c.attempted,0),COALESCE(c.succeeded,0),COALESCE(c.checked,0),COALESCE(c.next_attempt,0),COALESCE(c.failures,0),COALESCE(c.page,1),COALESCE(c.error,'') FROM follows f LEFT JOIN upload_checks c ON c.creator_id=f.id AND c.identity=f.identity WHERE f.kind='creator' ORDER BY COALESCE(c.attempted,0),f.id LIMIT ? OFFSET ?`, limit, (page-1)*limit)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var v UploadCheck
			if e = rows.Scan(&v.CreatorID, &v.Name, &v.Attempted, &v.Succeeded, &v.Completed, &v.NextAttempt, &v.Failures, &v.Page, &v.Error); e != nil {
				return e
			}
			items = append(items, v)
		}
		return rows.Err()
	})
	return items, total, err
}
