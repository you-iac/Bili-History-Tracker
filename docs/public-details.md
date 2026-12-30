# 公开只读详情与加载稳定性

公开总览中的 UP 主、视频和版本动态默认进入 `/view/{type}/{id}` 站内详情。“在 B站打开”作为单独链接。详情展示服务器已保存的资料、真实日指标和内容版本，不提供关注、视频发现、导入或管理操作；读取不访问上游、不写库。

## 调用和复用

```text
+--------------------------+     GET /view     +--------------------------+
| Browser                  | ----------------> | publicapi / publicview   |
| read-only detail         |                   | ID check / HTML shell    |
+--------------------------+                   +--------------------------+
             |
    GET existing JSON APIs
             v
+--------------------------+     SELECT        +--------------------------+
| publicapi/detail_sources | ----------------> | storage                  |
| saved / metrics / cursor |                   | saved records only       |
+--------------------------+                   +--------------------------+

+--------------------------+   embed whitelist  +--------------------------+
| client/frontend          | ----------------> | publicview/details.go    |
| view.mjs / trend.mjs      |                   | immutable asset bundle   |
+--------------------------+                   +--------------------------+
```

箭头表示运行时读取或构建时嵌入，返回沿原链路。后端只导入 `client/frontend` 的 `ReadOnlyFiles`，不导入 Agent 服务、会话、关注或发现控制器；纯数字格式、`snapshotChanges` 和趋势图直接使用同一份 Agent 源文件，避免两端规则漂移。

| 职责 | 实现与测试 |
|---|---|
| 详情外壳、返回地址及资源白名单 | [details.go](../backend/internal/publicview/details.go) 的 `ServeDetail/detailAssets/returnURL`；[测试](../backend/internal/publicview/details_test.go) |
| 详情只读编排 | [detail.mjs](../backend/internal/publicview/assets/detail.mjs)、[模板](../backend/internal/publicview/templates/detail.html)、[样式](../backend/internal/publicview/assets/detail.css)、[测试](../backend/internal/publicview/detail_test.mjs) |
| 共享展示资源 | [assets.go](../client/frontend/assets.go) 的 `ReadOnlyFiles`、[view.mjs](../client/frontend/view.mjs)、[trend.mjs](../client/frontend/trend.mjs) |
| 现有只读 API | [detail_sources.go](../backend/internal/publicapi/detail_sources.go)、[存储](../backend/internal/storage/detail_sources.go) |
| 总览加载恢复 | [navigation.js](../backend/internal/publicview/assets/navigation.js) 的 `withDeadline/load/saveScroll`；[回归](../backend/internal/publicview/navigation_test.cjs) |

## 首屏和按需读取

首屏分别读取以下三类数据，可独立成功或失败：

1. `/api/detail/{type}/{id}/saved`：当前保存的名称、简介、图片、计数及记录时间，一次目标限定 SQL。
2. `/api/detail/{type}/{id}?days=30`：观测记录和默认30日真实指标，两次 SQL。切换7/30/90日或全部只重新读取这一部分。
3. `/api/detail/{type}/{id}/versions`：最近10条版本索引，不计算全部版本总数，不加载 payload。

“加载更早版本”传 `before` 游标追加下一页；选择版本后才读取 `/snapshot?seq=...`。比较按钮再读取上一版本，已取得的快照有最多4份页内缓存。原始快照展开后才格式化显示。数字、缺失日期断线和稳定字段差异沿用 Agent 规则，粉丝数、播放量和评论数不会伪造内容修改。视频头部展示已保存的播放量和评论数。趋势指标在两条曲线间切换，复用当前窗口的响应，采样表、截断提示与图表始终使用同一条序列。

缺少完整作者资料时展示“尚未保存完整资料”，未知计数保留 `—`；空指标显示无采样，不填充零。时间范围失败时保留此前成功曲线和时间范围。详情需要 JavaScript；总览的普通 GET 回退继续保留。返回总览只接受本站 `/` 下的有效查询地址，保留来源排序/页码，拒绝外站返回地址。原 `/detail/{type}/{id}` JSON 接口保持原契约。

## 共享资源和构建

后端 [go.mod](../backend/go.mod) 用本地 replace 引用 `../client`，构建应从完整仓库检出，不应只复制 backend 源目录。服务器运行时仍只需要编译好的程序、数据库及日志目录，不需要客户端源码或 Go 环境。

总览仍提供三份独立摘要资源；详情额外提供 detail.css 及同一组合摘要目录内的 detail.mjs、view.mjs、trend.mjs。模块相对导入在嵌入时映射到白名单目录；内容变化会改变资源地址。详情资源与其他内嵌资源一样免于数据请求配额，其他未知资产路径继续404；不会公开 Agent 的 app.js 或 creator-videos.js。

## 加载问题调查

当前环境未发现8181/8183监听，未读取用户实际数据库或运行进程。以下是隔离样本、真实浏览器和故障注入得到的可复现结果，不能据此断言用户所有延迟均来自同一个原因：

| 场景 | 原实现 | 修复后 |
|---|---|---|
| 140次连续滚动 | 139次 History 写入 | 5次，按500ms节流 |
| 连续10次点击已选排行 | 10次请求 | 0次请求 |
| 连续10次点击同一待加载状态 | 反复取消/重发 | 合并为1次请求 |
| 网络不响应 abort | 12.5秒后仍在加载 | 独立8秒截止后结束加载并显示重试 |

History API 写入失败不会阻断取数；pushState 失败则正常导航回退。不同模块仍可独立操作，旧响应仍通过请求身份检查丢弃。服务器读取预算仍为8秒，真实数据库排队、冷查询或网络问题仍可能产生延迟；本轮没有在缺少证据时重写 storage 通用查询。

验证覆盖两类详情、版本游标与按需快照、比较、指标范围隔离、限流时保留曲线、未记录目标、390/320px布局和全程GET。读取前后 SQLite total_changes 不变、上游桩零调用；Go两模块、Node与构建记录见 [实施计划](../PLANs/archive/2026-11-29-public-details-and-navigation.md)。
