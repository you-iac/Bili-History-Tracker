// throttle.go 在启用后台发现时统一限制实际平台请求；测试/旧接入默认不增加等待。
package bilibili

import (
	"context"
	"errors"
	"time"
)

// SetRequestInterval 并发安全；所有使用此 Client 的平台能力共用请求间隔和限流冷却。
func (c *Client) SetRequestInterval(interval time.Duration) {
	c.requestMu.Lock()
	c.requestInterval = interval
	c.requestMu.Unlock()
}

// waitRequest 仅在实际放行时记账；等待者醒来后重新争取许可，不预留未来时隙。
func (c *Client) waitRequest(ctx context.Context) error {
	for {
		c.requestMu.Lock()
		if err := ctx.Err(); err != nil {
			c.requestMu.Unlock()
			return err
		}
		if c.requestInterval <= 0 {
			c.requestMu.Unlock()
			return nil
		}
		now := time.Now()
		if delay := c.requestCooldown.Sub(now); delay > 0 {
			c.requestMu.Unlock()
			return &Error{Code: "rate_limited", Message: "B站请求正在冷却，请稍后重试。", RetryAfter: delay}
		}
		wait := c.requestLast.Add(c.requestInterval).Sub(now)
		if wait <= 0 {
			c.requestLast = now
			c.requestMu.Unlock()
			return nil
		}
		c.requestMu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (c *Client) recordThrottle(err error) {
	var upstream *Error
	if !errors.As(err, &upstream) || (upstream.Code != "rate_limited" && upstream.Code != "restricted") {
		return
	}
	c.requestMu.Lock()
	defer c.requestMu.Unlock()
	if c.requestInterval <= 0 {
		return
	}
	until := time.Now().Add(max(time.Minute, upstream.RetryAfter))
	if upstream.Code == "restricted" {
		until = time.Now().Add(15 * time.Minute)
	}
	if until.After(c.requestCooldown) {
		c.requestCooldown = until
	}
}
