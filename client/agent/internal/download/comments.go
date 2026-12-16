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
	"strconv"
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

// 中断后从同一轮的已存主楼恢复名额和待补楼层。只保留 ID 和计数。
func resumeRoots(db *sql.DB, run string, expand bool) (map[int64]bool, []thread, error) {
	seen := map[int64]bool{}
	rows, err := db.Query(`WITH saved AS (
        SELECT root,count(*) n FROM records WHERE scope='评论' AND root<>'0' AND seen=? GROUP BY root
    )
    SELECT r.id,r.data,coalesce(saved.n,0) FROM records r LEFT JOIN saved ON saved.root=r.id
    WHERE r.scope='评论' AND r.root='0' AND r.seen=? ORDER BY r.rowid`, run, run)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var pending []thread
	for rows.Next() {
		var id, saved int64
		var data []byte
		if err = rows.Scan(&id, &data, &saved); err != nil {
			return nil, nil, err
		}
		seen[id] = true
		if expand {
			var root thread
			if err = json.Unmarshal(data, &root); err != nil {
				return nil, nil, err
			}
			if root.Replies > saved {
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

func (s *Service) comments(ctx context.Context, t *Task, i int, cookie string, k bilibili.Keys, db *sql.DB, save func([]Record) error) error {
	it, v := &t.Items[i], t.rule()
	aid := number(t.Info.Aid)
	expand := v.ReplyMode == "page" || v.ReplyMode == "all"
	seen, pending, err := resumeRoots(db, t.ID, expand)
	if err != nil {
		return err
	}
	it.Gaps = 0
	drain := func() error {
		for _, root := range pending {
			if err := s.replies(ctx, cookie, k, aid, t.Info.Owner.Mid, root, v.ReplyMode == "all", save); err != nil {
				if err != incomplete {
					return err
				}
				it.Gaps++
			}
		}
		pending = nil
		return nil
	}
	emit := func(batch []Record) error {
		if err := save(batch); err != nil {
			return err
		}
		if !expand {
			return nil
		}
		for _, r := range batch {
			if r.Root == "0" && r.Replies > 0 {
				pending = append(pending, thread{r.ID, r.Replies})
			}
		}
		if !v.RootsFirst {
			return drain()
		}
		return nil
	}
	if !it.RootsDone {
		if err = s.mainPages(ctx, t, i, cookie, k, db, seen, emit); err != nil {
			return err
		}
		it.RootsDone = true
		if err = s.progress(t, i); err != nil {
			return err
		}
	}
	empty := ""
	if _, err = s.checkpoint(t.ID, &empty); err != nil {
		return err
	}
	if err = drain(); err != nil {
		return err
	}
	if it.Gaps > 0 {
		it.Message = fmt.Sprintf("%d 个楼层的回复不完整，已保留可见内容，未核对消失", it.Gaps)
	}
	return nil
}

func (s *Service) mainPages(ctx context.Context, t *Task, i int, cookie string, k bilibili.Keys, db *sql.DB, seen map[int64]bool, emit func([]Record) error) error {
	it, v := &t.Items[i], t.rule()
	if v.LimitMode == "count" && it.Roots >= v.Limit {
		return nil
	}
	offset, _ := s.checkpoint(t.ID, nil)
	percent := v.LimitMode == "percent"
	if percent {
		// 临时表随连接关闭而销毁，未选完前的重试须从首页重新计算分母。
		if _, err := db.Exec("CREATE TEMP TABLE candidates(data BLOB NOT NULL)"); err != nil {
			return err
		}
		offset = ""
	}
	if offset == "" {
		it.Scanned, it.Matched = 0, 0
	}
	mode := "2"
	if v.Mode == "hot" {
		mode = "3"
	}
	resumed := offset != ""
	visited := map[string]bool{}
	checked := map[int64]bool{}
	for p := 0; p < 100000; p++ {
		visited[offset] = true
		q := url.Values{"type": {"1"}, "oid": {number(t.Info.Aid)}, "mode": {mode}, "pagination_str": {fmt.Sprintf(`{"offset":%q}`, offset)}, "plat": {"1"}, "web_location": {"1315875"}}
		var data struct {
			Replies json.RawMessage
			Top     struct{ Upper *reply }
			Cursor  *struct {
				Is_end           *bool
				All_count        *int64
				Pagination_reply struct{ Next_offset string }
			}
		}
		if err := s.api.DownloadJSON(ctx, "/x/v2/reply/wbi/main", q, cookie, k, &data); err != nil {
			return err
		}
		if data.Cursor == nil || data.Cursor.Is_end == nil {
			return incomplete
		}
		end := *data.Cursor.Is_end
		top := data.Top.Upper
		var replies []reply
		// 平台可用 null 表示空列表。缺字段或首屏声称有评论却返回空结果时不能算成功。
		if (len(data.Replies) == 0 && top == nil) || (len(data.Replies) > 0 && json.Unmarshal(data.Replies, &replies) != nil) {
			return errors.New("评论接口未返回有效的主评论列表")
		}
		emptyButExpected := end && it.Scanned == 0 && data.Cursor.All_count != nil && *data.Cursor.All_count > 0
		if len(replies) == 0 && top == nil && ((!end && string(data.Replies) == "null") || emptyButExpected) {
			return errors.New("评论接口的数量与列表不一致，已跳过消失核对")
		}
		if top != nil && (v.Mode != "hot" || end && len(replies) == 0 && it.Scanned == 0) {
			replies = append([]reply{*top}, replies...)
		}
		var batch []Record
		var staged [][]Record
		selected := it.Roots
		for _, r := range replies {
			if r.Rpid <= 0 || r.Root != 0 {
				return incomplete
			}
			if checked[r.Rpid] || resumed && seen[r.Rpid] {
				continue
			}
			checked[r.Rpid] = true
			it.Scanned++
			if !v.matches(r) {
				continue
			}
			it.Matched++
			if seen[r.Rpid] {
				continue
			}
			if top != nil && top.Rpid == r.Rpid {
				r.Reply_control.Is_up_top = true
			}
			if len(r.Replies) > 0 && r.Rcount == 0 {
				r.Rcount = int64(len(r.Replies))
			}
			group := []Record{r.record(t.Info.Owner.Mid)}
			if v.ReplyMode == "preview" {
				for _, child := range r.Replies {
					if child.Rpid > 0 && child.Root == r.Rpid {
						group = append(group, child.record(t.Info.Owner.Mid))
					}
				}
			}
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
		if percent {
			if err := stageRoots(db, staged); err != nil {
				return err
			}
			if err := s.progress(t, i); err != nil {
				return err
			}
		} else if err := emit(batch); err != nil {
			return err
		}
		if end || v.LimitMode == "page" {
			if percent {
				n := max(0, (it.Matched*v.Percent+99)/100-it.Roots)
				if n == 0 {
					return emit(nil)
				}
				return selectRoots(db, n, emit)
			}
			return nil
		}
		next := data.Cursor.Pagination_reply.Next_offset
		if next == "" || visited[next] {
			// 错误游标不能成为下次重试的起点，保留本轮已提交记录并从首页重新去重。
			empty := ""
			if _, err := s.checkpoint(t.ID, &empty); err != nil {
				return err
			}
			return incomplete
		}
		if !percent {
			if _, err := s.checkpoint(t.ID, &next); err != nil {
				return err
			}
		}
		offset = next
	}
	return incomplete
}

// 楼层计数滞后时只标记该楼覆盖不全。网络、账号和本地写入错误仍中止本项并允许重试。
func (s *Service) replies(ctx context.Context, cookie string, k bilibili.Keys, aid string, owner int64, root thread, all bool, save func([]Record) error) error {
	ids := map[int64]bool{}
	for n := 1; n <= 100000; n++ {
		var page struct {
			Replies []reply
			Page    struct{ Count int64 }
		}
		q := url.Values{"oid": {aid}, "type": {"1"}, "root": {root.ID}, "pn": {strconv.Itoa(n)}, "ps": {"20"}}
		if err := s.api.DownloadJSON(ctx, "/x/v2/reply/reply", q, cookie, k, &page); err != nil {
			return err
		}
		var batch []Record
		for _, r := range page.Replies {
			if r.Rpid <= 0 || number(r.Root) != root.ID {
				return incomplete
			}
			if !ids[r.Rpid] {
				ids[r.Rpid] = true
				batch = append(batch, r.record(owner))
			}
		}
		if len(batch) == 0 {
			return incomplete
		}
		if err := save(batch); err != nil {
			return err
		}
		if !all || int64(len(ids)) >= max(root.Replies, page.Page.Count) {
			return nil
		}
	}
	return incomplete
}
