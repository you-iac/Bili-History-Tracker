// Package storage 负责 SQLite 持久化：打开数据库、执行 schema 迁移、
// 按 docs/database.md 的五表设计读写当前索引、内容版本、指标采样与调度目标。
// creator_videos.go 为作者视频融合提供稳定续页和批量本地状态，见 docs/video-discovery.md。
// content.go 为视频/作者详情提供按目标限定的摘要查询；目录与性能边界见 docs/detail-query-performance.md。
// client_history.go 和 catalog_identity.go 提供本地优先客户端的批量历史与轻量目录，见 docs/local-first-metadata.md。
// detail_sources.go 提供目标主键详情、保存资料和无计数版本续页，见 docs/client-detail-data-sources.md。
// dashboard.go 的读取与异常分类同时服务 admin 和独立 publicview，见 docs/public-overview.md。
// collection.go 为调度监测采样到期视频并保存半小时历史，见 docs/dashboard.md。
// scheduler.go 读取全目标需求并保护既有调度设置的并发修改，配额参数不入库，见 docs/scheduler-control.md。
//
// 输入：tracker 传入的 source.Video / CreatorProfile 及内容指纹；admin 传入的
// 目标增删改查参数和详情读取请求。
// Raw 视为适配器提供的快照；repo.go 不解析或过滤平台字段，也不记录过滤规则版本。
// 输出：SaveResult、VideoDetail / CreatorDetail、Target 列表；最终写入 SQLite 文件。
// 它不认识：B站端点与 HTTP 调用、调度循环，也不决定"多久查一次"（间隔由调用方传入）；
// 例外是 fingerprint.go 目前按 B站 data 的字段做内容投影，这是已知的平台耦合点。
//
// 上下游关系：
//
//	┌────────────────────────────┐                                  ┌────────────────────────────┐
//	│ tracker                    │                                  │ admin                      │
//	│ 业务快照 / 统一资料        │                                  │ 详情 / 统计 / 目标操作     │
//	└────────────────────────────┘                                  └────────────────────────────┘
//	               │                                                               │
//	               │ Raw             Save / RecordMetric                           │ 读写
//	               ├────────────────────────────────┐                              │
//	               ▼                                │                              ▼
//	┌────────────────────────────┐                  │               ┌────────────────────────────┐
//	│ fingerprint.go             │  8 字节指纹      └──────────────►│ repo.go                    │
//	│ 投影 / 规范化 / 内容指纹   │─────────────────────────────────►│ 事务 / 内容 / 调度目标     │
//	└────────────────────────────┘                                  └────────────────────────────┘
//	                                                                               │
//	                                                                               │ SQL
//	                                                                               │
//	                                                                               ▼
//	┌────────────────────────────┐                                  ┌────────────────────────────┐
//	│ db.go                      │  建连 / 配置                     │ SQLite                     │
//	│ 连接初始化 / PRAGMA / 迁移 │─────────────────────────────────►│ data/bht.db                │
//	└────────────────────────────┘                                  └────────────────────────────┘
//	               ▲
//	               │ 嵌入迁移
//	               │
//	               │
//	┌────────────────────────────┐
//	│ migrations/*.sql           │
//	│ go:embed 迁移脚本          │
//	└────────────────────────────┘
//
// 本包只处理数据落库与指纹计算，不发起网络请求；查询与调度由 tracker 包协调。
// 数据库连接固定为单写者，读取也在同一连接池内串行，避免 SQLITE_BUSY 抖动。
package storage
