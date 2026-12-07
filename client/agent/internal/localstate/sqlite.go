// sqlite.go 管理关注数据库的打开、首次导入及一致性目录切换；业务表由 library 初始化。
// 数据库操作和其他状态文件共用目录锁；连接不向回调之外逃逸。见 docs/client-library.md。
package localstate

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func openLibraryDB(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	if volume := filepath.VolumeName(path); volume != "" {
		u.Path = "/" + u.Path
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON; PRAGMA synchronous=FULL; PRAGMA cache_size=-8192"); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// OpenLibrary 在发布新库前完成全部校验和导入。旧 JSON 保留，正式库存在时从不重新导入。
// initialize 仅在首次创建调用；它必须用事务完整初始化业务表，不能启动网络操作。
func (s *Store) OpenLibrary(initialize func(*sql.DB, []byte) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("本地数据目录已关闭")
	}
	if s.library != nil {
		return nil
	}
	path := filepath.Join(s.directory, "library.db")
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("关注数据库不是普通文件")
		}
		s.library, err = openLibraryDB(path)
		return err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	legacy, err := readLimited(filepath.Join(s.directory, "library.json"), 64<<20)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(s.directory, ".library-import-*.db")
	if err != nil {
		return err
	}
	temporary := f.Name()
	if err = f.Close(); err != nil {
		return err
	}
	defer os.Remove(temporary)
	db, err := openLibraryDB(temporary)
	if err != nil {
		return err
	}
	err = initialize(db, legacy)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("导入旧关注库失败，原 JSON 已保留: %w", err)
	}
	if err = os.Rename(temporary, path); err != nil {
		return err
	}
	s.library, err = openLibraryDB(path)
	return err
}

// WithLibrary 在整个回调期间固定活动数据库；回调须关闭所有 rows，不得递归调用 Store。
func (s *Store) WithLibrary(operation func(*sql.DB) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.library == nil {
		return errors.New("关注数据库未打开或已关闭")
	}
	return operation(s.library)
}

// copyLibraryLocked 在持有目录写锁时生成独立快照。返回的新连接在切换提交前已验证。
func (s *Store) copyLibraryLocked(target string) (*sql.DB, error) {
	if s.library == nil {
		return nil, nil
	}
	path := filepath.Join(target, "library.db")
	if _, err := s.library.Exec("VACUUM INTO ?", path); err != nil {
		return nil, err
	}
	db, err := openLibraryDB(path)
	if err != nil {
		return nil, err
	}
	var result string
	if err = db.QueryRow("PRAGMA quick_check").Scan(&result); err != nil || result != "ok" {
		db.Close()
		return nil, errors.New("目标关注数据库校验失败，原目录仍有效")
	}
	return db, nil
}
