// control_test.go 验证真实 HTTP 入口先获取共享预算，并透传限流诊断信息。
package bilibili

import (
	"context"
	"errors"
	"io"
	"math"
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

func TestProviderPreservesRetryAfter(t *testing.T) {
	deadline := time.Now().UTC().Truncate(time.Second).Add(10 * time.Minute)
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		header   string
		delay    time.Duration
		deadline time.Time
	}{
		{name: "long HTTP 429 delay", status: http.StatusTooManyRequests, header: "90000", delay: 25 * time.Hour},
		{name: "oversized delay saturates", status: http.StatusTooManyRequests, header: "100000000000000000000", delay: math.MaxInt64},
		{name: "business limit delay", status: http.StatusOK, body: `{"code":-799}`, header: "600", delay: 10 * time.Minute},
		{name: "business limit date", status: http.StatusOK, body: `{"code":-509}`, header: deadline.Format(http.TimeFormat), deadline: deadline},
		{name: "missing header", status: http.StatusOK, body: `{"code":-799}`},
		{name: "invalid header", status: http.StatusTooManyRequests, header: "-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.header != "" {
					w.Header().Set("Retry-After", tc.header)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			control := &testRequestControl{}
			provider := New(control)
			started := time.Now()
			_, err := provider.get(context.Background(), server.URL, new(any))
			var limit *source.Error
			if err == nil || err != control.observed || !errors.As(control.observed, &limit) || limit.Kind != source.RateLimited {
				t.Fatalf("request error=%v, observed error=%v", err, control.observed)
			}
			if tc.delay != 0 {
				if limit.RetryAt.Before(started.Add(tc.delay)) || limit.RetryAt.After(time.Now().Add(tc.delay)) {
					t.Fatalf("Retry-After %q: deadline=%v, want a delay of %s", tc.header, limit.RetryAt, tc.delay)
				}
			} else if !limit.RetryAt.Equal(tc.deadline) {
				t.Fatalf("Retry-After %q: deadline=%v, want %v", tc.header, limit.RetryAt, tc.deadline)
			}
		})
	}
}
