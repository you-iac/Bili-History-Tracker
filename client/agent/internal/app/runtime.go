// Package app 组装共享客户端运行实例，供控制台和 Windows 桌面入口复用。
// 只允许回环监听；统一管理请求、扫描、后台循环和数据目录占用的退出顺序。
// 密钥仅通过 BrowserURL 交给本地打开器，不写入日志。见 docs/client-windows-tray.md。
// 关注重试与共用历史/投稿调度由此绑定生命周期，见 docs/client-new-uploads.md。
package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"bili-history-tracker/client/agent/internal/bilibili"
	"bili-history-tracker/client/agent/internal/download"
	"bili-history-tracker/client/agent/internal/httpapi"
	"bili-history-tracker/client/agent/internal/library"
	"bili-history-tracker/client/agent/internal/localstate"
	"bili-history-tracker/client/agent/internal/remote"
	"bili-history-tracker/client/agent/internal/scanner"
)

const ShutdownTimeout = 10 * time.Second

// Runtime 拥有一组本地服务；Shutdown 可并发重复调用，退出完成前不会释放目录锁。
type Runtime struct {
	store             *localstate.Store
	downloads         *download.Service
	scanner           *scanner.Service
	server            *http.Server
	address, token    string
	cancel            context.CancelFunc
	workers, requests sync.WaitGroup
	mu                sync.Mutex
	stopping          bool
	once              sync.Once
	done, stopped     chan struct{}
	serveErr, stopErr error
}

// Start 验证地址并独占数据目录，返回时监听已建立；出错时释放所有已创建资源。
func Start(parent context.Context, address, directory string) (*Runtime, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("监听地址必须是回环 IP，例如 127.0.0.1:8183")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	store, err := localstate.Open(directory)
	if err != nil {
		return nil, fmt.Errorf("创建本地数据目录失败: %w", err)
	}
	platform := bilibili.New(nil)
	service, err := scanner.New(platform, store, 800*time.Millisecond)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	collection, err := library.New(store, remote.New(nil), service)
	if err != nil {
		service.Close()
		_ = store.Close()
		return nil, err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		service.Close()
		_ = store.Close()
		return nil, fmt.Errorf("启动本地端口失败: %w", err)
	}
	handler, err := httpapi.New(service, listener.Addr().String(), collection, store)
	if err != nil {
		_ = listener.Close()
		service.Close()
		_ = store.Close()
		return nil, err
	}
	collection.PrepareConfig()
	downloads, err := download.New(store.Directory, service.DownloadCookie, platform)
	if err != nil {
		_ = listener.Close()
		service.Close()
		_ = store.Close()
		return nil, err
	}
	handler.Downloads(downloads)
	ctx, cancel := context.WithCancel(parent)
	r := &Runtime{store: store, downloads: downloads, scanner: service, address: listener.Addr().String(), token: handler.BootstrapToken(), cancel: cancel, done: make(chan struct{}), stopped: make(chan struct{})}
	r.server = &http.Server{Handler: r.guard(handler), BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 95 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	r.workers.Add(3)
	go func() { defer r.workers.Done(); downloads.Run(ctx) }()
	go func() { defer r.workers.Done(); collection.RunPending(ctx) }()
	go func() { defer r.workers.Done(); collection.RunBackground(ctx) }()
	go func() { r.serveErr = r.server.Serve(listener); close(r.done) }()
	return r, nil
}

func (r *Runtime) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		r.mu.Lock()
		if r.stopping {
			r.mu.Unlock()
			http.Error(w, "客户端正在退出", http.StatusServiceUnavailable)
			return
		}
		r.requests.Add(1)
		r.mu.Unlock()
		defer r.requests.Done()
		next.ServeHTTP(w, request)
	})
}

func (r *Runtime) Address() string { return r.address }

// BrowserURL 含本次启动密钥，只能交给用户主动的本地浏览器打开操作。
func (r *Runtime) BrowserURL() string     { return "http://" + r.address + "/#token=" + r.token }
func (r *Runtime) BootstrapToken() string { return r.token }
func (r *Runtime) Directory() string      { return r.store.Directory() }
func (r *Runtime) Done() <-chan struct{}  { return r.done }
func (r *Runtime) Err() error {
	<-r.done
	if errors.Is(r.serveErr, http.ErrServerClosed) {
		return nil
	}
	return r.serveErr
}

// PrepareExit 暂停下载受理并返回退出将丢失的请求数。用户取消退出时传 false 恢复。
func (r *Runtime) PrepareExit(exiting bool) int { return r.downloads.PrepareExit(exiting) }

// Shutdown 停止接纳、取消工作并等待落盘。ctx 超时只结束等待，清理继续持有目录锁。
// 入口若随后退出进程，应明确报告未完成收尾，不能将超时当作全部保存成功。
func (r *Runtime) Shutdown(ctx context.Context) error {
	r.once.Do(func() {
		r.mu.Lock()
		r.stopping = true
		r.mu.Unlock()
		r.server.SetKeepAlivesEnabled(false)
		r.cancel()
		go func() {
			deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			httpStopped := make(chan error, 1)
			go func() { httpStopped <- r.server.Shutdown(deadline) }()
			r.requests.Wait()
			r.scanner.Close()
			r.workers.Wait()
			// 业务全部结束后关闭剩余传输连接；只建连不发请求的 StateNew 不能拖住退出。
			// 停止标记阻止新的业务登记，目录锁仍在上述所有保存完成后释放。
			closeErr := r.server.Close()
			err := <-httpStopped
			<-r.done
			r.stopErr = errors.Join(err, closeErr, r.store.Close())
			close(r.stopped)
		}()
	})
	select {
	case <-r.stopped:
		return r.stopErr
	case <-ctx.Done():
		return fmt.Errorf("客户端退出收尾未完成，部分任务可能尚未保存: %w", ctx.Err())
	}
}
