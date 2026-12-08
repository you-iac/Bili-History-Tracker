//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

// lease_unix.go 用内核 flock 保护控制台实例的数据目录，崩溃时由系统释放。
package localstate

import (
	"os"
	"path/filepath"
	"syscall"
)

func lockDirectory(directory string) (func() error, error) {
	file, err := os.OpenFile(filepath.Join(directory, leaseFile), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, leaseError(err)
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, leaseError(err)
	}
	return file.Close, nil
}
