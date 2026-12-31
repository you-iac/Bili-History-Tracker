//go:build unix

// 验证取消和进度写入失败后，传输返回时同组的合并进程已停止。
package download

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMediaTransferStopsProcessGroup(t *testing.T) {
	for _, reason := range []string{"cancel", "progress"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// 子进程不继承输出管道，不能靠等待 EOF 代替等待子进程。
			dir := t.TempDir()
			cmd := mediaCommand(ctx, "/bin/sh", "-c", `
				sleep 30 >/dev/null 2>&1 &
				echo $! > child
				while [ ! -f ready ]; do sleep 0.01; done
				echo '[Merger] Merging formats into video.mp4'
				wait
			`)
			cmd.Dir = dir
			cmd.WaitDelay = 2 * time.Second
			s := &Service{}
			task := &Task{ID: "missing", Items: []Item{{Kind: "视频"}}}
			done := make(chan error, 1)
			go func() {
				_, err := s.transfer(ctx, task, 0, cmd)
				done <- err
			}()
			var pid int
			deadline := time.Now().Add(5 * time.Second)
			for pid <= 1 {
				if time.Now().After(deadline) {
					t.Fatal("合并子进程未启动")
				}
				time.Sleep(10 * time.Millisecond)
				b, _ := os.ReadFile(filepath.Join(dir, "child"))
				pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			}
			if err := syscall.Kill(pid, 0); err != nil {
				t.Fatal("合并子进程未运行", err)
			}
			defer func() {
				if syscall.Kill(pid, 0) == nil {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}()
			if reason == "cancel" {
				cancel()
			} else if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if reason == "cancel" && !errors.Is(err, context.Canceled) || reason == "progress" && (err == nil || err.Error() != "任务不存在") {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("传输没有及时退出")
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("传输返回后合并进程 %d 仍存在: %v", pid, err)
			}
		})
	}
}
