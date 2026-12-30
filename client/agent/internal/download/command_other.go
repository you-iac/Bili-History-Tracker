//go:build !unix && !windows

// 没有 Unix 进程组或 Windows 作业对象的平台沿用标准库的单进程取消。
package download

import (
	"context"
	"os/exec"
)

func mediaCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, path, args...)
}
