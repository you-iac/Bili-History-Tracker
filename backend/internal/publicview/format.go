// format.go 只处理公开页面的数字、时间和固定图标，不参与数据查询、状态写入或版本判定。
package publicview

import (
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"
)

func integer(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case *int64:
		if v != nil {
			return *v, true
		}
	}
	return 0, false
}
func exact(value any) string {
	n, ok := integer(value)
	if !ok {
		return "—"
	}
	text := strconv.FormatInt(n, 10)
	start := 0
	if n < 0 {
		start = 1
	}
	for at := len(text) - 3; at > start; at -= 3 {
		text = text[:at] + "," + text[at:]
	}
	return text
}
func compact(value any) string {
	n, ok := integer(value)
	if !ok {
		return "—"
	}
	for _, unit := range []struct {
		base int64
		name string
	}{{100000000, "亿"}, {10000, "万"}} {
		if n >= unit.base || n <= -unit.base {
			return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/float64(unit.base)), ".0") + unit.name
		}
	}
	return strconv.FormatInt(n, 10)
}
func signed(value *int64) string {
	if value == nil {
		return "样本不足"
	}
	if *value > 0 {
		return "+" + compact(value)
	}
	return compact(value)
}
func clock(at int64) string {
	if at <= 0 {
		return "暂无记录"
	}
	return time.UnixMilli(at).In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04")
}
func functions() template.FuncMap {
	return template.FuncMap{"exact": exact, "compact": compact, "signed": signed, "clock": clock, "initial": initial, "position": func(page, index int) int { return (page-1)*6 + index + 1 }, "utcDate": func(at int64) string { return time.UnixMilli(at).UTC().Format("2006-01-02") }, "kind": func(kind string) string {
		if kind == "creator" {
			return "UP 主"
		}
		return "视频"
	}, "fetched": func(at time.Time) string {
		return at.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("01-02 15:04")
	}}
}
