// capacity_windows_test.go 读取当前测试进程的 Windows 写入传输字节，不把它当作物理磁盘写入量。
package library

import (
	"syscall"
	"testing"
	"unsafe"
)

func processWriteBytes(t *testing.T) uint64 {
	t.Helper()
	var counters struct{ ReadOperations, WriteOperations, OtherOperations, ReadBytes, WriteBytes, OtherBytes uint64 }
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessIoCounters")
	ok, _, err := proc.Call(^uintptr(0), uintptr(unsafe.Pointer(&counters)))
	if ok == 0 {
		t.Fatal("GetProcessIoCounters", err)
	}
	return counters.WriteBytes
}
