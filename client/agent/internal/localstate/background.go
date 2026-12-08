// background.go 保存声明式后台配置；配置随活动目录迁移，运行进度仍留在 library.db。
package localstate

import (
	"errors"
	"os"
	"path/filepath"
)

// BackgroundConfig 仅访问已知配置文件。首次缺失时原子生成默认内容，不覆盖已有用户配置。
func (s *Store) BackgroundConfig(initial []byte) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.directory, "config", "client.json")
	if s.closed {
		return nil, path, errors.New("本地数据目录已关闭")
	}
	data, err := readLimited(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) && initial != nil {
		if err = os.MkdirAll(filepath.Dir(path), 0700); err == nil {
			err = writeAt(filepath.Dir(path), "client.json", initial)
		}
		if err == nil {
			data = initial
		}
	}
	return data, path, err
}
