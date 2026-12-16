//go:build !windows

// 非 Windows 入口使用用户视频目录。
package download

import (
	"os"
	"path/filepath"
)

func suggestTools() string { return "" }
func defaultRoot() string {
	d, e := os.UserHomeDir()
	if e != nil {
		return ""
	}
	return filepath.Join(d, "Videos", "BHT")
}
