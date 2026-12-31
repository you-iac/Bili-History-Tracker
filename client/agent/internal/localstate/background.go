// background.go 保存声明式后台配置；配置随活动目录迁移，运行进度仍留在 library.db。
package localstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// BackgroundConfig 仅访问已知配置文件。initial 为 nil 时只读，空切片仅迁移旧文件，
// 非空时还可首次创建。区分这三种状态以避免配置删除后重新启用后台任务。
func (s *Store) BackgroundConfig(initial []byte) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.directory, "config.json")
	if s.closed {
		return nil, path, errors.New("本地数据目录已关闭")
	}
	data, err := readLimited(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) && initial != nil {
		// 旧版配置保留原件。无效文件留给用户修复，不用默认值替代。
		old, oldErr := readLimited(filepath.Join(s.directory, "config", "client.json"), 64<<10)
		if oldErr == nil {
			var root map[string]json.RawMessage
			if e := DecodeConfig(old, &root); e != nil || root == nil {
				return nil, path, errors.New("请检查 config/client.json")
			}
			initial = old
		} else if !errors.Is(oldErr, os.ErrNotExist) {
			return nil, path, oldErr
		}
	}
	if errors.Is(err, os.ErrNotExist) && len(initial) > 0 {
		err = writeAt(s.directory, "config.json", initial)
		if err == nil {
			data = initial
		}
	}
	return data, path, err
}

// JSON 配置拒绝重复键，避免网页、编辑器和程序各自解释成不同值。
func uniqueJSONKeys(d *json.Decoder) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	if delim == '{' {
		seen := map[string]bool{}
		for d.More() {
			t, err = d.Token()
			if err != nil {
				return err
			}
			key, ok := t.(string)
			if !ok || seen[key] {
				return errors.New("JSON 配置存在重复字段")
			}
			seen[key] = true
			if err = uniqueJSONKeys(d); err != nil {
				return err
			}
		}
	} else if delim == '[' {
		for d.More() {
			if err = uniqueJSONKeys(d); err != nil {
				return err
			}
		}
	} else {
		return errors.New("JSON 配置无效")
	}
	_, err = d.Token()
	return err
}

// DecodeConfig 对后台和下载偏好执行相同的单对象、大小及重复键校验。
func DecodeConfig(data []byte, dst any) error {
	if len(data) > 64<<10 || !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return errors.New("配置应为 64 KiB 以内的 JSON 对象")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := uniqueJSONKeys(d); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("配置文件必须是单个 JSON 对象")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(dst)
}
