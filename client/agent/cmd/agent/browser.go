// browser.go 保留控制台入口的浏览器打开接缝，具体平台实现与桌面入口共享。
package main

import "bili-history-tracker/client/agent/internal/browser"

func openBrowser(target string) error { return browser.Open(target) }
