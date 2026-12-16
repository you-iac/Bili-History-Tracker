# Agent 架构

Agent 是运行在本机的 Go 程序：提供网页、本地 UP/视频关注库、服务器连接与资料读取，并保留 Cookie 投稿扫描。

当前名称、图片、粉丝与播放数量优先由 Agent 直查 B站；服务器按页提供历史采样、版本和明确失败目标的已有资料兜底。UP 投稿汇总采用本地已关注视频范围；实现、请求预算及后端更新要求见 [本地优先资料](../../docs/local-first-metadata.md)。

```text
+------------------------------+
| browser: frontend            |
+------------------------------+
               | local HTTP + session
               v
+------------------------------+
| Agent: library / scanner     |
+------------------------------+
               | HTTP(S): read / submit
               v
+------------------------------+
| 8181: records / tracking     |
+------------------------------+
```

结果原路返回。另一路由 `scanner → bilibili` 使用本地 Cookie 获取投稿，不与公共服务器共享 Cookie。

| 模块 | 职责 |
|---|---|
| [控制台](cmd/agent/main.go)、[Windows桌面](cmd/client/main_windows.go)、[共享app](internal/app/runtime.go) | 组装同一回环业务，默认8183；桌面负责托盘和单实例，运行与退出由app管理 |
| [desktop](internal/desktop/doc.go)、[浏览器打开器](internal/browser/doc.go) | Windows托盘、固定唤醒事件、用户目录、受限日志与本地系统打开；见 [托盘说明](../../docs/client-windows-tray.md) |
| [httpapi](internal/httpapi/server.go)、[关注接口](internal/httpapi/library.go)、[独立资料接口](internal/httpapi/detail_sources.go) | 网页与33个API，会话、来源、CSRF保护 |
| [library](internal/library/service.go) | 本地关注/公开搜索、总览缓存、浏览与后台核对、缺失补申请和有界退避，见 [reconciliation.go](internal/library/reconciliation.go)、[pending.go](internal/library/pending.go) 和 [JSON协议](../../docs/public-response.md) |
| [remote](internal/remote/client.go) | 按8181公共协议的固定路径查询/提交，不转发平台 Cookie或本地会话 |
| [scanner](internal/scanner/service.go)、[bilibili](internal/bilibili/client.go) | Cookie验证、投稿分页、取消与检查点恢复 |
| [localstate](internal/localstate/store.go) | 状态原子保存、生产入口进程占用与 [目录迁移](internal/localstate/directory.go)，初始目录保留位置指向，包含观看历史 |

单条关注和互动自动关注先保存本地，再自动提交服务器；失败标为待提交并在Agent后台退避重试，不删除关注。“关注本页”采用独立的批量确认流程，服务器确认且本地保存成功后才成为关注，失败项保留在未关注列表，见 [批量确认](../../docs/client-batch-follow.md)。取消只影响本地，服务器继续公共跟踪。资料按需读取并缓存，断网显示缓存时间与错误；Agent不运行周期跟踪。

网页通过 [go:embed](../frontend/assets.go) 发布，无需前端开发服务。更新backend后，在网页保存8181公共接口地址并测试，即可使用远程资料；8182仅提供本地管理，不再兼容旧Agent接入。自定义地址不自动改写，见[公共接口与端口迁移](../../docs/public-api.md)。Cookie仅是本地投稿发现的前置条件。自动启动/认证及历史图片URL缓存见 [启动与图片](../../docs/client-launch-media.md)。

## 本地下载

[下载服务](internal/download/queue.go)随 Agent 启停。详情使用 `POST /api/downloads/quick`，下载设置在活动工作目录下的 `config.json` 的 `downloads` 段，与调度、新投稿配置一起保存。评论默认按热度取至少 10 赞的前 100 条主评论和随附回复。支持按回复条件、条数或百分比筛选及主评论优先。全部路由、迁移和边界见[本地下载](../../docs/client-local-download.md)。

## 目标扩展（待实施）

档案管理/完整备份、自选云盘、事件增量同步，以及公共服务完整准入均留待后续。当前一个实例使用一份本地关注和配置，不提供共享实例多用户隔离。

实现与限制见 [关注库技术说明](../../docs/client-library.md)，整体目标见 [协作设计](../../docs/client-server-architecture.md)，私人数据规划见 [数据管理](../../docs/client-data-management.md)。

浏览器侧栏包含总览、卡片库、独立详情、投稿发现和设置；详情趋势/版本与总览分页的数据来源见 [库与详情](../../docs/client-catalog.md)。工作台操作、队列和目录指向见 [工作台说明](../../docs/client-workspace.md)。

## API 接口

默认 `http://127.0.0.1:8183`。除建立会话外均需本地会话；写操作还需同源 JSON 与 `X-CSRF-Token`。

| 方法与路径 | 用途 / 参数 |
|---|---|
| `POST /api/session` | `{"token":"启动密钥"}` 建立会话并返回CSRF token |
| `GET /api/session` | 当前会话CSRF token |
| `GET /api/config` | Cookie配置与账号摘要，不返回Cookie |
| `PUT /api/config/cookie` | `{"cookie":"..."}` 验证并保存 |
| `POST /api/config/validate` | 验证已有Cookie |
| `DELETE /api/config/cookie` | 清除Cookie，保留其他数据 |
| `POST /api/scan` | `creator_id`、`resume`，扫描或继续 |
| `GET /api/scan?offset=0&limit=50` | 扫描进度与分页结果 |
| `POST /api/scan/cancel` | 停止扫描，保留结果 |
| `GET /api/scan/export?format=txt` | TXT或JSON导出扫描 |
| `GET /api/remote/connection` | 已保存的服务器地址 |
| `PUT /api/remote/connection` | `{"server_url":"http://...:8181"}`，空字符串断开；切服清缓存保留关注 |
| `POST /api/remote/test` | 测试已保存服务器的JSON能力 |
| `GET /api/overview` | 本地关注/待提交数量、服务器地址与最近公开总览 |
| `POST /api/overview/refresh` | 用既有UP/视频库接口聚合总数与首页列表并缓存 |
| `GET /api/remote/search?kind=creator&q=名称&page=1` | 添加关注时只查询服务器已收录资料，拒绝空关键词，不从 B 站补资料 |
| `GET /api/remote/catalog?kind=creator&q=&sort=published&page=1` | 名称/链接搜索，透传排序和可选 owner，补个人关注标记 |
| `GET /api/creator-videos/{UID}?scope=followed或discovered&sort=published&page=1` | UP 详情的关注/未关注投稿，支持 q 搜索和分页前排序，只读不启动扫描 |
| `GET /api/images/{kind}/{id}?seq=1` | 从既有快照解析头像/封面URL并按版本缓存；返回url/seq/available/cached，不代理图片文件 |
| `GET /api/settings` | 活动/启动目录与状态文件占用 |
| `PUT /api/settings/directory` | `data_directory` 绝对路径，复制到空目录并持久化切换 |
| `POST /api/follows/refresh?kind=creator或video` | 回填本地关注摘要；传入当前页 id 时按既有规则核对关注并按需补申请，摘要与提交确认仍独立；请求需 CSRF |
| `GET /api/follows?kind=creator&page=1&q=&sort=published` | 本地关注，链接搜索及分页前排序，可选 owner 筛选视频归属 |
| `POST /api/follows` | `{"kind":"creator或video","id":"UID/BV/标准链接"}` 保存本地关注并自动提交；失败返回待提交状态 |
| `POST /api/follows/batch` | 1至10个不同视频ids，可附creator_id；调用8181批量接口，确认后才保存，失败保留未关注，ignored尾项由页面继续；见 [批量确认](../../docs/client-batch-follow.md) |
| `DELETE /api/follows/{kind}/{id}` | 仅取消本地关注，不停服务器采集 |
| `POST /api/follows/{kind}/{id}/refresh` | 核对公共状态，读取并保存最近资料/版本/指标 |
| `POST /api/follows/{kind}/{id}/submit` | 核对并按需提交已保存目标到8181，返回确认或阶段失败 |
| `GET /api/library/{kind}/{id}?days=30&page=1&seq=1` | 读取公开详情、7/30/90/all趋势、版本页与快照；附带个人关注/来源和匹配的30日离线缓存状态，已本地关注时按既有规则核对并按需补申请 |
| `GET /api/current/{kind}/{id}?refresh=1` | 平台当前资料；失败后才读服务器保存资料，仍失败保留缓存，不申请任务；refresh不绕过失败退避 |
| `GET /api/current/{kind}/{id}/cache` | 零网络读当前资料缓存及本地关注；可先于其他分支展示 |
| `GET /api/history/{kind}/{id}?days=30` | 服务器记录、真实跟踪与7/30/90/all曲线；失败仅回退匹配来源/范围缓存 |
| `GET /api/history/{kind}/{id}/versions?before=序号` | 按需十条版本续页，无总数 |
| `GET /api/history/{kind}/{id}/snapshot?seq=序号` | 按需指定版本，不夹带完整详情 |

扫描后台执行，网页关闭不取消；关注刷新/提交的本地等待绑定请求，但服务器已接收的有效资料可继续独立有界保存，超时后先核对状态。关注库保留 `last_stage/last_outcome`，核对65秒、刷新90秒，本地 HTTP 写入95秒、网页相关等待100秒；待提交申请由后台退避处理。完整行为见 [分阶段申请设计](../../docs/request-stages.md)、[本地关注实现](../../docs/client-library.md)，原扫描协议见 [发现说明](../../docs/client-discovery.md#本地-api-与会话)。
