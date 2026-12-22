// native_windows.go 集中 Windows 系统调用与句柄边界，不依赖 CGO 或外置 DLL。
package desktop

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	user32          = syscall.NewLazyDLL("user32.dll")
	shell32         = syscall.NewLazyDLL("shell32.dll")
	kernel32        = syscall.NewLazyDLL("kernel32.dll")
	advapi32        = syscall.NewLazyDLL("advapi32.dll")
	messageBox      = user32.NewProc("MessageBoxW")
	createMutex     = kernel32.NewProc("CreateMutexW")
	createEvent     = kernel32.NewProc("CreateEventW")
	openEvent       = kernel32.NewProc("OpenEventW")
	setEvent        = kernel32.NewProc("SetEvent")
	resetEvent      = kernel32.NewProc("ResetEvent")
	waitObject      = kernel32.NewProc("WaitForSingleObject")
	convertSecurity = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	localFree       = kernel32.NewProc("LocalFree")
)

func wide(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }
func nativeError(operation string, err error) error {
	if err == nil || err == syscall.Errno(0) {
		return fmt.Errorf("%s失败", operation)
	}
	return fmt.Errorf("%s失败: %w", operation, err)
}

// ShowError 是日志目录尚不可用时仍能工作的错误提示；text 不得含平台凭据。
func ShowError(text string) { showMessage("Bili History Tracker", text, 0x10) }
func showMessage(title, text string, style uintptr) uintptr {
	t, b := wide(title), wide(text)
	result, _, _ := messageBox.Call(0, uintptr(unsafe.Pointer(b)), uintptr(unsafe.Pointer(t)), style)
	runtime.KeepAlive(t)
	runtime.KeepAlive(b)
	return result
}
