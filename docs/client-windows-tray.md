# Windows 单文件客户端与托盘

Windows 桌面入口复用现有 Go Agent 和浏览器工作台。发行程序为一个 `BiliHistoryTracker.exe`，双击后自动打开已认证网页并在右下角通知区域常驻；关闭网页不停止本机任务，通过托盘“退出”结束客户端。Windows 可以将图标放进折叠区，由用户决定是否常显。

实现计划与实际验收记录见 [Windows 托盘计划](../PLANs/2026-11-26-windows-tray.md)。独立 Qt 窗口、开机自启动、安装器和自动更新继续按后续计划推进。

## 构建与运行

构建需要 Go 1.26 或更高版本，在仓库根目录执行：

```powershell
powershell.exe -ExecutionPolicy Bypass -File .\client\build-windows.ps1
```

脚本策略只作用于本次 PowerShell 进程。脚本使用 Go 标准库生成内嵌图标与应用清单，以 `CGO_ENABLED=0` 构建 Windows amd64 GUI 程序，并校验 GUI 子系统、资源段与静态导入的 DLL；不会下载资源编译器或 GUI 框架。图标沿用现有蓝底白色 B 的视觉元素。生成过程中临时使用的 `.syso` 随脚本结束清理，不进入源码提交。

产物位于 `client/bin/windows-amd64/BiliHistoryTracker.exe`。运行端只需该 exe，网页与图标均已内嵌；数据和日志独立保存。可以双击启动，也可显式接续旧目录：

```powershell
& .\client\bin\windows-amd64\BiliHistoryTracker.exe -data 'D:\BHT-data'
```

参数包括 `-data`、`-listen` 和 `-open-browser`。默认回环地址仍是 `127.0.0.1:8183`；`-open-browser=false` 仅关闭首次自动打开，托盘和再次运行的唤醒仍可打开网页。端口被其他程序占用时明确失败，不自动打开占用者或切换端口。

控制台入口继续使用原有命令：

```powershell
cd client
go run ./agent/cmd/agent
go build -o bin/agent.exe ./agent/cmd/agent
```

GUI 子系统由发行编译参数 `-H=windowsgui` 决定；给 GUI exe 添加运行参数不会恢复控制台窗口。

## 托盘、认证与退出

托盘左键或键盘激活打开当前实例的已认证网页；右键菜单包括：

| 菜单 | 行为 |
|---|---|
| 打开客户端 | 当前实例构造完整认证链接，交给系统默认浏览器 |
| 打开数据目录 | 打开当前活动目录，跟随网页设置中的目录切换 |
| 打开日志目录 | 打开当前 Windows 用户的诊断目录 |
| 复制连接链接 | 用户主动复制本次启动链接；可粘贴到浏览器，不写入普通日志 |
| 退出 | 停止本机业务、取消并等待收尾、释放目录占用，再移除托盘图标 |

浏览器打开失败会显示系统错误提示，可从托盘重试或主动复制连接链接。首次桌面启动说明常驻行为、数据位置和旧目录接续方式，完成提示标记保存在用户应用目录，不扫描或搬走旧数据。

托盘窗口是不可见的顶层窗口，消息处理函数只投递有界操作。网络和文件工作不在窗口消息线程执行；退出使用独立信号，不会被连续点击填满操作队列而丢失。`TaskbarCreated` 到来后重新注册图标，支持 Explorer 重建通知区域。

退出时共享运行层拒绝新请求、禁用 keep-alive 并取消业务 context，等待 HTTP 请求、扫描和两条后台循环收尾。扫描沿用 `Close` 的取消与保存等待；业务结束后关闭剩余传输连接，避免未发送请求头的空连接拖满 HTTP 等待，存储目录占用最后释放。入口的等待预算为 10 秒；若仍未完成，报告未保存风险，不将其当作成功。清理 goroutine 在仍有业务工作时继续保留目录占用，进程最终结束时由操作系统回收句柄。

托盘退出不删除个人关注，也不向公共服务器发送停采请求。服务器已接收的跟踪独立运行。

## 数据与进程占用

| 入口 | 默认数据位置 | 默认日志位置 |
|---|---|---|
| Windows 桌面 | `%LOCALAPPDATA%\BiliHistoryTracker\data` | `%LOCALAPPDATA%\BiliHistoryTracker\logs` |
| 控制台 | 调用者当前工作目录下的 `data` | 原有终端输出 |

移动 exe、调整快捷方式起始目录不会改变桌面默认数据位置。显式 `-data` 优先，相对路径仍以调用者工作目录为基准；使用旧目录时，原有 `location.json` 指向继续生效。当前未提供导入合并向导；更换目录不等于完整备份。

生产入口统一通过 `localstate.Open` 独占启动目录、全部指向目录及本实例迁移到的目录。Windows 用不共享的 `.bht.lock` 文件句柄，Linux/macOS 控制台用内核 `flock`；锁文件可以保留，实际占用由内核句柄决定，异常退出无需删除锁文件。锁名不依赖路径字符串哈希，同一文件的大小写与路径别名由文件系统裁决。

目录切换先占用新目录，再校验目标、复制已知状态并更新启动指向；失败释放新占用，成功后保留原目录与新目录占用直至退出。已知状态包含 `library.db`、保留的旧 `library.json`、`history.json`、`scan.json` 和 `cookie.protected`；数据库使用一致性快照而非复制运行中的主文件，详见 [SQLite 关注库](client-sqlite-library.md)。原文件保留，不覆盖其他非空目录，不自动合并多账号数据。

## 单实例与本地安全

桌面实例使用应用身份、Windows 当前用户 SID 与交互会话登记命名互斥体；程序复制或移动后仍指向同一实例。再次运行等待就绪最多 5 秒，然后通过受当前用户 ACL 保护的自动复位事件发送固定“打开客户端”信号。没有管道请求正文、URL、Cookie 或密钥传输；不新增匿名 HTTP 唤醒或退出接口。

就绪、停止和启动参数使用独立内核对象标记；参数标记仅包含摘要。第二次启动未指定目录和端口时唤醒原实例；显式指定不同的 `-data` 或 `-listen` 时报告参数未应用，不自动切换原实例的设置。正在启动或退出时有界等待并明确提示。

两个入口访问同一数据目录时仍受目录进程锁保护，避免不同端口或控制台/桌面并行写入。回环 IP、Host/Origin、HttpOnly 会话、写操作 CSRF、每次启动密钥及 DPAPI 保护继续沿用 [原认证链路](client-launch-media.md#启动与认证)。

## 日志与模块导航

桌面日志写入 `client.log`，每份上限 1 MiB，保留当前文件及两份轮转文件。只记录阶段、目录、监听、操作编号和脱敏错误；不记录 Cookie、会话、完整认证链接、扫描正文或观看历史。日志目录不可写时仍由系统消息框报告错误，不依赖终端。复制连接链接是用户主动操作，剪贴板内容不会自动清除，以免覆盖用户后续复制内容。

```text
+------------------------------+
| desktop: tray / instance     |
+------------------------------+
               | start / open / stop
               v
+------------------------------+
| app: HTTP / scanner / loops  |
+------------------------------+
               | own / migrate / release
               v
+------------------------------+
| localstate: state + leases   |
+------------------------------+

console entry --> app
browser <------> app (loopback HTTP + session)
```

箭头表示运行协作；控制台和桌面是共享应用层的两种入口。具体实现与边界：

| 模块 | 入口与关键实现 | 验证 |
|---|---|---|
| 共享应用 | [runtime.go](../client/agent/internal/app/runtime.go) 的 `Start`、`Shutdown`、请求登记与后台循环等待 | [运行与退出测试](../client/agent/internal/app/runtime_test.go) |
| 桌面入口 | [main_windows.go](../client/agent/cmd/client/main_windows.go)、[run_windows.go](../client/agent/internal/desktop/run_windows.go)、[参数](../client/agent/internal/desktop/options.go)、[日志](../client/agent/internal/desktop/log.go) | [参数和日志测试](../client/agent/internal/desktop/options_test.go) |
| 原生托盘 | [tray_windows.go](../client/agent/internal/desktop/tray_windows.go) 的 `StartTray`、事件队列、任务栏重建与资源释放 | [真实隐藏窗口测试](../client/agent/internal/desktop/tray_windows_test.go) |
| 单实例 | [instance_windows.go](../client/agent/internal/desktop/instance_windows.go) 的 `Claim`、`Ready`、`Watch` | [就绪、唤醒与冲突测试](../client/agent/internal/desktop/instance_windows_test.go) |
| 平台打开器 | [browser](../client/agent/internal/browser/doc.go)、[Windows](../client/agent/internal/browser/browser_windows.go)、[其他系统](../client/agent/internal/browser/browser_other.go) | [控制台认证启动回归](../client/agent/cmd/agent/startup_test.go) |
| 状态与占用 | [存储](../client/agent/internal/localstate/store.go)、[目录切换](../client/agent/internal/localstate/directory.go)、[Windows锁](../client/agent/internal/localstate/lease_windows.go)、[Unix锁](../client/agent/internal/localstate/lease_unix.go) | [跨进程与迁移测试](../client/agent/internal/localstate/lease_test.go) |
| 发行资源 | [打包脚本](../client/build-windows.ps1)、[COFF生成与PE验证](../client/agent/tools/resources/main.go)、[内嵌图标](../client/agent/internal/desktop/icon.go) | [资源对象测试](../client/agent/tools/resources/main_test.go) |

自动化测试使用隔离目录、独立内核对象和替代浏览器；托盘测试只创建自动关闭的图标并模拟重建消息，不终止用户的 Explorer。真实菜单体验、Explorer 实际重启和干净 Windows 环境的验收结论以计划实施记录为准，不由构建通过推断。

平台依据：[Microsoft 通知区域](https://learn.microsoft.com/en-us/windows/win32/shell/notification-area)、[任务栏重建](https://learn.microsoft.com/en-us/windows/win32/shell/taskbar#taskbar-creation-notification)、[事件对象访问控制](https://learn.microsoft.com/en-us/windows/win32/sync/synchronization-object-security-and-access-rights)、[Go 链接器](https://pkg.go.dev/cmd/link)。
