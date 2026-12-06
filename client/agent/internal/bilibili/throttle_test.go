// throttle_test.go 验证排队请求服从后来触发的冷却，以及取消不会发出请求。
package bilibili

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestQueuedRequestHonorsNewCooldown(t *testing.T) {
	c := New(nil)
	c.SetRequestInterval(time.Millisecond)
	c.requestMu.Lock()
	c.requestNext = time.Now().Add(30 * time.Millisecond)
	c.requestMu.Unlock()
	done := make(chan error, 1)
	go func() { done <- c.waitRequest(context.Background()) }()
	c.recordThrottle(&Error{Code: "rate_limited", RetryAfter: time.Minute})
	select {
	case err := <-done:
		var rate *Error
		if !errors.As(err, &rate) || rate.Code != "rate_limited" {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("queued request did not finish")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := New(nil).waitRequest(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
