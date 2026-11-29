# publicview 模块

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

返回沿原链路传递。`Reader` 只有 `Summary/Catalog/Versions/CollectionSeries`；不依赖 admin、tracker、discovery、日志、写接口或上游客户端。SQL 和状态过滤留在 storage，模板不接收完整持久对象；脚本仅增强图表和图片回退。

[server_test.go](server_test.go) 验证投影、转义、错误、缓存和链接；[chart_test.cjs](chart_test.cjs) 验证真实样本与缺口；跨路由兼容及只读副作用见 [page_test.go](../publicapi/page_test.go)。
