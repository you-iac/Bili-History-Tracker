// 主评论按平台顺序去重、筛选和截取。楼中楼只对入选主楼发起请求。
// 范围语义及断点边界见 docs/client-local-download.md。
package download

import (
	"bili-history-tracker/client/agent/internal/bilibili"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

type reply struct {
	Replies                                      []reply
	Rpid, Root, Parent, Mid, Like, Ctime, Rcount int64
	Member                                       struct{ Uname, Avatar string }
	Content                                      struct {
		Message  string
		Pictures []struct{ Img_src string }
		Emote    map[string]struct{ Url string }
	}
	Up_action     struct{ Like bool }
	Reply_control struct{ Is_up_top bool }
	Is_deleted    bool
}

func (r reply) record(owner int64) Record {
	x := Record{ID: number(r.Rpid), UID: number(r.Mid), Name: r.Member.Uname, Face: r.Member.Avatar, Text: r.Content.Message, Root: number(r.Root), Parent: number(r.Parent), Likes: r.Like, Time: r.Ctime, MS: r.Ctime, Replies: r.Rcount, UP: r.Mid == owner, UpLiked: r.Up_action.Like, Pinned: r.Reply_control.Is_up_top, Deleted: r.Is_deleted}
	for _, p := range r.Content.Pictures {
		x.Images = append(x.Images, p.Img_src)
	}
	for _, p := range r.Content.Emote {
		x.Images = append(x.Images, p.Url)
	}
	return x
}

func (v CommentRule) matches(r reply) bool {
	has := r.Rcount > 0 || len(r.Replies) > 0
	return r.Like >= v.MinLikes && (v.ReplyFilter == "any" || (v.ReplyFilter == "with") == has)
}

type thread struct {
	ID      string
	Replies int64
}

// 完成标记只对同轮有效。旧库和中断时没有标记的楼层按需重读，不能从已存条数推断读完。
func resumeRoots(db *sql.DB, run string, expand bool) (map[int64]bool, []thread, error) {
	seen := map[int64]bool{}
	rows, err := db.Query(`SELECT r.id,r.data,coalesce(p.expected,0),coalesce(p.done,0)
    FROM records r LEFT JOIN reply_progress p ON p.root=r.id AND p.run=r.seen
    WHERE r.scope='评论' AND r.root='0' AND r.seen=? ORDER BY r.rowid`, run)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var pending []thread
	for rows.Next() {
		var id, expected int64
		var done bool
		var data []byte
		if err = rows.Scan(&id, &data, &expected, &done); err != nil {
			return nil, nil, err
		}
		seen[id] = true
		if expand && !done {
			var root thread
			if err = json.Unmarshal(data, &root); err != nil {
				return nil, nil, err
			}
			root.Replies = max(root.Replies, expected)
			if root.Replies > 0 {
				pending = append(pending, root)
			}
		}
	}
	return seen, pending, rows.Err()
}

// 分母只计命中条件的不同主楼。用当前连接的临时表保持平台顺序，
// 不把未入选的评论写进归档，也不在内存里堆积整部投稿的评论正文。
func stageRoots(db *sql.DB, batch [][]Record) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, group := range batch {
		b, err := json.Marshal(group)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO candidates(data) VALUES(?)", b); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func selectRoots(db *sql.DB, n int, emit func([]Record) error) error {
	if n == 0 {
		return emit(nil)
	}
	for start := 0; start < n; start += 100 {
		rows, err := db.Query("SELECT data FROM candidates WHERE rowid>? AND rowid<=? ORDER BY rowid", start, min(start+100, n))
		if err != nil {
			return err
		}
		var batch []Record
		for rows.Next() {
			var data []byte
			var group []Record
			if err = rows.Scan(&data); err == nil {
				err = json.Unmarshal(data, &group)
			}
			if err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, group...)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if err = rows.Close(); err != nil {
			return err
		}
		if err = emit(batch); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) comments(ctx context.Context, t *Task, i int, cookie string, k bilibili.Keys, db *sql.DB, save func([]Record, *replyProgress) error) error {
	it, v := &t.Items[i], t.rule()
	aid := number(t.Info.Aid)
	expand := v.ReplyMode == "page" || v.ReplyMode == "all"
	seen, pending, err := resumeRoots(db, t.ID, expand)
	if err != nil {
		return err
	}
	it.Gaps, it.Outcome, it.Message = 0, "", ""
	var gaps []string
	saveReplies := func(batch []Record, replies *replyProgress) error {
		if err := save(batch, replies); err != nil {
			return err
		}
		return s.progress(t, i)
	}
	drain := func() error {
		for _, root := range pending {
			if err := s.replies(ctx, cookie, k, aid, t.Info.Owner.Mid, root, v.ReplyMode == "all", saveReplies); err != nil {
				if _, ok := err.(pageIssue); !ok {
					return err
				}
				it.Gaps++
				gaps = append(gaps, root.ID)
			}
		}
		pending = nil
		return nil
	}
	emit := func(batch []Record) error {
		if err := save(batch, nil); err != nil {
			return err
		}
		// 百分比模式在读完主列表后分批保存，没有可复用的主列表游标。
		if v.LimitMode == "percent" {
			if err := s.progress(t, i); err != nil {
				return err
			}
		}
		if !expand {
			return nil
		}
		for _, r := range batch {
			if r.Root == "0" && r.Replies > 0 {
				pending = append(pending, thread{r.ID, r.Replies})
			}
		}
		return nil
	}
	var notes []string
	if !it.RootsDone {
		err = s.mainPages(ctx, t, i, cookie, k, db, seen, emit, drain)
		if issue, ok := err.(pageIssue); ok {
			// 后续可手动重试。保留已提交的主楼，并继续补齐它们的楼中楼。
			it.Outcome = "partial"
			notes = append(notes, fmt.Sprintf("主评论%s，已重试 %d 次", issue, commentPageRetries))
			if v.LimitMode == "percent" && it.Roots > 0 {
				notes = append(notes, "比例暂按已读匹配项计算")
			}
		} else if err != nil {
			return err
		} else {
			it.RootsDone = true
		}
		// 主列表分页异常时手动重试从首页开始，按同一任务已保存的 ID 去重。
		if err = s.checkpoint(t, i, ""); err != nil {
			return err
		}
	}
	if v.SmartStop && it.RootsDone && it.EmptyPages >= v.EmptyPageLimit {
		it.Outcome = "smart_stop"
		notes = append(notes, fmt.Sprintf("连续 %d 页无新增匹配主评论，已按设置停止翻页", it.EmptyPages))
	}
	if err = drain(); err != nil {
		return err
	}
	it.ReplyGaps = gaps
	if it.Gaps > 0 {
		it.Outcome = "partial"
		notes = append(notes, fmt.Sprintf("%d 个楼层的回复重试 %d 次后仍不完整", it.Gaps, commentPageRetries))
	}
	if it.Outcome == "partial" {
		if it.Count > 0 {
			notes = append(notes, "已保留读取结果，未核对消失")
		} else {
			notes = append(notes, "本次未保存评论，未核对消失")
		}
	}
	it.Message = strings.Join(notes, "。")
	return nil
}

func (r reply) group(owner int64, preview bool) []Record {
	if len(r.Replies) > 0 && r.Rcount == 0 {
		r.Rcount = int64(len(r.Replies))
	}
	group := []Record{r.record(owner)}
	if preview {
		for _, child := range r.Replies {
			if child.Rpid > 0 && child.Root == r.Rpid {
				group = append(group, child.record(owner))
			}
		}
	}
	return group
}

func (s *Service) mainPages(ctx context.Context, t *Task, i int, cookie string, k bilibili.Keys, db *sql.DB, seen map[int64]bool, emit func([]Record) error, drain func() error) error {
	it, v := &t.Items[i], t.rule()
	if v.LimitMode == "count" && it.Roots >= v.Limit {
		return nil
	}
	offset := s.commentCursor(t.ID)
	// 内容库先于队列提交。两次提交间断电或沿用旧断点时，从首页重建筛选计数并按 ID 去重。
	if it.CursorRoots != it.Roots {
		offset = ""
	}
	percent := v.LimitMode == "percent"
	if percent {
		// 临时表随连接关闭而销毁，未选完前的重试须从首页重新计算分母。
		if _, err := db.Exec("CREATE TEMP TABLE candidates(data BLOB NOT NULL)"); err != nil {
			return err
		}
		offset = ""
	}
	if offset == "" {
		it.Scanned, it.Matched, it.EmptyPages = 0, 0, 0
	}
	mode := "2"
	if v.Mode == "hot" {
		mode = "3"
	}
	resumed := offset != ""
	checked := map[int64]bool{}
	for p := 0; p < 100000; p++ {
		// 逐页补回复前，上一页的游标和连续空页数已一起保存。恢复时先补尚未完成的楼层。
		if !v.RootsFirst {
			if err := drain(); err != nil {
				return err
			}
		}
		q := url.Values{"type": {"1"}, "oid": {number(t.Info.Aid)}, "mode": {mode}, "pagination_str": {fmt.Sprintf(`{"offset":%q}`, offset)}, "plat": {"1"}, "web_location": {"1315875"}}
		// 同页重试共享去重结果。用筛选前的新 ID 判断翻页进展，筛选后的新增数只用于智能停止。
		scanned, matched := 0, 0
		var batch []Record
		var staged [][]Record
		selected := it.Roots
		var end bool
		var next string
		pageErr := retryCommentPage(ctx, func() error {
			page, err := s.readMainPage(ctx, q, cookie, k, v.Mode == "hot", it.Scanned == 0)
			if err != nil {
				return err
			}
			end, next = page.end || v.LimitMode == "page", page.next
			for _, r := range page.roots {
				if checked[r.Rpid] || resumed && seen[r.Rpid] {
					continue
				}
				checked[r.Rpid] = true
				scanned++
				if !v.matches(r) {
					continue
				}
				matched++
				if seen[r.Rpid] {
					continue
				}
				if page.topID == r.Rpid {
					r.Reply_control.Is_up_top = true
				}
				group := r.group(t.Info.Owner.Mid, v.ReplyMode == "preview")
				if percent {
					staged = append(staged, group)
					continue
				}
				batch = append(batch, group...)
				selected++
				if v.LimitMode == "count" && selected >= v.Limit {
					end = true
					break
				}
			}
			if !end {
				if next == "" {
					return pageIssue("缺少下一页游标")
				}
				// 平台可能复用同一游标返回不同内容，游标只用于构造下一次请求。
				if scanned == 0 {
					if len(page.roots) == 0 {
						return pageIssue("分页返回空列表")
					}
					return pageIssue("分页内容重复")
				}
			}
			return nil
		})
		if _, ok := pageErr.(pageIssue); pageErr != nil && !ok {
			return pageErr
		}
		if percent {
			if err := stageRoots(db, staged); err != nil {
				return err
			}
		} else if err := emit(batch); err != nil {
			return err
		}
		// 未提交的整页会在原游标重读，重试途中断网或保存失败时不能提前累计。
		it.Scanned += scanned
		it.Matched += matched
		if percent {
			if err := s.progress(t, i); err != nil {
				return err
			}
		}
		if end || pageErr != nil {
			if percent {
				// 异常结束也要在销毁临时表前保留当前比例；重试时重新计算，只补不足的部分。
				n := max(0, (it.Matched*v.Percent+99)/100-it.Roots)
				if err := selectRoots(db, n, emit); err != nil {
					return err
				}
			}
			return pageErr
		}
		if v.SmartStop {
			if matched == 0 {
				it.EmptyPages++
				if it.EmptyPages >= v.EmptyPageLimit {
					return nil
				}
			} else {
				it.EmptyPages = 0
			}
		}
		if !percent {
			if err := s.checkpoint(t, i, next); err != nil {
				return err
			}
		}
		offset = next
	}
	return errors.New("主评论页数超过安全上限")
}
