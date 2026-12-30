// 校验评论分页并在原位置有限重试。请求仍经过共享限速，登录、限流、网络和存储错误交给队列。
package download

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
)

const commentPageRetries = 3

// pageIssue 仅用于可重试的分页或响应结构异常，消息不含平台正文和游标。
type pageIssue string

func (e pageIssue) Error() string { return string(e) }

func retryCommentPage(ctx context.Context, read func() error) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := read()
		if err == nil {
			return nil
		}
		var apiErr *bilibili.Error
		if errors.As(err, &apiErr) && apiErr.Code == "invalid_response" {
			err = pageIssue("响应格式异常")
		}
		if _, ok := err.(pageIssue); !ok || attempt == commentPageRetries {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond << attempt):
		}
	}
}

type mainCommentPage struct {
	roots []reply
	end   bool
	next  string
	topID int64
}

// 缺列表与明确的空列表含义不同。先校验整页，再交给调用方去重、筛选并决定是否需要下一页。
func (s *Service) readMainPage(ctx context.Context, q url.Values, cookie string, k bilibili.Keys, hot, first bool) (mainCommentPage, error) {
	var page mainCommentPage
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
		return page, err
	}
	if data.Cursor == nil || data.Cursor.Is_end == nil {
		return page, pageIssue("缺少分页结束标记")
	}
	page.end, page.next = *data.Cursor.Is_end, data.Cursor.Pagination_reply.Next_offset
	top := data.Top.Upper
	if len(data.Replies) == 0 && top == nil || len(data.Replies) > 0 && json.Unmarshal(data.Replies, &page.roots) != nil {
		return page, pageIssue("缺少有效列表")
	}
	emptyButExpected := page.end && first && data.Cursor.All_count != nil && *data.Cursor.All_count > 0
	if len(page.roots) == 0 && top == nil && (!page.end && string(data.Replies) == "null" || emptyButExpected) {
		return page, pageIssue("评论数量与列表不一致")
	}
	if top != nil {
		page.topID = top.Rpid
		if !hot || page.end && len(page.roots) == 0 && first {
			page.roots = append([]reply{*top}, page.roots...)
		}
	}
	for _, r := range page.roots {
		if r.Rpid <= 0 || r.Root != 0 {
			return page, pageIssue("主评论标识异常")
		}
	}
	return page, nil
}

// 同轮按已见的最大计数判断完整性，后续页漏报总数不能使未取齐的楼层提前结束。
type replyProgress struct {
	thread
	done bool
}

func (s *Service) replies(ctx context.Context, cookie string, k bilibili.Keys, aid string, owner int64, root thread, all bool, save func([]Record, *replyProgress) error) error {
	ids := map[int64]bool{}
	for n := 1; n <= 100000; n++ {
		q := url.Values{"oid": {aid}, "type": {"1"}, "root": {root.ID}, "pn": {strconv.Itoa(n)}, "ps": {"20"}}
		var count int64
		var batch []Record
		err := retryCommentPage(ctx, func() error {
			var page struct {
				Replies []reply
				Page    struct{ Count int64 }
			}
			if err := s.api.DownloadJSON(ctx, "/x/v2/reply/reply", q, cookie, k, &page); err != nil {
				return err
			}
			for _, r := range page.Replies {
				if r.Rpid <= 0 || number(r.Root) != root.ID {
					return pageIssue("回复归属异常")
				}
			}
			for _, r := range page.Replies {
				if !ids[r.Rpid] {
					ids[r.Rpid] = true
					batch = append(batch, r.record(owner))
				}
			}
			if len(batch) == 0 {
				return pageIssue("回复页无新记录")
			}
			count = page.Page.Count
			return nil
		})
		if err != nil {
			return err
		}
		root.Replies = max(root.Replies, count)
		done := !all || int64(len(ids)) >= root.Replies
		if err := save(batch, &replyProgress{root, done}); err != nil {
			return err
		}
		if done {
			return nil
		}
	}
	return errors.New("楼中楼页数超过安全上限")
}
