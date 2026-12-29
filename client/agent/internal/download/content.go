// 投稿内容按稳定 ID 合并。只有完整且可比较的范围才结算缺失。
package download

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type Record struct {
	ID, Root, Parent, UID, Name, Face, Text     string
	Images                                      []string
	Likes, Replies, Time, MS, Mode, Color, Font int64
	Pinned, UP, UpLiked, Deleted                bool
}

const schema = `
CREATE TABLE IF NOT EXISTS records(scope TEXT,id TEXT,root TEXT,ms INTEGER,likes INTEGER,data BLOB,first INTEGER,last INTEGER,missing INTEGER DEFAULT 0,since INTEGER DEFAULT 0,status TEXT DEFAULT '正常',seen TEXT,baseline TEXT DEFAULT '',visible INTEGER DEFAULT 0,prev INTEGER DEFAULT 0,PRIMARY KEY(scope,id));
CREATE INDEX IF NOT EXISTS thread ON records(scope,root,ms,id);
CREATE INDEX IF NOT EXISTS by_run ON records(scope,seen);
CREATE INDEX IF NOT EXISTS timeline ON records(scope,ms,id);
CREATE TABLE IF NOT EXISTS reply_progress(root TEXT PRIMARY KEY,run TEXT NOT NULL,expected INTEGER NOT NULL,done INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS segment_progress(scope TEXT PRIMARY KEY,run TEXT NOT NULL,segment INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS change_events(run TEXT,scope TEXT,id TEXT,kind TEXT,at INTEGER,old TEXT,PRIMARY KEY(run,scope,id,kind));
CREATE TABLE IF NOT EXISTS sync_runs(run TEXT,scope TEXT,started INTEGER,ended INTEGER DEFAULT 0,complete INTEGER DEFAULT 0,progress INTEGER DEFAULT 0,PRIMARY KEY(run,scope));` + readableSchema

func merge(db *sql.DB, run, scope string, rows []Record) error {
	return mergeBatch(db, run, scope, rows, nil, nil)
}

// 按成功提交的新见 ID 累计进度，避免每保存一页回复就重新扫描本轮全部记录。
func mergeBatch(db *sql.DB, run, scope string, rows []Record, it *Item, replies *replyProgress) error {
	count, roots := 0, 0
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if _, e = tx.Exec("INSERT OR IGNORE INTO sync_runs(run,scope,started) VALUES(?,?,?)", run, scope, now); e != nil {
		return e
	}
	for _, r := range rows {
		if r.ID == "" || r.ID == "0" {
			return errors.New("记录标识缺失")
		}
		var status, lastRun string
		var data []byte
		var prev Record
		e = tx.QueryRow("SELECT data,status,seen FROM records WHERE scope=? AND id=?", scope, r.ID).Scan(&data, &status, &lastRun)
		fresh := errors.Is(e, sql.ErrNoRows)
		if !fresh && e != nil {
			return e
		}
		if lastRun == run {
			continue
		}
		count++
		if r.Root == "0" {
			roots++
		}
		if !fresh && json.Unmarshal(data, &prev) != nil {
			return errors.New("旧记录损坏")
		}
		event := func(kind, old string) error {
			_, err := tx.Exec("INSERT OR IGNORE INTO change_events VALUES(?,?,?,?,?,?)", run, scope, r.ID, kind, now, old)
			return err
		}
		next := "正常"
		if r.Deleted {
			next = "已删除"
			if !fresh {
				r = prev
			}
			if status != next {
				e = event(next, "")
			} else {
				e = nil
			}
		} else if fresh {
			e = event("新增", "")
		} else {
			if status != "正常" {
				e = event("恢复", "")
			}
			if e == nil && prev.Text != r.Text {
				e = event("修改", prev.Text)
			}
		}
		if e != nil {
			return e
		}
		b, e := json.Marshal(r)
		if e != nil {
			return e
		}
		_, e = tx.Exec(`INSERT INTO records(scope,id,root,ms,likes,data,first,last,status,seen,prev) VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(scope,id) DO UPDATE SET prev=likes,likes=excluded.likes,data=excluded.data,root=excluded.root,ms=excluded.ms,last=CASE WHEN excluded.status='已删除' THEN last ELSE excluded.last END,missing=0,since=0,status=excluded.status,seen=excluded.seen`, scope, r.ID, r.Root, r.MS, r.Likes, b, now, now, next, run, r.Likes)
		if e != nil {
			return e
		}
	}
	// 只保存各楼最近一轮的进度。重放时即使整页都是已存记录，也要提交完成标记。
	if replies != nil {
		if _, e = tx.Exec("INSERT OR REPLACE INTO reply_progress(root,run,expected,done) VALUES(?,?,?,?)",
			replies.ID, run, replies.Replies, replies.done); e != nil {
			return e
		}
	}
	// sync_runs.progress 是写入批次数，重放会重复计数。弹幕另记实际段号，空段也要提交。
	if it != nil && it.Kind == "弹幕" {
		if _, e = tx.Exec("INSERT OR REPLACE INTO segment_progress(scope,run,segment) VALUES(?,?,?)", scope, run, it.Segments+1); e != nil {
			return e
		}
	}
	if _, e = tx.Exec("UPDATE sync_runs SET progress=progress+1 WHERE run=? AND scope=?", run, scope); e != nil {
		return e
	}
	if e = tx.Commit(); e == nil && it != nil {
		it.Count += count
		it.Roots += roots
	}
	return e
}
func finish(db *sql.DB, run, scope, account string, full bool) error {
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	res, e := tx.Exec("UPDATE sync_runs SET ended=?,complete=? WHERE run=? AND scope=? AND ended=0", now, full, run, scope)
	if e != nil {
		return e
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(account)))
	if _, e = tx.Exec("UPDATE records SET baseline=? WHERE scope=? AND seen=? AND baseline=''", key, scope, run); e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n == 1 && full {
		gone := "已消失"
		if scope != "评论" {
			gone = "已不可见"
		}
		_, e = tx.Exec(`INSERT OR IGNORE INTO change_events SELECT ?,scope,id,CASE WHEN missing=0 THEN '疑似消失' ELSE ? END,? ,'' FROM records WHERE scope=? AND seen<>? AND baseline=? AND missing<2 AND status<>'已删除'`, run, gone, now, scope, run, key)
		if e != nil {
			return e
		}
		_, e = tx.Exec(`UPDATE records SET since=CASE WHEN missing=0 THEN ? ELSE since END,missing=missing+1,status=CASE WHEN missing=0 THEN '疑似消失' ELSE ? END WHERE scope=? AND seen<>? AND baseline=? AND status<>'已删除'`, now, gone, scope, run, key)
		if e != nil {
			return e
		}
		_, e = tx.Exec(`UPDATE records SET visible=(seen=?),missing=CASE WHEN baseline<>? THEN 0 ELSE missing END,baseline=? WHERE scope=?`, run, key, key, scope)
		if e != nil {
			return e
		}
	}
	return tx.Commit()
}
