// 字幕按 CID 和轨道更新。未选择入库时，播放器从清单登记的本地外挂文件读取。
package download

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func srtTime(ms int64) string {
	return fmt.Sprintf("%02d:%02d:%02d,%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}
func encodeSRT(rows []cue) []byte {
	var out strings.Builder
	for i, r := range rows {
		lines := strings.Split(r.Content, "\n")
		for j, line := range lines {
			if strings.TrimSpace(line) == "" {
				lines[j] = "\u00a0"
			}
		}
		fmt.Fprintf(&out, "%d\r\n%s --> %s\r\n%s\r\n\r\n", i+1, srtTime(r.Start), srtTime(r.End), strings.Join(lines, "\r\n"))
	}
	return []byte(out.String())
}
func decodeSRT(raw []byte) ([]cue, error) {
	var rows []cue
	for _, block := range strings.Split(strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n")), "\n\n") {
		parts := strings.SplitN(block, "\n", 3)
		if len(parts) != 3 {
			return nil, invalid
		}
		var a, b, c, d, e, f, g, h int64
		if n, err := fmt.Sscanf(parts[1], "%d:%d:%d,%d --> %d:%d:%d,%d", &a, &b, &c, &d, &e, &f, &g, &h); n != 8 || err != nil {
			return nil, invalid
		}
		start, end := ((a*60+b)*60+c)*1000+d, ((e*60+f)*60+g)*1000+h
		if start < 0 || end <= start {
			return nil, invalid
		}
		rows = append(rows, cue{start, end, parts[2]})
	}
	return rows, nil
}

func sidecar(dir, name, key string) string {
	return filepath.Join(dir, strings.TrimSuffix(name, ".mp4")+"."+key)
}

// 一条轨道的外挂和清单在同一目录暂存。常规失败时只撤销本轮发布且未再
// 变动的文件，不能把恢复操作变成对外部新文件的覆盖。
type trackOutput struct {
	path, staged, backup string
	before, after        os.FileInfo
}

func writeStaged(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (out *trackOutput) prepare(temp string, data []byte, owned bool) error {
	prior, err := fileSnapshot(out.path)
	if err == nil {
		old, err := readSidecar(out.path)
		if err != nil {
			return err
		}
		out.before = prior
		if bytes.Equal(old, data) {
			// 发布后清单落盘前中断，仅认领内容相同的孤立文件。
			return nil
		}
		if !owned {
			return os.ErrExist
		}
		out.backup = temp + ".old"
		if err = writeStaged(out.backup, old); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	out.staged = temp
	if err = writeStaged(temp, data); err != nil {
		return err
	}
	out.after, err = fileSnapshot(temp)
	return err
}

func (out trackOutput) apply() error {
	if out.staged != "" {
		return publishFile(out.staged, out.path, out.before)
	}
	if !unchangedFile(out.path, out.before) {
		return os.ErrExist
	}
	return nil
}

func (out trackOutput) restore() error {
	if out.staged == "" {
		return nil
	}
	if out.backup != "" {
		return publishFile(out.backup, out.path, out.after)
	}
	if !unchangedFile(out.path, out.after) {
		return os.ErrExist
	}
	return os.Remove(out.path)
}

var errSubtitleRestore = errors.New("字幕保存未完成，部分文件无法安全恢复，请检查投稿目录中的 .subtitle- 备份")

// 调用方持有清单锁，m 已合并当前轨道。数据库最后提交，提交前失败逆序
// 恢复文件。跨文件系统和 SQLite 不能保证异常断电时的原子性。
func writeTrack(ctx context.Context, dir, cid string, m Manifest, tr, old SubtitleTrack, rows []cue, raw []byte, guard func() error) (err error) {
	tmp, err := os.MkdirTemp(dir, ".subtitle-")
	if err != nil {
		return err
	}
	var outputs []trackOutput
	applied := 0
	defer func() {
		if err != nil {
			for i := applied - 1; i >= 0; i-- {
				if outputs[i].restore() != nil {
					err = errSubtitleRestore
				}
			}
		}
		if err != errSubtitleRestore {
			_ = os.RemoveAll(tmp)
		}
	}()
	stage := func(label, path string, data []byte, owned bool) error {
		out := trackOutput{path: path}
		if err := out.prepare(filepath.Join(tmp, label), data, owned); err != nil {
			return err
		}
		outputs = append(outputs, out)
		return nil
	}
	path := sidecar(dir, m.name(cid), tr.Key)
	if tr.Raw {
		if err = stage("track.json", path+".json", raw, old.Raw || old.HasRaw); err != nil {
			return err
		}
	}
	if tr.SRT {
		if err = stage("track.srt", path+".srt", encodeSRT(rows), old.SRT || old.HasSRT); err != nil {
			return err
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err = stage("manifest.json", filepath.Join(dir, "manifest.json"), append(data, '\n'), true); err != nil {
		return err
	}
	var tx *sql.Tx
	if tr.Database {
		db, err := dbAt(filepath.Join(dir, "content.db"))
		if err != nil {
			return err
		}
		defer db.Close()
		if _, err = db.ExecContext(ctx, schema); err != nil {
			return err
		}
		tx, err = db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = replaceTimeline(ctx, tx, cid, tr, rows); err != nil {
			return err
		}
	}
	if err = guard(); err != nil {
		return err
	}
	for _, out := range outputs {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = out.apply(); err != nil {
			return err
		}
		applied++
	}
	if tx != nil {
		return tx.Commit()
	}
	return nil
}

func replaceTimeline(ctx context.Context, tx *sql.Tx, cid string, tr SubtitleTrack, rows []cue) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM subtitles WHERE cid=? AND track=?", cid, tr.Key); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO subtitles(cid,track,language,source,seq,start_ms,end_ms,content) VALUES(?,?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, r := range rows {
		if _, err = stmt.ExecContext(ctx, cid, tr.Key, tr.Language, tr.Source, i+1, r.Start, r.End, r.Content); err != nil {
			return err
		}
	}
	return nil
}

func readSubtitles(dir string, m Manifest, cid, key string) ([]cue, error) {
	for _, tr := range m.Subtitles[cid] {
		if tr.Key != key {
			continue
		}
		if tr.Database {
			rows, err := readTimeline(dir, cid, key)
			if err == nil && len(rows) > 0 {
				return rows, nil
			}
		}
		path := sidecar(dir, m.name(cid), key)
		if tr.Raw {
			if raw, err := readSidecar(path + ".json"); err == nil {
				if rows, err := decodeCues(raw); err == nil {
					return rows, nil
				}
			}
		}
		if tr.SRT {
			if data, err := readSidecar(path + ".srt"); err == nil {
				return decodeSRT(data)
			}
		}
	}
	return nil, invalid
}

func readSidecar(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 16<<20+1))
	if len(b) > 16<<20 {
		return nil, invalid
	}
	return b, err
}

func readTimeline(dir, cid, key string) ([]cue, error) {
	path := filepath.Join(dir, "content.db")
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := dbAt(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query("SELECT start_ms,end_ms,content FROM subtitles WHERE cid=? AND track=? ORDER BY seq", cid, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []cue
	for rows.Next() {
		var r cue
		if err = rows.Scan(&r.Start, &r.End, &r.Content); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}
