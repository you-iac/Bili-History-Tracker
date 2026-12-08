// persistence.go 将关注按记录保存到本地 SQLite，缓存分表；兼容旧接入方的 Storage 接口。
// 调用者持有 Service.mu，网络操作不能进入事务。见 docs/client-library.md。
package library

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/remote"
)

const maxFollows = 100000

type recordStorage interface {
	OpenLibrary(func(*sql.DB, []byte) error) error
	WithLibrary(func(*sql.DB) error) error
}

const librarySchema = `
CREATE TABLE settings (id INTEGER PRIMARY KEY CHECK(id=1), payload BLOB NOT NULL);
CREATE TABLE follows (
 kind TEXT NOT NULL, id TEXT NOT NULL, identity TEXT NOT NULL,
 added INTEGER NOT NULL, pending INTEGER NOT NULL, attention INTEGER NOT NULL,
 checked INTEGER NOT NULL, next_attempt INTEGER NOT NULL, run_id TEXT NOT NULL,
 owner TEXT NOT NULL, discovery_owner TEXT NOT NULL, name TEXT NOT NULL,
 search_text TEXT NOT NULL, metric INTEGER, growth INTEGER, published INTEGER, video_views INTEGER,
 observed INTEGER NOT NULL, has_content INTEGER NOT NULL, payload BLOB NOT NULL, PRIMARY KEY(kind,id)
);
CREATE INDEX follows_added ON follows(added DESC,id);
CREATE INDEX follows_kind_added ON follows(kind,added DESC,id);
CREATE INDEX follows_due ON follows(attention,pending,checked,next_attempt);
CREATE INDEX follows_owner ON follows(kind,owner,metric,published);
CREATE INDEX follows_popular ON follows(kind,metric DESC,id);
CREATE INDEX follows_counts ON follows(kind,pending);
CREATE INDEX follows_title ON follows(kind,name,id);
CREATE INDEX follows_search ON follows(kind,search_text,id);
CREATE INDEX follows_published ON follows(kind,(CASE WHEN published<1000000000000 THEN published*1000 ELSE published END) DESC,id);
CREATE INDEX follows_observed ON follows(kind,observed DESC,id);
CREATE INDEX follows_growth ON follows(kind,growth DESC,id);
CREATE TABLE follow_details (kind TEXT NOT NULL,id TEXT NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(kind,id),FOREIGN KEY(kind,id) REFERENCES follows(kind,id) ON DELETE CASCADE);
CREATE TABLE caches (space TEXT NOT NULL, key TEXT NOT NULL, payload BLOB NOT NULL, PRIMARY KEY(space,key));
PRAGMA user_version=1;`

func validateLibrary(v *state) error {
	base, err := remote.NormalizeBase(v.ServerURL)
	if err != nil || base != v.ServerURL || v.Version != 1 {
		return errors.New("本地关注库格式无效")
	}
	seen := map[string]bool{}
	for index, f := range v.Follows {
		id, err := Normalize(f.Kind, f.ID)
		key := targetKey(f.Kind, f.ID)
		if err != nil || id != f.ID || seen[key] || f.AddedAt.IsZero() || f.Attempts < 0 {
			return errors.New("本地关注标识或格式无效")
		}
		seen[key] = true
		if f.Identity == "" {
			v.Follows[index].Identity = rand.Text()
		}
	}
	return nil
}

func settingsData(v state) ([]byte, error) {
	v.Follows, v.Current, v.History, v.Images = nil, nil, nil, nil
	return json.Marshal(v)
}

func (s *Service) initializeRecords(db *sql.DB, legacy []byte) error {
	v := state{Version: 1, Follows: []Follow{}}
	if len(legacy) > 0 {
		if err := json.Unmarshal(legacy, &v); err != nil {
			return err
		}
	}
	if err := validateLibrary(&v); err != nil {
		return err
	}
	for index, f := range v.Follows {
		if f.Status == nil || !f.Status.Tracking {
			v.Follows[index].Pending = f.Status == nil || f.Status.State != "paused" && f.Status.TrackingState != "paused"
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(librarySchema + uploadsSchema); err != nil {
		return err
	}
	if err = writeSettings(tx, v); err != nil {
		return err
	}
	for _, f := range v.Follows {
		if err = writeFollow(tx, f, v); err != nil {
			return err
		}
	}
	if err = writeCaches(tx, state{}, v); err != nil {
		return err
	}
	return tx.Commit()
}

func writeSettings(tx *sql.Tx, v state) error {
	data, err := settingsData(v)
	if err == nil {
		_, err = tx.Exec("INSERT INTO settings VALUES(1,?) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload", data)
	}
	return err
}

func displayFollow(f Follow, v state) Follow {
	if current, ok := v.Current[targetKey(f.Kind, f.ID)]; ok && current.Item.ObservedAt >= followItem(f).ObservedAt && (current.Source == "platform" || current.ServerURL == v.ServerURL) {
		current.LocalFollow = nil
		f.Current = &current
	}
	return f
}

func writeFollow(tx *sql.Tx, f Follow, v state) error {
	core := f
	core.Summary, core.SummaryAt, core.Current, core.Discovery, core.Data, core.UpdatedAt = nil, nil, nil, nil, nil, nil
	data, err := json.Marshal(core)
	if err != nil {
		return err
	}
	display := displayFollow(f, v)
	i := followItem(display)
	owner := i.OwnerID
	if owner == "" {
		owner = f.DiscoveryOwnerID
	}
	var published any
	if i.PublishedAt > 0 {
		published = i.PublishedAt
	}
	checked, next := int64(0), int64(0)
	if f.CheckedAt != nil {
		checked = f.CheckedAt.UnixMilli()
	}
	if f.NextAttempt != nil {
		next = f.NextAttempt.UnixMilli()
	}
	_, err = tx.Exec(`INSERT INTO follows VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(kind,id) DO UPDATE SET identity=excluded.identity,added=excluded.added,pending=excluded.pending,
 attention=excluded.attention,checked=excluded.checked,next_attempt=excluded.next_attempt,run_id=excluded.run_id,owner=excluded.owner,
 discovery_owner=excluded.discovery_owner,name=excluded.name,search_text=excluded.search_text,metric=excluded.metric,
 growth=excluded.growth,published=excluded.published,video_views=excluded.video_views,observed=excluded.observed,has_content=excluded.has_content,payload=excluded.payload`,
		f.Kind, f.ID, f.Identity, f.AddedAt.UnixNano(), f.Pending, f.NeedsAttention, checked, next, v.session, owner, f.DiscoveryOwnerID,
		strings.ToLower(i.Name), strings.ToLower(f.ID+" "+i.Name+" "+i.OwnerName), i.Metric, i.Growth, published, i.VideoViews, i.ObservedAt, display.Summary != nil || display.Current != nil || display.Data != nil, data)
	if err != nil {
		return err
	}
	content := followContent{Summary: f.Summary, SummaryAt: f.SummaryAt, Current: f.Current, Discovery: f.Discovery, Data: f.Data, UpdatedAt: f.UpdatedAt}
	payload, err := json.Marshal(content)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO follow_details VALUES(?,?,?) ON CONFLICT(kind,id) DO UPDATE SET payload=excluded.payload WHERE payload<>excluded.payload", f.Kind, f.ID, payload)
	return err
}

// followContent 只含可重建展示资料，避免核心状态更新重写同一目标的大段历史缓存。
type followContent struct {
	Summary   *remote.Item    `json:"summary,omitempty"`
	SummaryAt *time.Time      `json:"summary_at,omitempty"`
	Current   *CurrentView    `json:"current,omitempty"`
	Discovery *bilibili.Video `json:"discovery,omitempty"`
	Data      *remote.Detail  `json:"data,omitempty"`
	UpdatedAt *time.Time      `json:"updated_at,omitempty"`
}

func decodeFollow(core, content []byte) (Follow, error) {
	var f Follow
	if err := json.Unmarshal(core, &f); err != nil {
		return f, err
	}
	var c followContent
	if err := json.Unmarshal(content, &c); err != nil {
		return f, err
	}
	f.Summary, f.SummaryAt, f.Current, f.Discovery, f.Data, f.UpdatedAt = c.Summary, c.SummaryAt, c.Current, c.Discovery, c.Data, c.UpdatedAt
	return f, nil
}

const followContentSQL = "(SELECT payload FROM follow_details d WHERE d.kind=follows.kind AND d.id=follows.id)"

func cacheValues(v state) map[string]map[string]any {
	values := map[string]map[string]any{"current": {}, "history": {}, "images": {}}
	for k, x := range v.Current {
		values["current"][k] = x
	}
	for k, x := range v.History {
		values["history"][k] = x
	}
	for k, x := range v.Images {
		values["images"][k] = x
	}
	return values
}

func writeCaches(tx *sql.Tx, old, next state) error {
	a, b := cacheValues(old), cacheValues(next)
	for space, values := range b {
		for key, value := range values {
			if reflect.DeepEqual(value, a[space][key]) {
				continue
			}
			data, err := json.Marshal(value)
			if err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT INTO caches VALUES(?,?,?) ON CONFLICT(space,key) DO UPDATE SET payload=excluded.payload", space, key, data); err != nil {
				return err
			}
		}
		for key := range a[space] {
			if _, ok := values[key]; !ok {
				if _, err := tx.Exec("DELETE FROM caches WHERE space=? AND key=?", space, key); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *Service) loadRecords() error {
	return s.records.WithLibrary(func(db *sql.DB) error {
		var version int
		if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if version != 1 && version != 2 && version != 3 {
			return fmt.Errorf("不支持的本地关注数据库版本 %d", version)
		}
		var data []byte
		if err := db.QueryRow("SELECT payload FROM settings WHERE id=1").Scan(&data); err != nil {
			return err
		}
		if err := json.Unmarshal(data, &s.state); err != nil {
			return err
		}
		if err := validateLibrary(&s.state); err != nil {
			return err
		}
		s.state.Current, s.state.History, s.state.Images = map[string]CurrentView{}, map[string]HistoryView{}, map[string]ImageRecord{}
		rows, err := db.Query("SELECT space,key,payload FROM caches")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var space, key string
			if err = rows.Scan(&space, &key, &data); err != nil {
				return err
			}
			switch space {
			case "current":
				var v CurrentView
				err = json.Unmarshal(data, &v)
				s.state.Current[key] = v
			case "history":
				var v HistoryView
				err = json.Unmarshal(data, &v)
				s.state.History[key] = v
			case "images":
				var v ImageRecord
				err = json.Unmarshal(data, &v)
				s.state.Images[key] = v
			default:
				return errors.New("关注缓存类型无效")
			}
			if err != nil {
				return err
			}
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
		// 先验证旧设置和缓存，避免旧数据格式错误时已经提交结构升级。
		return migrateUploads(db, version)
	})
}

func (s *Service) persistRecords(next state) error {
	return s.records.WithLibrary(func(db *sql.DB) error {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		before, _ := settingsData(s.state)
		after, encodeErr := settingsData(next)
		if encodeErr != nil {
			return encodeErr
		}
		if string(before) != string(after) {
			if err = writeSettings(tx, next); err != nil {
				return err
			}
		}
		for _, f := range next.Follows {
			if err = writeFollow(tx, f, next); err != nil {
				return err
			}
		}
		for _, f := range next.removed {
			if _, err = tx.Exec("DELETE FROM follows WHERE kind=? AND id=? AND identity=?", f.Kind, f.ID, f.Identity); err != nil {
				return err
			}
		}
		if err = writeCaches(tx, s.state, next); err != nil {
			return err
		}
		// 当前资料变更只重建受影响目标的列表投影，缓存淘汰后恢复关注自身资料。
		oldCurrent, newCurrent := cacheValues(s.state)["current"], cacheValues(next)["current"]
		for key, value := range oldCurrent {
			if !reflect.DeepEqual(value, newCurrent[key]) {
				next.reindex = append(next.reindex, key)
			}
		}
		for key, value := range newCurrent {
			if !reflect.DeepEqual(value, oldCurrent[key]) {
				next.reindex = append(next.reindex, key)
			}
		}
		seen := map[string]bool{}
		for _, key := range next.reindex {
			if seen[key] {
				continue
			}
			seen[key] = true
			kind, id, ok := strings.Cut(key, ":")
			if !ok {
				continue
			}
			var data, content []byte
			if err = tx.QueryRow("SELECT payload,"+followContentSQL+" FROM follows WHERE kind=? AND id=?", kind, id).Scan(&data, &content); errors.Is(err, sql.ErrNoRows) {
				continue
			} else if err != nil {
				return err
			}
			f, decodeErr := decodeFollow(data, content)
			if decodeErr != nil {
				return decodeErr
			}
			display := displayFollow(f, next)
			i := followItem(display)
			owner := i.OwnerID
			if owner == "" {
				owner = f.DiscoveryOwnerID
			}
			var published any
			if i.PublishedAt > 0 {
				published = i.PublishedAt
			}
			_, err = tx.Exec("UPDATE follows SET owner=?,name=?,search_text=?,metric=?,growth=?,published=?,video_views=?,observed=?,has_content=? WHERE kind=? AND id=?", owner, strings.ToLower(i.Name), strings.ToLower(f.ID+" "+i.Name+" "+i.OwnerName), i.Metric, i.Growth, published, i.VideoViews, i.ObservedAt, display.Summary != nil || display.Current != nil || display.Data != nil, f.Kind, f.ID)
			if err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

// selectFollowsLocked 的查询只用于受界的页/目标集合；全库读取限于显式切服操作。
func (s *Service) selectFollowsLocked(where string, args []any, suffix string) []Follow {
	return s.selectFollowsWithPrefixLocked("", where, args, suffix)
}

func (s *Service) selectFollowsWithPrefixLocked(prefix, where string, args []any, suffix string) []Follow {
	result := []Follow{}
	err := s.records.WithLibrary(func(db *sql.DB) error {
		rows, err := db.Query(prefix+"SELECT payload,"+followContentSQL+",run_id FROM follows WHERE "+where+" "+suffix, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var data, content []byte
			var runID string
			if err = rows.Scan(&data, &content, &runID); err != nil {
				return err
			}
			f, decodeErr := decodeFollow(data, content)
			if decodeErr != nil {
				return decodeErr
			}
			if runID != s.state.session {
				f.CheckedAt = nil
			}
			result = append(result, f)
		}
		return rows.Err()
	})
	if err != nil {
		s.dbReadErr = err
	}
	return result
}

func (s *Service) followSliceLocked(kind string, ids ...string) []Follow {
	if s.records == nil {
		result := []Follow{}
		for _, f := range s.state.Follows {
			if kind == "" || f.Kind == kind {
				for _, id := range ids {
					if f.ID == id {
						result = append(result, f)
						break
					}
				}
			}
		}
		return result
	}
	if len(ids) == 0 {
		return nil
	}
	marks := make([]string, len(ids))
	args := []any{kind}
	for i, id := range ids {
		marks[i] = "?"
		args = append(args, id)
	}
	return s.selectFollowsLocked("kind=? AND id IN ("+strings.Join(marks, ",")+")", args, "")
}

func (s *Service) firstFollowsLocked(kind string, limit int) []Follow {
	if s.records != nil {
		return s.selectFollowsLocked("kind=?", []any{kind}, fmt.Sprintf("ORDER BY added,id LIMIT %d", limit))
	}
	result := []Follow{}
	for _, f := range s.state.Follows {
		if f.Kind == kind {
			result = append(result, f)
			if len(result) == limit {
				break
			}
		}
	}
	return result
}

func (s *Service) allFollowsLocked() []Follow {
	if s.records == nil {
		return s.state.Follows
	}
	return s.selectFollowsLocked("1", nil, "ORDER BY added,id")
}

func (s *Service) copyFollowsLocked(kind string, ids ...string) state {
	next := s.copyState()
	if s.records != nil {
		next.Follows = s.followSliceLocked(kind, ids...)
	}
	return next
}

func (s *Service) readErrorLocked() error {
	if s.dbReadErr == nil {
		return nil
	}
	err := s.dbReadErr
	s.dbReadErr = nil
	return &Error{Message: "本地关注库读取失败，请检查磁盘或重新启动客户端：" + err.Error(), Status: 500}
}

func (s *Service) countLocked() int {
	if s.records == nil {
		return len(s.state.Follows)
	}
	var count int
	if err := s.records.WithLibrary(func(db *sql.DB) error { return db.QueryRow("SELECT count(*) FROM follows").Scan(&count) }); err != nil {
		s.dbReadErr = err
	}
	return count
}

func (s *Service) followedIDsLocked(kind string, ids []string) map[string]bool {
	result := map[string]bool{}
	if len(ids) == 0 {
		return result
	}
	if s.records == nil {
		wanted := map[string]bool{}
		for _, id := range ids {
			wanted[id] = true
		}
		for _, f := range s.state.Follows {
			if f.Kind == kind && wanted[f.ID] {
				result[f.ID] = true
			}
		}
		return result
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		s.dbReadErr = err
		return result
	}
	err = s.records.WithLibrary(func(db *sql.DB) error {
		rows, err := db.Query("SELECT id FROM follows WHERE kind=? AND id IN (SELECT value FROM json_each(?))", kind, string(encoded))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return err
			}
			result[id] = true
		}
		return rows.Err()
	})
	if err != nil {
		s.dbReadErr = err
	}
	return result
}
