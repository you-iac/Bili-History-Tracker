# 8181 公开信息总览

列表中的作者和视频默认进入站内只读详情，独立原站链接保留在详情页；最近版本和旧快照按需读取。导航重复请求、历史写入及超时恢复的证据见 [公开详情与加载稳定性](public-details.md)。

浏览器访问 `http://服务器地址:8181/`，默认看到只读总览：记录规模、已记录 UP 主、近期内容版本变化和视频访问情况。搜索、排序和分页仍在同一页，可以打开原站空间和视频。

实现独立于管理后台。`admin` 继续负责 8182 管理；公开页不提供添加、取消跟踪、间隔设置、手动采集、日志或导入入口。只读约束针对网页，客户端的 `POST /targets` 等现有 API 继续保留，整个 8181 并非只读端口。

## 模块与数据链路

```text
+--------------------------+       GET /       +--------------------------+
| Browser                  | ----------------> | publicapi                |
| one read-only overview   |                   | Accept / shared gate     |
+--------------------------+                   +--------------------------+
                                                           |
                                                  render HTML through
                                                           v
+--------------------------+       read        +--------------------------+
| storage                  | <---------------- | publicview               |
| SQL / count / pagination |                   | Reader / projection      |
| summary / series        | ----------------> | template / bounded cache |
+--------------------------+   saved results   +--------------------------+
             |
         SELECT only
             v
+--------------------------+
| SQLite                   |
| existing saved records   |
+--------------------------+
```

箭头是运行时调用与读取，结果沿调用链返回。`publicapi.New` 创建 `publicview.Server`，后者只接受四个方法的 `Reader`，没有写接口、tracker、discovery 或 admin 依赖。数据读取和异常过滤复用 storage，页面不编写 SQL，不访问上游。

| 职责 | 实现及测试 |
|---|---|
| 资源、缓存及渲染 | [server.go](../backend/internal/publicview/server.go) 的 `New/ServeHTTP/load`；[测试](../backend/internal/publicview/server_test.go) |
| 投影、参数和页内链接 | [data.go](../backend/internal/publicview/data.go) 的 `read/parseQuery` |
| 模块片段、独立读取及参数规范化 | [sections.go](../backend/internal/publicview/sections.go) 的 `ServeSection/sectionQuery`；[读取与缓存测试](../backend/internal/publicview/sections_test.go) |
| 无整页导航、历史与错误恢复 | [navigation.js](../backend/internal/publicview/assets/navigation.js)；[导航测试](../backend/internal/publicview/navigation_test.cjs) |
| 数字与北京时间 | [format.go](../backend/internal/publicview/format.go) |
| 页面和图表增强 | [模板](../backend/internal/publicview/templates/overview.html)、[CSS](../backend/internal/publicview/assets/overview.css)、[JS](../backend/internal/publicview/assets/overview.js)、[绘图测试](../backend/internal/publicview/chart_test.cjs) |
| HTML/JSON 兼容 | [page.go](../backend/internal/publicapi/page.go)、[路由](../backend/internal/publicapi/server.go)、[兼容与只读测试](../backend/internal/publicapi/page_test.go) |
| 聚合与异常 SQL | [dashboard.go](../backend/internal/storage/dashboard.go) 的 `Summary/Catalog/Versions/CollectionSeries`；[异常筛选测试](../backend/internal/storage/public_overview_test.go) |

## 路由与参数

| 请求 | 结果 |
|---|---|
| `GET /`、无 Accept 或 `*/*` | HTML 总览 |
| `GET /`，明确优先接受 `application/json` | 原 JSON 总览；与明确 HTML 偏好比较 q，q=0 不接受，同权重 JSON 优先 |
| `GET /api/overview` | 始终使用原 JSON 总览协议 |
| `GET/HEAD /public/sections/{section}` | 仅 `creators/updates/availability` 的独立 HTML 片段，无页面外壳或脚本；未知模块404，写方法405 |
| `GET/HEAD /public-assets/<摘要>-overview.css`、`overview.js`、`navigation.js` | 三份内嵌资源，只匹配完整名称，无目录浏览 |
| 其他原有 API | 原 JSON，不进行页面协商 |

根入口带 `Vary: Accept`。浏览器通常接受 HTML，现有 Agent 显式设置 `Accept: application/json`，无需改动。直接请求根入口且未声明媒体类型的脚本会收到 HTML，应改用 `/api/overview` 或补充 Accept。

页面支持 `q`（UP 主昵称/UID，最多 80 个字符）、`rank=popular/growth`、`issue=unavailable/collection/stale`，以及独立的 `creators_page/updates_page/issues_page`。页码为 1–100000；UP 主每页 6 项，更新和异常各 8 项。切换排序重置作者页，切换分类重置异常页，保留另外两个列表页码。表单和分页只使用 GET。非法参数返回通用 400 页面，未知参数不进入查询或缓存身份。

## 模块局部更新

首次访问继续服务端渲染完整页面。启用脚本时，`navigation.js` 只接管标记了 `data-public-param` 的页内操作和作者搜索；fetch 返回对应 Go 子模板，替换单个 `section`，不重新创建页面、记录图或其他列表。普通导航锚点、原站链接、修饰键和新标签页行为保留。无脚本仍使用原 GET 链接和表单。

| 交互 / section | 本模块参数 | storage 调用 |
|---|---|---|
| UP 主搜索、粉丝/涨粉排行与分页 / `creators` | `q/rank/creators_page` | 一次 `Catalog(creator)` |
| 近期更新分页 / `updates` | `updates_page` | 一次 `Versions` |
| 视频异常分类与分页 / `availability` | `issue/issues_page` | 一次 `Catalog(video)`；片段不额外读取顶部统计 |

片段入口复用当前四方法 Reader，不发起整页 Summary/CollectionSeries；全页仍读取所有概况。顶部时间和图表保持整页读取时的快照，不跟随列表操作刷新。

每次导航以当前 URL 合并被操作的参数，不能直接采用旧模块 href 或隐藏字段中的其他列表参数。地址栏先记录目标状态；加载失败时原内容保留并显示错误，URL 仍表示待加载目标，重试或“重新打开”使用该地址。`pushState/popstate` 恢复三个模块的排序与页码，记录滚动位置；替换时保持滚动并合理恢复键盘焦点。新头像重新绑定失败回退，图表节点保持不变。

每个模块只有一个当前请求；新操作取消同模块旧请求，旧响应即使忽略取消并晚到，也通过请求身份和当前 URL 状态检查被丢弃。模块间可独立请求，后台未命中读取仍共享串行门。片段响应校验 HTTP 状态、HTML 类型、`X-Public-Section` 和匹配的单一模块结构，拒绝脚本和错误片段；HTTP200 限流 JSON 不会插入页面。客户端使用独立8秒截止时间，即使网络不响应取消也会显示重试；服务器仍执行8秒读取预算。错误提示只使用固定公开文案。

页面 CSP 增加 `connect-src 'self'`，仅允许同源异步请求。三个片段仍经过原进程请求限额；精确匹配的内嵌资源免于数据限额。

## 数据口径

- 规模和 UP 主总数复用 `Summary`，包含视频中发现的作者引用行。资料未采集时保留昵称/UID 和待补全提示，未知粉丝数显示 `—`。
- 粉丝排行使用已保存指标。近 7 日涨粉使用 UTC 日窗口内至少两个有效采样，按真实差值排序，样本不足不伪造成零；不是全站排行。
- 图表复用最近 14 日 `CollectionSeries`，表示累计已记录视频数，不表示播放量，不补造收录前数据。图表日期按 UTC 日，其他时间按北京时间；无脚本可展开统计表，缺失日不连线。
- 近期更新复用 `Versions(..., days=7)`，只含 `seq>1` 的作者/视频内容版本。首次收录、粉丝数和播放量采样不制造内容更新。
- 异常只展示已保存且启用跟踪的视频，不把未收录、暂停或未跟踪目标计为异常。按最近结果分类，并展示成功/失败时间，不推断永久删除。

| 分类 | `CatalogFilter.State` | 条件 |
|---|---|---|
| 访问异常 | `unavailable` | 最近结果为 `not_found/access_restricted` |
| 采集异常 | `query_errors` | 其他非空且非 `ok` 的失败，如限流或上游失败 |
| 数据较旧 | `stale` | 最近结果为空或成功，上次成功早于 `now - (max(2 × interval, 1800秒) + 1800秒)` |

分类参与 SQL 的计数和分页，不在取得一页后过滤。成功覆盖 `last_result` 并清零连续失败；历史 `failure_reason` 仍保留，不能据此继续显示异常。不改变原有 [观察台](dashboard.md) 的状态口径或数据库结构。

## 缓存与公开边界

全页与片段共享 10 秒 TTL、最多32项容量及读取门。片段缓存身份只包含模块名与本模块参数；其他列表状态不重复缓存数据。缓存保留数据，响应时结合当前请求完整参数重新生成链接和隐藏字段，避免串页。相同身份的并发读取合并，错误不缓存，等待可取消。各查询沿用独立 SELECT，不承诺跨 SQL 的事务快照；页面不自动轮询。

动态 HTML、片段和 JSON 共享原进程限额，超限沿用 `HTTP 200 + ok:false/code:RATE_LIMITED`；整页请求可能显示 JSON，局部请求显示重试提示。总览和详情的白名单内嵌资源不读库、不占数据限额，可缓存一年；HTML 为 no-store。更新资源内容会改变资源名称。

模板只接收展示字段，不传递完整快照、内部错误、日志或调度配置。Go 模板转义上游文字；图表通过 DOM API 绘制。局部更新只接收服务器匹配模块的已转义 HTML，不执行内嵌脚本。头像只允许平台图片域名的 HTTPS URL，失败显示昵称首字；页面使用 CSP、no-referrer 和 nosniff。

## 验证与更新

测试覆盖协商、既有申请接口、管理隔离、读取前后 SQLite `total_changes()` 不变、上游桩零调用、异常恢复与分页、转义及缓存合并/过期/容量。图表测试覆盖有效零值、未知值和跨日缺口。

[preview_test.go](../backend/internal/publicapi/preview_test.go) 的 `TestPublicOverviewPreview` 只有设置 `BHT_PUBLIC_PREVIEW_FILE` 时启动隔离临时服务，结束核对无写库及上游请求，普通测试跳过。本次真实浏览器检查覆盖 1440px、390px、320px、搜索、排行、三组分页、异常分类、空库和无脚本回退。实施与验证见 [计划](../PLANs/archive/2026-11-28-public-overview.md)。

模板和资源嵌入 backend，更新需重新构建并重启服务；不需要更新 Agent exe，也不迁移数据库。监听配置见 [公共接口](public-api.md)，模块导航见 [架构](architecture.md#module-navigation)。

局部更新实施与验证见 [计划](../PLANs/archive/2026-11-29-public-overview-partial.md)。新增回归覆盖独立读取、缓存与链接参数、真实点击期间 document/图表/其他模块保持、三组分页、搜索与历史、并发旧响应、限流/断网/错误片段/超时及重试、手机布局和无脚本回退。合并读取的首个请求被取消时，仍有效的跟随请求以自身剩余预算重新取得数据，避免继承其他请求的取消错误。
