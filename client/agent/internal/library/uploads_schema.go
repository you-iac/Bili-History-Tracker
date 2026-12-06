// uploads_schema.go 扩展同一个本地库；schema 1 的升级为短事务，不改写已有关注和缓存。
// upload_checks.successes 统计成功页（含首页复核），完整检查单独由 checked 表达。
package library

import (
	"database/sql"
	"fmt"
)

const uploadsSchema = `
CREATE TABLE upload_checks (
 creator_id TEXT PRIMARY KEY, identity TEXT NOT NULL,
 checked INTEGER NOT NULL DEFAULT 0, completed_days INTEGER NOT NULL DEFAULT 0,
 attempted INTEGER NOT NULL DEFAULT 0, succeeded INTEGER NOT NULL DEFAULT 0,
 next_attempt INTEGER NOT NULL DEFAULT 0, failures INTEGER NOT NULL DEFAULT 0,
 turn INTEGER NOT NULL, page INTEGER NOT NULL DEFAULT 1,
 scan_id TEXT NOT NULL DEFAULT '', cutoff INTEGER NOT NULL DEFAULT 0,
 scan_days INTEGER NOT NULL DEFAULT 0, head TEXT NOT NULL DEFAULT '', previous TEXT NOT NULL DEFAULT '',
 error TEXT NOT NULL DEFAULT '', successes INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX upload_checks_due ON upload_checks(next_attempt,turn);
CREATE INDEX upload_checks_turn ON upload_checks(turn);
CREATE TABLE discovered_videos (
 video_id TEXT PRIMARY KEY, published INTEGER NOT NULL, title TEXT NOT NULL,
 cover TEXT NOT NULL, views INTEGER, first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL
);
CREATE INDEX discovered_published ON discovered_videos(published DESC,video_id);
CREATE TABLE creator_video_sources (
 creator_id TEXT NOT NULL, video_id TEXT NOT NULL, scan_id TEXT NOT NULL,
 PRIMARY KEY(creator_id,video_id), FOREIGN KEY(video_id) REFERENCES discovered_videos(video_id) ON DELETE CASCADE
);
CREATE INDEX discovered_sources_video ON creator_video_sources(video_id,creator_id);
CREATE TABLE uploads_runtime (id INTEGER PRIMARY KEY CHECK(id=1), cooldown INTEGER NOT NULL DEFAULT 0, config_seen INTEGER NOT NULL DEFAULT 0, cooldown_code TEXT NOT NULL DEFAULT '');
INSERT INTO uploads_runtime(id) VALUES(1);
PRAGMA user_version=2;`

func migrateUploads(db *sql.DB, version int) error {
	if version == 2 {
		return nil
	}
	if version != 1 {
		return fmt.Errorf("不支持的本地关注数据库版本 %d", version)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(uploadsSchema); err != nil {
		return err
	}
	return tx.Commit()
}
