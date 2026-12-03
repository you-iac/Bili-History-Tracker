// 本地 HTTP 桩验证业务结果、限流停发、身份校验及冷却时间解析；不访问 B站。
package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestClassificationPreservesRestrictionMeaning(t *testing.T) {
	id := "BV1z6421u78w"
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{200, `{"code":0,"data":{"bvid":"BV1z6421u78w"}}`, "ok"},
		{200, `{"code":0,"data":{"bvid":"other"}}`, "identity_mismatch"},
		{200, `{"code":-509}`, "rate_limited"},
		{429, ``, "rate_limited"},
		{412, ``, "access_restricted"},
		{200, `{"code":-352}`, "access_restricted"},
		{200, `{"code":-404}`, "resource_unavailable"},
		{200, `<html>challenge</html>`, "invalid_response"},
		{200, `{}`, "invalid_response"},
	} {
		t.Run(tc.want+fmt.Sprint(tc.status), func(t *testing.T) {
			got, _ := classify(tc.status, []byte(tc.body), id)
			if got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRetryAfterSupportsSecondsAndHTTPDate(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if got := retryAt("3600", now); !got.Equal(now.Add(time.Hour)) {
		t.Fatal(got)
	}
	date := now.Add(2 * time.Hour).Format(http.TimeFormat)
	if got := retryAt(date, now); !got.Equal(now.Add(2 * time.Hour)) {
		t.Fatal(got)
	}
	if got := retryAt("garbage", now); !got.IsZero() {
		t.Fatal(got)
	}
}

func TestQueryIsAnonymousAndVerifiesIdentity(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("credentials supplied")
		}
		if r.URL.Path != "/x/web-interface/view" {
			t.Error(r.URL.Path)
		}
		fmt.Fprintf(w, `{"code":0,"data":{"bvid":%q}}`, r.URL.Query().Get("bvid"))
	}))
	defer s.Close()
	o := query(context.Background(), s.Client(), s.URL, target{ID: "BV1z6421u78w"})
	if o.Class != "ok" || o.Status != 200 {
		t.Fatalf("%+v", o)
	}
}

func TestRoundStopsAtFirstRestriction(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(429)
	}))
	defer s.Close()
	pool := []target{{ID: "BV1z6421u78w"}}
	cursor := 0
	r := measure(context.Background(), s.Client(), s.URL, pool, &cursor, 10, 500*time.Millisecond, 2)
	if !r.StoppedEarly || r.BlockedBy == nil || r.BlockedBy.RetryAt.IsZero() {
		t.Fatalf("%+v", r)
	}
	if calls.Load() != 1 || r.Sent != 1 {
		t.Fatalf("continued after restriction: %d calls, %d sent", calls.Load(), r.Sent)
	}
}

func TestRoundDoesNotPretendSkippedRequestsWereSent(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(90 * time.Millisecond)
		fmt.Fprintf(w, `{"code":0,"data":{"bvid":%q}}`, r.URL.Query().Get("bvid"))
	}))
	defer s.Close()
	pool := []target{{ID: "BV1z6421u78w"}}
	cursor := 0
	r := measure(context.Background(), s.Client(), s.URL, pool, &cursor, 10, 50*time.Millisecond, 2)
	if r.Sent != 2 || r.SkippedBusy != 8 || r.Stable || r.CompletedInWindow != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestSuccessfulDrainIsNotAnUpstreamFailure(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		fmt.Fprintf(w, `{"code":0,"data":{"bvid":%q}}`, r.URL.Query().Get("bvid"))
	}))
	defer s.Close()
	pool := []target{{ID: "BV1z6421u78w"}}
	cursor := 0
	done := make(chan round, 1)
	go func() {
		done <- measure(context.Background(), s.Client(), s.URL, pool, &cursor, 2, 100*time.Millisecond, 2)
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("requests did not start")
		}
	}
	time.Sleep(110 * time.Millisecond)
	close(release)
	r := <-done
	if !r.Stable || r.OK != 2 || r.CompletedInWindow != 0 || r.SuccessfulInWindow != 0 || r.DrainSeconds <= 0 {
		t.Fatalf("successful drain misclassified: %+v", r)
	}
}

func TestRestrictionDoesNotWaitForResponseBody(t *testing.T) {
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(429)
		w.(http.Flusher).Flush()
		<-release
	}))
	defer s.Close()
	defer close(release)
	client := s.Client()
	client.Timeout = 100 * time.Millisecond
	o := query(context.Background(), client, s.URL, target{ID: "BV1z6421u78w"})
	if o.Class != "rate_limited" || o.RetryAt.IsZero() {
		t.Fatalf("body failure hid restriction: %+v", o)
	}
}

func TestRecoveryNeverPrecedesServerWait(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if got := nextRecoveryAt(start, start, start.Add(time.Hour), time.Minute); !got.Equal(start.Add(time.Hour)) {
		t.Fatal(got)
	}
	if got := nextRecoveryAt(start, start.Add(10*time.Minute), time.Time{}, time.Minute); !got.Equal(start.Add(11 * time.Minute)) {
		t.Fatal(got)
	}
}

func TestExplicitRoundsRespectTotalBudget(t *testing.T) {
	counts, err := roundCounts("60,90", 60)
	if err != nil || len(counts) != 2 || counts[0] != 60 || counts[1] != 90 {
		t.Fatalf("%v %v", counts, err)
	}
	for _, bad := range []string{"90,60", "60,91", "60,60", "10,20,30,40,50,60,70,80,90"} {
		if _, err := roundCounts(bad, 60); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestNetworkContinuationCannotIgnoreRestriction(t *testing.T) {
	r := round{Requested: 60, Sent: 60, Classes: map[string]int{"ok": 58, "read_error": 1, "transport_error": 1}}
	if !onlyNetworkFailures(r) {
		t.Fatal("bounded network-error profile should continue")
	}
	r.Classes["access_restricted"] = 1
	if onlyNetworkFailures(r) {
		t.Fatal("restriction was ignored")
	}
	delete(r.Classes, "access_restricted")
	r.SkippedBusy = 1
	if onlyNetworkFailures(r) {
		t.Fatal("client shortfall was ignored")
	}
}
