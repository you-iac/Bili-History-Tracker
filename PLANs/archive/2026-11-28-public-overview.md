# 8181 公开只读信息总览

## 完成摘要

- 状态：已完成，本地实现和必要验证通过；2026-11-29 用户授权提交，代码随本计划提交，未推送、未部署。
- 原创建时间：2026-11-28 22:37（Asia/Shanghai）。
- 完成时间：2026-11-28 23:01（Asia/Shanghai）。

基于本地 develop 的 `cbf51ae` 在 `feat/public-overview` 完成独立 [publicview](../../backend/internal/publicview/README.md)，复用 storage 的四项读取及 SQL 异常分类，使 8181 默认提供单页只读总览。保留客户端 API、原根入口 JSON 协商及明确 `/api/overview`；不挂载 admin，不改变数据库结构，普通浏览不写库、不请求上游。Go 全量测试、vet、Windows/Linux 构建、Node 图表回归、客户端 lint/31 项前端测试和 remote 协议测试通过；隔离库真实浏览器验证桌面、手机、分页筛选、空库和无脚本回退，文档新链接有效。数据范围、短缓存及媒体类型兼容边界详见 [技术说明](../../docs/public-overview.md)，必要验收均完成。

## 原计划

- 创建时间：2026-11-28 22:37（Asia/Shanghai）。
- 状态：实施中；用户已同意实现，暂不提交或推送。
- 分支：`feat/public-overview`，基于本地 `develop` 的 `cbf51ae`；托盘实现保留在独立分支，不混入本次功能。
- 目标：浏览器访问 8181 根路径时获得一个可浏览的公开总览页面，展示已记录 UP 主、收录规模、近期内容变化及视频访问异常；保留客户端 API 能力。
- 用户已确认：公开网页只读，客户端现有 `POST /targets` 等 API 继续保留；功能模块独立，数据读取复用 `storage`。

## 范围与实现

1. 新增 `backend/internal/publicview`，仅依赖小型读取接口和 `storage` 数据类型，不持有 tracker、discovery、日志或任何写入接口，不导入 admin。
2. 独立 Go 模板、CSS 和轻量绘图脚本，参考 admin 的配色、卡片和排行样式；一页包含统计、累计收录图、UP 主列表、最近版本动态和视频异常列表。
3. 页内搜索、排序和独立分页只产生 GET；卡片、导航和“更多”都定位到本页区块，原站链接另开页面，不新增公开管理、视频库或详情 HTML 页面。
4. 保留已有 JSON 协议；根路径通过 Accept 协商兼容旧 JSON 客户端，新增明确的 `/api/overview` JSON 别名。其他 API 及 8182 管理路由保持原有职责。
5. 在 `storage.Catalog` 增加白名单异常分类筛选，SQL 计数、排序、分页与列表使用相同过滤，避免取一页后在 Go 中过滤导致漏项或计数不符；不变更数据库结构。
6. 页面只展示最近一次观测的分类和时间：未找到、访问受限、限流/其他采集失败、数据较旧分别表达；不推断永久删除或已下架，恢复后按 `last_result` 移出异常列表，不误用仍保留的历史 `failure_reason`。
7. 只读页面提供有界短缓存和并发合并，查询参数规范化、容量和读取时间受限。带内容摘要的公开静态资源可缓存且不占用数据库/API 请求限额，动态 HTML 和 JSON 继续使用现有入口限额。

## 路由与边界

| 请求 | 行为 |
|---|---|
| 浏览器 `GET /` | 公开 HTML 总览；无管理导航、添加按钮、管理脚本或写操作 |
| `GET /` 且优先接受 `application/json` | 保留原 JSON 总览协议 |
| `GET /api/overview` | 始终返回原格式 JSON 总览 |
| `GET/HEAD /public-assets/明确资源名` | 仅提供本模块内嵌的只读 CSS/JS，未知名称不进入文件系统遍历 |
| 既有 `/creators`、`/videos`、详情、指标和跟踪申请 API | 行为和 JSON 保持兼容 |
| 公开端口的管理/日志/导入路由 | 继续不可用 |

`storage` 负责 SQL、聚合及状态过滤；`publicview` 负责页面数据投影和渲染；`publicapi` 负责端口路由、协商和既有 API。头像 URL 仅允许 HTTPS 的既有平台图片域名；不公开数据库路径、原始错误、调度配置或日志。普通浏览不会请求上游、写库或创建跟踪。

## 实施顺序

1. 计划与基线核对；保持用户原有 exe 和本地数据库不动。
2. 存储异常分类、独立公开页面模块、缓存与专用静态资源。
3. 接入 8181 根路径和 JSON 别名，补兼容、只读及端口隔离测试。
4. 隔离样本的真实浏览器检查，覆盖桌面、手机、搜索/排序/分页、空库和无脚本回退。
5. 同步技术说明、模块导航与 API 文档；必要检查全部通过后记录完成摘要并归档计划。

## 验收

- [x] 浏览器默认看到完整单页总览；桌面与手机无横向溢出，图表有表格回退，未知指标不伪造成零。
- [x] 旧根路径 JSON 客户端与新 `/api/overview` 协议一致；媒体类型优先级得到验证，其他 API 继续通过回归。
- [x] UP 主、近期版本和异常列表可在本页查找、排序及分页；数量与 SQL 筛选一致，首次收录不混入近期版本变化。
- [x] 未找到、访问受限、采集失败和数据较旧区分；恢复后不因旧失败原因而继续显示异常。
- [x] 页面、脚本和公开路由无管理操作；浏览前后目标/版本/指标数量不变，上游桩调用为零；原客户端跟踪申请仍可用。
- [x] HTML 自动转义上游文字，图片 URL 受限，错误不泄露数据库路径和内部异常；缓存容量、过期及并发合并有验证。
- [x] 服务端 Go 测试、vet、服务构建、后台原有 Node 测试、新增绘图测试及客户端兼容检查通过；测试只使用隔离数据库。
- [x] 模块注释、技术文档与相对链接有效；代码和功能按本地实现交付，不部署远程服务器。

## 实施记录

- 用户同意独立模块并复用 storage；已创建功能分支，本次使用当前已同步 main 的本地 develop。
- 当前存储已有 Summary、Catalog、Versions、CollectionSeries；新页面复用这些能力，并补充必要的异常过滤，不复制 admin 的查询和管理入口。

### 最终实现与验证

- UP 主支持昵称/UID 搜索、粉丝/近 7 日涨粉排序；三个列表分别分页，异常列表另有访问异常/采集异常/数据较旧分类。首次收录不计入近期变化。上述“查找、排序及分页”按这一具体范围验收。
- 缓存最多 32 份、10 秒有效、相同查询并发合并、不同查询串行读取，8 秒页面上下文；静态资源精确匹配并独立缓存，不消耗数据门额度。根 JSON 的显式 Accept 兼容和别名都有测试。
- `backend`：`go test ./...`、`go vet ./...`、Windows `go build -o bin/server.exe ./cmd/server`、`GOOS=linux GOARCH=amd64 go build -o bin/server-linux-amd64 ./cmd/server` 通过。
- `node --test internal/admin/chart_test.cjs internal/admin/discovery_test.cjs internal/publicview/chart_test.cjs`：8 项通过。
- `client`：通过已安装 Corepack 调用 `pnpm lint`、`pnpm test`，31 项前端测试通过；`go test ./agent/internal/remote` 通过。
- `TestPublicOverviewPreview` 使用临时 SQLite 和上游桩，通过本机 Edge CDP 检查 1440/390/320px、作者搜索、涨粉排序、三个分页、两种附加异常分类、空库与禁用 JS；页面没有横向溢出、运行异常或非 GET 请求。预览结束再次核对 `total_changes()` 不变及上游零调用，测试通过；专用浏览器和预览服务已关闭。
- 页面和截图仅使用隔离样本，测试产物位于已忽略的 `backend/bin/public-overview-qa/`。用户原有 `client/agent.exe` 哈希保持不变，未操作真实数据库。
- 模块注释、README、[架构导航](../../docs/architecture.md#module-navigation) 和 [API 文档](../../docs/public-api.md) 已更新；相对链接验证仅识别到原架构文档中的链接语法示例占位，无新增失效目标。仓库没有 AOCI 索引/配置或可调用 AOCI 工具，本次以当前源码为依据，不声称完成正式索引维护。
