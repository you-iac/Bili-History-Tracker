// tray_windows_test.go 验证实际隐藏窗口、通知区交互和任务栏重建消息；不重启 Explorer 或打开浏览器。
package desktop

import (
	"testing"
	"time"
	"unsafe"
)

func TestTrayNativeWindowAndTaskbarRecovery(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && (unsafe.Sizeof(notifyData{}) != 976 || unsafe.Sizeof(windowClass{}) != 80 || unsafe.Sizeof(windowMessage{}) != 48) {
		t.Fatal("Win32 ABI layout mismatch", unsafe.Sizeof(notifyData{}), unsafe.Sizeof(windowClass{}), unsafe.Sizeof(windowMessage{}))
	}
	tray, err := StartTray()
	if err != nil {
		t.Fatal(err)
	}
	defer tray.Close()
	hwnd := tray.window.Load()
	if visible, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); visible != 0 {
		t.Fatal("tray created visible desktop window")
	}
	postMessage.Call(hwnd, uintptr(tray.restart), 0, 0)
	d := notifyData{Window: hwnd, ID: 1}
	d.Size = uint32(unsafe.Sizeof(d))
	notifyIcon.Call(2, uintptr(unsafe.Pointer(&d)))
	postMessage.Call(hwnd, uintptr(tray.restart), 0, 0)
	postMessage.Call(hwnd, uintptr(tray.restart), 0, 0)
	postMessage.Call(hwnd, trayMessage, 0, 1<<16|0x401)
	select {
	case action := <-tray.Events():
		if action != OpenClient {
			t.Fatal(action)
		}
	case <-tray.Done():
		t.Fatal(tray.Err())
	case <-time.After(3 * time.Second):
		t.Fatal("tray not responding after recovery")
	}
	for range 10 {
		tray.enqueue(OpenClient)
	}
	tray.enqueue(Exit)
	select {
	case <-tray.Quit():
	default:
		t.Fatal("busy action queue dropped exit")
	}

	// 第一次退出可能被用户取消，再次点击仍要送达。
	tray.enqueue(Exit)
	select {
	case <-tray.Quit():
	default:
		t.Fatal("second exit not delivered")
	}
}
