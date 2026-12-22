# 本地下载受理与后台交接设计

首期已在本机 Agent 实现。关联[当前下载流程](client-local-download.md)、[下载计划](../PLANs/2026-12-11-本地下载.md)和[通用任务队列计划](../PLANs/archive/2026-12-21-client-task-queue.md)。

**点击下载时先写入 Agent 内存中的 `download_inbox`。** 工作台立即显示「已受理，待转入」。下载模块按原格式保存正式任务后，工作台才显示「已加入下载队列」。两阶段使用同一个 ID。

| 发生的事情 | 待转入的内存请求 | 已交接的下载任务 |
| --- | --- | --- |
| 关闭网页、刷新、浏览器与 Agent 临时断连 | Agent 仍在运行即可继续处理，重连可查 | 继续执行 |
| B 站超时或限流 | 在内存中延迟重试 | 沿用下载模块现有规则 |
| 退出、崩溃、重启 Agent 或关机 | 尚未交接的请求丢失，需重新提交 | 从现有 `downloads.db` 恢复 |

## 首期边界

旧版[提交入口](../client/agent/internal/download/http.go)会在入队前调用 `preview`，串行验证登录和读取投稿详情。[网页](../client/frontend/app.js)等待 25 秒，[平台客户端](../client/agent/internal/bilibili/client.go)单次请求默认超时 15 秒，另有共享限流等待。现由[后台消费者](../client/agent/internal/download/consumer.go)执行两次请求，同一凭据的成功登录结果最多复用 30 秒，显式选择分 P 的预览仍需联网。

首期使用通用内存队列，仅注册下载业务。`download_inbox` 是队列实例名，消息类型为 `download.enqueue`。不新增表、数据库文件、配置段或持久化字段。消息不进入下载模块的 `State`，避免被现有 `save` 随整份 JSON 一同保存。视频、字幕、评论和弹幕仍由[现有下载器](../client/agent/internal/download/queue.go)执行。

## 一次点击如何处理

```mermaid
sequenceDiagram
    participant UI as 工作台
    participant API as 本地 Agent
    participant Q as 通用内存队列
    participant C as 下载请求消费者
    participant D as 现有下载模块
    UI->>API: 提交 BV 和可选的单次选项
    API->>Q: Publish 到 download_inbox
    Q-->>API: 已受理或已存在
    API-->>UI: 返回 ID 和当前阶段
    C->>Q: Receive 领取到期消息
    Q-->>C: 消息和本次领取凭证
    C->>C: 核验账号并联网解析投稿
    alt 解析成功
        C->>D: Accept 按原 ID 提交正式任务
        alt 已保存或已确认同一任务存在
            D-->>C: 正式任务 ID
            C->>Q: Ack 移除内存消息
        else 保存失败
            C->>Q: 保留消息并标明原因
        end
    else 临时网络错误
        C->>Q: Retry 延迟重投
    end
```

由[共享入口](../client/agent/internal/app/runtime.go)启动一个下载请求消费者，由 `Service.Run` 在独立协程运行。前一个投稿还在下载评论时，消费者能继续解析后面的投稿。解析和正式执行仍共用平台请求间隔及冷却规则。提交响应只等待本地校验和内存接收，后台任务使用 Agent 的上下文，关闭网页不取消它。

## 通用队列接口

[taskqueue.Queue](../client/agent/internal/taskqueue/queue.go) 定义投递接口。每个队列使用一种载荷类型，队列不解析载荷。下载模块在组装时提供处理器。未来可以替换队列实现，保持网页和下载业务的调用方式。

| 操作 | 契约 |
| --- | --- |
| `Publish(message) → entry, existing, error` | 按消息 ID 和去重键接收。重复请求返回已有 ID，容量不足立即返回 `queue_full`，不挤掉旧消息 |
| `Receive(ctx) → delivery, error` | 等待可执行消息，返回消息和本次领取凭证。领取后标记在途，仍保留消息。没有工作时等待唤醒、最近到期时间或取消 |
| `Ack(token) → error` | 仅确认当前有效投递。重复确认不影响其他投递，旧凭证不能删除已重新领取的消息 |
| `Retry(token, due, reason) → error` | 释放本次领取，按到期时间重新排队。等待期间允许处理下一条 |
| `Fail(token, reason) → error` | 记录可展示的失败原因，停止自动投递，允许手动重试或移除 |
| `Defer / Current` | 延期且不消耗网络重试次数，或确认领取凭证仍有效 |
| `Lookup / List / Control / Close` | 查询快照，按 ID 置顶、暂停、继续、取消或手动重试。暂停或取消使旧领取凭证失效 |

消息只包含 ID、类型、版本、去重键、创建时间、最早执行时间和载荷。尝试次数、状态、领取代次和脱敏原因由队列维护。内存实现使用互斥锁保护按 ID 索引的记录和待执行顺序，配合定时器和唤醒通道。通道仅作通知，消费者从记录中领取消息。默认按提交顺序执行，跳过暂停、在途和未到期项。[下载受理](../client/agent/internal/download/intake.go)限制请求体和序列化选项各 64 KiB，队列上限 256 条，消息版本为 1，在途、延迟和待人工处理的消息均占容量。

## 下载处理器负责的业务规则

1. **冻结选择。** 根据[下载设置](../client/agent/internal/download/settings.go)校验内容、画质、评论和字幕选项，已有档案沿用原目录。快捷提交保留「全部分 P」或「仅 P1」，后台再展开。显式页码必须为正且不重复，可附预览时的 CID，后台发现变更时要求重新选择。后续修改默认值不影响已受理请求。
2. **绑定账号。** 使用[本机会话](../client/agent/internal/scanner/service.go)的已知 UID 或当前进程内的会话代号，消费者按需读取 Cookie。无 Cookie 时保留现有提示。核验前后校对会话，换号后将请求标为转入失败并丢弃旧结果，恢复原会话后可重试。消息、回执和日志均不携带 Cookie、请求头或临时鉴权地址。
3. **去重。** 在下载侧串行核对内存请求与现有活动、暂停任务。同 BV、相同账号、目录和生效选项复用原 ID，冲突则提示。新网页可发送 `Idempotency-Key`，同一提交重发沿用原键，进程内保存最近 256 组键与 ID 的对应关系。重启后先查正式队列，避免未确认的请求被自动重复提交。
4. **接管。** 下载侧 `Service.accept` 负责构造和保存任务。使用预分配的 ID 和冻结的选项，不重新读取默认选项。按 ID 复核正式记录，已接管的同一任务直接返回原 ID。写入成功后再确认内存消息，无需等媒体下载结束。网络调用期间不持队列锁。
5. **处理交接竞态。** 内存确认与数据库保存不能组成同一事务。保存失败时保留请求，提交结果不明时先按 ID 核对数据库。保存后确认失败只补确认，不能重复建单。页面按 ID 合并，两处都存在时优先正式记录。若已保存但确认前进程退出，重启只恢复正式任务。
6. **控制和退出。** 接管前再次核对领取凭证。暂停、取消和接管按同一 ID 串行，已接管的操作转给下载器。切换工作目录前停收并等待在途接管结束，如仍有内存请求则提示先处理或取消，避免带到新目录。正常退出前显示未转入数量及丢失风险，强制退出无法保证提示。

## 网页兼容和故障反馈

| 入口 | 当前行为 |
| --- | --- |
| `POST /api/downloads/quick` | 仍只需 `BV`，保留 HTTP 200 和 `id`、`existing`、`status`，补充 `stage` 与 `volatile` 标识 |
| `POST /api/downloads/preview` | 显式查询分 P，不创建消息 |
| `POST /api/downloads` | 显式提交保留原 `id`，也返回受理阶段，无需同步重复预览 |
| `GET /api/downloads`、`GET /api/downloads/{id}` | 将内存消息投影为临时行，未解析时使用 BV、空的 `Info.Pages` 和 `Items` 数组。响应增加 `Stage`、`Volatile`、`Message` 和可选的 `NextAttemptAt`，不写回正式队列 |
| `POST /api/downloads/{id}/{action}` | 由 Agent 按当前归属路由操作，内存请求取消后移除，正式任务沿用现有历史记录 |

- 保留回环、会话、同源和 CSRF 校验。[下载页](../client/frontend/downloads.js)和 [UP 卡片](../client/frontend/creator-videos.js)显示「待转入」「解析中」「等待重试」或具体错误。只有已核实的本地媒体才显示「已下载」。队列满时提示稍后再试，未收到提交应答时显示「结果待确认」并在重连后查队列。
- 临时网络错误会在首次失败后间隔 5、15、60 秒重试，最多再试 3 次。限流按[共享冷却](../client/agent/internal/bilibili/throttle.go)或更晚的上游要求推迟，冷却中不消耗网络重试次数。权限、账号、磁盘问题保留原因并等待人工处理。正式任务交接后只走下载器原有重试。
- [公共总览](../client/frontend/library.js)刷新失败只提示数据未更新。平台超时只影响对应任务。连续 3 次本地传输失败才提示 Agent 中断，成功后立即恢复，未授权则立即要求重新连接。渲染错误单独报告。

## 限流试验和后续迁移

默认保持 `scheduler.min_request_interval_ms=1000`，验证上游被阻塞时仍能立即受理。再用[现有配置](../client/agent/internal/library/background_config.go)单独比较 800 ms，理论稳态上限由每分钟约 60 次变为 75 次。比较受理延迟 P95、转入耗时、限流等待、超时和成功率，出现限流或退化即停止提速并恢复原值。100 ms 是无锁竞争时的受理 P95 目标，模拟登录阻塞并持有正式队列锁时，两组各连续受理 255 个不同请求，P95 均约 1.5 毫秒。虚拟时钟下连续解析 6 次，均为 1 次登录和 6 次详情，累计等待分别为 6 秒和 4.8 秒。该结果不代表真实平台吞吐。见[故障与时序测试](../client/agent/internal/download/intake_test.go)。

`GET /api/downloads` 返回的 `Inbox` 包含当前深度、容量、受理和拒绝计数、重试与冷却次数。最近一次受理耗时 `LastSubmitUs` 用微秒。领取时的消息年龄、平台限流等待、HTTP 请求、正式保存和媒体子进程耗时分别见 `LastQueueMs`、`LastGateMs`、`LastHTTPMs`、`LastSaveMs`、`LastTransferMs`。各字段独立更新，可能来自不同请求，重启清零。

未来需要跨重启保留未交接消息时，再实现持久化适配器。保留稳定 ID、业务端幂等接管和接管后确认的顺序，增加租约超时回收。替换时还须验证查询和控制能力。通用队列只负责交付请求，下载进度与历史继续归下载模块。
