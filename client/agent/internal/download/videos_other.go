//go:build !windows

// 非 Windows 入口使用用户视频目录，子进程取消策略由各平台的 mediaCommand 设置。
package download

import (
	"os"
	"os/exec"
	"path/filepath"
)

func startTransfer(cmd *exec.Cmd) (func(), error) {
	return func() {}, cmd.Start()
}

func suggestTools() string { return "" }
func defaultRoot() string {
	d, e := os.UserHomeDir()
	if e != nil {
		return ""
	}
	return filepath.Join(d, "Videos", "BHT")
}
