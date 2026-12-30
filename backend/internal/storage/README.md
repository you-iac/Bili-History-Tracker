# storage 模块

SQLite 持久化：打开库、迁移、算指纹、读写五表与调度目标，并为观察台提供只读聚合。单写者连接。

本地优先客户端使用 [client_history.go](client_history.go) 的批量采样/历史头/资料兜底，以及 [catalog_identity.go](catalog_identity.go) 的轻量目标目录，避免列表刷新进入投稿聚合。职责和验证见 [本地优先资料](../../../docs/local-first-metadata.md)。

> 与 [doc.go](doc.go) 的包注释保持一致；架构总览见 [docs/architecture.md](../../../docs/architecture.md)。

## 子模块协作

```text
┌────────────────────────────┐                                  ┌────────────────────────────┐
│ tracker                    │                                  │ admin                      │
│ 业务快照 / 统一资料        │                                  │ 详情 / 统计 / 目标操作     │
└────────────────────────────┘                                  └────────────────────────────┘
               │                                                               │
               │ Raw             Save / RecordMetric                           │ 读写
               ├────────────────────────────────┐                              │
               ▼                                │                              ▼
┌────────────────────────────┐                  │               ┌────────────────────────────┐
│ fingerprint.go             │  8 字节指纹      └──────────────►│ repo.go                    │
│ 投影 / 规范化 / 内容指纹   │─────────────────────────────────►│ 事务 / 内容 / 调度目标     │
└────────────────────────────┘                                  └────────────────────────────┘
                                                                               │
                                                                               │ SQL
                                                                               │
                                                                               ▼
┌────────────────────────────┐                                  ┌────────────────────────────┐
│ db.go                      │  建连 / 配置                     │ SQLite                     │
│ 连接初始化 / PRAGMA / 迁移 │─────────────────────────────────►│ data/bht.db                │
└────────────────────────────┘                                  └────────────────────────────┘
               ▲
               │ 嵌入迁移
               │
               │
┌────────────────────────────┐
│ migrations/*.sql           │
│ go:embed 迁移脚本          │
└────────────────────────────┘
```

`repo.go` 是写入五表和调度目标的 SQL 出口；`db.go` 只管连接、PRAGMA 和迁移；`dashboard.go` 是只读出口，供观察台做概览、分页列表、日指标、版本动态和快照读取。看板查询只取列表需要的当前字段和封面表达式，不返回整份 payload；口径见 [观察台](../../../docs/dashboard.md)。

[content.go](content.go) 的 `Content` 按单目标主键与指标窗口读取摘要，不复用目录计数；与 `dashboard.go` 共享字段和状态推导。兼容回归见 [content_test.go](content_test.go)，基准与执行计划见 [content_benchmark_test.go](content_benchmark_test.go)，详情链路及列表剩余成本见 [性能说明](../../../docs/detail-query-performance.md)。

## 输入 / 输出 / 边界

公开总览 [publicview](../publicview/README.md) 复用 `Summary/Catalog/Versions/CollectionSeries`。`CatalogFilter.State` 新增 `unavailable/query_errors/stale` 白名单分类，筛选先于计数和分页，按最近 `last_result` 判断，成功后不因历史 `failure_reason` 继续报错。口径与范围见 [公开总览](../../../docs/public-overview.md)，回归见 [public_overview_test.go](public_overview_test.go)。

- **输入**：tracker 的 `source.Video` / `CreatorProfile` + 指纹；admin 的详情/目标参数。
- **输出**：`SaveResult`、`VideoDetail` / `CreatorDetail`、`Target` 列表；最终写入 SQLite。
- **它不认识**：B站端点、HTTP、调度循环；间隔由调用方传入（例外：`fingerprint.go` 按 B站字段投影）。

## 关键约束

- 版本行 + 当前表 + 指针在同一个事务内。
- 内容未变只更新计数；迟到响应整次丢弃。
- `MaxOpenConns(1)`：读写串行，避免 `SQLITE_BUSY`。
- `repo.go` 不裁剪平台数据，保存 `Video.Raw`，不接收或记录过滤规则版本。`hash_version` 继续记录内容指纹规则。
- [0003 迁移](migrations/0003_drop_video_snapshot_version.sql) 删除 0002 曾引入的 `snapshot_version` 列，保持 payload、指纹和内容序号不变；兼容性测试见 [migration_test.go](migration_test.go)，覆盖 schema 1/2 升级与重复打开。裁剪规则变化本身不会触发内容版本。
- [0004 迁移](migrations/0004_observation_status.sql) 为 `tracking_targets` 增加最近采集状态，并回填旧目标的 `last_success_at`；不改变内容快照、指纹和 UTC 日采样。失败只记录分类，不保存上游正文，也不推断删除。
- [0005 迁移](migrations/0005_collection_activity.sql) 为 `videos` 追加可空、非负的 `comment_count`，与 `view_count` 同语义（未知 `NULL`、真实零 `0`）；评论数随成功视频观测写入当前值和 `comment` 日采样，视频读取同时返回当前评论数与独立日序列，并入本版本避免新增 schema 版本。同一迁移新增 `collection_activity`，每半小时保存自动调度成功、失败、成功目标耗时累计和视频积压摘要；实时 30 秒桶留在内存，不回填旧查询记录。口径见 [采集调度统计](../../../docs/dashboard.md#采集调度统计)。
- 配额参数与控制记录不入库，不增加数据库版本。[scheduler.go](scheduler.go) 只读取周期/积压并保护既有目标的并发修改。运行期设置见[采集配额控制](../../../docs/scheduler-control.md)。
