//go:build !windows

// 非 Windows 入口使用用户视频目录和标准子进程启动方式。
package download

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
)

func mediaCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, path, args...)
}

func suggestTools() string { return "" }
func defaultRoot() string {
	d, e := os.UserHomeDir()
	if e != nil {
		return ""
	}
	return filepath.Join(d, "Videos", "BHT")
}
