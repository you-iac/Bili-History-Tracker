// control_test.go 验证真实 HTTP 入口先获取共享预算，并透传限流诊断信息。
package bilibili

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"bili-history-tracker/backend/internal/source"
)

type testRequestControl struct {
	block    error
	waits    int
	observed error
}

func (g *testRequestControl) Wait(context.Context) error { g.waits++; return g.block }
func (g *testRequestControl) Observe(err error)          { g.observed = err }

func TestProviderSharedControlBeforeHTTP(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(429)
	}))
	defer server.Close()
	g := &testRequestControl{block: context.Canceled}
	p := New(g)
	if _, err := p.get(context.Background(), server.URL, new(any)); !errors.Is(err, context.Canceled) || calls.Load() != 0 {
		t.Fatalf("gate bypassed: calls=%d err=%v", calls.Load(), err)
	}
	g.block = nil
	if _, err := p.get(context.Background(), server.URL, new(any)); err == nil {
		t.Fatal("429 accepted")
	}
	var e *source.Error
	if !errors.As(g.observed, &e) || e.Kind != source.RateLimited || e.HTTPStatus != 429 || time.Until(e.RetryAt) < 119*time.Second || calls.Load() != 1 || g.waits != 2 {
		t.Fatalf("limit feedback=%+v calls=%d waits=%d", e, calls.Load(), g.waits)
	}
}
