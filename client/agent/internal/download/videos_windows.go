// Windows 使用系统视频目录，兼容用户重定向。
package download

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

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
