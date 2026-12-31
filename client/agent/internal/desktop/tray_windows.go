// tray_windows.go 维护隐藏顶层窗口、通知图标和键盘/鼠标菜单；事件只进入有界队列。
// TaskbarCreated 重新注册图标，所有窗口资源在同一 OS 线程释放。见 docs/client-windows-tray.md。
package desktop

import (
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"
)

type Action uint32

const (
	OpenClient Action = iota + 1
	OpenData
	OpenLogs
	CopyLink
	Exit
)
const (
	trayMessage = 0x8001
	wmClose     = 0x10
	wmDestroy   = 2
)

var (
	registerClass    = user32.NewProc("RegisterClassExW")
	unregisterClass  = user32.NewProc("UnregisterClassW")
	createWindow     = user32.NewProc("CreateWindowExW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	defaultWindow    = user32.NewProc("DefWindowProcW")
	getMessage       = user32.NewProc("GetMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessage  = user32.NewProc("DispatchMessageW")
	postMessage      = user32.NewProc("PostMessageW")
	postQuit         = user32.NewProc("PostQuitMessage")
	registerMessage  = user32.NewProc("RegisterWindowMessageW")
	notifyIcon       = shell32.NewProc("Shell_NotifyIconW")
	destroyIcon      = user32.NewProc("DestroyIcon")
	traySequence     atomic.Uint32
)

type windowClass struct {
	Size, Style                        uint32
	Procedure                          uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Name                         *uint16
	SmallIcon                          uintptr
}
type point struct{ X, Y int32 }
type windowMessage struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          point
	Private        uint32
}
type notifyData struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	Title               [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	Balloon             uintptr
}

type Tray struct {
	window  atomic.Uintptr
	events  chan Action
	done    chan struct{}
	quit    chan struct{}
	err     error
	icon    uintptr
	restart uint32
}

func StartTray() (*Tray, error) {
	t := &Tray{events: make(chan Action, 4), done: make(chan struct{}), quit: make(chan struct{}, 1)}
	ready := make(chan error, 1)
	go func() { t.err = t.run(ready); close(t.done) }()
	if err := <-ready; err != nil {
		<-t.done
		return nil, err
	}
	return t, nil
}
func (t *Tray) Events() <-chan Action { return t.events }
func (t *Tray) Done() <-chan struct{} { return t.done }
func (t *Tray) Quit() <-chan struct{} { return t.quit }
func (t *Tray) Err() error            { <-t.done; return t.err }
func (t *Tray) Close() {
	if hwnd := t.window.Load(); hwnd != 0 {
		postMessage.Call(hwnd, wmClose, 0, 0)
	}
	<-t.done
}
func (t *Tray) enqueue(a Action) {
	if a == Exit {
		// 用户可以取消退出，下一次菜单操作仍须能送达。
		select {
		case t.quit <- struct{}{}:
		default:
		}
		return
	}
	select {
	case t.events <- a:
	default:
	}
}

func (t *Tray) run(ready chan<- error) (result error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	announced := false
	defer func() {
		if !announced {
			ready <- result
		}
	}()
	className := wide(fmt.Sprintf("BiliHistoryTracker.Tray.%d.%d", os.Getpid(), traySequence.Add(1)))
	instance, _, err := kernel32.NewProc("GetModuleHandleW").Call(0)
	if instance == 0 {
		return nativeError("读取程序模块", err)
	}
	dib := IconDIB(32)
	t.icon, _, err = user32.NewProc("CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&dib[0])), uintptr(len(dib)), 1, 0x30000, 32, 32, 0)
	runtime.KeepAlive(dib)
	if t.icon == 0 {
		return nativeError("创建托盘图标", err)
	}
	defer destroyIcon.Call(t.icon)
	callback := syscall.NewCallback(func(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
		return t.handle(hwnd, msg, wparam, lparam)
	})
	class := windowClass{Procedure: callback, Instance: instance, Name: className, Icon: t.icon, SmallIcon: t.icon}
	class.Size = uint32(unsafe.Sizeof(class))
	atom, _, err := registerClass.Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 {
		return nativeError("注册托盘窗口", err)
	}
	defer unregisterClass.Call(uintptr(unsafe.Pointer(className)), instance)
	hwnd, _, err := createWindow.Call(0x80, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(wide("Bili History Tracker"))), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	runtime.KeepAlive(className)
	if hwnd == 0 {
		return nativeError("创建托盘窗口", err)
	}
	t.window.Store(hwnd)
	defer func() { t.window.Store(0); destroyWindow.Call(hwnd) }()
	restart, _, err := registerMessage.Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	if restart == 0 {
		return nativeError("注册任务栏恢复消息", err)
	}
	t.restart = uint32(restart)
	if err = t.addIcon(hwnd); err != nil {
		return err
	}
	defer func() {
		d := notifyData{Window: hwnd, ID: 1}
		d.Size = uint32(unsafe.Sizeof(d))
		notifyIcon.Call(2, uintptr(unsafe.Pointer(&d)))
	}()
	announced = true
	ready <- nil
	var msg windowMessage
	for {
		n, _, err := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(n) == -1 {
			return nativeError("托盘消息循环", err)
		}
		if n == 0 {
			break
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
	return t.err
}

func (t *Tray) addIcon(hwnd uintptr) error {
	d := notifyData{Window: hwnd, ID: 1, Flags: 1 | 2 | 4 | 0x80, Callback: trayMessage, Icon: t.icon}
	d.Size = uint32(unsafe.Sizeof(d))
	copy(d.Tip[:], syscall.StringToUTF16("Bili History Tracker · 本地客户端"))
	ok, _, err := notifyIcon.Call(0, uintptr(unsafe.Pointer(&d)))
	if ok == 0 {
		// DPI 变化也可能广播 TaskbarCreated；已有图标用修改保持恢复幂等。
		ok, _, err = notifyIcon.Call(1, uintptr(unsafe.Pointer(&d)))
		if ok == 0 {
			return nativeError("添加或恢复托盘图标", err)
		}
	}
	d.Version = 4
	ok, _, err = notifyIcon.Call(4, uintptr(unsafe.Pointer(&d)))
	if ok == 0 {
		notifyIcon.Call(2, uintptr(unsafe.Pointer(&d)))
		return nativeError("设置托盘交互", err)
	}
	return nil
}

func (t *Tray) handle(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	switch msg {
	case trayMessage:
		switch uint16(lparam) {
		case 0x400, 0x401:
			t.enqueue(OpenClient)
		case 0x7b:
			t.menu(hwnd)
		}
		return 0
	case wmClose:
		destroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		postQuit.Call(0)
		return 0
	case 0x11:
		t.enqueue(Exit)
		return 1
	}
	if t.restart != 0 && msg == t.restart {
		if err := t.addIcon(hwnd); err != nil {
			t.err = err
			destroyWindow.Call(hwnd)
		}
		return 0
	}
	result, _, _ := defaultWindow.Call(hwnd, uintptr(msg), wparam, lparam)
	return result
}

func (t *Tray) menu(hwnd uintptr) {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	for _, item := range []struct {
		id    Action
		label string
	}{{OpenClient, "打开客户端"}, {OpenData, "打开数据目录"}, {OpenLogs, "打开日志目录"}, {CopyLink, "复制连接链接"}, {Exit, "退出"}} {
		label := wide(item.label)
		user32.NewProc("AppendMenuW").Call(menu, 0, uintptr(item.id), uintptr(unsafe.Pointer(label)))
		runtime.KeepAlive(label)
	}
	// WM_CONTEXTMENU 的版本4 wParam 未定义，不能把它当作可靠屏幕坐标。
	var position point
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&position)))
	user32.NewProc("SetForegroundWindow").Call(hwnd)
	chosen, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100|0x80|2, uintptr(position.X), uintptr(position.Y), 0, hwnd, 0)
	postMessage.Call(hwnd, 0, 0, 0)
	if chosen >= uintptr(OpenClient) && chosen <= uintptr(Exit) {
		t.enqueue(Action(chosen))
	}
}

func copyText(text string, owner uintptr) error {
	opened, _, err := user32.NewProc("OpenClipboard").Call(owner)
	if opened == 0 {
		return nativeError("打开剪贴板", err)
	}
	defer user32.NewProc("CloseClipboard").Call()
	if ok, _, err := user32.NewProc("EmptyClipboard").Call(); ok == 0 {
		return nativeError("清空剪贴板", err)
	}
	data, err := syscall.UTF16FromString(text)
	if err != nil {
		return err
	}
	memory, _, err := kernel32.NewProc("GlobalAlloc").Call(2, uintptr(len(data)*2))
	if memory == 0 {
		return nativeError("分配剪贴板内容", err)
	}
	transferred := false
	defer func() {
		if !transferred {
			kernel32.NewProc("GlobalFree").Call(memory)
		}
	}()
	pointer, _, err := kernel32.NewProc("GlobalLock").Call(memory)
	if pointer == 0 {
		return nativeError("写入剪贴板", err)
	}
	kernel32.NewProc("RtlMoveMemory").Call(pointer, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
	runtime.KeepAlive(data)
	kernel32.NewProc("GlobalUnlock").Call(memory)
	if result, _, err := user32.NewProc("SetClipboardData").Call(13, memory); result == 0 {
		return nativeError("设置剪贴板内容", err)
	}
	transferred = true
	return nil
}
