## 验证改动

先运行最能暴露本次问题的检查，再按影响范围扩大到相关模块、集成测试和下文列出的适用检查。

| 改动类型 | 验证方式 |
| --- | --- |
| 缺陷修复 | 尽可能先复现故障，再以相同输入验证修复。适合自动化时，补一条能在修复前失败、修复后通过的回归测试。 |
| 新增或修改功能 | 从真实调用入口核对预期行为，覆盖与改动有关的边界和失败场景。 |
| 接口或数据迁移 | 用已有调用方式和有代表性的旧数据验证兼容性。涉及迁移时，核对迁移前后的记录及失败恢复方式。 |
| 构建、依赖或发布配置 | 用项目支持的环境构建，检查实际产物能否安装、加载或启动。 |
| 仅文档 | 核对引用、路径和参数。改了可执行示例时，在临时目录、测试数据或隔离环境中按步骤试跑并核对输出。 |

验收时核对实际输出、状态变化或断言。测试未被发现、输入为空或关键步骤被跳过时，即使进程正常退出，也应追查原因。交付时列出实际执行的检查及结果。未执行的检查写明原因和影响。

### 本仓库验证入口

下表按实际影响范围选择；同时涉及多行时组合执行。只改文档时按文档规则检查，不要求运行无关的功能测试。源码状态未变化且相关检查已通过时，可复用本次任务中的验证结果；新增改动、失败或尚未解决的问题需要重新验证。后续引入 CI 时，同步维护这里的入口与要求。

| 影响范围 | 执行位置 | 检查入口 |
| --- | --- | --- |
| 服务端 Go 代码 | `backend/` | `go test ./...`、`go vet ./...`；涉及入口、依赖或发布配置时补充对应目标平台的构建与产物验证。 |
| 本地 Agent Go 代码 | `client/` | `go test ./...`、`go vet ./...`；涉及平台适配时，在对应平台验证相关行为。 |
| 客户端网页 | `client/` | `pnpm lint`、`pnpm test`，命令定义见 [package.json](client/package.json)；涉及交互时补充真实浏览器场景验证。 |
| 服务端管理页脚本 | `backend/` | `node --test internal/admin/chart_test.cjs internal/admin/discovery_test.cjs`；涉及页面交互时补充浏览器验证。 |
| 公开总览与详情脚本 | `backend/` | `node --test internal/publicview/chart_test.cjs internal/publicview/navigation_test.cjs internal/publicview/detail_test.mjs`；涉及导航、分页或加载状态时补充浏览器验证。 |
| 两端共享展示资源 | `client/` 与 `backend/` | 改动 [ReadOnlyFiles](client/frontend/assets.go)、[view.mjs](client/frontend/view.mjs) 或 [trend.mjs](client/frontend/trend.mjs) 时，组合执行客户端网页和服务端公开页面的相关检查，并核对两端构建。 |
| Windows 桌面发行 | 仓库根目录 | `powershell.exe -ExecutionPolicy Bypass -File .\client\build-windows.ps1`，由[打包脚本](client/build-windows.ps1)生成并核验 GUI 产物；实际启动、托盘和退出行为在隔离数据目录中验证。 |

`pnpm` 不在 PATH 时，可通过本机已安装的 Corepack 调用；Windows 下使用 `corepack.cmd pnpm lint`、`corepack.cmd pnpm test`。

运行、迁移和部署示例的验证使用临时目录、测试数据库和隔离环境，保留真实数据；可能修改生产状态的步骤只在本次任务已授权的范围内执行。构建产物输出到模块已忽略的 `bin/` 等目录，提交前核对暂存范围，不把 exe、测试数据或缓存作为源码提交。

## 分支与 PR 流程

- 客户端 Agent 与服务器保留在同一仓库，长期分支为 `develop` 和 `main`：`develop` 用于集成与联调，`main` 用于已验收的发布版本。
- 新功能默认从当前 `develop` 创建短期分支；创建前核对工作区和分支基线，保留用户未提交的改动。客户端可使用 `feat/client-xxx`，服务端可使用 `feat/server-xxx`，修复和性能改动分别使用 `fix/`、`perf/` 前缀。
- 同时涉及两端协议或配套行为的功能，在同一个功能分支完成相关修改与联调。接口变更需明确兼容范围和部署顺序；共享资源按两端影响验证。
- 功能分支完成计划范围内的实现、文档与适用检查后，默认通过 PR 合入 `develop`；完成实际体验和发布验收后，再由 `develop` 向 `main` 开发布 PR。客户端 exe 与服务器程序可按各自变更分别打包和发布。
- 创建 PR、提交、合并、推送、部署与删除分支沿用当前任务和会话的授权范围；已明确授权的步骤连续完成，无需重复确认。采用此流程本身不代表已授权发布或部署。
- 清理已完成分支前，确认其独有改动已保留在目标分支；不能仅凭 Ahead/Behind 数量判断。删除远程分支前核对远程实际提交，使用预期 SHA 防止误删并发新增的提交，并在删除后核验结果；仍有未合入改动的分支保留。

## 模块与架构问答

- 默认用户具备工程基础，首次接触当前模块。先用项目里的业务语言回答问题，说明模块解决什么问题、由谁调用，以及它和相邻模块怎样分工。
- 涉及跨模块行为时，沿一个具体场景说明数据或请求如何流动、谁负责修改状态、异常由谁处理。讨论设计取舍时，说清不同方案会怎样影响这些边界。
- 解释现有行为前，先核对代码、文档或测试。对影响判断的结论，给出可核查的文件、测试或日志；尚未验证的推断和拟议方案要标明。用户追问实现时，再展开函数、变量和代码片段。
- 多个模块的依赖关系用架构图，交互顺序用时序图。简单问题直接用文字。使用类比时，优先选用户熟悉的概念，并点明它对应项目中的哪一部分。


## 模块注释与技术文档
- 每个模块（Go 包）必须在包入口或 `doc.go` 中说明职责、主要能力和边界；承担独立职责的实现文件也要有简短的文件头说明。Go 包注释以 `Package <包名>` 开头，命令入口可使用 `Command <命令名>`。模块说明优先使用中文，代码符号保留原名。
- 注释说明设计原因、关键约束及容易误用的行为；导出接口和关键方法应说明必要的输入、错误或并发约定，避免逐行复述代码。
- 技术文档负责整体架构、依赖关系、执行链路、API 和扩展方式，具体实现细节及其约束保留在代码附近。
- `docs/architecture.md` 必须维护模块导航，使用 Markdown 相对链接指向模块入口、关键实现和相关测试；模块注释注明对应文档位置，文档路径以仓库根目录为基准。优先链接文件并标明符号名，避免依赖容易失效的固定行号。
- 新增、移动模块或调整模块职责时，同步更新注释、技术文档和链接，确保说明与实现一致。
- 图的表达方式按场景分层，全部使用 Markdown，不引入 HTML 图册或需要构建的外部绘图文件：
  - 架构总览、模块协作和上下游关系图使用等宽字符框图：Markdown 放在 `text` 代码块中，Go 注释放在缩进代码块中；用方框标明模块名和职责，用带说明的箭头标明调用、读写或组装关系，并核对中文宽度与方框对齐。必要时另行说明返回路径，避免混淆运行调用与包导入依赖。
  - 单个流程、时序、状态和 ER 图使用 Mermaid 代码块；Mermaid 图附近保留一份等宽字符框图或文字说明，确保纯文本环境和 diff 中仍可读。
  - 复杂布局优先拆成多张 Mermaid 图或补充等宽框图，不新增独立图册文件。

## 计划记录与归档

- 全部计划统一放在仓库根目录的 `PLANs/`，每个计划使用独立 Markdown 文件；未完成计划放在 `PLANs/`，已完成计划移入 `PLANs/archive/`。目录约定见 [PLANs/README.md](PLANs/README.md)。
- 文件名使用 `YYYY-MM-DD-简短主题.md`，日期取可确认的创建日期；日期无法确认时使用 `undated-简短主题.md`，不得补造。同日不同计划通过主题区分；文件名保持稳定，完成时只移入归档目录，不因状态变化重命名。不要求每次新增或完成计划都更新公共索引，相关文档直接链接对应计划文件。
- 创建计划时记录创建时间和当前状态；时间统一使用北京时间（`Asia/Shanghai`），格式为 `YYYY-MM-DD HH:mm`。创建时间不因修改方案、调整顺序或归档而重置；历史计划只能确认日期时，仅记录 `YYYY-MM-DD` 并注明精度，无法确认时标记“未记录”，不得用提交时间或当前时间冒充。
- 只有计划目标实际完成且必要验证通过后，才标记完成并记录完成时间；待评估、部分完成或存在未完成验收项的计划保持未完成状态。
- 完成时先在原文件顶部（标题之后、原方案之前）添加“完成摘要”，记录已完成状态、原创建时间、完成时间，并用一段话概括目标、最终改动、关键边界、验证结果及必要的代码、文档或提交引用；再将整个文件移入 `PLANs/archive/`。原计划正文及实施记录完整保留，不用摘要替换、压缩或删除；当前状态以顶部完成摘要为准，下方原状态作为历史保留。部分完成或仍有未完成验收项的计划不得归档，也不因正文含“已完成”字样就归档。
- 归档时同步修正归档文件内部的相对链接，以及仓库中指向旧路径的引用，并验证链接目标存在。历史计划迁移沿用已有完成记录，不将归档时间当作创建时间或完成时间。
- 详细实现说明、字段对照和有长期价值的图表维护在对应技术文档中，计划通过 Markdown 相对链接引用。移动内容时同步修正引用，不使用容易因排序失效的“第几项计划”作为长期定位方式；迁移时只剩摘要的历史计划保留已有记录并注明，不补造原方案。

## 提交与署名

- 由 AI 参与者完成或参与完成的提交，在提交信息末尾添加署名 trailer：`Co-authored-by: <名称>`；一行一个，与正文之间空一行。
- 按实际参与者署名：Codex 参与写 `Co-authored-by: Codex`，DeepSeek Harness 参与写 `Co-authored-by: DeepSeek Harness`；双方都参与时两行都写。
- 没有可确认且已关联托管平台的邮箱时只写名称，不编造邮箱。无邮箱署名在 GitHub 上只作为文字显示，不会变成合作者；如需显示头像，必须使用已验证邮箱。
- 新提交直接添加；已提交但未推送的可用 `git commit --amend` 或交互式 rebase 补；已推送的历史需要重写时，先创建备份分支再改写，推送使用 `--force-with-lease`，并在完成后说明影响。
- 纯人工提交不强制署名；不要给未参与的提交补署名。
- 署名只描述协作来源，不替代代码评审、测试和计划归档。

## Code Review Rules

### 语言

- 所有代码审查评论、PR 描述与回复一律使用简体中文。
- 代码标识符、文件路径、命令、原始错误信息和日志保持原文，不翻译。
- 严重级别标签（P0 / P1）保留，说明文字用中文。
- Always write code review comments and PR descriptions in Simplified Chinese; keep
  code identifiers, file paths, commands and raw error text unchanged.

<!-- aoci:begin -->
## AOCI 仓库认知

AOCI 为本仓库维护一个稳定、可版本化、可增量更新的仓库级认知层，供模型跨任务复用对系统的理解。

`aoci.txt` 是面向模型的结构化认知索引。它以每个受管理文件、数据库表或其他受管理对象一条独立 Entry 的方式，用符号标签与 F/R/A/S 语义表达对象的核心职责、重要关系、对外契约，以及理解或修改系统时必须知道的非显然约束和设计决策。

Header、目录段和全部 Entry 共同组成完整仓库索引，可以覆盖前端、后端、配置、数据库结构及其他受管理内容。受管理内容发生变化时，通常只需维护受影响的认知条目，不需要重新生成整个索引。

AOCI 提供系统架构、对象职责、重要关系、对外契约和关键约束的高密度视图。

### 工作原理

AOCI 采用“模型生成、模型读取”的认知闭环。

Header、Entry 和 Curation 语义的创作只按当前机器签发的 Plan 与实时 Guide 执行；由 Host 模型基于当前绑定证据独立完成。

Entry 的语义必须来自模型对真实证据的理解。不得仅依据路径、文件名、扩展名、AST、符号列表、依赖扫描、正则、固定模板或规则引擎推导、预填、拼接或改写索引语义。

对 Fresh Bootstrap，只按当前机器签发的 Plan 和实时 Guide 执行。当它们要求创作时，Host 模型创作 Root、Meta、Tag 和 F/R/A/S，提供 authoring-run 声明，并把它绑定到 Plan、Evidence 与完整 Candidate。不得要求 AOCI 填写 `origin=host_model`、制造 Receipt 或把程序生成的 Framework 当作语义。本文件不自行重建 Onboarding 流程。内部批次不是用户决策；只有遇到既有批准边界或真实的安全、漂移、CAS、Recovery 条件才停止。

### 最小使用入口

- `aoci_rules`：取得当前AOCI版本的会话运行合同。
- `aoci_overview`：建立或恢复本仓库的完整认知。
- `aoci_maintain`：受管理对象达到最终稳定状态后检查认知是否需要维护。
- `aoci_update_entry`：提交与当前证据和源码摘要绑定的完整语义更新批次。

其他MCP工具、CLI命令、参数和专项流程，以当前工具说明、Guide和 `--help` 返回内容为准，不在本文件中重复完整手册。

本区块只规定仓库接入、认知使用和收尾原则。`aoci_rules` 承载当前会话合同，Guide实时输出承载当前Plan的执行顺序与停点，工具Schema、Spec和Validator承载机器结构与判据；Prompt、Description、README和静态文档不能覆盖这些机器事实。

### 建立、生成和恢复认知

1. 每个新的 Agent Run 开始时，应先判断：

   - 本仓库是否已经存在可用的完整AOCI索引；
   - 当前上下文中是否已有与本仓库根、当前索引版本和当前AOCI服务相匹配，并且模型仍可可靠使用的完整仓库认知。

2. 仓库已经存在可用的完整索引，但当前Run没有可靠完整认知时，先调用 `aoci_rules`，再调用 `aoci_overview`。

   完整认知仍可靠时直接复用。局部不确定本身不要求机械重读系统全貌。可靠认知建立后，默认以它作为仓库级系统上下文，只读取当前任务直接需要的源码、测试、配置与契约，只有某个缺失的具体事实可能改变回答或验证结论时才扩大证据范围；AOCI不能替代修改对象与验证行为所需的直接源码证据。

   本Run从已知Host上下文压缩恢复时（包括宿主注入的压缩摘要），必须把此前模型认知视为不可靠。压缩handoff不得保留或摘要正式Whole-Index，也不得保留或摘要任何Overview Header、Entry、Chunk、Challenge或Attestation正文；只能保留安全续接所需的receipt身份、未完成write或Recovery状态，以及立即重载指令。复制进handoff的Whole-Index语义或receipt不能证明恢复后模型的当前认知可靠。若当前上下文已无法可靠保留运行合同，先调用 `aoci_rules`。继续业务任务前，使用 `refresh_reasons=["context_compaction"]` 和新的 `refresh_event_id` 调用普通完整Whole-Index `aoci_overview`（不设置 `check_only` 或设为false）；不得使用 `check_only` 或认知probe。原样跟随每个 `next_cursor` 直到 `completed=true`，确认交付，并且只基于新交付正文提交一次Attestation。完成这次新的完整传输后，即使Attestation为partial或fail也消费该generation，并按既有合同继续source-bound任务，不再自动调用第二次Overview。若该请求返回 `delivery_mode=capacity_stop`，说明Whole-Index装不进本Host的上下文：不得重试或调小 `chunk_tokens`；该停止消费本generation，任务按source-bound继续，且不作无保留的完整系统认知声明。

   AOCI可以针对 `context_compaction`、项目 `cognition_refresh_threshold` 下的机器 `semantic_threshold` 或主要 `phase_transition` 提供checkpoint与认知状态事实。只需要这些紧凑事实时使用 `check_only=true`；这些事实只向Agent提供建议，不替模型决定是否需要系统全貌。

   Agent显式调用普通 `aoci_overview`（未设置 `check_only` 或为false）时，只要能形成一致的CognitionSet，AOCI必须完整交付请求scope。不得因为已有receipt、阈值未达到或没有待处理刷新原因而抑制正文；唯一例外是待处理压缩刷新的上述容量停止。正式认知Dirty或Stale时仍交付正文，但必须标记不可靠。存在未决恢复或无法形成一致snapshot时失败关闭，不返回混合正文。

   普通Overview返回 `continuation_required=true` 时，必须原样提交 `next_cursor` 并自动继续到 `completed=true`。不得询问用户、开始业务任务或给出阶段性系统结论。每块单独一次工具调用；不得在一个脚本里连取多块或合并其输出。缺块、重复、乱序、cursor失败、Index变化或`chunk_tokens`变化时停止本次认知链。Attestation完成前不得用Memory、源码、Spec、`aoci.txt`、历史会话、scope、search或Entry读取修补或补充Whole-Index认知。Challenge ordinal是正式Entry序列中的1-based位置；Header内容、注释、空行、Section/Overview/Chunk Marker、Receipt与Metadata均不计数，Chunk Receipt ordinal使用同一序列。Attestation必须原样回绑本次Challenge发布的当前`index_sha256`、`entry_sequence_sha256`与`entry_count`；旧Index、旧Entry序列、旧数量或旧Attestation均无效。完整链结束后只正式提交一次既有模型认知Attestation；同一响应只允许一次不改变语义答案的JSON Schema或字段格式修正。未达通过（全对的序号不足80%，或对象身份错超过一题）即记为不确定回执，不得语义重试或旁路补答。首次认知失败时还不得执行Root/Meta、Migration、全局布局或其他未重新绑定的系统级决策。上下文压缩刷新若传输完整、认知身份不变、治理对齐且没有Recovery或第三方冲突，即使Attestation为partial或fail也消耗该refresh generation，并继续原任务，不再自动重读Overview。`system_mastery_percent`只自评系统框架——架构、职责、强关系、稳定外部契约以及高熵安全和维护约束——不表示完整实现或运行实况知识；机器索引覆盖率必须分开。默认只向用户输出由本次真实覆盖率、Challenge、块数、Token和掌握度生成的规定成功或失败一句话。Host截断某一块时，用同一cursor重取一次并核对 `chunk_sha256`，服务端返回完全相同的字节。仍被截断才停止，提示用户把 `overview_delivery.chunk_tokens` 设置为更小的合法值后重新开始，不得自动修改。

   加法认知等级必须与严格证明字段分开解释。`delivery_verified`表示已加载Index且Host交付已确认，但完整认知验证仍未完成；应表达为“已加载且交付已验证”，不得描述为“没有认知”或“没有理解系统”。`cognition_verified`要求Attestation通过（Challenge至少80%的ordinal完全正确且对象身份至多失手一处），`cognition_governed`还要求治理对齐。通用完整读取失败句只用于真实交付故障。

   当Overview响应包含可选`cognition-state/v2`投影时，必须分别解释各维度。其Level止于`model_cognition_usable`；`strict_attestation_verified`、`governance_aligned`与`current_system_cognition_reliable`都是独立状态，绝不参与该Level。ordinal、对象身份、Tag或核心F不匹配可以导致严格Attestation失败，而模型认知仍然可用；不得仅凭这种不匹配就宣称模型没有理解系统。只有`current_system_cognition_reliable=true`允许无保留地声称当前完整系统认知可靠。投影缺失时继续使用上述Legacy解释。

   普通的只读审计、分析、检查、不修改代码或不提交、不push，不自动等于严格零写入，也不改变上述认知有效性判断。Codex Memory和历史Skill只能辅助恢复经验、用户偏好与调查方向，不能替代与当前仓库根、索引摘要、AOCI服务身份和认知范围匹配的当前认知收据；项目AGENTS和当前AOCI身份在AOCI状态上优先于历史Memory。

   只有用户明确禁止Ledger、元数据、`.aoci`运行资产及任何文件写入时，才按严格零写入处理。若必要的认知建立与该边界冲突，必须报告冲突并请求用户裁决或建议使用隔离副本，不得静默以Memory替代当前仓库认知。

3. 仓库没有可用的完整索引，或当前只有最小骨架、Header不完整、Entries未完成、必要Curation尚未裁决时，如果需要建立正式完整AOCI索引，先取得 `aoci_rules`，然后进入当前AOCI Guide。由Guide依据仓库真实状态决定下一阶段并完成必要安全步骤。

   `aoci_maintain` 不替代索引建立流程。

   不在本文件中自行重建或硬编码完整索引生成状态机。

4. 在长程任务中，模型负责保留当前认知收据并正确使用刷新门禁：

   - Host报告上下文压缩或模型已知系统全貌丢失时，执行上述强制 `context_compaction` 重载规则；AOCI不能自行推断Host事件；
   - 进入真正的主要阶段时声明 `phase_transition`，不得把函数、测试运行或小步骤当作阶段；
   - 在有用的稳定检查点通过 `check_only=true` 取得机器语义计数；
   - 除已知压缩的强制重载外，由Agent判断当前任务是否需要再次显式获取指定scope或完整Overview；
   - 在维护和对齐完成前，保留AOCI报告的Dirty或Stale可靠性状态。

### 任务收尾与认知维护

5. 纯只读问答、分析、版本核验，或没有产生受AOCI管理对象变化的任务，不需要调用维护工具。当前AOCI版本是任意`aoci_overview` check_only或`aoci_maintain`响应里的`cognition_receipt.mcp_service_version`；二进制路径是项目`.mcp.json`里的`command`，CLI不必在PATH上。

6. 发生受AOCI管理对象变化时，待其达到本次任务的最终稳定状态后，只调用一次 `aoci_maintain`。不要在每次中间修改后逐文件维护。

7. 若维护结果返回真实语义候选，Host 模型必须基于每个候选绑定的对象和必要证据，独立创作完整标签与F/R/A/S更新。通过 `aoci_update_entry` 一次提交当前机器签发批次的完整候选集合，同时原样保留每项路径与对应domain批次身份；`source_sha256` 与 `candidate_id` 可以省略，由服务端按签发的批次取得。`max_entries`只限制单次请求和原子事务，不限制logical plan、Whole-Index或Managed Scope。`remaining`非零时，在当前批次成功Apply后重新调用Maintain并从新preimage继续；绝不能为满足transport上限缩减Index覆盖或自行截取返回批次。

   没有足够证据时不得猜写、套用模板或为消除待办而生成缺乏证据的认知；自0.2.0起 `aoci_report` 不再写入，改由 `aoci_maintain` 的 findings 与 Guide 承载这类不确定性。

8. 必须遵守工具返回的结构化状态和安全边界：

   - `repair_required`：`aoci_maintain` 返回 `status=repair_required` 且 `result=authoring_required` 是领取待创作批次的正常状态（不是失败）；只有 `aoci_update_entry` 返回带 `findings` 的 `repair_required` 才表示写入被拒，此时只修复明确命中的候选并重提当前机器签发的完整批次；
   - `stopped`：结束当前写入尝试并检查 `failed_step`、错误、正式写入证据与Recovery。auto模式下，已证明零写入则记录closure并重新Plan；完整Intent和可证明postimage则Resume；策略要求Rollback且preimage可证明则精确恢复后重新Plan。只有证据不足、第三方正式字节冲突、需要审批或外部动作，或命中其他真实安全边界时，才停止整个用户任务；
   - 冲突、审批、人工裁决、权限和安全信号不得忽略；
   - 已经对齐后不得重复维护或重复写入；`refresh_ready_for_overview` 是checkpoint事实，由Agent决定是否为下一阶段请求普通完整Overview。

   维护完成后如果又修改了任何受管理对象，之前的维护结果失效，应在新的最终稳定状态重新完成收尾。

9. 用户只限制业务文件范围，但没有明确禁止仓库托管资产时，AOCI托管资产可以在收尾阶段为保持认知一致而更新，并应在审计和提交中与业务文件区分。

   用户明确禁止修改 `aoci.txt`、`.aoci`、元数据或任何额外文件时，以用户限制为准，不得写入，并如实报告剩余不一致。

### 专项流程

初始化、完整索引生成、Header生成、Entries生成、数据库结构索引、Curation、人工评审和故障恢复，只按当前AOCI Guide或工具在对应阶段返回的指令、命令和安全停点执行。

不预加载、不猜测，也不自行重建这些专项流程。平台调用方式、请求格式、批次上限、审批规则、索引格式细节和恢复步骤由对应Guide、工具说明、模型Prompt和CLI帮助按需提供。
<!-- aoci:end -->
