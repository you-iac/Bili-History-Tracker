// Package desktop 为现有 Go 客户端提供 Windows 托盘入口、单实例唤醒和系统提示。
// 只负责桌面生命周期，业务与认证由 app 管理；IPC 仅发送固定事件，不传递密钥。
// 用户目录、日志、GUI 打包及验证边界见 docs/client-windows-tray.md。
package desktop
