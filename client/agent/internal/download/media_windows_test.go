// 验证 Windows 下载与校验工具的实际启动参数，防止托盘客户端弹出终端。
package download

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// 用真实子进程模拟 yt-dlp 调用 FFmpeg，检查父进程退出后合并进程是否仍在运行。
func TestMediaTransferStopsJob(t *testing.T) {
	const role = "BHT_TEST_JOB_ROLE"
	const run = "-test.run=^TestMediaTransferStopsJob$"
	switch os.Getenv(role) {
	case "child":
		time.Sleep(30 * time.Second)
		return
	case "parent":
		child := mediaCommand(t.Context(), os.Args[0], run)
		child.Env = append(child.Environ(), role+"=child")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		defer child.Process.Kill()
		if err := os.WriteFile("child.pid", []byte(strconv.Itoa(child.Process.Pid)), 0600); err != nil {
			t.Fatal(err)
		}
		_ = child.Wait()
		return
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := mediaCommand(ctx, exe, run)
	cmd.Env = append(cmd.Environ(), role+"=parent")
	dir := t.TempDir()
	cmd.Dir = dir
	done := make(chan error, 1)
	go func() {
		_, err := new(Service).transfer(ctx, &Task{Items: []Item{{Kind: "视频"}}}, 0, cmd)
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	var pid int
	for pid == 0 {
		select {
		case err := <-done:
			t.Fatal("媒体工具过早退出", err)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("未启动合并进程")
		}
		b, _ := os.ReadFile(filepath.Join(dir, "child.pid"))
		pid, _ = strconv.Atoi(string(b))
	}
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(h)
	if state, err := syscall.WaitForSingleObject(h, 0); err != nil || state != syscall.WAIT_TIMEOUT {
		t.Fatal("合并进程未运行", state, err)
	}
	defer syscall.TerminateProcess(h, 1)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("媒体传输取消超时")
	}
	if state, err := syscall.WaitForSingleObject(h, 0); err != nil || state != syscall.WAIT_OBJECT_0 {
		start := time.Now()
		eventual, waitErr := syscall.WaitForSingleObject(h, 2000)
		t.Fatalf("取消后合并进程仍在运行: state=%d, err=%v, eventual=%d wait=%v err=%v", state, err, eventual, time.Since(start), waitErr)
	}
}

func TestMediaToolsWithoutConsole(t *testing.T) {
	// 由实际启动的子进程检查 Windows 收到的显示参数及窗口可见性。
	const child = "BHT_TEST_MEDIA_WINDOW"
	if os.Getenv(child) == "1" {
		var si syscall.StartupInfo
		if err := syscall.GetStartupInfo(&si); err != nil || si.Flags&syscall.STARTF_USESHOWWINDOW == 0 || si.ShowWindow != syscall.SW_HIDE {
			t.Fatalf("子进程未收到隐藏窗口设置: %v, flags=%x show=%d", err, si.Flags, si.ShowWindow)
		}
		hwnd, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
		if hwnd != 0 {
			visible, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("IsWindowVisible").Call(hwnd)
			if visible != 0 {
				t.Fatal("媒体工具的控制台窗口可见")
			}
		}
		fmt.Println("BHT_BACKGROUND_OK")
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "video.mp4")
	for name, cmd := range map[string]*exec.Cmd{
		"yt-dlp":  ytCommand(t.Context(), exe, "ffmpeg.exe", "cookies.txt", dest, &Task{}, Part{Page: 1}),
		"ffprobe": probeCommand(t.Context(), exe, dest),
	} {
		t.Run(name, func(t *testing.T) {
			const createNoWindow = 0x08000000
			attr := cmd.SysProcAttr
			if attr == nil || !attr.HideWindow || attr.CreationFlags&createNoWindow == 0 {
				t.Fatalf("媒体工具未设置后台启动参数: %+v", attr)
			}
			cmd.Args = []string{exe, "-test.run=^TestMediaToolsWithoutConsole$"}
			cmd.Env = append(cmd.Environ(), child+"=1")
			if output, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(output, []byte("BHT_BACKGROUND_OK")) {
				t.Fatalf("子进程验证失败: %v, %s", err, output)
			}
		})
	}
}
