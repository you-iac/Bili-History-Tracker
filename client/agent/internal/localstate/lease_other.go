//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

// lease_other.go 对尚未实现进程占用的平台明确失败，避免静默允许并发写入。
package localstate

import "errors"

func lockDirectory(string) (func() error, error) {
	return nil, errors.New("当前平台尚未实现数据目录进程锁")
}
