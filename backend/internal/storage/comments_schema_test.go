// comments_schema_test.go 验证0005预留评论数、旧数据兼容与迁移失败的原子回滚。
// 仅操作隔离数据库，不接入评论采集或读取接口。
package storage

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func commentLegacySchema4(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 4 {
		t.Fatal("schema 4 fixture requires four migrations")
	}
	for _, file := range files[:4] {
		script, err := migrationsFS.ReadFile("migrations/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(script)); err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.Exec(`
INSERT INTO creators(platform,creator_id,name,follower_count,first_seen_at,last_referenced_at,last_profile_observed_at,current_profile_hash,current_profile_seq)
VALUES ('bilibili','123','UP',77,1,1,1,X'0102030405060708',1);
INSERT INTO videos(platform,video_id,creator_id,title,duration_seconds,view_count,first_seen_at,last_observed_at,current_hash,current_seq)
VALUES ('bilibili','BV17x411w7KC','123','legacy',42,123,1,1,X'0102030405060708',1);
INSERT INTO video_versions(platform,video_id,seq,observed_at,source_url,content_hash,hash_version,payload)
VALUES ('bilibili','BV17x411w7KC',1,1,'source',X'0102030405060708',1,'{"bvid":"BV17x411w7KC"}');
INSERT INTO metric_samples(platform,subject_type,subject_id,metric,sampled_at,value) VALUES
('bilibili','video','BV17x411w7KC','view',0,123),('bilibili','creator','123','follower',0,77);
PRAGMA user_version=4;`)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSchema5ReservesVideoCommentCount(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "fresh", true: "schema4_upgrade"}[legacy], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fresh.db")
			if legacy {
				path = commentLegacySchema4(t)
			}
			for range 2 {
				store, err := Open(path)
				if err != nil {
					t.Fatal(err)
				}
				func() {
					defer store.Close()
					var version, notNull int
					var columnType string
					var defaultValue sql.NullString
					if err := store.DB().QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 5 {
						t.Fatalf("schema=%d err=%v", version, err)
					}
					if err := store.DB().QueryRow(`SELECT type,"notnull",dflt_value FROM pragma_table_info('videos') WHERE name='comment_count'`).Scan(&columnType, &notNull, &defaultValue); err != nil || columnType != "INTEGER" || notNull != 0 || defaultValue.Valid {
						t.Fatalf("comment column type=%q notnull=%d default=%+v err=%v", columnType, notNull, defaultValue, err)
					}
					var durationType string
					var durationNotNull int
					if err := store.DB().QueryRow(`SELECT type,"notnull" FROM pragma_table_info('collection_activity') WHERE name='success_duration_ms'`).Scan(&durationType, &durationNotNull); err != nil || durationType != "INTEGER" || durationNotNull != 1 {
						t.Fatalf("duration column type=%q notnull=%d err=%v", durationType, durationNotNull, err)
					}
					if !legacy {
						return
					}
					var comments sql.NullInt64
					var views, followers, seq, metrics int64
					var hash, payload string
					if err := store.DB().QueryRow(`SELECT comment_count,view_count,current_seq,hex(current_hash) FROM videos WHERE video_id='BV17x411w7KC'`).Scan(&comments, &views, &seq, &hash); err != nil {
						t.Fatal(err)
					}
					if err := store.DB().QueryRow(`SELECT follower_count FROM creators WHERE creator_id='123'`).Scan(&followers); err != nil {
						t.Fatal(err)
					}
					if err := store.DB().QueryRow(`SELECT payload FROM video_versions WHERE video_id='BV17x411w7KC' AND seq=1`).Scan(&payload); err != nil {
						t.Fatal(err)
					}
					if err := store.DB().QueryRow(`SELECT COUNT(*) FROM metric_samples WHERE (metric='view' AND value=123) OR (metric='follower' AND value=77)`).Scan(&metrics); err != nil {
						t.Fatal(err)
					}
					if comments.Valid || views != 123 || followers != 77 || seq != 1 || hash != "0102030405060708" || payload != `{"bvid":"BV17x411w7KC"}` || metrics != 2 {
						t.Fatalf("legacy data changed: comments=%+v views=%d followers=%d seq=%d hash=%s payload=%s metrics=%d", comments, views, followers, seq, hash, payload, metrics)
					}
					if _, err := store.DB().Exec(`UPDATE videos SET comment_count=-1`); err == nil {
						t.Fatal("negative comment count accepted")
					}
					if _, err := store.DB().Exec(`UPDATE videos SET comment_count=0`); err != nil {
						t.Fatalf("real zero rejected: %v", err)
					}
					if err := store.DB().QueryRow(`SELECT comment_count FROM videos WHERE video_id='BV17x411w7KC'`).Scan(&comments); err != nil || !comments.Valid || comments.Int64 != 0 {
						t.Fatalf("zero confused with unknown: %+v %v", comments, err)
					}
					if _, err := store.DB().Exec(`UPDATE videos SET comment_count=NULL`); err != nil {
						t.Fatal(err)
					}
				}()
			}
		})
	}
}

func TestSchema5CommentMigrationRollback(t *testing.T) {
	path := commentLegacySchema4(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE VIEW collection_activity AS SELECT 1 AS occupied`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if store, err := Open(path); err == nil {
		store.Close()
		t.Fatal("conflicting migration unexpectedly succeeded")
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var version, columns int
	if err = db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('videos') WHERE name='comment_count'`).Scan(&columns); err != nil || version != 4 || columns != 0 {
		t.Fatalf("partial migration: version=%d columns=%d err=%v", version, columns, err)
	}
	if _, err = db.Exec(`DROP VIEW collection_activity`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.DB().QueryRow(`SELECT COUNT(*) FROM pragma_table_info('videos') WHERE name='comment_count'`).Scan(&columns); err != nil || columns != 1 {
		t.Fatalf("migration retry failed: columns=%d err=%v", columns, err)
	}
}
