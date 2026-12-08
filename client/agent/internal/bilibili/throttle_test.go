// throttle_test.go 验证请求仅在放行时占用节流间隔，以及等待中仍遵守取消和冷却。
package bilibili

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestCanceledRequestDoesNotDelayNextAdmission(t *testing.T) {
	for _, cancelBeforeWait := range []bool{true, false} {
		name := "waiting"
		if cancelBeforeWait {
			name = "already canceled"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := New(nil)
				interval := time.Second
				c.SetRequestInterval(interval)
				if err := c.waitRequest(context.Background()); err != nil {
					t.Fatal(err)
				}
				first := time.Now()

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if cancelBeforeWait {
					cancel()
				}
				done := make(chan error, 1)
				go func() { done <- c.waitRequest(ctx) }()
				synctest.Wait()
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled waiter returned %v", err)
				}

				if err := c.waitRequest(context.Background()); err != nil {
					t.Fatal(err)
				}
				if elapsed := time.Since(first); elapsed != interval {
					t.Fatalf("next admission after %v, want %v", elapsed, interval)
				}
			})
		})
	}
}

func TestConcurrentRequestAdmissionsAreSpaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New(nil)
		interval := time.Second
		c.SetRequestInterval(interval)
		start := time.Now()
		type result struct {
			at  time.Duration
			err error
		}
		done := make(chan result)
		for range 3 {
			go func() {
				err := c.waitRequest(context.Background())
				done <- result{time.Since(start), err}
			}()
		}
		for i := range 3 {
			got := <-done
			if want := time.Duration(i) * interval; got.err != nil || got.at != want {
				t.Fatalf("admission %d: got %v, %v; want %v, nil", i, got.at, got.err, want)
			}
		}
	})
}

func TestQueuedRequestHonorsNewCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New(nil)
		c.SetRequestInterval(time.Second)
		if err := c.waitRequest(context.Background()); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- c.waitRequest(context.Background()) }()
		synctest.Wait()
		c.recordThrottle(&Error{Code: "rate_limited", RetryAfter: time.Minute})

		var rate *Error
		if err := <-done; !errors.As(err, &rate) || rate.Code != "rate_limited" {
			t.Fatalf("queued request returned %v, want rate_limited", err)
		}
	})
}

func TestUnthrottledRequestHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := New(nil).waitRequest(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
