// Command agent 启动本地浏览器客户端；回环提供扫描和关注库，按需连接项目服务器。
// 自动打开与图片见 docs/client-launch-media.md，使用说明见 client/README.md，扫描边界见 docs/client-discovery.md。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"

	"bili-history-tracker/client/agent/internal/app"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8183", "本地回环监听地址")
	data := flag.String("data", "data", "本地状态目录，Windows Cookie 在此加密保存")
	automatic := flag.Bool("open-browser", true, "启动后自动打开默认浏览器")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *listen, *data, *automatic, openBrowser, os.Stdout); err != nil {
		log.Fatal(err)
	}
}
func run(ctx context.Context, address, directory string, automatic bool, launch func(string) error, output io.Writer) error {
	runtime, err := app.Start(context.WithoutCancel(ctx), address, directory)
	if err != nil {
		return err
	}
	announceStartup(output, runtime.Address(), runtime.BootstrapToken(), automatic, launch)
	select {
	case <-runtime.Done():
		err = runtime.Err()
	case <-ctx.Done():
	}
	if n := runtime.PrepareExit(true); n > 0 {
		fmt.Fprintf(output, "Agent 正在退出，%d 个未转入下载队列的内存请求将丢失。\n", n)
	}
	shutdown, cancel := context.WithTimeout(context.Background(), app.ShutdownTimeout)
	defer cancel()
	return errors.Join(err, runtime.Shutdown(shutdown))
}
