// interval.go 将管理表单的周期转换为存储使用的秒数，并保留旧小时表单的兼容入口。
package admin

import (
	"errors"
	"net/http"
	"strconv"
	"time"
)

const maxTargetInterval = 30 * 24 * time.Hour

var errTargetInterval = errors.New("请输入正整数并选择分钟、小时或天，周期须在 1 分钟至 30 天之间。")

type intervalUnit struct {
	key, label string
	seconds    int64
}

// 优先用能无损表示原值的最大单位，旧的秒级周期只在概要中显示原值。
var targetIntervalUnits = [...]intervalUnit{{"days", "天", 86400}, {"hours", "小时", 3600}, {"minutes", "分钟", 60}}

func readTargetInterval(r *http.Request, fallback time.Duration) (time.Duration, error) {
	value, key := r.FormValue("interval_value"), r.FormValue("interval_unit")
	if r.Form.Has("interval_value") || r.Form.Has("interval_unit") {
		amount, err := strconv.ParseUint(value, 10, 64)
		if err == nil && amount > 0 {
			for _, unit := range targetIntervalUnits {
				if key == unit.key && amount <= uint64(maxTargetInterval/time.Second)/uint64(unit.seconds) {
					return time.Duration(amount) * time.Duration(unit.seconds) * time.Second, nil
				}
			}
		}
		return 0, errTargetInterval
	}

	// 详情页、缓存中的旧表单及已有调用仍可以按小时提交。
	hours, err := strconv.ParseFloat(r.FormValue("interval_hours"), 64)
	if err == nil && hours >= time.Minute.Hours() && hours <= maxTargetInterval.Hours() {
		return time.Duration(hours * float64(time.Hour)), nil
	}
	if fallback > 0 {
		return fallback, nil
	}
	return 0, errTargetInterval
}

type intervalField struct {
	Value, Unit string
	Required    bool
}

func exactIntervalUnit(seconds int64) intervalUnit {
	for _, unit := range targetIntervalUnits {
		if seconds >= unit.seconds && seconds%unit.seconds == 0 {
			return unit
		}
	}
	return intervalUnit{}
}

func intervalFields(seconds int64, required bool) intervalField {
	unit := exactIntervalUnit(seconds)
	if unit.seconds == 0 || seconds > int64(maxTargetInterval/time.Second) {
		return intervalField{Unit: "minutes", Required: required}
	}
	return intervalField{Value: strconv.FormatInt(seconds/unit.seconds, 10), Unit: unit.key, Required: required}
}

func formatInterval(seconds int64) string {
	if unit := exactIntervalUnit(seconds); unit.seconds != 0 {
		return strconv.FormatInt(seconds/unit.seconds, 10) + " " + unit.label
	}
	return (time.Duration(seconds) * time.Second).String()
}
