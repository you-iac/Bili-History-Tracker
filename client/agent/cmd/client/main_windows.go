// Command client 启动 Windows 单文件托盘客户端；默认用户目录、单实例唤醒和共享业务生命周期。
// 使用及发行构建见 docs/client-windows-tray.md，控制台入口保留在 cmd/agent。
package main

import (
	"bili-history-tracker/client/agent/internal/desktop"
	"os"
)

func main() {
	options, err := desktop.ParseOptions(os.Args[1:])
	if err == nil {
		err = desktop.Run(options)
	}
	if err != nil {
		desktop.ShowError(err.Error())
		os.Exit(1)
	}
}
