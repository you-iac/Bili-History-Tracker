// Windows 使用系统视频目录，兼容用户重定向，并在后台启动媒体工具。
package download

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

// GUI 主程序没有可继承的控制台。禁止为媒体工具另开终端，保留队列的输出管道和取消信号。
func mediaCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	const createNoWindow = 0x08000000 // Win32 CREATE_NO_WINDOW
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow, HideWindow: true}
	return cmd
}

// 只把本机固定盘中与用户视频目录同路径的工具目录作为建议，用户保存后才执行。
func suggestTools() string {
	root := defaultRoot()
	if root == "" {
		return ""
	}
	base := filepath.Dir(root)
	vol := filepath.VolumeName(base)
	if len(vol) != 2 {
		return ""
	}
	driveType := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")
	for drive := 'C'; drive <= 'Z'; drive++ {
		name := string(drive) + ":"
		ptr, _ := syscall.UTF16PtrFromString(name + "\\")
		typ, _, _ := driveType.Call(uintptr(unsafe.Pointer(ptr)))
		if typ != 3 {
			continue
		}
		for _, sub := range []string{"", "视频", "Yt"} {
			dir := filepath.Join(name+base[2:], sub)
			found := true
			for _, file := range []string{"yt-dlp.exe", "ffprobe.exe", "ffmpeg.exe"} {
				st, e := os.Stat(filepath.Join(dir, file))
				if e != nil || !st.Mode().IsRegular() {
					found = false
					break
				}
			}
			if found {
				return dir
			}
		}
	}
	return ""
}
func defaultRoot() string {
	var b [260]uint16
	r, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("SHGetFolderPathW").Call(0, 14, 0, 0, uintptr(unsafe.Pointer(&b[0])))
	if r != 0 {
		return ""
	}
	return filepath.Join(syscall.UTF16ToString(b[:]), "BHT")
}
