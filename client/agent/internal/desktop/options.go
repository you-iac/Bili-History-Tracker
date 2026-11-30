// options.go 解析桌面入口参数；默认目录与程序位置无关，显式 -data 仍按调用工作目录解析。
package desktop

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
)

type Options struct {
	Data, Logs, Listen           string
	OpenBrowser                  bool
	ExplicitData, ExplicitListen bool
}

func ParseOptions(args []string) (Options, error) {
	root, err := os.UserCacheDir()
	if err != nil || root == "" {
		return Options{}, errors.New("无法定位 Windows 用户目录，请检查 LOCALAPPDATA")
	}
	root = filepath.Join(root, "BiliHistoryTracker")
	return parseOptions(args, root)
}

func parseOptions(args []string, root string) (Options, error) {
	var o Options
	flags := flag.NewFlagSet("BiliHistoryTracker", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&o.Data, "data", filepath.Join(root, "data"), "本地数据目录")
	flags.StringVar(&o.Listen, "listen", "127.0.0.1:8183", "本地回环监听地址")
	flags.BoolVar(&o.OpenBrowser, "open-browser", true, "启动时自动打开网页")
	if err := flags.Parse(args); err != nil {
		return o, errors.New("启动参数无效；支持 -data、-listen、-open-browser")
	}
	if flags.NArg() != 0 {
		return o, errors.New("不接受位置参数，请使用 -data 指定旧数据目录")
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "data" {
			o.ExplicitData = true
		}
		if f.Name == "listen" {
			o.ExplicitListen = true
		}
	})
	var err error
	o.Data, err = filepath.Abs(o.Data)
	if err != nil {
		return o, errors.New("无法解析本地数据目录")
	}
	// 已存在的目录解析路径别名；尚未创建的默认目录不在解析阶段写入。
	if resolved, e := filepath.EvalSymlinks(o.Data); e == nil {
		o.Data = resolved
	}
	o.Logs = filepath.Join(root, "logs")
	return o, nil
}
