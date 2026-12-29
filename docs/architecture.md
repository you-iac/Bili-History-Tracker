# 服务端查询模块

作者详情的数据来源已拆分，见 [数据来源与服务器回退设计](client-detail-data-sources.md) 和 [实施任务](../PLANs/2026-11-19-client-detail-data-sources.md)：Agent 读取平台当前资料，服务器用两次SQL提供记录、跟踪与曲线；平台失败时再用一次SQL读取服务器最后保存资料。作者历史版本/快照/比较按需加载；独立视频详情和旧协议仍沿用原链路。真实平台及VM验收待完成。

公共JSON业务应答和Agent核对见 [协议](public-response.md) 与 [实施计划](../PLANs/archive/2026-11-17-public-json-response.md)。实现位于现有publicapi、remote、library和详情模块，不变更数据库结构。

跟踪申请的阶段预算、错误原因、部分提交及 Agent 等待链见 [分阶段申请设计](request-stages.md)；实现入口为 [RequestTarget](../backend/internal/tracker/request.go)、[阶段策略](../backend/internal/tracker/request_policy.go) 和 [公共申请应答](../backend/internal/publicapi/targets.go)，回归见 [tracker 阶段测试](../backend/internal/tracker/request_stages_test.go) 与 [publicapi 阶段测试](../backend/internal/publicapi/request_stages_test.go)。

当前实现一次性视频元数据查询、UP 主资料查询、SQLite 持久化、8182 观察台和循环调度。成功观测按 [数据库设计](database.md) 的五表写入当前索引与内容版本表；查询失败只记日志，不修改已有内容。尚未实现完整投稿列表发现（B站列表接口需要登录态，当前只用公开合集发现）、可访问性状态机、事件日志和 Agent 同步，不能视为完整实现 FR-005、FR-006、FR-008 或 FR-009。

数据库由 0001 迁移建表；0002 曾增加 `snapshot_version`，0003 删除该列，过滤规则版本改为仅由适配器代码管理；0004 为 `tracking_targets` 增加最近采集状态并回填旧目标；0005 为 `videos` 接入评论数当前值与日采样，并保存半小时采集统计（含成功目标耗时）和视频积压摘要。当前 `PRAGMA user_version = 5`；调度配置不属于内容设计，迁移不裁剪已有 payload，也不新增历史内容版本。

<a id="module-navigation"></a>

## 模块导航与维护约定

本地“新投稿”支持从本地关注 UP 发现近期视频、共用后台调度、JSON 文件配置及同库进度，见 [当前范围与完整设计](client-new-uploads.md) 和 [实施计划](../PLANs/2026-12-06-client-new-uploads.md)。入口为 [后台调度](../client/agent/internal/library/background.go)、[投稿获取](../client/agent/internal/library/uploads.go)、[SQL 视频列表](../client/agent/internal/library/uploads_catalog.go)、[UP 分组](../client/agent/internal/library/uploads_creators.go)、[HTTP API](../client/agent/internal/httpapi/uploads.go) 与 [页面](../client/frontend/new-uploads.js)；分组展开复用 [库的横排资料与图片组件](../client/frontend/cards.js)。验证见 [库与配置](../client/agent/internal/library/uploads_test.go)、[分组 SQL](../client/agent/internal/library/uploads_creators_test.go)、[展开交互](../client/frontend/new-uploads.test.mjs)、[HTTP](../client/agent/internal/httpapi/uploads_test.go) 和 [浏览器](../client/agent/internal/httpapi/uploads_browser_test.go)。自定义名单、其他库和 AI 接入仍待后续实现。

公开只读详情使用 [details.go](../backend/internal/publicview/details.go) 的 `ServeDetail` 和 [detail.mjs](../backend/internal/publicview/assets/detail.mjs)，复用 [Agent纯展示资源](../client/frontend/assets.go) 的 `ReadOnlyFiles`，数据仍走既有 storage 只读接口。路由、资源依赖和导航性能证据见 [详情设计](public-details.md)，回归见 [外壳与共享资源](../backend/internal/publicview/details_test.go)、[只读请求](../backend/internal/publicview/detail_test.mjs)。

公开只读详情使用 [details.go](../backend/internal/publicview/details.go) 的 `ServeDetail` 和 [detail.mjs](../backend/internal/publicview/assets/detail.mjs)，复用 [Agent纯展示资源](../client/frontend/assets.go) 的 `ReadOnlyFiles`，数据仍走既有 storage 只读接口。路由、资源依赖和导航性能证据见 [详情设计](public-details.md)，回归见 [外壳与共享资源](../backend/internal/publicview/details_test.go)、[只读请求](../backend/internal/publicview/detail_test.mjs)。

8181 根路径现在由独立 `publicview` 提供公开只读总览；页面只接受 storage 读取接口，后台仍由 admin 管理。入口协商、数据口径与缓存边界见 [公开总览](public-overview.md)。

公开页的局部读取和模板在 [sections.go](../backend/internal/publicview/sections.go) 的 `ServeSection/sectionQuery` 与 [三个子模板](../backend/internal/publicview/templates/creators.html)，[navigation.js](../backend/internal/publicview/assets/navigation.js) 负责参数合并、独立请求、历史和错误恢复。回归见 [独立读取及缓存](../backend/internal/publicview/sections_test.go)、[导航协议](../backend/internal/publicview/navigation_test.cjs)。入口和写入边界沿用 publicapi，不引入 admin 依赖。

下表链接均相对于本文件所在的 `docs/` 目录，可在支持本地 Markdown 链接的查看器中打开对应代码。代码文件的模块注释反向注明本文档位置，文档路径以仓库根目录为基准。

| 模块或独立职责 | 功能与边界 | 实现入口与关键符号 | 相关测试 |
|---|---|---|---|
| 详情数据来源与回退 | Agent平台当前资料与服务器历史独立；基础2次SQL，平台失败回退额外1次，历史按需 | [平台适配](../client/agent/internal/bilibili/metadata.go) 的 `Current`、[Agent编排](../client/agent/internal/library/detail_sources.go) 的 `Current/History`、[公共接口](../backend/internal/publicapi/detail_sources.go)、[精确存储](../backend/internal/storage/detail_sources.go)、[前端独立读取](../client/frontend/detail-sources.mjs)；见 [设计](client-detail-data-sources.md) | [SQL计数与索引](../backend/internal/storage/detail_sources_test.go)、[回退缓存](../client/agent/internal/library/detail_sources_test.go)、[真实Agent浏览器桩联调](../client/agent/internal/httpapi/detail_browser_test.go)、[本机对照](performance-detail-optimization-2026-11-19.md) |
| 性能诊断 | 默认关闭的独立回环 pprof 入口，按需 CPU/内存/阻塞/锁/trace 采样，不挂载到业务端口 | [profiling.go](../backend/cmd/server/profiling.go) 的 `profilingOptions/newProfilingServer`；使用与火焰图见 [性能诊断](performance-profiling.md) | [配置、采样数据与路由隔离](../backend/cmd/server/profiling_test.go) |
| Agent 视角吞吐压测 | 默认按 ID 读取详情，支持类型筛选和固定目标；保留混合读取、独立 HTTP 基线与申请诊断，区分业务成功、限流和收尾 | [load_test.py](../scripts/perf/load_test.py) 的 `run_load/run_operation`，见 [测量口径与用法](../scripts/perf/README.md) | [协议、统计、详情目标隔离与 HTTP 连接复用回归](../scripts/perf/test_load_test.py) |
| 上游配额测量与调度模拟 | 以只读导出的目标池做30秒分档匿名视频查询，受限即停且仅稀疏观察恢复；离线模型对照固定配额和临时周期降级，不修改生产调度 | [bilibili_probe.go](../scripts/perf/bilibili_probe.go) 的 `measure/query/recoverLowRate`、[scheduler_simulation.cjs](../scripts/perf/scheduler_simulation.cjs) 的 `simulate/transitionOnLimit`，见 [口径与用法](../scripts/perf/README.md#b站上游有界测量) | [业务身份、限流停发、冷却解析与收尾边界回归](../scripts/perf/bilibili_probe_test.go)；[设计及副本诊断](../PLANs/2026-12-01-server-scheduler-backlog.md) |
| 服务启动 | 组装数据源和查询服务、读取配置、管理 HTTP 服务生命周期；公共入口默认监听所有 IPv4 网卡，管理入口默认本机 | [main.go](../backend/cmd/server/main.go) 的 `main/listenAddresses` | [main_test.go](../backend/cmd/server/main_test.go)（监听配置与限额）、[shutdown_linux_test.go](../backend/cmd/server/shutdown_linux_test.go)（Linux 空闲服务信号入口）；启动与查询见本文命令 |
| 通用查询层 | 定义统一数据与错误，按平台和能力分发；平台格式校验交给适配器 | [source.go](../backend/internal/source/source.go) 的 `Provider`、`CreatorProvider`、`Service` | [source_test.go](../backend/internal/source/source_test.go) |
| 实时查询内核 | 保留原实时平台查询，由publicapi统一挂载与限流 | [handler.go](../backend/internal/httpapi/handler.go) 的 `Querier`、`New` | [handler_test.go](../backend/internal/httpapi/handler_test.go) |
| B站 Provider 与视频查询 | 初始化客户端、校验 BV、转换视频元数据和业务错误 | [bilibili.go](../backend/internal/provider/bilibili/bilibili.go) 的 `Provider`、`GetVideo` | [bilibili_test.go](../backend/internal/provider/bilibili/bilibili_test.go) |
| B站视频快照 | 仅移除顶层 `ugc_season`，保留分 P、未知字段与大整数；过滤版本只在模块代码中选择 | [snapshot.go](../backend/internal/provider/bilibili/snapshot.go) 的 `videoSnapshot`、`videoSnapshotVersion`、`videoSnapshotV1` | [snapshot_test.go](../backend/internal/provider/bilibili/snapshot_test.go) |
| B站 UP 主资料查询 | 校验 UID、查询并归一化资料；不获取投稿列表 | [creator.go](../backend/internal/provider/bilibili/creator.go) 的 `GetCreator` | [creator_test.go](../backend/internal/provider/bilibili/creator_test.go) |
| B站共用请求处理 | 发送上游请求，检查 HTTP 和业务状态、响应大小及 JSON；返回原始 data 和解析结果 | [http.go](../backend/internal/provider/bilibili/http.go) 的 `get` | 由 [视频测试](../backend/internal/provider/bilibili/bilibili_test.go) 和 [资料测试](../backend/internal/provider/bilibili/creator_test.go) 覆盖 |
| B站作者视频发现 | 适配器内部续页遍历公开目录与成员，扁平化为视频；不发送 Cookie，分类有限重试 | [list_page.go](../backend/internal/provider/bilibili/list_page.go) 的 `GetCreatorVideoPage`、`listGet` | [list_page_test.go](../backend/internal/provider/bilibili/list_page_test.go) |
| 作者视频融合与导入任务 | 融合本地和平台视频、过滤已关注、统一续页；显式选择或跨页添加全部，保留失败并可恢复 | [service.go](../backend/internal/discovery/service.go) 的 `Service`、[jobs.go](../backend/internal/discovery/jobs.go) 的 `Start`、`Retry`、[模块说明](../backend/internal/discovery/README.md) | [service_test.go](../backend/internal/discovery/service_test.go)、[HTTP 测试](../backend/internal/admin/discovery_test.go) |
| 作者视频本地查询 | 按视频 ID 稳定续页与批量状态，记录和关注独立 | [creator_videos.go](../backend/internal/storage/creator_videos.go) 的 `CreatorVideos`、`VideoStates` | [creator_videos_test.go](../backend/internal/storage/creator_videos_test.go) |
| 持久化 | 打开 SQLite、执行迁移、计算内容指纹、保存适配器快照、读写调度目标与采集历史 | [db.go](../backend/internal/storage/db.go)、[fingerprint.go](../backend/internal/storage/fingerprint.go)、[repo.go](../backend/internal/storage/repo.go)、[collection.go](../backend/internal/storage/collection.go)、[迁移目录](../backend/internal/storage/migrations) | [storage_test.go](../backend/internal/storage/storage_test.go)、[migration_test.go](../backend/internal/storage/migration_test.go)、[collection_test.go](../backend/internal/storage/collection_test.go) |
| 查询与调度 | 执行目标查询、经作者归属验证的显式视频导入、日志、到期调度及容量统计 | [tracker.go](../backend/internal/tracker/tracker.go)、[ingest.go](../backend/internal/tracker/ingest.go)、[scheduler.go](../backend/internal/tracker/scheduler.go)、[log.go](../backend/internal/tracker/log.go)、[collection.go](../backend/internal/tracker/collection.go) | [tracker_test.go](../backend/internal/tracker/tracker_test.go)、[ingest_test.go](../backend/internal/tracker/ingest_test.go)、[collection_test.go](../backend/internal/tracker/collection_test.go) |
| 采集配额控制 | 自动/手动配额、固定追赶截止时间、共享 HTTP 预算与冷却 | [quota.go](../backend/internal/tracker/quota.go)、[存储](../backend/internal/storage/scheduler.go)、[后台入口](../backend/internal/admin/scheduler.go)，见[控制说明](scheduler-control.md) | [控制与执行验证](../backend/internal/tracker/quota_test.go)、[迁移验证](../backend/internal/storage/scheduler_test.go)、[后台验证](../backend/internal/admin/scheduler_test.go)、[HTTP 入口验证](../backend/internal/provider/bilibili/control_test.go) |
| 观察台（本地后台） | 8182 信息看板、对象详情、关注管理、作者视频选择和采集统计；常规页面读本地，发现只读，显式导入才采集 | [pages.go](../backend/internal/admin/pages.go)、[views.go](../backend/internal/admin/views.go)、[server.go](../backend/internal/admin/server.go)、[collection.go](../backend/internal/admin/collection.go)、[templates](../backend/internal/admin/templates)、[assets](../backend/internal/admin/assets) | [pages_test.go](../backend/internal/admin/pages_test.go)、[collection_test.go](../backend/internal/admin/collection_test.go)、[chart_test.cjs](../backend/internal/admin/chart_test.cjs) |
| 看板查询 | 概览统计、内容库分页、日指标、版本动态与快照读取；只读本地，异常过滤参与计数与分页 | [dashboard.go](../backend/internal/storage/dashboard.go) 的 `Catalog`、`Summary`、`Metrics`、`Versions`、`CollectionSeries`、`ReadSnapshot` | [dashboard_test.go](../backend/internal/storage/dashboard_test.go)、[公开异常分类](../backend/internal/storage/public_overview_test.go) |
| 公开只读总览 | 独立单页、公开投影、有界缓存和静态资源；只依赖 storage 读取，不导入 admin 或写入能力 | [server.go](../backend/internal/publicview/server.go) 的 `Reader/New/ServeHTTP`、[data.go](../backend/internal/publicview/data.go)、[模板](../backend/internal/publicview/templates/overview.html)、[模块说明](../backend/internal/publicview/README.md) | [投影与缓存](../backend/internal/publicview/server_test.go)、[图表](../backend/internal/publicview/chart_test.cjs)、[HTTP 兼容及副作用](../backend/internal/publicapi/page_test.go) |
| 单目标详情查询 | 按目标限定资料和指标窗口；公共详情复用一次摘要并重新确认任务状态，见 [性能与列表分析](detail-query-performance.md) | [content.go](../backend/internal/storage/content.go) 的 `Content`、[response.go](../backend/internal/publicapi/response.go) 的 `targetStatusWithContent` | [字段与窗口](../backend/internal/storage/content_test.go)、[请求内复用](../backend/internal/publicapi/detail_query_test.go)、[基准与执行计划](../backend/internal/storage/content_benchmark_test.go) |
| 本地当前资料与批量历史 | 当前资料本地查询；服务器提供指定ID的变化、版本与失败兜底；UP汇总只用本地关注，见 [职责与协议](local-first-metadata.md) | [本地适配器](../client/agent/internal/bilibili/metadata.go) 的 `Current`、[组合服务](../client/agent/internal/library/current.go)、[本地汇总](../client/agent/internal/library/local_stats.go)、[历史存储](../backend/internal/storage/client_history.go)、[轻量目录](../backend/internal/storage/catalog_identity.go)、[公共路由](../backend/internal/publicapi/client_history.go) | [本地回归](../client/agent/internal/library/current_test.go)、[存储回归](../backend/internal/storage/client_history_test.go)、[目录回归](../backend/internal/storage/catalog_identity_test.go)、[接口回归](../backend/internal/publicapi/client_history_test.go) |
| 客户端共享运行 | 控制台与桌面复用扫描、本地关注和远程接入，只监听回环；取消、请求登记、后台等待和目录释放统一收尾 | [runtime.go](../client/agent/internal/app/runtime.go) 的 `Start/Shutdown`、[控制台](../client/agent/cmd/agent/main.go)、[Agent说明](../client/agent/README.md) | [运行与退出测试](../client/agent/internal/app/runtime_test.go)、[关注接入验证](client-library.md#验证) |
| Windows桌面与发行 | 原生托盘、固定单实例事件、用户目录和诊断，不接管平台业务或公开服务器API | [桌面入口](../client/agent/cmd/client/main_windows.go)、[desktop](../client/agent/internal/desktop/doc.go)、[托盘](../client/agent/internal/desktop/tray_windows.go)、[实例](../client/agent/internal/desktop/instance_windows.go)、[打包](../client/build-windows.ps1)、[资源生成](../client/agent/tools/resources/main.go)；见 [Windows托盘](client-windows-tray.md) | [托盘消息](../client/agent/internal/desktop/tray_windows_test.go)、[实例](../client/agent/internal/desktop/instance_windows_test.go)、[参数日志](../client/agent/internal/desktop/options_test.go)、[资源](../client/agent/tools/resources/main_test.go) |
| 浏览器界面 | 本地关注、远程资料、Cookie/扫描/导出，同源无外部依赖 | [assets.go](../client/frontend/assets.go)、[app.js](../client/frontend/app.js)、[library.js](../client/frontend/library.js) | [view.test.mjs](../client/frontend/view.test.mjs)、[接入验证](client-library.md#验证) |
| 本地观看历史 | 增量同步（新增少即停止）、按 `bvid + viewed_at` 保留多次观看并聚合展示；进入页先读缓存再自动同步；历史不上传服务器 | [history.js](../client/frontend/history.js) 的 `initHistory`、[同步/聚合/互动查询](../client/agent/internal/scanner/history.go)、[HTTP组合](../client/agent/internal/httpapi/history.go)，见 [交互与边界](client-catalog.md#观看历史) | [前端交互](../client/frontend/history.test.mjs)、[HTTP关注状态](../client/agent/internal/httpapi/history_test.go)、[同步/去重/分页](../client/agent/internal/scanner/history_test.go) |
| 互动自动关注 | 按来源（点赞/投币/收藏）发现最近 30 天有互动且未关注的视频，复用 `Follow`/`Submit` 自动关注并推送；后台循环可配置频率/上限，TTL 重查与失败退避；互动数据只存本地 | [interactions.go](../client/agent/internal/library/interactions.go) 的 `RunInteractions`、`InteractionConfig`、[HTTP设置](../client/agent/internal/httpapi/interactions.go)、[设置页](../client/frontend/library.js) 的 `settings`，见 [互动自动关注](client-catalog.md#互动自动关注) | [互动查询/退避](../client/agent/internal/scanner/history_test.go)、[HTTP设置](../client/agent/internal/httpapi/interactions_test.go) |
| 卡片、独立详情与趋势 | 三档内容密度、左右详情、UTC真实采样、版本对比、UP 详情内投稿关注、逐条下载与本地回放入口 | [cards.js](../client/frontend/cards.js)、[detail.js](../client/frontend/detail.js)、[creator-videos.js](../client/frontend/creator-videos.js)、[downloads.js](../client/frontend/downloads.js) 的 `quickDownload`、[browse.go](../client/agent/internal/download/browse.go) 的 `DownloadedVideos`、[trend.mjs](../client/frontend/trend.mjs)、[catalog.css](../client/frontend/catalog.css)，见 [目录与指标口径](client-catalog.md) | [投稿卡片交互](../client/frontend/creator-videos.test.mjs)、[趋势测试](../client/frontend/trend.test.mjs)、[路由/日期测试](../client/frontend/view.test.mjs)、[HTTP目录测试](../client/agent/internal/httpapi/catalog_test.go) |
| 自动打开与图片地址 | 默认浏览器启动后自动会话；图片URL按版本缓存、可见懒加载并直连白名单CDN，不改后端 | [startup.go](../client/agent/cmd/agent/startup.go)、[Windows](../client/agent/internal/browser/browser_windows.go)/[其他系统](../client/agent/internal/browser/browser_other.go)、[images.go](../client/agent/internal/library/images.go)、[image.go](../client/agent/internal/remote/image.go)、[images.js](../client/frontend/images.js)，见 [启动与图片](client-launch-media.md) | [启动测试](../client/agent/cmd/agent/startup_test.go)、[缓存测试](../client/agent/internal/library/images_test.go)、[HTTP测试](../client/agent/internal/httpapi/images_test.go)、[地址测试](../client/frontend/images.test.mjs) |
| 客户端本地 API | 会话、Host/Origin/CSRF、扫描、关注、远程、UP视频、历史与互动等本地API；固定模块MIME | [server.go](../client/agent/internal/httpapi/server.go)、[library.go](../client/agent/internal/httpapi/library.go) | [server_test.go](../client/agent/internal/httpapi/server_test.go)、[catalog_test.go](../client/agent/internal/httpapi/catalog_test.go) |
| 本地平台适配器 | Cookie 登录验证、WBI 签名、全部可见投稿分页，无 120 条截断或合集回退 | [client.go](../client/agent/internal/bilibili/client.go) 的 `Login`、`Videos`、[wbi.go](../client/agent/internal/bilibili/wbi.go) | [client_test.go](../client/agent/internal/bilibili/client_test.go) |
| 本地扫描任务 | 后台逐页去重、完整性判断、取消与恢复，网页关闭不取消任务 | [service.go](../client/agent/internal/scanner/service.go) 的 `Service`、`Start`、`Close` | [service_test.go](../client/agent/internal/scanner/service_test.go) |
| 客户端持久化 | Cookie保护、扫描/历史原子写入、关注 SQLite 连接与快照；运行实例独占启动与迁移目录 | [store.go](../client/agent/internal/localstate/store.go) 的 `Open/Close`、[Windows目录锁](../client/agent/internal/localstate/lease_windows.go)、[Unix目录锁](../client/agent/internal/localstate/lease_unix.go)、[protect_windows.go](../client/agent/internal/localstate/protect_windows.go) | [store_test.go](../client/agent/internal/localstate/store_test.go)、[跨进程占用与历史迁移](../client/agent/internal/localstate/lease_test.go)、[关注测试](../client/agent/internal/library/service_test.go) |
| 客户端 SQLite 存储 | 关注核心、详情和公共缓存分表；单项事务、列表投影、旧 JSON 导入、独立版本和目录快照；见 [存储设计](client-sqlite-library.md) | [persistence.go](../client/agent/internal/library/persistence.go)、[catalog_sqlite.go](../client/agent/internal/library/catalog_sqlite.go)、[连接与快照](../client/agent/internal/localstate/sqlite.go) | [迁移与事务](../client/agent/internal/library/persistence_test.go)、[语义兼容](../client/agent/internal/library/sqlite_compat_test.go)、[容量验证](../client/agent/internal/library/capacity_test.go) |
| 本地关注库 | 本地库/公开搜索、总览缓存、自动提交与失败保留、互动自动关注、分页前排序和扫描来源持久化，取消不全局停采 | [service.go](../client/agent/internal/library/service.go)、[catalog.go](../client/agent/internal/library/catalog.go)、[summaries.go](../client/agent/internal/library/summaries.go)，[接入说明](client-library.md) | [service_test.go](../client/agent/internal/library/service_test.go)、[catalog_test.go](../client/agent/internal/library/catalog_test.go)、[summaries_test.go](../client/agent/internal/library/summaries_test.go) |
| 个人库与按需搜索 | 个人库只筛本地关注；添加框非空条件查询共享记录，不请求平台补齐 | [follow-search.js](../client/frontend/follow-search.js)、[library.go](../client/agent/internal/httpapi/library.go) | [浏览器事件](../client/frontend/follow-search.test.mjs)、[本地 HTTP](../client/agent/internal/httpapi/catalog_test.go) |
| 工作台与后台队列 | 侧栏白名单路由、既有库接口聚合总览/公开搜索、待提交退避，目录迁移受会话保护 | [navigation.js](../client/frontend/navigation.js)、[pending.go](../client/agent/internal/library/pending.go)、[directory.go](../client/agent/internal/localstate/directory.go)，见 [工作台说明](client-workspace.md) | [队列测试](../client/agent/internal/library/workspace_test.go)、[目录测试](../client/agent/internal/localstate/directory_test.go)、[设置测试](../client/agent/internal/httpapi/settings_test.go) |
| Agent远程客户端 | JSON业务码、新旧应答解析、共享节流与限流冷却，无Cookie转发 | [client.go](../client/agent/internal/remote/client.go)，见 [协议](public-response.md) | [client_test.go](../client/agent/internal/remote/client_test.go)、[业务失败](../client/agent/internal/remote/response_test.go) |
| 关注本页批量确认 | 每批最多10个，复用服务器批量协议，确认后一次保存；失败保留未关注，ignored续传，见 [设计](client-batch-follow.md) | [本地入口](../client/agent/internal/httpapi/batch.go)、[确认后落盘](../client/agent/internal/library/batch.go) 的 `FollowBatch`、[远端批量](../client/agent/internal/remote/batch.go) 的 `SubmitBatch`、[页面](../client/frontend/creator-videos.js) | [HTTP与持久化](../client/agent/internal/httpapi/batch_test.go)、[并发与失败](../client/agent/internal/library/batch_test.go)、[协议校验](../client/agent/internal/remote/batch_test.go)、[页面交互](../client/frontend/creator-videos.test.mjs) |
| 关注状态核对 | 浏览与后台精确核对、缺失补申请、暂停保留、六次失败转人工、代际和身份隔离 | [reconciliation.go](../client/agent/internal/library/reconciliation.go) 的 `Reconcile`、[pending.go](../client/agent/internal/library/pending.go)，见 [协议](public-response.md) | [reconciliation_test.go](../client/agent/internal/library/reconciliation_test.go) |
| 8181公共入口 | JSON库/详情/指标/状态、有界单项及批量申请；统一滚动RPS与在途限制，保留实时查询 | [server.go](../backend/internal/publicapi/server.go)、[read.go](../backend/internal/publicapi/read.go)、[targets.go](../backend/internal/publicapi/targets.go)、[limit.go](../backend/internal/publicapi/limit.go)，[response.go](../backend/internal/publicapi/response.go)、[legacy.go](../backend/internal/publicapi/legacy.go)，见[协议](public-response.md) | [业务应答](../backend/internal/publicapi/response_test.go)、[路由](../backend/internal/publicapi/routes_test.go)、[读取](../backend/internal/publicapi/read_test.go)、[截断](../backend/internal/publicapi/targets_test.go)、[限流](../backend/internal/publicapi/limit_test.go) |
| 显式申请阶段与收尾 | 独立阶段预算、有效资料有界保存、错误原因与最终结果确认；停机等待在途工作 | [request.go](../backend/internal/tracker/request.go) 的 `RequestTarget`、[request_policy.go](../backend/internal/tracker/request_policy.go) 的 `RequestBudgets/RequestError`、[tracker.go](../backend/internal/tracker/tracker.go) 的 `Stop/Wait`；见 [阶段设计](request-stages.md) | [阶段与事务回归](../backend/internal/tracker/request_stages_test.go)、[阶段应答回归](../backend/internal/publicapi/request_stages_test.go)、[Agent结果核对](../client/agent/internal/library/request_stages_test.go) |
| 公共准入（规划） | 完整准入、总预算及公共搜索增强 | [目标设计](client-server-architecture.md) | 见该文验收，当前尚未全部实现 |
| 通用任务队列 | 进程内有界投递，首期只接收下载 | [Queue 与 NewMemory](../client/agent/internal/taskqueue/queue.go)、[受理与投影](../client/agent/internal/download/intake.go)、[解析与接管](../client/agent/internal/download/consumer.go)、[生命周期](../client/agent/internal/app/runtime.go) | [队列契约](../client/agent/internal/taskqueue/queue_test.go)、[交接与重启](../client/agent/internal/download/intake_test.go)、[设计](client-download-intake.md) |
| 媒体工具进程 | 管理下载器和合并进程的启动、取消与退出等待 | [传输入口](../client/agent/internal/download/transfer.go) 的 `transfer`、[Unix 进程组](../client/agent/internal/download/command_unix.go)、[Windows 作业对象](../client/agent/internal/download/command_windows.go)、[其他平台](../client/agent/internal/download/command_other.go) | [Unix 取消与进度失败](../client/agent/internal/download/media_unix_test.go)、[Windows 取消与隐藏窗口](../client/agent/internal/download/media_windows_test.go) |
| 下载队列与本地视频库 | Agent 管理独立的任务库，每个 BV 目录可迁移、只读回放并按需增量更新 | [下载设计](client-local-download.md)、[队列 Run](../client/agent/internal/download/queue.go)、[配置](../client/agent/internal/download/settings.go)、[媒体](../client/agent/internal/download/media.go)、[传输与诊断](../client/agent/internal/download/transfer.go)、[评论筛选和回复](../client/agent/internal/download/comments.go)、[分页校验与重试](../client/agent/internal/download/comment_pages.go) 的 `retryCommentPage`、[弹幕与进度](../client/agent/internal/download/fetch.go)、[内容](../client/agent/internal/download/content.go)、[Routes](../client/agent/internal/download/http.go)、[下载页](../client/frontend/downloads.js)、[本地查询](../client/agent/internal/download/browse.go)、[本地视频](../client/frontend/local-videos.js)、[播放器](../client/frontend/local-player.js) | [队列回放](../client/agent/internal/download/queue_test.go)、[媒体重试](../client/agent/internal/download/media_test.go)、[空结果](../client/agent/internal/download/outcome_test.go)、[热门与迁移](../client/agent/internal/download/settings_test.go)、[评论范围与中断](../client/agent/internal/download/comments_test.go)、[一键下载](../client/frontend/downloads.test.mjs)、[卡片与楼中楼](../client/agent/internal/download/browse_test.go)、[回放路由](../client/frontend/local-videos.test.mjs)、[验收](../PLANs/2026-12-11-本地下载.md#验收) |
| 投稿文件和字幕 | 按 cid 固定标题文件名，按来源与语言保存字幕并提供本地时间轴 | [文件名与旧档案整理](../client/agent/internal/download/filenames.go)、[平台清单与字幕正文](../client/agent/internal/bilibili/download.go)、[字幕筛选](../client/agent/internal/download/subtitles.go)、[字幕存取](../client/agent/internal/download/subtitle_store.go)、[SQLite 查询视图](../client/agent/internal/download/readable.go) | [命名、字幕及视图回归](../client/agent/internal/download/subtitles_test.go) |
| 本机媒体工具 | 确定视频目录与工具位置。Windows 后台下载和校验不打开终端 | [Windows](../client/agent/internal/download/videos_windows.go) 和 [其他平台](../client/agent/internal/download/videos_other.go) 的 `mediaCommand`、[下载与校验命令](../client/agent/internal/download/transfer.go) | [Windows 窗口检查](../client/agent/internal/download/media_windows_test.go)、[进度、诊断与取消](../client/agent/internal/download/media_test.go) |
| Qt桌面客户端（规划） | 未来以C++ + Qt重构客户端，应用内整合界面与业务，保持现有功能与数据迁移 | [技术路线](../client/README.md#未来技术路线c--qt)、[实施计划](../PLANs/2026-11-15-qt-client.md)；尚无Qt实现入口 | 计划中的功能对等、迁移、生命周期和安装验收；实现后补测试入口 |
| 用户档案与数据管理（规划） | 本地管理、导入导出和备份恢复；未来直连用户自选云盘自动备份，公共服务器不托管私人数据 | [数据管理设计](client-data-management.md)，尚无实现入口；现有 [localstate](../client/agent/internal/localstate/store.go) 已保存状态并可迁移目录，完整档案与备份未实现 | 同文档“实施顺序与验收”，实现后补测试入口 |

注释与技术文档分工：包注释和文件头说明模块职责、边界及文档位置；接口、关键方法和复杂逻辑附近解释输入约束、错误语义及设计原因；本文负责模块关系、执行链路、API、字段映射及扩展方式。普通赋值和显而易见的调用不需要逐行注释。

各模块目录下的 `README.md` 以一张子模块协作图为主，说明内部文件如何协作，以及输入、输出和边界；模块地图见 [backend/internal/README.md](../backend/internal/README.md)。架构与协作图统一使用 `text` 代码块中的等宽字符框图，方框表示模块，箭头标明调用、组装或读写关系；查询结果沿调用链返回。

作者视频融合、关注过滤、统一分页、添加全部及单管理员口径见 [作者视频融合与按需关注设计](video-discovery.md)。通用接口与用户端只处理作者和视频，B站合集遍历封装在适配器内部；发现和导入会话只保存在当前进程，重启后需重新加载，成功采集的历史与关注保持持久化。

已实现的 [浏览器界面](../client/frontend/README.md) 与 [Agent](../client/agent/README.md) 统一在 `client/`，提供扫描及本地关注库，关注和缓存按记录事务保存于 `library.db`；通过8181公共入口提交目标和读取历史。浏览器与API同源，保留会话/来源/CSRF校验，Cookie不转发公共服务器。协议与验证见 [本地关注接入](client-library.md)，原扫描见 [客户端发现](client-discovery.md)。

已实现多人共用公共数据、各自 Agent 保存私人关注的基本接入：按标识读取公共资料与历史，提交目标经验证后加入跟踪，已有目标直接复用；本地取消不停止公共任务。8182只提供本机管理；8181已提供简单限流，不使用访问令牌，长期目标预算和完整公共准入仍待实现。本地下载、评论和弹幕的数据边界见 [协作设计](client-server-architecture.md)。

当前8181由`publicapi`分发公开只读总览、库/详情/版本JSON、精确状态与验证后跟踪申请，同时保留原实时查询API。动态页面及API共用滚动每秒次数和在途上限，公开页白名单内嵌资源独立缓存；根JSON兼容与别名见[公开总览](public-overview.md)。8182取消Agent协议，`/api/*`不再提供，管理页面内部请求改为`/manage/...`。批量只处理前N项、逐项应答且不排队尾部；未增加访问令牌或长期目标预算，见[公共接口](public-api.md)。

新增或移动模块、变更接口或职责时，同步更新上述导航及相关章节。定位实现优先使用文件链接和符号名，避免固定行号随着代码调整而失效。具体要求见 [AGENTS.md](../AGENTS.md)。

私人数据由用户自行管理，规划在 Agent 提供档案、导入导出、备份恢复和清理，再支持直接备份到用户自选存储；不要求公共服务器提供个人账户或中转数据。当前 Windows Cookie 保护与扫描导出不能视为完整可迁移档案，具体范围、凭据和多设备边界见 [本地数据管理](client-data-management.md)。本次只更新设计，未调整 `localstate` 等 Go 包职责。

## 模块边界

```text
+--------------------------+                 +--------------------------+
| admin :8182              |                 | publicapi :8181          |
| HTML / private UI actions|                 | routes / rate / batch    |
+--------------------------+                 +--------------------------+
             |                                            |
        read / command                       read / accept / live query
             |                                            |
             v                                            v
+--------------------------+                 +--------------------------+
| storage / tracker       | <--------------- | public read / targets    |
| history / sampling      |  read / accept   | httpapi: live query      |
+--------------------------+                 +--------------------------+
             |                                            |
        SQL read/write                              platform query
             v                                            v
+--------------------------+                 +--------------------------+
| SQLite                   |                 | source / provider        |
| bht.db                   |                 | Bilibili HTTPS endpoints |
+--------------------------+                 +--------------------------+
```

图中箭头表示运行时调用，查询结果沿原链路返回；tracker采集也经source/provider请求上游。包导入依赖方向由适配器指向通用契约。HTTP 层不导入 B站实现，只有启动入口负责组装具体 Provider。查询模块不依赖用户、订阅、数据库或 HTTP 服务，可直接通过 `Service.GetVideo(ctx, platform, id)` 或 `Service.GetCreator(ctx, platform, id)` 调用。

平台 ID、视频 ID 和作者 ID 均使用字符串。视频的唯一业务标识是 `(platform, id)`，不要把 B站 BV 或 UID 的格式限制放到通用类型中。

新增平台时：

1. 在 `internal/provider/<platform>` 实现 `source.Provider` 的 `Platform()` 和 `GetVideo()`。
2. 转换为 `source.Video`，将可识别的查询错误转换为 `source.Error`，保留上下文取消和超时错误。
3. 在 `cmd/server` 的 `source.NewService(...)` 中注册，无需修改 HTTP 路由。

`Service` 在构造时拒绝重复的平台，运行期间不修改注册表；Provider 需要支持并发调用。

## 启动时如何组装服务

入口为 [main.go](../backend/cmd/server/main.go)。执行 `go run ./cmd/server` 或运行已编译程序时，依次完成：

1. `bilibili.New()` 创建 B站 Provider，内部持有一个可复用的 `http.Client`，此时还不查询 B站。
2. `source.NewService(bilibili.New())` 创建查询服务，按 Provider 的 `Platform()` 返回值注册为 `providers["bilibili"]`。
3. 创建共享`storage`、`tracker`、调度器和`admin`后，`publicapi.New(store, trk, queries, "bilibili", limits)`创建公共入口，内部通过`httpapi.New(queries)`保留实时查询。
4. `http.Server` 使用该路由器作为 `Handler`，`ListenAndServe()` 开始监听并处理请求。

停机入口通过 `signal.NotifyContext` 接收 `os.Interrupt`（Linux 的 `SIGINT`，通常由 Ctrl+C 触发）和 `syscall.SIGTERM`，主 context 也作为业务及已启用诊断 HTTP 服务的 `BaseContext`。停止时 `Tracker.Stop` 关闭新工作登记并取消查询，已进入保存的显式申请继续短预算收尾；已启用的 HTTP 服务并行 `Shutdown`，共用45秒预算并记录错误，之后等待 tracker 已登记工作及调度 goroutine，再退出并关闭日志和数据库。`RunNow` 在启动 goroutine 前登记，避免停机漏等。发现服务目前仍只取消任务，分页后台工作的完整等待及真实 Linux 活跃任务信号验收继续见 [BACK-SHUTDOWN](../PLANs/2026-11-17-backend-api-freeze-review.md#back-shutdownlinux-sigterm-与后台退出链路不完整)；本次预算和收尾范围见 [分阶段申请设计](request-stages.md#停止接纳与收尾)。

对应的核心代码为：

```go
queries, err := source.NewService(bilibili.New())
// 实际代码在这里检查 err。
// store、trk由入口创建；此处省略其组装和错误处理。
publicHandler, err := publicapi.New(store, trk, queries, "bilibili", limits)
server := &http.Server{
    Addr:    addr,
    Handler: publicHandler.Handler(),
}
// 实际代码还配置了超时、信号处理和关闭逻辑。
err = server.ListenAndServe()
```

监听地址由 `main.go` 的 `listenAddresses` 读取环境变量 `BHT_ADDR` 决定，未设置或为空时为 `0.0.0.0:8181`，监听所有 IPv4 网卡。本机可通过 `127.0.0.1:8181` 访问，其他主机通过服务器实际 IP 的 8181 端口访问；`0.0.0.0` 是监听地址，不作为客户端目标地址。`BHT_ADMIN_ADDR` 默认仍为 `127.0.0.1:8182`，两个入口独立覆盖。

例如，在启动服务的 PowerShell 中设置：

```powershell
cd backend
$env:BHT_ADDR = "127.0.0.1:9090"
go run ./cmd/server
```

之后查询地址相应改成 `http://127.0.0.1:9090/...`。环境变量需要在启动前设置，修改后需要重启服务；修改此地址不会改变 B站的上游端点。

## 观察台与循环查询

调度器把实际完成的目标结果追加到内存统计。独立采样循环读取已到期的视频积压并将半小时摘要交给 [storage](../backend/internal/storage/collection.go)，由观察台的 [统计 API](../backend/internal/admin/collection.go) 提供给采集记录页。图表与字段口径见[采集调度统计](dashboard.md#采集调度统计)。

后台默认监听 `127.0.0.1:8182`，不设登录和权限，访问即进入。

| 页面或操作 | 路径 | 说明 |
|---|---|---|
| 信息总览 | `GET /` | 记录数量、近 7 日更新、问题、排行与累计趋势 |
| 视频库 / UP 主库 | `GET /videos`、`GET /creators` | 封面或头像、指标、状态、搜索、排序、分页 |
| 动态与提醒 | `GET /activity` | 版本变化（`seq > 1`）、采集异常、近期恢复 |
| 关注管理 | `GET /manage` | 添加、间隔、立即刷新、停止关注 |
| 采集记录 | `GET /logs` | 内存最近 500 条，重启时从日志文件末尾恢复 |
| 对象详情 | `GET /detail/{type}/{id}` | 指标趋势、自记录增量、版本时间线与字段对比、业务快照 |
| 趋势 JSON | `GET /api/metrics/{type}/{id}` | 7/30/90/全部，缺失日不补零 |
| 状态 JSON | `GET /api/targets/status` | 当前关注状态，不含上游请求 |
| 命令 | `POST /targets`、`/targets/run`、`/targets/delete`、`/targets/interval` | 异步执行；页面浏览本身不触发采集 |

常规内容与统计页面只读本地；作者的“可添加视频”会触发只读平台发现，列表结果不写入内容或关注。添加、刷新与视频导入才会采集并写入。页面口径见 [观察台](dashboard.md)，新增接口见 [作者视频设计](video-discovery.md#分页与状态契约)。

添加 UP 主只查询并关注作者资料，不自动关注视频。用户浏览统一作者视频列表时，`discovery` 融合本地记录和平台发现、去重并排除已关注项；B站适配器使用公开目录和成员接口，不附带 Cookie、不调用空间投稿列表。勾选提交或点击“一键添加全部”后，由后台任务继续枚举并复用 `tracker.IngestVideo` 校验作者、保存与关注。失败页只按适配器策略有限重试，最终不完整时保留成功结果并等待显式恢复。旧 `VideoLister` 保留兼容代码，新链路只使用 `CreatorVideoPager`。

服务入口从程序默认值初始化自动/手动配额控制。参数、运行状态和近期控制记录仅在进程内保留，重启恢复默认；不为配额增加数据库版本。窗口固定 30 秒、初始配额 20，默认每 300 秒计算周期总需求和积压追赶需求，每次最多增减 5；默认追赶截止时间为发现积压后的一个默认采集周期。调度器均匀启动最早到期目标，排除在途目标，使用两个执行槽；没有任务时至多每秒检查。真实上游 HTTP 请求共享独立预算和平台冷却，`BHT_API_RPS` 仍只限制公共入站。执行完成后使用数据库内有效周期推进 `next_run_at`，失败也推进，但停机取消、忙目标跳过和并发暂停/删除不被误记。参数、算法和故障边界见[采集配额控制](scheduler-control.md)。

```mermaid
flowchart TD
    T["等待预算及执行槽"] --> D["查询最早到期目标，排除在途"]
    D --> E{"有到期目标?"}
    E -->|否| T
    E -->|是| R["登记并复核目标，有限并发执行"]
    R --> M["按当前有效设置安排下次运行"]
    M --> T
```

若渲染器不支持 Mermaid，该流程为：等待任务预算和执行槽，逐个读取、登记、复核最早到期目标；完成后保护并发修改并安排下一次运行，再继续取任务；没有任务时短暂等待。控制决策周期独立于任务执行，模块协作框图见[采集配额控制](scheduler-control.md#模块协作与验证)。

| 环境变量 | 默认值 | 作用 |
|---|---|---|
| `BHT_ADDR` | `0.0.0.0:8181` | 对外查询 API 监听所有 IPv4 网卡 |
| `BHT_ADMIN_ADDR` | `127.0.0.1:8182` | 观察台监听地址 |
| `BHT_PPROF_ADDR` | 空，关闭 | 独立回环诊断入口；CPU/阻塞/锁采样步骤见 [性能诊断](performance-profiling.md) |
| `BHT_DB` | `data/bht.db` | SQLite 文件路径 |
| `BHT_QUERY_LOG` | 与数据库同目录的 `query.log` | 查询日志，JSON Lines |
| `BHT_BILI_COOKIE` | 空 | 可选，访问需要登录态的接口时使用 |

查询日志同时保留最近 500 条在内存中供后台展示；文件日志适合排查失败原因和将来回填状态。数据库和日志文件位于本地 `data/` 目录，已被 `.gitignore` 忽略。

## 从 curl 到响应的完整链路

在保持服务运行的同时，另开一个终端执行：

```powershell
curl.exe "http://127.0.0.1:8181/api/v1/platforms/bilibili/videos/BV17x411w7KC"
```

命令中直接填写 URL，不要把 Markdown 的 `[文字](链接)` 格式复制进命令。这里没有指定请求体或其他方法，curl 默认发起 GET 请求。

本次查询涉及两段网络通信：curl 向本项目服务发送 HTTP 请求，本项目服务再作为 HTTP 客户端向 B站发送 HTTPS 请求。`httpapi` 处理第一段，B站 Provider 处理第二段。

```text
┌────────────────────────────┐
│ curl                       │
│ GET videos/{id}            │
└────────────────────────────┘
               │
               │ HTTP 请求
               │
               ▼
┌────────────────────────────┐
│ httpapi / handler.go       │
│ 提取 platform 与 BV        │
└────────────────────────────┘
               │
               │ GetVideo
               │
               ▼
┌────────────────────────────┐                                  ┌────────────────────────────┐
│ source.Service             │  接口分发                        │ bilibili.GetVideo          │
│ 选择视频查询 Provider      │─────────────────────────────────►│ 校验 BV / 转换字段         │
└────────────────────────────┘                                  └────────────────────────────┘
                                                                               │
                                                                               │
                                                                               │
                                                                               ▼
                                                                ┌────────────────────────────┐
                                                                │ http.go / B站              │
               ┌────────────────────────────────────────────────│ GET view?bvid=...          │
               │                                                └────────────────────────────┘
               │
               │ 原路返回 / 编码 JSON
               │
               ▼
┌────────────────────────────┐
│ JSON 响应                  │
│ 返回 data 或 error.code    │
└────────────────────────────┘
```

成功路径的具体步骤如下：

1. curl 连接本机 `8181` 端口，将请求交给运行中的 Go HTTP 服务。
2. Go 标准库 `http.ServeMux` 匹配 GET 方法和路由模板，进入 `httpapi.New()` 中注册的处理函数。
3. 处理函数从路径中取出 `platform="bilibili"` 和 `id="BV17x411w7KC"`，创建带 12 秒超时的请求上下文。
4. `source.Service.GetVideo()` 用平台名查找已注册的 Provider，并把视频 ID 和上下文传给它。这个步骤不拼接 B站 URL，也不发起网络请求。
5. `bilibili.Provider.GetVideo()` 校验 BV 格式，构造 B站查询 URL，通过公共 `get()` 方法调用 `p.client.Do(req)` 发起上游请求。
6. Provider 检查上游 HTTP 状态、读取有大小上限的响应体，再检查 JSON 业务码 `code`。HTTP 200 和 `code=0` 是两项独立检查，不能只看 HTTP 状态就认定查询成功。
7. Provider 解析 B站字段，转换为通用的 `source.Video`，经过查询服务返回给 `httpapi`。
8. `httpapi` 把结果包装成 `{"data": ...}`，设置 HTTP 200、JSON 内容类型和 `Cache-Control: no-store`，通过 `json.NewEncoder(w).Encode(...)` 写回连接。
9. curl 接收响应并把 JSON 正文打印到终端。当前命令没有加 `-i`，所以不会同时打印 HTTP 响应头。

8181 查询 API 这条路径不读写本地数据库或缓存，每次请求都会重新执行上游查询，并在同一个请求内同步返回。后台跟踪和 SQLite 入库走独立的 `admin → tracker → storage` 路径。

## httpapi 与 B站 Provider 的职责

`httpapi` 是本项目对调用方提供 HTTP API 的入口。它通过 `Querier` 接口调用查询服务；该接口包含 `GetVideo` 和 `GetCreator`。Go 的接口采用隐式实现，`*source.Service` 具有匹配的方法，因此能够直接传给 `httpapi.New()`。

B站 Provider 的实现位于 `backend/internal/provider/bilibili` 包，具体类型为 `*bilibili.Provider`，负责适配 B站的数据获取方式。

| 模块 | 输入 | 负责的工作 | 输出 |
|---|---|---|---|
| `httpapi` | curl 等调用方的 HTTP 请求 | 匹配路由、提取参数、设置查询超时、映射错误和编码 JSON | 本项目 HTTP 响应 |
| `source.Service` | 平台名、视频 ID 或作者 ID、上下文 | 根据平台名选择数据源，并检查所需能力 | 通用 `source.Video`、`source.CreatorProfile` 或错误 |
| `bilibili.Provider` | BV 号或 UID、上下文 | 校验标识、请求 B站、解析响应、归一化字段 | 通用 `source.Video`、`source.CreatorProfile` 或错误 |

`httpapi` 不导入 B站包，不需要知道 B站接口路径、BV 校验规则或 B站业务码。B站 Provider 不处理本项目的 `ResponseWriter`，也不决定 curl 最终收到的 HTTP 状态码。启动入口负责把这些模块连接起来。

新增平台时，实现相同的 `source.Provider` 接口并在启动入口注册即可。注册表不会自动扫描目录；只创建新文件而不注册，不会使新平台生效。支持作者资料查询的平台还需实现可选的 `source.CreatorProvider` 接口；仅支持视频的平台可以继续注册，作者资料请求将返回 HTTP 501 和 `unsupported_operation`。现有通用 HTTP 路由均可复用。

## HTTP 接口

`GET /healthz` 仅检查进程可用，不请求上游。

`GET /api/v1/platforms/{platform}/videos/{id}` 当前支持 `platform=bilibili` 和完整 BV 号。请求不接受任意上游 URL。

`GET /api/v1/platforms/{platform}/creators/{id}` 当前支持 `platform=bilibili` 和 UP 主 UID。资料查询和视频查询是两条独立路由，不会自动查询投稿列表。

### 本项目 API 路由如何设置

路由在 [handler.go](../backend/internal/httpapi/handler.go) 的 `New()` 中注册：

```go
mux := http.NewServeMux()
mux.HandleFunc("GET /api/v1/platforms/{platform}/videos/{id}", func(w http.ResponseWriter, r *http.Request) {
    ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
    defer cancel()
    video, err := queries.GetVideo(ctx, r.PathValue("platform"), r.PathValue("id"))
    // 后续代码处理 err，或把 video 编码为 JSON 返回。
})
```

模板各部分的含义如下：

| 部分 | 含义 |
|---|---|
| `GET` | HTTP 方法；这段路由语法要求 Go 1.22 或更高版本 |
| `/api/v1` | 本项目约定的 API 前缀和版本号，属于路由中的固定文本 |
| `/platforms/{platform}` | 平台资源及平台名路径参数，本次值为 `bilibili` |
| `/videos/{id}` | 视频资源及视频 ID 路径参数，本次值为 `BV17x411w7KC` |

`r.PathValue(...)` 的参数名对应模板花括号中的名字。这是内存中的路由匹配，不要求磁盘上存在 `api/v1/platforms/...` 目录。`bilibili` 是参数值，具体使用哪个实现由查询服务的注册表决定。

Go 路由器也会将 HEAD 匹配到 GET 路由；其他未注册的方法返回 405，未匹配的路径返回 404。这两类响应由标准库路由器生成，当前不是本项目的 JSON 错误格式。

### 成功与错误响应

成功响应示例（示例内容为构造数据）：

```json
{
  "data": {
    "platform": "bilibili",
    "id": "BV17x411w7KC",
    "title": "示例标题",
    "description": "示例简介",
    "url": "https://www.bilibili.com/video/BV17x411w7KC",
    "cover_url": "https://example.com/cover.jpg",
    "creator": { "id": "12345", "name": "示例UP" },
    "published_at": "2023-11-14T22:13:20Z",
    "duration_seconds": 42,
    "observed_at": "2026-11-01T00:00:00Z",
    "source_url": "https://api.bilibili.com/x/web-interface/view?bvid=BV17x411w7KC"
  }
}
```

时间使用 UTC RFC3339。来源没有返回发布时间时，`published_at` 为 `null`，不会用首次查询时间代替。`observed_at` 是本次成功读取并解析结果的时间，不是内容修改或消失时间。

失败响应为 `{"error":{"code":"access_restricted"}}` 等，不透传上游响应正文或底层网络错误。

| HTTP 状态 | error.code | 含义 |
|---|---|---|
| 400 | invalid_input | 视频标识格式无效或上游明确拒绝参数 |
| 404 | unsupported_platform | 没有注册对应平台 |
| 501 | unsupported_operation | 平台已注册，但未实现当前查询能力 |
| 404 | not_found | 上游业务响应表示未找到，不表示已确认删除 |
| 502 | access_restricted | 上游拒绝访问或需要权限，包括 HTTP 412 |
| 503 | rate_limited | 上游限流，当前不能完成查询 |
| 502 | invalid_response | 缺少必要字段、视频 ID 不匹配、非法 JSON 或响应超过 2 MiB |
| 502 | upstream_failure | 网络错误、上游服务错误或未知业务错误 |
| 504 | upstream_failure | 上游查询超时 |
| 408 | upstream_failure | 请求上下文被取消（连接断开时客户端可能收不到响应） |

B站 API 路由本身返回 HTTP 404 时映射为 `upstream_failure`；只有可解析的业务错误 `code=-404` 才映射为 `not_found`。没有依据时，不将访问失败转化为“视频已删除”。

## B站适配器范围

### 服务端在哪里请求 B站

视频查询入口位于 [bilibili.go](../backend/internal/provider/bilibili/bilibili.go) 的 `GetVideo()` 中。B站地址由同文件的 `videoEndpoint` 常量指定，与本项目提供给 curl 的路由相互独立：

```go
const videoEndpoint = "https://api.bilibili.com/x/web-interface/view"

// GetVideo 内部：
endpoint := videoEndpoint + "?" + url.Values{"bvid": {id}}.Encode()
var data videoData
err := p.get(ctx, endpoint, &data)
```

视频和 UP 主资料查询共用 [http.go](../backend/internal/provider/bilibili/http.go) 的 `get()`，实际网络请求在这里发送：

```go
req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
// 实际代码在这里检查 err，并设置 Accept 和 User-Agent 请求头。
resp, err := p.client.Do(req) // 真正向 B站发送请求的位置。
```

本次实际查询的上游地址是：

```text
https://api.bilibili.com/x/web-interface/view?bvid=BV17x411w7KC
```

如果要修改本项目的对外路径，修改 `httpapi` 的路由注册；如果 B站的端点或响应格式变化，修改 B站 Provider；如果要修改本项目监听的 IP 或端口，设置 `BHT_ADDR`。三者分别负责不同配置。

### B站字段如何转换为返回结果

Provider 先从 B站返回的 `data` 中读取字段，再构造 `source.Video`，不会把上游完整响应原样透传。

### 视频存档快照的边界

`GetVideo()` 校验 BV 和上游身份后调用 [snapshot.go](../backend/internal/provider/bilibili/snapshot.go) 的 `videoSnapshot()`。该函数用 `map[string]json.RawMessage` 只删除顶层 `ugc_season`，保留当前视频的全部 `pages`、`dynamic`、字幕、统计、`season_id` 及其他已知或未知字段；嵌套同名字段不删除，大整数不转浮点数。`http.go` 仍返回完整上游 data，作者资料和投稿发现查询不应用视频裁剪规则。

下面表示存档数据传递关系；网络请求在存储事务外完成，结果沿调用链返回。

```text
+----------------------------------+
| bilibili.GetVideo                |
| validate identity; read data     |
+----------------------------------+
                 |
                 | call with full data
                 v
+----------------------------------+
| snapshot.go                      |
| remove top-level ugc_season      |
+----------------------------------+
                 |
                 | Raw via tracker
                 v
+----------------------------------+
| storage.repo                     |
| save snapshot + content hash     |
+----------------------------------+
```

`source.Video.Raw` 是适配器准备的快照，不进入 HTTP JSON。过滤版本仅在 `snapshot.go` 中用包级常量 `videoSnapshotVersion` 选择实现，当前选择 `videoSnapshotV1()`；该版本不附加到 JSON，不经过 source/tracker 传递，也不写入数据库。读取 payload 不依赖过滤版本，指纹规则 `hash_version` 与数据库 `user_version` 仍保留各自用途。

已有 schema 2 数据库由 0003 迁移删除 `snapshot_version`；schema 1 和新数据库按 0001 → 0002 → 0003 顺序升级。保留已执行的迁移历史，最终视频版本表只有内容快照及相关观测、指纹信息。

裁剪不改变现有指纹，内容相同时不新增版本、不重写旧快照。只有首次保存或真实内容变化后才保存新格式，因此已有目标的详情可能暂时仍含合集数据。历史裁剪和空间回收需单独安排。字段图例见 [裁剪前后对照](database.md#视频快照裁剪前后对照)，采样体积对比见 [存储成本与压缩](database.md#存储成本与压缩)，实施摘要见 [快照裁剪计划](../PLANs/archive/2026-11-07-video-snapshot.md)，存储契约见 [数据库设计](database.md#payload-保存什么)。

### 查询 API 的字段映射

| 本项目字段 | 来源或处理方式 |
|---|---|
| `platform` | Provider 固定为 `bilibili` |
| `id` | B站 `bvid`，同时要求与本次请求的 BV 一致 |
| `title` | B站 `title` |
| `description` | B站 `desc` |
| `cover_url` | B站 `pic`，仅返回地址，不下载封面 |
| `creator.id` | B站 `owner.mid`，转换为字符串 |
| `creator.name` | B站 `owner.name` |
| `published_at` | B站 `pubdate` 秒级 Unix 时间，转换为 UTC 时间；没有时间则为 `null` |
| `duration_seconds` | B站 `duration`，单位为秒 |
| `url` | 使用 BV 拼接 B站视频页面地址 |
| `observed_at` | 本服务解析成功时的 `time.Now().UTC()` |
| `source_url` | 本次构造并请求的上游查询地址 |

因此，响应里的 `published_at` 和 `observed_at` 含义不同：前者来自 B站投稿时间，后者来自本服务的观测时间。JSON 时间末尾的 `Z` 表示 UTC；在北京时间显示时需要加 8 小时。

当前请求 `GET https://api.bilibili.com/x/web-interface/view?bvid=...`，不使用个人认证凭据，不跟随重定向，不获取播放链接和视频内容。这是网页端点的实验性接入，不能由一次查询成功推导出长期可用性或任意目标的授权范围；正式运行条件仍以 PRD 的真实数据源验证要求为准。

每次查询主动发起一次上游请求，没有应用层自动重试。HTTP 客户端超时 10 秒，HTTP 入口上下文超时 12 秒；上下文沿 `httpapi → Service → Provider → HTTP 请求` 传递，客户端断开或超时时可取消上游调用。服务默认只监听本机。实时查询本身仍不使用缓存或自动重试；当前经publicapi共享入口限流，默认每秒20次且在途最多20个，不提供长期跟踪总预算或访问令牌。

适配器只输出元数据，没有 `AVAILABLE` 或“已删除”状态。后续状态机必须另行记录观测依据、失败原因与确认次数；元数据可读取不等于当前可播放。

服务器公开发现仍通过独立列表能力与不透明续页隔离平台差异；本地登录态的完整投稿扫描已在独立客户端适配器实现，见 [客户端发现](client-discovery.md)，不在服务器公开请求中注入用户 Cookie。

## 按 UID 查询 UP 主资料

请求示例（服务默认端口为 `8181`）：

```powershell
curl.exe "http://127.0.0.1:8181/api/v1/platforms/bilibili/creators/122541"
```

也可以在 PowerShell 中格式化显示：

```powershell
Invoke-RestMethod -Uri "http://127.0.0.1:8181/api/v1/platforms/bilibili/creators/122541" | ConvertTo-Json -Depth 5
```

成功响应示例（内容为构造数据，字段名与实际实现一致）：

```json
{
  "data": {
    "platform": "bilibili",
    "id": "122541",
    "name": "示例UP",
    "description": "个人签名",
    "avatar_url": "https://example.com/avatar.jpg",
    "url": "https://space.bilibili.com/122541",
    "follower_count": 1234,
    "observed_at": "2026-11-04T00:00:00Z",
    "source_url": "https://api.bilibili.com/x/web-interface/card?mid=122541"
  }
}
```

### 查询链路与平台能力

```text
┌────────────────────────────┐
│ curl                       │
│ GET creators/{id}          │
└────────────────────────────┘
               │
               │ HTTP 请求
               │
               ▼
┌────────────────────────────┐
│ httpapi / handler.go       │
│ 提取 platform 与 UID       │
└────────────────────────────┘
               │
               │ GetCreator
               │
               ▼
┌────────────────────────────┐                                  ┌────────────────────────────┐
│ source.Service             │  接口分发                        │ bilibili.GetCreator        │
│ 检查 CreatorProvider 能力  │─────────────────────────────────►│ 校验 UID / 转换资料        │
└────────────────────────────┘                                  └────────────────────────────┘
                                                                               │
                                                                               │
                                                                               │
                                                                               ▼
                                                                ┌────────────────────────────┐
                                                                │ http.go / B站              │
               ┌────────────────────────────────────────────────│ GET card?mid=...           │
               │                                                └────────────────────────────┘
               │
               │ 原路返回 / 编码 JSON
               │
               ▼
┌────────────────────────────┐
│ JSON 响应                  │
│ 返回 data 或 error.code    │
└────────────────────────────┘
```

通用类型及能力接口位于 [source.go](../backend/internal/source/source.go)：

```go
type CreatorProvider interface {
    GetCreator(ctx context.Context, id string) (CreatorProfile, error)
}
```

`source.Service.GetCreator()` 先验证平台和 ID 是否为空，再查找已注册的平台，使用接口断言检查资料查询能力，最后调用具体 Provider。UID 的具体格式只由 B站适配器校验，其他平台的作者 ID 可以采用其他格式。

保留视频结果中原有的 `Creator{ID, Name}` 简要作者引用，单独使用 `CreatorProfile` 表示资料查询结果，避免给现有视频接口增加未知的作者资料字段。

### B站端点、输入与字段映射

实现位于 [creator.go](../backend/internal/provider/bilibili/creator.go)，使用固定端点 `https://api.bilibili.com/x/web-interface/card`，将 UID 放入 `mid` 查询参数。不接受任意上游 URL，不使用 Cookie，不会请求该 UID 的投稿列表。

UID 必须是规范的正十进制整数，范围为 `1` 到 `9223372036854775807`。空值、零、正负号、前导零、空格、小数、科学计数法、溢出值和个人空间链接均不接受；到达 Provider 的无效值会在发起上游请求前返回 `invalid_input`。HTTP 路径中完全缺失 ID 时，由路由器返回 404。

| 本项目字段 | 来源或处理方式 |
|---|---|
| `platform` | 固定为 `bilibili` |
| `id` | 请求 UID，并校验响应 `data.card.mid` 与它相等 |
| `name` | `data.card.name`，为空视为无效响应 |
| `description` | `data.card.sign`（个人签名），缺失时为空字符串 |
| `avatar_url` | `data.card.face`，缺失时为空字符串；仅返回地址 |
| `url` | 使用 UID 拼接个人空间地址 |
| `follower_count` | `data.follower`，缺失或为 `null` 时保持 `null`；负值视为无效响应 |
| `observed_at` | 本服务成功解析时的 UTC 时间 |
| `source_url` | 本次上游查询 URL |

B站的 `card.mid` 可以是字符串形式，解析时使用 `json.Number` 同时兼容字符串和整数，避免经过浮点数导致大 UID 精度丢失。错误响应沿用视频查询的分类、超时和 2 MiB 响应体限制；接口返回未知资料时，不推断账号已注销。

这一步只建立单个 UP 主的资料查询能力，返回的粉丝数是本次观测值，不是历史统计。后续获取全部投稿需要另行实现分页列表能力和相应调度。

## 验证

运行 `cd backend` 后执行 `go test ./...`、`go vet ./...` 和 `go build -o bin/server.exe ./cmd/server`。自动化测试使用本地构造的上游响应，不依赖 B站网络可用性，覆盖字段归一化、BV/UID 校验、UID 精度、未知与零粉丝数、访问限制、限流、无效响应、响应体上限、取消和超时传播、多平台能力分发、两类 HTTP 接口的错误映射、内容指纹与版本追加、观察台页面与看板查询。

观察台的图表逻辑使用 Node 内置测试：

```powershell
cd backend
node --test internal/admin/chart_test.cjs
```

覆盖缺失日切断曲线、空数据和单点不伪造增长、回落显示为负值。当前仓库没有 `package.json` 或 `.github/workflows`，上述命令就是全部检查入口。

手动验证持久化：

```powershell
cd backend
$env:BHT_DB = "data/bht.db"
go run ./cmd/server
```

另开终端访问 `http://127.0.0.1:8182/`，添加 UP 主 `122541`，等待日志出现 `query_creator` 和 `discover`。SQLite 文件中应出现 `creators`、`videos`、`creator_versions`、`video_versions`、`metric_samples`、`tracking_targets` 六张表，`videos.current_hash` 与 `seq = current_seq` 的版本行一致。重复点击“立即查询”不应增加版本数，只更新 `last_observed_at`。

观察台页面检查：`/`、`/videos`、`/creators`、`/activity`、`/manage`、`/logs`、`/logs/collection?range=live`、`/manage/scheduler`、`/detail/video/{BV}`、`/detail/creator/{UID}`、`/manage/metrics/{type}/{id}` 和 `/manage/targets/status` 均应返回 200；8182原`/api/*`应返回404，Agent改连8181；空库显示空状态而不是错误。迁移后 `PRAGMA user_version = 5`，`tracking_targets` 保存目标周期和采集状态，`collection_activity` 保存半小时统计；配额参数和近期控制记录只保存在内存。
