# publicview 模块

公开只读详情由 [details.go](details.go) 和 [detail.mjs](assets/detail.mjs) 提供；后端只嵌入 client/frontend 的纯 view/trend 资源，数据复用既有 JSON 读取。构建需要完整仓库的 client 本地模块，运行时资源全部嵌入二进制；见 [详情与加载稳定性](../../../docs/public-details.md)。

8181 公开单页的独立实现，只接收 storage 读取能力，输出 HTML 和内嵌 CSS/JS。口径和边界见 [公开总览设计](../../../docs/public-overview.md)，系统导航见 [架构](../../../docs/architecture.md#module-navigation)。

```text
+--------------------------+      render       +--------------------------+
| publicapi/page.go        | -----------------> | server.go                |
| Accept / entry routing   |                    | cache / template / assets|
+--------------------------+                    +--------------------------+
                                                            |
                                                       load through
                                                            v
+--------------------------+      read         +--------------------------+
| storage.Reader methods   | <----------------- | data.go                  |
| summary/catalog/versions |                    | query / public projection|
| collection series        | -----------------> | format.go / templates    |
+--------------------------+    saved results   +--------------------------+
```

返回沿原链路传递。`Reader` 只有 `Summary/Catalog/Versions/CollectionSeries`；不依赖 admin、tracker、discovery、日志、写接口或上游客户端。SQL 和状态过滤留在 storage，模板不接收完整持久对象。[sections.go](sections.go) 独立读取并渲染三个模块，[navigation.js](assets/navigation.js) 只用同源 GET 更新对应模块、合并 URL 并恢复历史；[overview.js](assets/overview.js) 负责图表和新头像回退。无脚本继续普通 GET。

[server_test.go](server_test.go) 验证投影、转义、错误、缓存和链接；[chart_test.cjs](chart_test.cjs) 验证真实样本与缺口；跨路由兼容及只读副作用见 [page_test.go](../publicapi/page_test.go)。

[sections_test.go](sections_test.go) 验证独立查询、参数规范化、缓存链接重建及错误/取消；[navigation_test.cjs](navigation_test.cjs) 验证跨模块状态合并、取消隔离和 HTTP200 限流响应。
