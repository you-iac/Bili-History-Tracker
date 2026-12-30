// 本地下载只允许固定平台端点，复用登录与请求限速。见 docs/client-local-download.md。
package bilibili

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DownloadJSON 仅向允许的投稿、字幕清单和评论端点发送凭据。
func (c *Client) DownloadJSON(ctx context.Context, route string, q url.Values, cookie string, k Keys, dst any) error {
	switch route {
	case "/x/web-interface/view", "/x/v2/reply/reply":
	case "/x/v2/reply/wbi/main", "/x/player/wbi/v2":
		q = k.Sign(q, time.Now())
	default:
		return errors.New("无效下载端点")
	}
	return c.get(ctx, route, q, cookie, "", dst)
}

// Subtitle 获取平台返回的字幕正文。独立于登录请求，不把 Cookie 或签名 URL 传给其他主机或日志。
func (c *Client) Subtitle(ctx context.Context, raw string) ([]byte, error) {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, e := url.Parse(raw)
	if e != nil || len(raw) > 8192 || u.Scheme != "https" || u.User != nil || u.Hostname() != u.Host ||
		!(strings.HasSuffix(u.Host, ".hdslb.com") || strings.HasSuffix(u.Host, ".biliimg.com") || strings.HasSuffix(u.Host, ".bilibili.com")) {
		return nil, errors.New("字幕地址无效")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if e != nil {
		return nil, errors.New("字幕地址无效")
	}
	req.Header.Set("Referer", "https://www.bilibili.com/")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if e = c.waitRequest(ctx); e != nil {
		return nil, e
	}
	client := *c.http
	client.Jar = nil
	resp, e := client.Do(req)
	if e != nil {
		return nil, errors.New("字幕连接失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 || resp.StatusCode == 412 || resp.StatusCode == 403 {
		err := &Error{Code: "restricted", Message: "字幕请求受限"}
		c.recordThrottle(err)
		return nil, err
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	if e != nil || resp.StatusCode != 200 || len(b) > 8<<20 {
		return nil, errors.New("字幕响应不完整")
	}
	return b, nil
}

// Segment 返回指定分 P 的一个弹幕段，限制响应大小和状态。
func (c *Client) Segment(ctx context.Context, cookie, cid, index string) ([]byte, error) {
	if err := c.waitRequest(ctx); err != nil {
		return nil, err
	}
	q := url.Values{"type": {"1"}, "oid": {cid}, "segment_index": {index}}
	r, e := http.NewRequestWithContext(ctx, "GET", "https://api.bilibili.com/x/v2/dm/web/seg.so?"+q.Encode(), nil)
	if e != nil {
		return nil, e
	}
	r.Header.Set("Cookie", cookie)
	r.Header.Set("Referer", "https://www.bilibili.com/")
	r.Header.Set("User-Agent", "Mozilla/5.0")
	resp, e := c.http.Do(r)
	if e != nil {
		return nil, errors.New("弹幕连接失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 || resp.StatusCode == 412 || resp.StatusCode == 403 {
		err := &Error{Code: "restricted", Message: "弹幕请求受限"}
		c.recordThrottle(err)
		return nil, err
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 16<<20+1))
	if e != nil || resp.StatusCode != 200 || len(b) > 16<<20 {
		return nil, errors.New("弹幕分段不完整")
	}
	return b, nil
}
