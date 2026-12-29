// 本地视频和 UP 投稿页只读取已登记的归档。按当前页检查媒体、读取卡片和楼中楼预览。
// 协议与旧客户端兼容，见 docs/client-local-download.md。
package download

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type archiveCard struct {
	BV, Title, Pic, Creator                   string
	Updated, Duration                         int64
	Parts, Videos                             int
	UnavailableVideos                         int `json:",omitempty"`
	Comments, Danmaku, Subtitles, Unavailable bool
}

func readArchive(a Archive) (Manifest, Info, error) {
	m, err := manifest(a.Dir)
	var info Info
	if err != nil || m.BV != a.BV {
		return m, info, invalid
	}
	info, err = archiveInfo(a, m)
	return m, info, err
}

func archiveInfo(a Archive, m Manifest) (Info, error) {
	var info Info
	raw, err := os.ReadFile(filepath.Join(a.Dir, "metadata.json"))
	if err != nil || json.Unmarshal(raw, &info) != nil || info.Bvid != a.BV || info.Aid != m.Aid {
		return info, invalid
	}
	return info, nil
}

// 清单归属已由 manifest 校验。列表和详情只核对当前文件类型、长度，扫描和复用时才读完整摘要。
func availableMedia(dir string, p Part) bool {
	if p.File == "" || p.Size <= 0 {
		return false
	}
	st, err := os.Lstat(filepath.Join(dir, p.File))
	return err == nil && st.Mode().IsRegular() && st.Size() == p.Size
}

func cardFor(a Archive) archiveCard {
	card := archiveCard{BV: a.BV, Title: a.Title, Updated: a.Updated}
	m, v, err := readArchive(a)
	if err != nil {
		card.Unavailable = true
		return card
	}
	card.Pic, card.Creator = v.Pic, v.Owner.Name
	card.Subtitles = len(m.Subtitles) > 0
	card.Comments = m.Updated["评论"] > 0
	for cid, p := range m.Parts {
		if availableMedia(a.Dir, p) {
			card.Videos++
			card.Duration += int64(p.Duration)
		} else if p.File != "" {
			card.UnavailableVideos++
		}
		if m.Updated["弹幕"+cid] > 0 {
			card.Danmaku = true
		}
	}
	card.Parts = len(m.Parts)
	return card
}

// DownloadedVideos 按当前页的 BV 顺序返回至少有一个本地视频分 P 的投稿。
// 仅在锁内取索引。评论任务可能失败或单独完成，不能用任务状态推断有无媒体。
func (s *Service) DownloadedVideos(ctx context.Context, ids []string) []string {
	s.mu.Lock()
	archives := make([]Archive, 0, len(ids))
	for _, id := range ids {
		if a, ok := s.state.Archives[id]; ok && a.BV == id {
			archives = append(archives, a)
		}
	}
	s.mu.Unlock()

	saved := make([]string, 0, len(archives))
	for _, a := range archives {
		if ctx.Err() != nil {
			break
		}
		m, _, err := readArchive(a)
		if err != nil {
			continue
		}
		for _, p := range m.Parts {
			if availableMedia(a.Dir, p) {
				saved = append(saved, a.BV)
				break
			}
		}
	}
	return saved
}

// 不持有队列锁访问磁盘。某个目录被移走时仍显示该条目，其他卡片继续可用。
func (s *Service) archiveList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.Lock()
	if q.Get("view") != "cards" {
		index := maps.Clone(s.state.Archives)
		s.mu.Unlock()
		send(w, index)
		return
	}
	all := make([]Archive, 0, len(s.state.Archives))
	for _, a := range s.state.Archives {
		all = append(all, a)
	}
	s.mu.Unlock()
	needle := strings.ToLower(strings.TrimSpace(q.Get("q")))
	list := all[:0]
	for _, a := range all {
		if strings.Contains(strings.ToLower(a.Title+" "+a.BV), needle) {
			list = append(list, a)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Updated != list[j].Updated {
			return list[i].Updated > list[j].Updated
		}
		return list[i].BV < list[j].BV
	})
	const limit = 24
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(1, min(page, (len(list)+limit-1)/limit))
	items := []archiveCard{}
	start := (page - 1) * limit
	for _, a := range list[start:min(start+limit, len(list))] {
		if r.Context().Err() != nil {
			return
		}
		items = append(items, cardFor(a))
	}
	send(w, struct {
		Items       []archiveCard
		Page, Total int
	}{items, page, len(list)})
}

type localRecord struct {
	Record
	Status                   string
	First, Last, Since, Prev int64
	LocalReplies             int           `json:",omitempty"`
	Preview                  []localRecord `json:",omitempty"`
}

type threadPage struct {
	Items []localRecord
	Total int
	More  bool
}

type recordReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readRecords(ctx context.Context, db recordReader, query string, params ...any) ([]localRecord, error) {
	rows, e := db.QueryContext(ctx, "SELECT data,status,first,last,since,prev FROM records WHERE "+query, params...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []localRecord{}
	for rows.Next() {
		var x localRecord
		var b []byte
		if e = rows.Scan(&b, &x.Status, &x.First, &x.Last, &x.Since, &x.Prev); e != nil {
			return nil, e
		}
		if json.Unmarshal(b, &x.Record) != nil {
			return nil, invalid
		}
		list = append(list, x)
	}
	return list, rows.Err()
}

// 同一次只读事务内统计命中数，按主楼取前两条本地回复。先关闭主查询，再复用单连接。
func readThreads(ctx context.Context, db *sql.DB, where, order string, args []any, off int, preview bool) (threadPage, error) {
	page := threadPage{Items: []localRecord{}}
	tx, e := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return page, e
	}
	defer tx.Rollback()
	if e = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM records WHERE "+where, args...).Scan(&page.Total); e != nil {
		return page, e
	}
	// where 和 order 仅来自路由中的白名单，用户输入全部走参数绑定。
	page.Items, e = readRecords(ctx, tx, where+" ORDER BY "+order+" LIMIT 50 OFFSET ?", append(args, off)...)
	if e != nil {
		return page, e
	}
	page.More = off+len(page.Items) < page.Total
	if preview {
		for i := range page.Items {
			x := &page.Items[i]
			if e = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM records WHERE scope='评论' AND root=?", x.ID).Scan(&x.LocalReplies); e != nil {
				return page, e
			}
			if x.LocalReplies > 0 {
				x.Preview, e = readRecords(ctx, tx, "scope='评论' AND root=? ORDER BY ms,id LIMIT 2", x.ID)
				if e != nil {
					return page, e
				}
			}
		}
	}
	return page, tx.Commit()
}
