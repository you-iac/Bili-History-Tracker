// 验证 Windows 下载与校验工具的实际启动参数，防止托盘客户端弹出终端。
package download

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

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
