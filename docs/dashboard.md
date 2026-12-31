# 观察台：页面、数据口径与接口

8182 观察台的产品化重构。常规内容与统计页面只读本地 SQLite；作者可添加视频列表可只读发现平台视频，列表本身不写入内容或关注；添加、刷新、停止关注等命令仍走 POST，由 `tracker` 异步执行。代码入口：[pages.go](../backend/internal/admin/pages.go)、[views.go](../backend/internal/admin/views.go)、[server.go](../backend/internal/admin/server.go)、[dashboard.go](../backend/internal/storage/dashboard.go)；模板与静态资源在 [templates](../backend/internal/admin/templates) 和 [assets](../backend/internal/admin/assets)。

## 信息架构

```text
┌──────────────────────────────────────────────────────────────┐
│ 侧栏                                                          │
│  信息看板：信息总览 / 视频库 / UP 主库 / 动态与提醒            │
│  工作空间：关注管理 / 采集记录                                 │
└──────────────────────────────────────────────────────────────┘
                              │
        ┌─────────────────────┼─────────────────────┐
        ▼                     ▼                     ▼
┌───────────────┐     ┌───────────────┐     ┌───────────────┐
│ 列表与概览     │     │ 对象详情       │     │ 管理与日志     │
│ 只读聚合       │     │ 指标/版本/快照 │     │ 命令 + 本地日志│
└───────────────┘     └───────────────┘     └───────────────┘
```

常规浏览不触发采集；“可添加视频”经 discovery 只读发现，勾选提交或添加全部才采集入库。作者关注只查询资料，不自动添加视频。

## 路由

| 方法与路径 | 页面 | 数据来源 |
|---|---|---|
| `GET /` | 信息总览 | `Summary`、`Catalog`、`Versions`、`CollectionSeries` |
| `GET /videos` | 视频库 | `Catalog`（kind=video） |
| `GET /creators` | UP 主库 | `Catalog`（kind=creator） |
| `GET /activity` | 动态与提醒 | `Versions`（updates）或 `Catalog`（issues/recovered） |
| `GET /manage` | 关注管理 | `Catalog`（OnlyTargets） |
| `GET /logs` | 采集记录 | 采集调度统计与内存日志 `Recent(500)` |
| `GET /logs/collection?range=` | 调度统计 JSON | `live` 为进程内窗口，`24h`、`7d`、`30d` 为 SQLite 历史 |
| `GET /manage/scheduler` | 调度配置、当前需求与决策历史 | 控制器快照与本进程最近 100 条记录 |
| `POST /manage/scheduler` | 应用自动/手动模式与参数 | 同源 JSON、完整配置和版本校验 |
| `GET /detail/{video\|creator}/{id}` | 对象详情 | `Content`、`ReadSnapshot`、`Metrics`、`Versions`、`Catalog`（作者视频） |
| `GET /manage/metrics/{type}/{id}?days=` | 趋势 JSON | `Metrics` |
| `GET /api/targets/status` | 关注状态 JSON | `Catalog` + 在途状态 |
| `GET /assets/*` | 样式与脚本 | `go:embed` |
| `POST /targets` | 添加关注 | `AddTarget` + `RunNow` |
| `POST /targets/delete` | 停止关注 | `RemoveTarget`，保留历史 |
| `POST /targets/run` | 立即刷新 | `RunNow` |
| `POST /targets/interval` | 修改间隔 | `SetTargetInterval` |

添加关注支持 BV、UID，以及可本地解析的标准视频/空间链接；短链和其它 URL 不解析、不传给上游。重复添加按 `(platform, type, id)` 去重，并提示“已关注该目标，已更新设置”。

## 页面职责

- **信息总览**：已记录视频/UP 主、正在关注、近 7 日新增版本、需关注问题；最近 14 日累计记录趋势；关注范围内的 UP 主与视频排行（粉丝/播放，或近 7 日增量）；最近内容动态和问题摘要。
- **视频库 / UP 主库**：封面或头像、名称、作者、指标、最近观测、版本数、状态；搜索、排序、关注状态筛选、分页，每页 18 条。
- **动态与提醒**：`updates` 展示 `seq > 1` 的版本变化（首次收录单独处理），支持 7/30/90/全部和类型筛选；`issues` 展示采集异常与数据较旧；`recovered` 展示近期恢复。
- **对象详情**：摘要、指标趋势（7/30/90/全部）、自首次记录以来的增量、版本时间线、相邻版本内容字段对比、采集快照（默认收起）、B站原链接；UP 主详情另有“已记录投稿”，每页 6 条。
- **关注管理**支持添加、调整周期、立即刷新和停止关注。直接添加视频或编辑已有目标时，周期输入正整数，可选分钟、小时或天，范围为 1 分钟至 30 天。详情页的「开始关注」和作者视频列表的「仅关注作者资料」使用提交时配置的新目标默认周期。已有周期按能精确表示的最大单位预填。旧记录若含非整分钟的秒数，保留原周期，输入新值后才更新。列表包含未成功采集的目标，失败时显示原因。
- **采集记录**：顶部显示自动调度成功、失败、平均成功耗时和待采集视频趋势。逐条日志保留最近 500 条，重启时从日志文件末尾 2 MiB 恢复；按结果、类型、关键词筛选，每页 25 条。

## 采集调度统计

顶部的「采集配额控制」可设置自动/手动模式、当前手动配额、上下限、新目标默认周期、积压追赶时间、控制决策间隔及独立上游请求预算。默认自动模式、20 次/30 秒、每 300 秒决策、每次最多增减 5；首次建立基线。需求由全部启用目标的周期及排除在途的到期积压计算，追赶目标默认是一个默认周期，记录固定截止时间。明确限流立即减半并冷却；连续 5 个决策周期查询异常时也减半并冷却 2 分钟。配额参数与近期控制记录不入库，重启恢复程序默认值，已有目标周期不批量修改。算法、参数、错误与模块入口见[采集配额控制](scheduler-control.md)。

- **计数**。每次自动调度完成一个视频或 UP 主目标，按完成时刻计为一次。保存主要内容成功计为成功，查询、数据处理或主要内容保存失败计为失败。手动刷新、发现、导入、首次关注、同目标互斥导致跳过和停机取消的任务不计入。一次目标采集可能包含多个上游请求。
- **积压**。独立于调度轮次，每 30 秒采样本平台所有已启用且已到期的视频，排除采样前已登记在途的视频。最老超期按采样时刻减去最早到期时间计算。查询采样失败时保留上次卡片值，并留空本次曲线数据。下次到期时间位于未来的目标暂不进入待执行积压。
- **留存**。最近一小时按 30 秒显示，进程内保留 120 个时间桶。每半小时将已结束窗口的成功与失败总数、成功目标耗时累计、积压末值和峰值写入 SQLite。正常退出会补写当前部分窗口，同一次写入的重试不会重复计数。同一半小时里的重启记录会合并，覆盖不足半小时的窗口标为部分覆盖。异常退出可能丢失尚未写入的窗口，写入失败会在运行期重试，待写窗口最多保留约 24 小时。统计从启用后开始。
- **读取**。管理页每 30 秒刷新，时轴采用北京时间。JSON 的 `from`、`now`、`at` 是 Unix 毫秒，`bucket_ms` 是桶宽，`success_duration_ms` 是成功目标耗时累计（毫秒）。未记录的时间桶在列表里缺失，未取得的积压采样用 `null` 表达。历史查询范围只影响图表，顶部积压卡片显示最近一次采样。
- **图表与汇总**。所选时段显示采集总数、成功数、失败数、成功率（无完成任务时留空）和平均成功耗时（只统计成功目标，失败超时不计入）。成功与失败用堆叠柱状图，视频积压单独用折线图；历史点悬停/键盘查看时也显示该窗口的平均成功耗时。历史汇总仅计算已入库窗口，当前窗口通常在结束后写入；缺失记录不按零查询补齐。

实现见 [采集聚合](../backend/internal/tracker/collection.go)、[存储](../backend/internal/storage/collection.go)和[后台统计接口](../backend/internal/admin/collection.go)。容量治理目标见[服务器采集调度容量与积压治理](../PLANs/2026-12-01-server-scheduler-backlog.md)。

## 状态与问题口径

`ContentItem.Status` 在 [dashboard.go](../backend/internal/storage/dashboard.go) 的 `scanContent` 中按固定顺序判定：

| 顺序 | 条件 | 状态 | 页面文案 |
|---|---|---|---|
| 1 | 不在启用的关注中 | `unfollowed` | 已记录 |
| 2 | `last_result` 非空且不是 `ok` | `error` | 查询失败 |
| 3 | `last_success_at = 0` | `pending` | 等待采集 |
| 4 | 距最近成功超过阈值 | `stale` | 数据较旧 |
| 5 | `recovered_at > 0` | `recovered` | 已恢复 |
| 6 | 作者、`seq = 0`、且已停止关注 | `profile_pending` | 资料待采集 |

- 阈值：`max(间隔 × 2, 30 分钟) + 30 分钟`，即允许一次周期抖动和一次宽限。
- `running` 只来自本进程的在途查询（`Tracker.IsRunning`），不持久化，避免重启后遗留“采集中”。
- `issues` 条件：正在关注，且 `last_result` 非空非 `ok`，或 `last_success_at` 早于阈值。
- `recovered` 条件：正在关注、`last_result = ok`、`recovered_at` 在窗口内，且当前不再满足 `issues`。
- 失败只代表采集异常，不代表视频已删除、下架或不可播放；完整可访问性状态机仍属后续能力。

## 统计与指标口径

| 指标 | 口径 |
|---|---|
| 已记录视频 / UP 主 | `videos` / `creators` 当前表行数 |
| 正在关注 | `tracking_targets` 中 `enabled = 1` |
| 近 7 日更新 | `video_versions` + `creator_versions` 中 `seq > 1` 且 `observed_at >= now - 7d` |
| 需关注问题 | `issues` 查询的总数，不是单次失败次数 |
| 记录规模 | 最近 14 日按 `first_seen_at` 的 UTC 日桶累计，非播放量插值 |
| 增长 | 近 7 日窗口内至少 2 个有效采样，取首末差值；单点或缺失返回“样本不足” |
| 排行 | 仅在本地已记录/正在关注范围内排序，不是 B站全站榜 |

指标来自 `metric_samples`：

- `sampled_at` 是 UTC 日窗口起点，不是抓取时刻；趋势图明确标注 UTC 采样日，操作时间显示北京时间。
- 支持 7/30/90 日和全部。视频详情同时读取播放和评论，切换指标时复用已加载的数据。每条曲线独立保留最近 5000 点，超出时 `truncated = true`。上方的全期净变化仍指播放，图内摘要与采样表随所选指标更新。
- 缺失日不补零、不插值；计数回落保留真实负值。
- 首版沿用现有采样粒度，不因展示需求新增每次查询的历史行。

列表和卡片只从最新快照提取封面（`json_extract(v.payload, '$.pic')` / `$.card.face`），不在列表读取整份 payload。详情页的“采集快照”默认收起，选中历史版本时才读取对应 `seq`。

## 查询接口

[storage/dashboard.go](../backend/internal/storage/dashboard.go) 提供只读视图，调用方通过 `dashboardReader` 接口依赖所需能力：

| 方法 | 作用 |
|---|---|
| `Summary` | 概览统计 |
| `Catalog` | 内容/关注列表、搜索、排序、分页、问题筛选 |
| `Content` | 单个对象及其状态 |
| `Metrics` | 日指标序列 |
| `CollectionSeries` | 累计记录规模 |
| `Versions` | 内容动态与版本时间线 |
| `ReadSnapshot` | 按 `seq` 读取快照，`0` 表示最新 |

约束：

- `Catalog` 排序名走白名单；搜索转义 `%`、`_`、`\`；分页上限 48；`OnlyTargets` 才能包含未成功采集的目标。
- 每次查询都带时间上界，避免一次读取全部历史 payload。
- 版本对比只对照内容指纹投影中的字段（标题、简介、封面、发布时间、时长、作者归属、动态摘要、分P；作者为昵称、签名、头像、标识），忽略统计数和分P顺序。

## JSON 接口

`GET /manage/metrics/{type}/{id}?days=7|30|90|all`：

```json
{"points":[{"at":1793836800000,"value":16271}],"truncated":false}
```

`days` 缺省为 30；非法范围返回 400。`GET /api/targets/status` 返回当前关注的 `Key/Name/State/Label/Reason/Last/Next`，供页面轮询“采集中”状态，不涉及上游请求。

## 迁移 0004

[0004_observation_status.sql](../backend/internal/storage/migrations/0004_observation_status.sql) 为每个关注目标保存一份最近采集状态，异常历史仍由查询日志承载：

- 新增列：`last_result`、`last_success_at`、`failure_count`、`last_failure_at`、`failure_reason`、`recovered_at`。
- 旧目标用已有成功观测回填 `last_success_at`；不改变内容快照、指纹和采样粒度。
- 新增索引：`idx_metrics_window`、`idx_video_versions_observed`、`idx_creator_versions_observed`。
- 失败累计与恢复在 `RecordTargetResult` 中一次覆盖：成功清零失败数，并从失败恢复时记录 `recovered_at`。

## 前端行为

- 样式与脚本内嵌在 [app.css](../backend/internal/admin/assets/app.css)、[app.js](../backend/internal/admin/assets/app.js)，无外部依赖。
- 趋势图使用内联 SVG；`segments` 在缺失日切断曲线，`summary` 对空数据和单点不计算增长，回落保留负值。
- 图表下方保留可展开的数据表；无脚本时表格仍可读。菜单、跳过导航、`focus-visible` 和 `prefers-reduced-motion` 已处理。
- 状态同时用文字和颜色表达；封面加载失败保留占位。

## 验证

- `go test ./...`：页面与 API、空库、输入规范化、停止关注保留历史、内容字段对比、看板查询、失败恢复、日志恢复。
- `node --test internal/admin/chart_test.cjs`：缺失日切断、单点不造增长、负增长。
- 手动检查：`/`、`/videos`、`/creators`、`/activity`、`/manage`、`/logs`、两类详情和两个 JSON 接口返回 200；空库、重复添加、失败目标、重启后状态恢复各一条路径。

## 边界

- 不新增登录、权限、多平台或前端构建流程。
- 内容页只读本地；作者视频发现只读，显式提交才经共用用例采集和关注。
- 不把 `last_run_at` 当最近成功时间；不使用内存日志推断对象状态。
- 不展示虚构曲线、全站排名、完整投稿数或未经确认的删除状态；作者视频发现范围、分页与限制见 [架构说明](architecture.md)。

作者视频选择、跨页添加全部、任务失败恢复和取消见 [作者视频设计](video-discovery.md)。
