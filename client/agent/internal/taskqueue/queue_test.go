// 虚拟时钟和无业务依赖的处理器验证投递契约。
package taskqueue

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewMemory[int](3, nil)
		defer q.Close()
		for i, id := range []string{"a", "b", "c"} {
			if _, dup, e := q.Publish(Message[int]{ID: id, Key: id, Payload: i}); e != nil || dup {
				t.Fatal(e)
			}
		}
		if r, dup, e := q.Publish(Message[int]{ID: "retry", Key: "b"}); e != nil || !dup || r.ID != "b" {
			t.Fatal(r, dup, e)
		}
		if _, _, e := q.Publish(Message[int]{ID: "d", Key: "d"}); e != ErrFull {
			t.Fatal(e)
		}
		if e := q.Control("c", "top"); e != nil {
			t.Fatal(e)
		}
		take := func(id string) Delivery[int] {
			d, e := q.Receive(t.Context())
			if e != nil || d.ID != id || !q.Current(d.Token) {
				t.Fatal(d, e)
			}
			return d
		}
		c := take("c")
		if q.Retry(c.Token, time.Now().Add(time.Minute), "busy") != nil {
			t.Fatal("retry")
		}
		a := take("a")
		if q.Control("a", "pause") != nil || a.Context.Err() == nil || q.Ack(a.Token) != ErrStale {
			t.Fatal("pause")
		}
		b := take("b")
		if q.Fail(b.Token, "failed") != nil || q.Control("b", "retry") != nil {
			t.Fatal("fail")
		}
		if q.Control("a", "resume") != nil {
			t.Fatal("resume")
		}
		again := take("a")
		if q.Ack(a.Token) != ErrStale || q.Ack(again.Token) != nil || q.Ack(again.Token) != ErrStale {
			t.Fatal("stale ack")
		}
		if q.Ack(take("b").Token) != nil {
			t.Fatal("ack")
		}
		start := time.Now()
		next := take("c")
		if next.Attempts != 1 || time.Since(start) != time.Minute || q.Ack(c.Token) != ErrStale {
			t.Fatal(next)
		}
		if q.Control("c", "cancel") != nil || next.Context.Err() == nil || len(q.List()) != 0 {
			t.Fatal("cancel")
		}
	})
}
func TestWaitingConsumers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewMemory[string](1, func(m Message[string]) bool { return len(m.Payload) < 4 })
		if _, _, err := q.Publish(Message[string]{ID: "x", Key: "x", Payload: "long"}); err != ErrInvalid {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e := q.Receive(ctx); e != context.Canceled {
			t.Fatal(e)
		}
		out := make(chan error, 2)
		for range 2 {
			go func() { _, e := q.Receive(t.Context()); out <- e }()
		}
		synctest.Wait()
		for range 4 {
			if _, _, e := q.Publish(Message[string]{ID: "one", Key: "one"}); e != nil {
				t.Fatal(e)
			}
		}
		synctest.Wait()
		if len(out) != 1 || <-out != nil {
			t.Fatal("duplicate delivery")
		}
		q.Close()
		if <-out != ErrClosed {
			t.Fatal("blocked")
		}
		if _, _, e := q.Publish(Message[string]{ID: "two", Key: "two"}); e != ErrClosed {
			t.Fatal(e)
		}
	})
}
