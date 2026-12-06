//go:build !windows

// capacity_other_test.go 保留跨平台容量测试；进程写入计数仅在 Windows 上采样。
package library

import "testing"

func processWriteBytes(t *testing.T) uint64 { t.Helper(); return 0 }
