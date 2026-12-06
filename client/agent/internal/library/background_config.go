// background_config.go 加载新投稿的文件配置；无效编辑暂停投稿任务，不覆盖文件或恢复为自动运行。
// 本批仅支持本地关注名单；总设计与后续统一配置见 docs/client-new-uploads.md。
package library

import (
	"bytes"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

//go:embed background.schema.json
var backgroundSchema string

// BackgroundSchema 返回当前已实现配置格式的机器说明，与总设计中的后续字段区分。
func BackgroundSchema() string { return backgroundSchema }

type backgroundStorage interface {
	BackgroundConfig([]byte) ([]byte, string, error)
}

// BackgroundConfig 是首批文件格式；所有时间字段明确单位，不保存凭据和执行进度。
type BackgroundConfig struct {
	Version   int `json:"version"`
	Scheduler struct {
		TickSeconds          int `json:"tick_seconds"`
		MinRequestIntervalMS int `json:"min_request_interval_ms"`
	} `json:"scheduler"`
	NewUploads struct {
		Enabled            bool `json:"enabled"`
		LookbackDays       int  `json:"lookback_days"`
		CheckIntervalHours int  `json:"check_interval_hours"`
		MaxPagesPerRound   int  `json:"max_pages_per_round"`
	} `json:"new_uploads"`
}

type uploadsState struct {
	mu                              sync.Mutex
	run                             sync.Mutex
	config                          BackgroundConfig
	path, configError, runtimeError string
	initialized                     bool
	configRecorded                  bool
	wake                            chan struct{}
}

func defaultBackgroundConfig() BackgroundConfig {
	var c BackgroundConfig
	c.Version = 1
	c.Scheduler.TickSeconds, c.Scheduler.MinRequestIntervalMS = 60, 1000
	c.NewUploads.Enabled, c.NewUploads.LookbackDays = true, 7
	c.NewUploads.CheckIntervalHours, c.NewUploads.MaxPagesPerRound = 12, 20
	return c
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

func parseBackgroundConfig(data []byte) (BackgroundConfig, error) {
	var c BackgroundConfig
	d := json.NewDecoder(bytes.NewReader(data))
	if err := uniqueJSONKeys(d); err != nil {
		return c, err
	}
	if _, err := d.Token(); err != io.EOF {
		return c, errors.New("配置文件必须是单个 JSON 对象")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	if c.Version != 1 || c.Scheduler.TickSeconds < 30 || c.Scheduler.TickSeconds > 600 || c.Scheduler.MinRequestIntervalMS < 800 || c.Scheduler.MinRequestIntervalMS > 60000 || c.NewUploads.LookbackDays < 1 || c.NewUploads.LookbackDays > 90 || c.NewUploads.CheckIntervalHours < 1 || c.NewUploads.CheckIntervalHours > 720 || c.NewUploads.MaxPagesPerRound < 1 || c.NewUploads.MaxPagesPerRound > 100 {
		return c, errors.New("配置范围无效：tick_seconds 30–600，min_request_interval_ms 800–60000，lookback_days 1–90，check_interval_hours 1–720，max_pages_per_round 1–100，version 必须为 1")
	}
	// bool 的缺失不隐式启用；完整模板要求显式 enabled。
	var root map[string]json.RawMessage
	_ = json.Unmarshal(data, &root)
	var uploads map[string]json.RawMessage
	_ = json.Unmarshal(root["new_uploads"], &uploads)
	if _, ok := uploads["enabled"]; !ok || bytes.Equal(bytes.TrimSpace(uploads["enabled"]), []byte("null")) {
		return c, errors.New("new_uploads.enabled 必须显式为 true 或 false")
	}
	return c, nil
}

// reloadBackground 每轮及每个投稿页前读取完整文件；删除/非法配置不会被默认内容重新覆盖。
func (s *Service) reloadBackground() (BackgroundConfig, string, string) {
	s.uploads.mu.Lock()
	defer s.uploads.mu.Unlock()
	c := defaultBackgroundConfig()
	store, ok := s.store.(backgroundStorage)
	if !ok || s.records == nil {
		c.NewUploads.Enabled = false
		return c, "", "当前存储不支持新投稿"
	}
	var initial []byte
	if !s.uploads.configRecorded {
		var seen int
		if err := s.records.WithLibrary(func(db *sql.DB) error {
			return db.QueryRow("SELECT config_seen FROM uploads_runtime WHERE id=1").Scan(&seen)
		}); err != nil {
			c.NewUploads.Enabled = false
			return c, "", "无法读取配置初始化状态：" + err.Error()
		}
		s.uploads.configRecorded = seen != 0
	}
	if !s.uploads.initialized && !s.uploads.configRecorded {
		initial, _ = json.MarshalIndent(c, "", "  ")
	}
	data, path, err := store.BackgroundConfig(initial)
	s.uploads.initialized = true
	if err == nil {
		c, err = parseBackgroundConfig(data)
	}
	if err == nil && !s.uploads.configRecorded {
		err = s.records.WithLibrary(func(db *sql.DB) error {
			_, e := db.Exec("UPDATE uploads_runtime SET config_seen=1 WHERE id=1")
			return e
		})
		if err == nil {
			s.uploads.configRecorded = true
		}
	}
	message := ""
	if err != nil {
		message = fmt.Sprintf("新投稿配置未生效：%v", err)
		c = s.uploads.config
		c.NewUploads.Enabled = false
		if c.Scheduler.TickSeconds == 0 {
			c = defaultBackgroundConfig()
			c.NewUploads.Enabled = false
		}
	}
	s.uploads.config, s.uploads.path, s.uploads.configError = c, path, message
	return c, path, message
}
