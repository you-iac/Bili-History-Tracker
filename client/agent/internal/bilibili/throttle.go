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

func (c *Client) waitRequest(ctx context.Context) error {
	c.requestMu.Lock()
	now := time.Now()
	if c.requestInterval <= 0 {
		c.requestMu.Unlock()
		return ctx.Err()
	}
	if now.Before(c.requestCooldown) {
		delay := time.Until(c.requestCooldown)
		c.requestMu.Unlock()
		return &Error{Code: "rate_limited", Message: "B站请求正在冷却，请稍后重试。", RetryAfter: delay}
	}
	start := c.requestNext
	if now.After(start) {
		start = now
	}
	c.requestNext = start.Add(c.requestInterval)
	c.requestMu.Unlock()
	t := time.NewTimer(time.Until(start))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		// 排队期间别的请求也可能触发限流，发出请求前再次检查共享冷却。
		c.requestMu.Lock()
		remaining := time.Until(c.requestCooldown)
		c.requestMu.Unlock()
		if remaining > 0 {
			return &Error{Code: "rate_limited", Message: "B站请求正在冷却，请稍后重试。", RetryAfter: remaining}
		}
		return ctx.Err()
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
