// log.go 提供有上限的桌面诊断日志；调用方仅写入阶段和已脱敏错误，不接收请求正文。
package desktop

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const logLimit = 1 << 20

type rotatingLog struct {
	mu        sync.Mutex
	directory string
	file      *os.File
	size      int64
}

func openLog(directory string) (*rotatingLog, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, fmt.Errorf("无法创建日志目录: %w", err)
	}
	l := &rotatingLog{directory: directory}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}
func (l *rotatingLog) open() error {
	f, err := os.OpenFile(filepath.Join(l.directory, "client.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	l.file = f
	l.size = info.Size()
	return nil
}
func (l *rotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return 0, os.ErrClosed
	}
	if len(p) > logLimit {
		return 0, errorsTooLarge()
	}
	if l.size+int64(len(p)) > logLimit {
		if err := l.file.Close(); err != nil {
			return 0, err
		}
		l.file = nil
		oldest := filepath.Join(l.directory, "client.log.2")
		if err := os.Remove(oldest); err != nil && !os.IsNotExist(err) {
			return 0, err
		}
		previous := filepath.Join(l.directory, "client.log.1")
		if err := os.Rename(previous, oldest); err != nil && !os.IsNotExist(err) {
			return 0, err
		}
		if err := os.Rename(filepath.Join(l.directory, "client.log"), previous); err != nil {
			return 0, err
		}
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.file.Write(p)
	l.size += int64(n)
	return n, err
}
func errorsTooLarge() error { return fmt.Errorf("单条诊断日志超过大小限制") }
func (l *rotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

var _ io.WriteCloser = (*rotatingLog)(nil)
