//go:build unix

// Unix 下每个媒体工具独占进程组，取消 yt-dlp 时一并停止它启动的 FFmpeg。
package download

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

func mediaCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// 进度写入失败和上下文取消可能并发。只发一次信号，避免再次使用已释放的组号。
	cmd.Cancel = sync.OnceValue(func() error {
		group := -cmd.Process.Pid
		if err := syscall.Kill(group, syscall.SIGKILL); err != nil {
			if err == syscall.ESRCH {
				return os.ErrProcessDone
			}
			return err
		}
		// Cmd.Wait 回收直接子进程，孙进程由系统回收。输出管道关闭并不能证明后者已退出。
		// 某些容器的 PID 1 不回收僵尸，限制等待时间，避免永久阻塞队列。
		deadline := time.Now().Add(2 * time.Second)
		for syscall.Kill(group, 0) == nil {
			if time.Now().After(deadline) {
				return context.DeadlineExceeded
			}
			time.Sleep(10 * time.Millisecond)
		}
		return nil
	})
	return cmd
}
