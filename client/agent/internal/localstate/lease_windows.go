// lease_windows.go 用不共享的文件句柄独占目录；路径别名仍由 Windows 文件身份裁决。
package localstate

import (
	"path/filepath"
	"syscall"
)

func lockDirectory(directory string) (func() error, error) {
	path, err := syscall.UTF16PtrFromString(filepath.Join(directory, leaseFile))
	if err != nil {
		return nil, leaseError(err)
	}
	handle, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_HIDDEN, 0)
	if err != nil {
		return nil, leaseError(err)
	}
	return func() error { return syscall.CloseHandle(handle) }, nil
}
