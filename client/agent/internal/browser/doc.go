// Package browser 调用系统默认处理程序打开已验证的本地 URL 或用户主动选择的目录。
// 不拼接 shell 命令；认证链接仅交给本地处理程序，不输出或持久化。
// 调用方负责目标来源，不允许网页提供任意路径。见 docs/client-windows-tray.md。
package browser
