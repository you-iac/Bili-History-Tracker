// lease.go 规范化进程占用标识；锁文件只作系统锁载体，不写入用户数据或凭据。
// 启动指向和迁移过的目录保持占用至 Store.Close，见 docs/client-windows-tray.md。
package localstate

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

const leaseFile = ".bht.lock"

func pathKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func leaseError(err error) error {
	return fmt.Errorf("本地数据目录已被其他实例占用或无法加锁，请先退出使用该目录的客户端: %w", err)
}
