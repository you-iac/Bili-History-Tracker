// run_windows.go 组装托盘、实例、诊断和共享 app；所有业务退出都经过同一有界收尾。
package desktop

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"bili-history-tracker/client/agent/internal/app"
	"bili-history-tracker/client/agent/internal/browser"
)

// Run 启动桌面实例或唤醒已有实例。返回错误不含认证链接，由命令入口显示系统提示。
func Run(o Options) (result error) {
	instance, err := Claim(o)
	if err != nil {
		return err
	}
	if instance == nil {
		return nil
	}
	defer instance.Close()
	output, err := openLog(o.Logs)
	if err != nil {
		return err
	}
	defer output.Close()
	logger := log.New(output, "", log.LstdFlags)
	logger.Printf("启动桌面客户端；数据目录=%s；监听=%s", o.Data, o.Listen)
	runtime, err := app.Start(context.Background(), o.Listen, o.Data)
	if err != nil {
		logger.Printf("启动失败: %v", err)
		return fmt.Errorf("%w\n日志目录：%s", err, o.Logs)
	}
	var tray *Tray
	defer func() {
		if result != nil {
			logger.Printf("桌面运行失败: %v", result)
		}
		instance.Stopping()
		ctx, cancel := context.WithTimeout(context.Background(), app.ShutdownTimeout)
		defer cancel()
		stopErr := runtime.Shutdown(ctx)
		if stopErr != nil {
			logger.Printf("退出收尾失败: %v", stopErr)
		} else {
			logger.Print("客户端已完成退出收尾")
		}
		result = errors.Join(result, stopErr)
		if tray != nil {
			tray.Close()
		}
	}()
	tray, err = StartTray()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	var watchers sync.WaitGroup
	defer func() { cancel(); watchers.Wait() }()
	commands := make(chan Action, 4)
	send := func(action Action) {
		select {
		case commands <- action:
		default:
		}
	}
	watchers.Add(1)
	go func() { defer watchers.Done(); instance.Watch(ctx, func() { send(OpenClient) }) }()
	if err = instance.Ready(); err != nil {
		return err
	}
	// 打开器可能等待系统 URL 处理程序，独立的有界队列不阻塞退出事件。
	operations := make(chan Action, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case action := <-operations:
				var err error
				switch action {
				case OpenClient:
					err = browser.Open(runtime.BrowserURL())
				case OpenData:
					err = browser.Open(runtime.Directory())
				case OpenLogs:
					err = browser.Open(o.Logs)
				case CopyLink:
					err = copyText(runtime.BrowserURL(), tray.window.Load())
				}
				if err != nil {
					logger.Printf("桌面操作 %d 失败: %v", action, err)
					ShowError("操作未完成，请重试；浏览器打不开时可从托盘复制连接链接。\n日志目录：" + o.Logs)
				}
			}
		}
	}()
	if o.OpenBrowser {
		send(OpenClient)
	}
	intro := filepath.Join(filepath.Dir(o.Logs), "desktop-intro.seen")
	if _, err = os.Stat(intro); os.IsNotExist(err) {
		if err = os.WriteFile(intro, []byte("1\n"), 0600); err == nil {
			go showMessage("Bili History Tracker · 首次启动", "客户端已常驻右下角托盘，关闭网页后仍会继续运行。\n请从托盘菜单退出程序。\n\n本地数据目录："+runtime.Directory()+"\n\n接续旧数据：退出程序后，使用 -data 指定原目录；不会自动搬走或合并旧数据。", 0x40)
		}
	}
	for {
		select {
		case <-tray.Quit():
			if n := runtime.PrepareExit(true); n > 0 {
				// MB_YESNO | MB_ICONWARNING | MB_DEFBUTTON2，默认保留后台。
				text := fmt.Sprintf("还有 %d 个下载请求保存在内存中，退出会丢失这些请求。已转入的任务可以在下次启动后恢复。\n\n仍要退出吗？", n)
				if showMessage("退出 Bili History Tracker", text, 0x134) != 6 {
					runtime.PrepareExit(false)
					continue
				}
			}
			return nil
		case action := <-tray.Events():
			select {
			case operations <- action:
			default:
			}
		case action := <-commands:
			select {
			case operations <- action:
			default:
			}
		case <-runtime.Done():
			return runtime.Err()
		case <-tray.Done():
			return tray.Err()
		}
	}
}
