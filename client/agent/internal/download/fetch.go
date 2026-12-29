// 分段弹幕解码和互动数据的本地提交、断点恢复与可见性结算。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"unicode/utf8"
)

var incomplete = errors.New("平台分页不完整，已保留读取结果")

// wire 只解析弹幕协议中的标量与长度编码字段，越界时拒绝整段。
func wire(b []byte, fn func(uint64, uint64, []byte) error) error {
	for len(b) > 0 {
		k, n := binary.Uvarint(b)
		if n <= 0 || k < 8 {
			return incomplete
		}
		b = b[n:]
		var v uint64
		var d []byte
		switch k & 7 {
		case 0, 2:
			v, n = binary.Uvarint(b)
			if n <= 0 {
				return incomplete
			}
			b = b[n:]
			if k&7 == 2 {
				if v > uint64(len(b)) {
					return incomplete
				}
				d = b[:v]
				b = b[v:]
			}
		case 1:
			if len(b) < 8 {
				return incomplete
			}
			b = b[8:]
		case 5:
			if len(b) < 4 {
				return incomplete
			}
			b = b[4:]
		default:
			return incomplete
		}
		if e := fn(k>>3, v, d); e != nil {
			return e
		}
	}
	return nil
}
func decode(b []byte) ([]Record, error) {
	// HTTP 200 也可能是 JSON 提示或 HTML 错误页，不能当成没有弹幕。
	trimmed := bytes.TrimSpace(b)
	if bytes.HasPrefix(b, []byte("<")) || (bytes.HasPrefix(trimmed, []byte("{")) || bytes.HasPrefix(trimmed, []byte("["))) && json.Valid(trimmed) {
		return nil, errors.New("弹幕接口未返回有效的分段数据")
	}
	var rows []Record
	e := wire(b, func(f, v uint64, d []byte) error {
		if f == 2 && v != 0 {
			return incomplete
		}
		if f != 1 {
			return nil
		}
		var r Record
		err := wire(d, func(key, x uint64, y []byte) error {
			switch key {
			case 1:
				r.ID = strconv.FormatUint(x, 10)
			case 2:
				r.MS = int64(x)
			case 3:
				r.Mode = int64(x)
			case 4:
				r.Font = int64(x)
			case 5:
				r.Color = int64(x)
			case 7:
				r.Text = string(y)
			case 8:
				r.Time = int64(x)
			case 12:
				if len(y) > 0 {
					r.ID = string(y)
				}
			}
			return nil
		})
		if err != nil || r.ID == "" || !utf8.ValidString(r.Text) || r.Text == "" {
			return incomplete
		}
		rows = append(rows, r)
		return nil
	})
	return rows, e
}
func (s *Service) collect(ctx context.Context, t *Task, i int, cookie string, k bilibili.Keys, guard func() error) error {
	it := &t.Items[i]
	scope := it.Kind
	var p Part
	if it.Page > 0 {
		p = t.Info.Pages[it.Page-1]
		scope = number(p.CID)
	}
	db, e := dbAt(filepath.Join(t.Dir, "content.db"))
	if e != nil {
		return e
	}
	defer db.Close()
	if _, e = db.Exec(schema); e != nil {
		return e
	}
	// 两个库可以被分别恢复。内容库落后时，队列的完成标记不能用来跳过已丢失的页或段。
	queuedRoots := it.Roots
	if e = db.QueryRow("SELECT count(*),count(*) FILTER (WHERE root='0') FROM records WHERE scope=? AND seen=?", scope, t.ID).Scan(&it.Count, &it.Roots); e != nil {
		return e
	}
	if it.Page == 0 && it.Roots < queuedRoots {
		it.RootsDone = false
		it.Scanned, it.Matched, it.EmptyPages = 0, 0, 0
		if e = s.checkpoint(t, i, ""); e != nil {
			return e
		}
	}
	if it.Segments > 0 {
		var committed int
		if e = db.QueryRow("SELECT coalesce(max(segment),0) FROM segment_progress WHERE scope=? AND run=?", scope, t.ID).Scan(&committed); e != nil {
			return e
		}
		// 只信任队列和内容库都确认的段。旧库没有段号时从第一段重读，仍按本轮 ID 去重。
		it.Segments = min(it.Segments, committed)
	}
	save := func(rows []Record, replies *replyProgress) error {
		if e := guard(); e != nil {
			return e
		}
		return mergeBatch(db, t.ID, scope, rows, it, replies)
	}
	if it.Page == 0 {
		e = s.comments(ctx, t, i, cookie, k, db, save)
	} else {
		// 断点只沿用同一轮已提交的段，提交后崩溃最多重复读取一段。
		for n := it.Segments + 1; n <= (p.Duration+359)/360; n++ {
			var b []byte
			b, e = s.api.Segment(ctx, cookie, scope, strconv.Itoa(n))
			if e != nil {
				return e
			}
			rows, err := decode(b)
			if err != nil {
				return err
			}
			if e = save(rows, nil); e != nil {
				return e
			}
			it.Segments = n
			if e = s.progress(t, i); e != nil {
				return e
			}
		}
	}
	if e != nil {
		return e
	}
	if e = guard(); e != nil {
		return e
	}
	// 空结果仅描述本次可见范围，不能据此把此前整个评论区或弹幕池标成消失。
	if it.Count == 0 && it.Outcome == "" {
		it.Outcome = "empty"
		if it.Kind == "评论" && it.Scanned > 0 && it.Matched == 0 {
			it.Outcome = "filtered"
		}
	}
	// 分页未取全时保持本轮可续作，避免手动重试成功后被已结算标记挡住。
	if it.Outcome != "partial" {
		if e = finish(db, t.ID, scope, t.Account, t.Full && it.Gaps == 0 && it.Count > 0); e != nil {
			return e
		}
	}
	return db.QueryRow("SELECT count(*) FILTER(WHERE kind='新增'),count(*) FILTER(WHERE kind IN ('已删除','已消失','已不可见')),count(*) FILTER(WHERE kind='恢复') FROM change_events WHERE run=? AND scope=?", t.ID, scope).Scan(&it.Added, &it.Missing, &it.Restored)
}
