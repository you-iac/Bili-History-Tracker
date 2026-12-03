// quota_types.go 定义进程内调度参数与控制记录；重启从程序默认值开始。见 docs/scheduler-control.md。
package tracker

import (
	"errors"

	"bili-history-tracker/backend/internal/storage"
)

// SchedulerConfig 的时间单位为秒；CatchupSeconds 为 0 时跟随默认目标周期。
type SchedulerConfig struct {
	Mode            string `json:"mode"`
	Quota           int    `json:"quota"`
	MinQuota        int    `json:"min_quota"`
	MaxQuota        int    `json:"max_quota"`
	DecisionSeconds int64  `json:"decision_seconds"`
	DefaultSeconds  int64  `json:"default_seconds"`
	CatchupSeconds  int64  `json:"catchup_seconds"`
	HTTPQuota       int    `json:"http_quota"`
}

// DefaultSchedulerConfig 初始保持 20 个目标，默认自动模式，上游预算独立控制，所有值只用于本次进程。
func DefaultSchedulerConfig() SchedulerConfig {
	return SchedulerConfig{Mode: "auto", Quota: 20, MinQuota: 1, MaxQuota: 60, DecisionSeconds: 300, DefaultSeconds: 10800, HTTPQuota: 60}
}

// Validate 拒绝越界配置，避免时间乘法溢出和无界队列；上限不是平台承诺。
func (c SchedulerConfig) Validate() error {
	if c.Mode != "auto" && c.Mode != "manual" {
		return errors.New("模式必须为自动或手动")
	}
	if c.MinQuota < 1 || c.MaxQuota < c.MinQuota || c.MaxQuota > 600 || c.Quota < 1 || c.Quota > 600 || (c.Mode == "manual" && c.Quota > c.MaxQuota) {
		return errors.New("须满足 1 ≤ 最小自动配额 ≤ 最大配额 ≤ 600；手动配额须为 1 至最大配额")
	}
	if c.DecisionSeconds < 30 || c.DecisionSeconds > 86400 {
		return errors.New("控制决策间隔须为 30 至 86400 秒")
	}
	if c.DefaultSeconds < 60 || c.DefaultSeconds > 2592000 || c.CatchupSeconds < 0 || c.CatchupSeconds > 2592000 || (c.CatchupSeconds > 0 && c.CatchupSeconds < 60) {
		return errors.New("默认周期和追赶时间须为 60 至 2592000 秒；追赶时间可为 0，表示跟随默认周期")
	}
	if c.HTTPQuota < 1 || c.HTTPQuota > 600 {
		return errors.New("上游请求预算须为 1 至 600 次/30秒")
	}
	return nil
}

// SchedulerState 为本次进程的控制状态；配额可因限流低于配置最小值。
type SchedulerState struct {
	Quota         int                     `json:"quota"`
	Needed        int                     `json:"needed"`
	Base          int                     `json:"base"`
	Demand        storage.SchedulerDemand `json:"demand"`
	EvaluatedAt   int64                   `json:"evaluated_at"`
	NextDecision  int64                   `json:"next_decision"`
	CooldownUntil int64                   `json:"cooldown_until"`
	CatchupUntil  int64                   `json:"catchup_until"`
	Reason        string                  `json:"reason"`
}

type SchedulerRecord struct {
	Version int64           `json:"version"`
	Config  SchedulerConfig `json:"config"`
	State   SchedulerState  `json:"state"`
}

type SchedulerDecision struct {
	ID     string          `json:"id"`
	At     int64           `json:"at"`
	Reason string          `json:"reason"`
	Record SchedulerRecord `json:"record"`
}

var ErrSchedulerConflict = errors.New("调度配置已经变化，请刷新后重试")
