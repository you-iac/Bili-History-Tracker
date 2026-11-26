// runtime_test.go 验证共享入口的真实监听、请求取消、目录独占和超时后继续持锁收尾。
package app

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"bili-history-tracker/client/agent/internal/localstate"
)

func stop(t *testing.T, r *Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.Shutdown(ctx); err != nil {
		t.Error(err)
	}
}

func TestStartAndShutdownReleaseListenerAndLease(t *testing.T) {
	dir := t.TempDir()
	r, err := Start(context.Background(), "127.0.0.1:0", dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(t, r) })
	if _, err = Start(context.Background(), "127.0.0.1:0", dir); err == nil {
		t.Fatal("second instance wrote same data")
	}
	response, err := http.Get("http://" + r.Address() + "/")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal(response.Status)
	}
	stop(t, r)
	if conn, err := net.DialTimeout("tcp", r.Address(), time.Second); err == nil {
		conn.Close()
		t.Fatal("listener survived shutdown")
	}
	s, err := localstate.Open(dir)
	if err != nil {
		t.Fatal("lease not released", err)
	}
	s.Close()
}

func TestShutdownTimeoutRetainsLeaseUntilSavingRequestEnds(t *testing.T) {
	dir := t.TempDir()
	r, err := Start(context.Background(), "127.0.0.1:0", dir)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(r.guard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		if err := r.store.SaveHistory(map[string]int{"version": 1}); err != nil {
			t.Error(err)
		}
	})))
	defer server.Close()
	defer stop(t, r)
	defer unblock()
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		response, err := http.Get(server.URL)
		if err == nil {
			response.Body.Close()
		}
	}()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := r.Shutdown(ctx); err == nil {
		t.Fatal("incomplete request reported as saved")
	}
	if s, err := localstate.Open(dir); err == nil {
		s.Close()
		t.Fatal("lease released while request could still write")
	}
	recorder := httptest.NewRecorder()
	r.guard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("work admitted during stop") })).ServeHTTP(recorder, httptest.NewRequest("GET", "/", nil))
	if recorder.Code != 503 {
		t.Fatal(recorder.Code)
	}
	unblock()
	<-requestDone
	stop(t, r)
	s, err := localstate.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var state map[string]int
	if err = s.LoadHistory(&state); err != nil || state["version"] != 1 {
		t.Fatal("request save not drained", state, err)
	}
}

func TestStartFailureDoesNotKeepDirectoryLocked(t *testing.T) {
	dir := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if _, err = Start(context.Background(), listener.Addr().String(), dir); err == nil {
		t.Fatal("occupied listener accepted")
	}
	s, err := localstate.Open(dir)
	if err != nil {
		t.Fatal("failed startup kept lease", err)
	}
	s.Close()
	if _, err = Start(context.Background(), "0.0.0.0:8183", dir); err == nil {
		t.Fatal("unsafe listener accepted")
	}
}

func TestShutdownClosesConnectionWithoutRequestHeaders(t *testing.T) {
	r, err := Start(context.Background(), "127.0.0.1:0", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer stop(t, r)
	connection, err := net.DialTimeout("tcp", r.Address(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = r.Shutdown(ctx); err != nil {
		t.Fatal("empty connection delayed completed business shutdown", err)
	}
}
