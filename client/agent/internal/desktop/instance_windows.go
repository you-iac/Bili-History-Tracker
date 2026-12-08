// instance_windows.go 用当前用户/会话的互斥体登记桌面实例，以受 ACL 保护的事件发送固定唤醒指令。
// 不传递 URL、路径或密钥；事件合并重复点击，就绪与配置标记确保启动竞争有界。见 docs/client-windows-tray.md。
package desktop

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type securityAttributes struct {
	Length     uint32
	Descriptor uintptr
	Inherit    int32
}
type Instance struct {
	handles               []syscall.Handle
	open, ready, stopping syscall.Handle
}

func instanceName() (string, string, error) {
	var token syscall.Token
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return "", "", err
	}
	if err := syscall.OpenProcessToken(process, syscall.TOKEN_QUERY, &token); err != nil {
		return "", "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", "", err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return "", "", err
	}
	var session uint32
	ok, _, err := kernel32.NewProc("ProcessIdToSessionId").Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&session)))
	if ok == 0 {
		return "", "", nativeError("读取 Windows 会话", err)
	}
	return fmt.Sprintf(`Local\BiliHistoryTracker.v1.%s.%d`, sid, session), sid, nil
}

// Claim 返回 nil 表示已有实例已收到打开请求；新实例由调用方在托盘和服务可用后 Ready。
func Claim(o Options) (*Instance, error) {
	name, sid, err := instanceName()
	if err != nil {
		return nil, err
	}
	return claim(name, sid, o, 5*time.Second)
}

func marker(name, kind, value string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(value)))
	return fmt.Sprintf("%s.%s.%x", name, kind, sum[:16])
}

func claim(name, sid string, o Options, timeout time.Duration) (*Instance, error) {
	descriptorText := wide("D:P(A;;GA;;;" + sid + ")")
	var descriptor uintptr
	ok, _, err := convertSecurity.Call(uintptr(unsafe.Pointer(descriptorText)), 1, uintptr(unsafe.Pointer(&descriptor)), 0)
	runtime.KeepAlive(descriptorText)
	if ok == 0 {
		return nil, nativeError("创建实例访问控制", err)
	}
	defer localFree.Call(descriptor)
	attributes := securityAttributes{Length: uint32(unsafe.Sizeof(securityAttributes{})), Descriptor: descriptor}
	n := wide(name)
	handle, _, last := createMutex.Call(uintptr(unsafe.Pointer(&attributes)), 0, uintptr(unsafe.Pointer(n)))
	runtime.KeepAlive(n)
	if handle == 0 {
		return nil, nativeError("登记桌面实例", last)
	}
	if last == syscall.ERROR_ALREADY_EXISTS {
		defer syscall.CloseHandle(syscall.Handle(handle))
		return nil, wake(name, o, timeout)
	}
	i := &Instance{handles: []syscall.Handle{syscall.Handle(handle)}}
	fail := func(e error) (*Instance, error) { i.Close(); return nil, e }
	add := func(suffix string, manual bool) (syscall.Handle, error) {
		p := wide(suffix)
		var reset uintptr
		if manual {
			reset = 1
		}
		h, _, e := createEvent.Call(uintptr(unsafe.Pointer(&attributes)), reset, 0, uintptr(unsafe.Pointer(p)))
		runtime.KeepAlive(p)
		if h == 0 {
			return 0, nativeError("创建实例事件", e)
		}
		if e == syscall.ERROR_ALREADY_EXISTS {
			_ = syscall.CloseHandle(syscall.Handle(h))
			return 0, errors.New("实例事件已被占用，请稍后重试")
		}
		i.handles = append(i.handles, syscall.Handle(h))
		return syscall.Handle(h), nil
	}
	if i.open, err = add(name+".open", false); err != nil {
		return fail(err)
	}
	if i.ready, err = add(name+".ready", true); err != nil {
		return fail(err)
	}
	if i.stopping, err = add(name+".stopping", true); err != nil {
		return fail(err)
	}
	for kind, value := range map[string]string{"data": o.Data, "listen": o.Listen} {
		if _, err = add(marker(name, kind, value), true); err != nil {
			return fail(err)
		}
	}
	return i, nil
}

func getEvent(name string, access uintptr) (syscall.Handle, error) {
	p := wide(name)
	h, _, err := openEvent.Call(access, 0, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
	if h == 0 {
		return 0, nativeError("连接已有实例", err)
	}
	return syscall.Handle(h), nil
}

func wake(name string, o Options, timeout time.Duration) error {
	end := time.Now().Add(timeout)
	var ready syscall.Handle
	for time.Now().Before(end) {
		h, err := getEvent(name+".ready", 0x100000)
		if err == nil {
			ready = h
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if ready == 0 {
		return errors.New("已有客户端尚未就绪或正在退出，请稍后重试")
	}
	defer syscall.CloseHandle(ready)
	remaining := time.Until(end).Milliseconds()
	if remaining < 0 {
		remaining = 0
	}
	status, _, _ := waitObject.Call(uintptr(ready), uintptr(remaining))
	if status != 0 {
		return errors.New("已有客户端尚未就绪或正在退出，请稍后重试")
	}
	stop, err := getEvent(name+".stopping", 0x100000)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(stop)
	if status, _, _ := waitObject.Call(uintptr(stop), 0); status == 0 {
		return errors.New("客户端正在退出，请稍后重试")
	}
	for kind, value := range map[string]string{"data": o.Data, "listen": o.Listen} {
		explicit := o.ExplicitData
		if kind == "listen" {
			explicit = o.ExplicitListen
		}
		if !explicit {
			continue
		}
		h, err := getEvent(marker(name, kind, value), 0x100000)
		if err != nil {
			return errors.New("已有客户端正在使用其他启动参数，本次参数未应用；请先退出已有客户端")
		}
		_ = syscall.CloseHandle(h)
	}
	event, err := getEvent(name+".open", 2)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(event)
	ok, _, err := setEvent.Call(uintptr(event))
	if ok == 0 {
		return nativeError("唤醒已有客户端", err)
	}
	return nil
}

func (i *Instance) Ready() error {
	ok, _, err := setEvent.Call(uintptr(i.ready))
	if ok == 0 {
		return nativeError("标记客户端就绪", err)
	}
	return nil
}
func (i *Instance) Stopping() { setEvent.Call(uintptr(i.stopping)); resetEvent.Call(uintptr(i.ready)) }
func (i *Instance) Watch(ctx context.Context, open func()) {
	for ctx.Err() == nil {
		result, _, _ := waitObject.Call(uintptr(i.open), 100)
		if result == 0 && ctx.Err() == nil {
			open()
		}
		if result == 0xffffffff {
			return
		}
	}
}
func (i *Instance) Close() {
	for j := len(i.handles) - 1; j >= 0; j-- {
		_ = syscall.CloseHandle(i.handles[j])
	}
	i.handles = nil
}
