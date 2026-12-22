// 字幕按 CID 和轨道更新。未选择入库时，播放器从清单登记的本地外挂文件读取。
package download

import (
	"bytes"
	"context"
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

func writeSidecar(path string, data []byte, owned bool) error {
	if !owned {
		if prior, err := readSidecar(path); err == nil {
			// 发布后清单落盘前中断，仅认领内容相同的孤立文件。
			if bytes.Equal(prior, data) {
				return nil
			}
			return invalid
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".subtitle-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func writeTrack(ctx context.Context, dir, name, cid string, tr, old SubtitleTrack, rows []cue, raw []byte) error {
	path := sidecar(dir, name, tr.Key)
	if tr.Raw {
		if err := writeSidecar(path+".json", raw, old.Raw || old.HasRaw); err != nil {
			return err
		}
	}
	if tr.SRT {
		if err := writeSidecar(path+".srt", encodeSRT(rows), old.SRT || old.HasSRT); err != nil {
			return err
		}
	}
	if !tr.Database {
		return nil
	}
	db, err := dbAt(filepath.Join(dir, "content.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err = db.ExecContext(ctx, schema); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM subtitles WHERE cid=? AND track=?", cid, tr.Key); err != nil {
		return err
	}
	stmt, err := tx.Prepare("INSERT INTO subtitles(cid,track,language,source,seq,start_ms,end_ms,content) VALUES(?,?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, r := range rows {
		if _, err = stmt.Exec(cid, tr.Key, tr.Language, tr.Source, i+1, r.Start, r.End, r.Content); err != nil {
			return err
		}
	}
	return tx.Commit()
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
