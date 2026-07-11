## Context

蓝图 06 定义了 Agent 接口的完整形态：两种调用姿势（高层"给意图要结果" / 低层"自己一步步驱动"）、13 个核心 MCP 工具契约（`explore_task`/`run_skill`/`search_skills`/`get_skill`/`diff_skill`/`observe`/`act`/`extract`/`generate_template`/`run_batch`/`open_session`/`close_session`/`approve`）、与 Skills 概念对齐（manifest 即发现入口）、错误与升级语义（`SKILL_NOT_FOUND`/`NEEDS_HUMAN`/`NEEDS_APPROVAL`/`TIER_ESCALATED`/`BUDGET_EXCEEDED` 显式回环）。蓝图 10 §2 把它定位为 inbound 方向（Agent → 底座），与 outbound（Cognition Port）刻意对称——Cursor 这类 Agent 既是 inbound server 的 client、又是 outbound 回调的被调方。

上游现状：

- **M0 `cognition-port-contract`（已实现归档）**：`internal/cognition/session.go` 冻结了 `CallerSession{CallerID, AdapterName, Present}` / `CallerSessionSource` 约定（文件头注释"类型归 inbound MCP 骨架桩拥有、由 M5 mcp-agent-interface 的实现填充"）；`mcpstub.go` 的 `MCPServerStub` 占住组件位置（Name `mcp-server`、Start/Stop 空、`SessionForRun` 恒 not found），注释明文"完整 MCP 工具面与真实会话表属 M5 mcp-agent-interface"且"MUST NOT 含任何 MCP 工具实现、不监听端口"；`cmd/praxisd/main.go:115` 以 `cognition.NewMCPServerStub()` 注册。`Router.Dispatch` 的三分支路由 + 脱敏/裁剪/校验/护栏/审计单点编排已实现。
- **M1 `explore-record-crystallize` / `replay-interpreter-zero-token`（已实现归档）**：`orchestrator.ExploreService` 提供探索 Run 会话模型与 CreateRun/Observe/Act/Extract/MarkStep/Complete/Abandon 全套原语（explore spec 的 I-6 边界 requirement："底座 SHALL NOT 在探索链路内实现或托管任何 Planner-Actor-Validator 推理循环……无 Agent 驱动时原语仍可用，供程序化/测试驱动"）；`interpreter.Interpreter` 提供 0 Token 回放与 `RunContext` 的 `token_cost` 计量/零断言。
- **M0 `skill-registry`（已实现归档）**：`Registry` 接口只有按 `skill_ref` 精确读（`GetSkill`/`GetVersion`/`ListVersions`/`GetDiff`），**无清单枚举**；其"存储 schema 可移植" requirement 禁止调用方绕过 Go 接口直查 SQLite。
- **M4 同期提案**：`orchestration-governance` 的 orchestrator spec 明文"Run Manager 收到一个 `run_skill` 回放请求"走准入→会话→回放，且"MCP `approve` 工具面不在本能力（属 M5 `mcp-agent-interface`）"，observability 提供待批可见性；`batch-parameter-template` 的 design 明文"本 change 暴露进程内 Go 接口……是 M5 `mcp-agent-interface` 的 `generate_template`/`run_batch` 工具的直接落点（返回形状按蓝图 06 预留 `batch_id, summary, export_ref`）"。**两者均未实现**（`internal/runmodel` 不存在、`internal/batch` 为占位）。
- **M5 同期提案 `agent-driver-adapters`**：其 design "Boundaries and Ownership" 冻结了 Cursor 双角色的接线约定——"`mcp-agent-interface` 实施时 MUST 让其会话对象同时满足 `cognition.CallerSessionSource`（M0 已冻结，供路由判在场）与本 change 的 `CallbackSessionSource`（供回调执行）"；其 D2 已论证引入官方 MCP Go SDK（"一次引入两处复用，届时 server 侧同样需要"）；其 D3 选定 Cursor outbound 经同一 inbound 会话的 MCP 反向请求（sampling 类），真实会话 gate 在本 change（其 tasks 6.2）。
- **M0 `config`（已实现归档）**：顶层段含 `adapters`（"inbound 适配器占位段，默认空"）——M0 已为本 change 预留配置落点；"未知顶层字段报错"约束意味着不消费占位段就得 MODIFIED config。
- **M0 `daemon-runtime`（已实现归档）**：组件占位替换是其 spec 预期模式（"后续变更以替换实现的方式接入，SHALL NOT 要求修改生命周期机制"）。

约束（不可违背）：

- **I-4**：`run_skill`/`run_batch` 默认 0 Token，`cost > 0` 必附 `heal_events`；`observe` 采集本身 0 Token；检索/查看/模板工具全程零 LLM；工具面唯一认知调用点是 `explore_task` 泵，Token 只发生在 Agent 侧且经 cognition 审计计量。
- **I-5**：机密永不出现在工具入参，最多 `%vault:...%` 引用；工具面零 Vault 解引用调用边；日志/留痕/返回值只见占位。
- **I-6**：底座不内置 Agent——MCP 是 inbound，思考在 Agent 侧；`explore_task` 的全部决策经 Cognition Port 回 Agent；无 Agent 驱动时低层工具与确定性高层工具仍可程序化调用；MCP server 禁用/无会话时确定性能力零影响。
- **I-1**：工具面不依赖具体驱动库（全部经既有能力间接触达 `BrowserNode`）。
- **接口冻结**：`CallerSession`/`CallerSessionSource`/`Port`/`Router`/`Adapter`/`Component` 零修改；`CallbackSessionSource` 定义权归 `agent-driver-adapters`；`Registry` 只做向后兼容的只读扩展。
- **roadmap**：本 change 承载 `mcp-server` 与 `agent-tools` 两个 capability，验收 SC6。

stakeholders / 下游：M5 里程碑验收（SC6 本体，连同 `agent-driver-adapters` 构成 SC6/SC9 完整闭环）；`agent-driver-adapters`（Cursor 回调适配器的真实会话 gate）；`service-mode-multinode`（M6，本地 UDS/loopback → mTLS 只换传输的语义单源基础）；驱动本项目的本 AI（SC6 的验收执行者即第一用户）。

## Goals / Non-Goals

**Goals:**

- 落地 inbound MCP Server 本体：协议面（官方 MCP Go SDK）、默认 loopback 监听（可配 UDS）、工具注册单一入口、组件占位替换、消费 `adapters` 配置占位段。
- 落地真实会话表：MCP 会话登记 + Run 发起归属，实现 `CallerSessionSource`（attached 路由生效）并满足 `CallbackSessionSource` 双接口约束（Cursor 双角色接线）。
- 落地 13 个工具的语义实现：高层 7 个（含 `explore_task` 零决策认知泵与 `run_skill` 0 Token 承诺）+ 低层 6 个，全部薄封装既有/同期能力。
- 落地本地 REST 程序化调用面（工具语义单源、无 Agent 可用）与统一错误升级语义信封（六语义码显式回环）。
- 机器强制 I-4/I-5/I-6 的接口半边（守护测试 + 静态校验），跑通 SC6 三旅程 e2e。

**Non-Goals:**

- 不实现 outbound 适配器与 `CallbackSessionSource` 接口定义（属 `agent-driver-adapters`；本 change 只实现该接口）。
- 不实现探索/结晶/回放/自愈/批量/Run 模型/准入/审批机制/Vault/观测本体（各归其 change；本 change 是纯 inbound 封装层，零业务逻辑复制）。
- 不修改 explore 三原语本体与其 spec（低层工具是 inbound 暴露；`explore_task` 泵是原语消费方，见 D4）。
- 不做服务化多节点、mTLS、远程监听（M6 `service-mode-multinode`）；不做 gRPC 承载（语义单源已备，M6 换传输）。
- 不做面向人类的可视化看板/UI（蓝图 00 N2）；不重复 observability 的 Run 查询/告警本体。
- 不新增 config 顶层段、不改任何 proto、不扩任何冻结接口。

## Architecture Assessment

### Existing Design Reuse

- **`explore` 能力全套复用**：`open_session`/`close_session`/`observe`/`act`/`extract` 与 `explore_task` 泵全部落在 `orchestrator.ExploreService` 既有原语上（CreateRun 绑定隐身会话与录制、Observe 返回多模态 + `%变量%` 候选、Act 白名单 + `secretRef`、Extract 按 schema、Complete/Abandon 收尾）——工具层零采集/执行/录制逻辑。
- **`cognition-port` 全套复用**：`explore_task` 泵经 `Router.Dispatch` 发既有 `plan`/`decide_step`/`validate` 信封，脱敏/能力裁剪/schema 校验/写动作护栏/审计全在 Router 单点（泵零安全逻辑）；attached/detached 路由语义现成——本 change 只是让 `SessionForRun` 第一次返回真实在场会话；探索 `cost` 汇总自既有 `AuditEntry` 计量。
- **`replay-interpreter` + `orchestration-governance`（提案）复用**：`run_skill` 经 Run Manager 既定链路（准入→会话→回放→Run 记录），`token_cost`/`heal_events` 从 Run 记录读取；`approve` 经其内部 approve/resume 机制与 ESCALATION 处置。
- **`batch-parameter-template`（提案）复用**：`generate_template`/`run_batch` 直接调用其为本 change 预留的 Go 接口（`batch_id, summary, export_ref` 返回形状、逐行错误报告、机密不出模板语义），零批量逻辑重复。
- **`skill-package`/`skill-registry` 复用**：发现数据本体就是 manifest 的 `description`/`when_to_use` 与 `io` schema（Skills 对齐无需新数据结构）；`get_skill`/`diff_skill` 直接落 `GetVersion`/`GetDiff`；`search_skills` 只补一个枚举读接口（见 D7）。
- **MCP Go SDK 复用**：`agent-driver-adapters` D2 已论证引入官方 `modelcontextprotocol/go-sdk` 且明文"inbound MCP server 是 M5 另一 change 的本体，SDK 一次引入两处复用"——本 change 是该论证的第二受益方，不新增论证负担；其手写最小实现回退路径对 server 侧同样成立。
- **`config`/`daemon-runtime` 模式复用**：消费 M0 预留的 `adapters` 占位段（沿用 `agent-adapter-contract` 细化 `cognition` 段、orchestration-governance 的 vault capability 消费 `vault` 段的既定模式，无需 MODIFIED config）；组件占位替换是 daemon spec 预期。
- **测试模式复用**：契约测试 + fake 依赖先行 + 不变量守护（静态 import 校验 + 运行时断言）+ in-proc 回环（MCP client/server 进程内对接，同 adapters 的 fake MCP server 模式）。

无法复用、需本 change 新建的：MCP server 协议面与监听生命周期、会话表与 Run 归属登记、工具注册表与双面 dispatch、13 个工具的参数 schema 与语义编排（含 `explore_task` 泵）、统一错误信封映射、REST 程序化面、检索匹配排序、入参机密扫描——这些是"inbound 接口本体"，代码库中除骨架桩外无既有实现。

### Boundaries and Ownership

- **capability 归属与包边界**：`mcp-server` → `internal/mcpserver/`（协议/监听/会话表/错误信封/REST 面/状态查询）；`agent-tools` → `internal/agenttools/`（13 个工具的语义实现与依赖注入接缝）。依赖方向单一：`mcpserver` → `agenttools` → 既有能力；`agenttools` 不依赖 `mcpserver`（语义独立于传输，REST/MCP 双面与 M6 gRPC 共享同一语义层）。`mcpserver` MUST 零业务调用边（不 import orchestrator/interpreter/registry/batch）；`agenttools` MUST 零协议依赖（不 import MCP SDK）。
- **与 `agent-driver-adapters` 的边界（Cursor 双角色协调点）**：inbound 半边归本 change——MCP server 本体、会话表、`CallerSessionSource` 真实实现；outbound 半边归其——`CallbackSessionSource` 接口定义与 Cursor 回调适配器。会话对象是两 change 的交汇物：本 change 实现双接口，接口定义权分属（`CallerSessionSource` M0 冻结、`CallbackSessionSource` adapters 拥有），本 change MUST NOT 变形任何一个。反向请求通道基于同一条 inbound 会话（其 D3），client 不支持时结构化降级等价"不在场"。
- **与 `orchestration-governance` 的边界**：Run 生命周期/准入/审批状态机/待批可见性归其；本 change 只做 `run_skill`/`approve` 的入参出参映射与错误信封化。判别式：凡"对任意触发方式都成立"的 Run 机制归 orchestration，凡"只有面向 Agent 的呈现"（语义码、`cost`/`heal_events` 返回形状）归本 change。
- **与 `batch-parameter-template` 的边界**：模板/导入/校验/调度/汇聚本体归其；本 change 只透传其 Go 接口并把逐行错误报告结构化进信封。
- **与 `explore` 的边界（D4 详述）**：原语本体、录制、I-6 边界 requirement 归 explore 且零修改；`explore_task` 泵是原语的进程内消费方（与"程序化/测试驱动"同一入口），泵内每步动作 1:1 来自 Cognition Port 结构化决策，不含任何决策启发式。
- **数据/状态所有权**：会话表（MCP 会话 + `run_id → 会话` 归属映射）归 `mcpserver`，进程内、并发安全、容量有界、`Stop`/会话关闭/Run 终态清理，不持久化；归属只登记工具调用**直接发起**的 Run（`explore_task`/`run_skill`/`open_session`）——`run_batch` 的行 Run 经 Work Queue 消费创建，不登记归属（其认知级自愈按 `batch-execution` 契约走 detached `default_healer`，与蓝图 11 §6 一致）；工具注册表归 `agenttools` 构造、`mcpserver` 消费；Run/批次/审批/技能的持久化归各自能力，本 change 零新增持久化实体。
- **失败/超时/取消/并发/资源释放**：工具调用超时与取消一律经 `ctx` 传播（MCP 取消通知 → ctx cancel → 底层 Run 放弃/收尾语义）；长时调用（`run_skill` 分钟级、`explore_task` 更长）经 MCP progress 通知报告进度，命中 `NeedsHuman`/`NeedsApproval` 时 MUST 显式返回语义码 + `run_id` 而非空等（回环经 `approve`）；工具面并发安全（多 client 多会话并发调用不同工具）；`close_session` 与组件 Stop 负责低层会话的浏览器资源释放（复用 ExploreService 既有收尾语义）。

### Options and Rationale

- **`explore_task` 的循环归属：agent-tools 零决策泵 vs MODIFIED explore 让编排层承载推理循环 vs 只建 Run 让 Agent 低层自驱**——选零决策泵归 `agent-tools`。explore spec 的 I-6 边界 requirement 禁止的是底座**实现或托管决策逻辑**（Planner-Actor-Validator 推理、目标拆解、元素选择/达成判定）；泵不含任何此类逻辑——它把每步"做什么"经 `Router.Dispatch` 交给 Agent（attached 回发起会话 / detached `default_explorer`，蓝图 10 §2 明文 outbound 用于"无人值守探索"），拿到 `ActionDecision` 才发起 act，本质是"外部决策的机械传送带"，与 Agent 亲手逐步调低层工具在决策归属上同构。否决 MODIFIED explore：原语本体行为零变化，泵是其消费方（探索原语 spec 已允许"程序化驱动"入口），把消费方语义上提进原语 spec 会让 explore 契约背上工具面职责；泵的"零决策"以本 change 自己的 requirement + 静态审计 + "每 act 可回溯到一条结构化决策"契约测试机器强制，比改 explore spec 更可验证。否决"只建 Run"：不满足蓝图 06 §2 `explore_task` "NL 意图 → 结果" 的签名承诺，且该姿势已由低层工具完整覆盖，重复无价值。
- **cognition-port 的 delta 类型：MODIFIED 骨架桩 requirement vs ADDED 新 requirement 并存**——选 MODIFIED。既有 requirement 的规范文本是禁止性的："MUST NOT 实现任何具体 MCP 工具（`explore_task`/`run_skill` 等属于 M5 `mcp-agent-interface`）"——本 change 恰恰要做被禁止的事，不修改该 requirement 则归档后 spec 自相矛盾（一边禁止实现工具面、一边存在工具面能力）。这与 `agent-driver-adapters` D4 选 ADDED 的情形相反：那里抽象契约文本无一字需要变化；这里骨架桩 requirement 的行为约束被本 change 直接推翻且其文本自带日落条款（"属 M5 mcp-agent-interface"）。MODIFIED 保持 header 不变、正文改写为落地语义（真实会话表 + 工具面指针 + 无会话等价语义），归档后该 requirement 成为"骨架桩已被替换"的历史锚点与双接口约束的宿主。
- **`MCPServerStub` 处置：文件零修改保留 vs 删除退役**——选保留零修改。`internal/cognition` 包内测试（`invariant_i6_test.go`/`e2e_stub_test.go` 等）以桩为"恒无会话"fake 构造 Router，删除会迫使 M0 归档代码变更且违背 adapters change"冻结文件零 diff"的静态守护；真实组件在新包实现，只在 `cmd/praxisd` 装配点替换注册（`cognition.NewMCPServerStub()` → `mcpserver.New(...)`），桩退役为测试 fixture——回滚也因此是一行装配还原。
- **MCP 传输形态：daemon 常驻 + streamable HTTP（loopback，默认）/UDS 可配 vs stdio 子进程**——选前者。`praxisd` 是单守护进程（蓝图 05 §1），MCP server 是其组件而非独立可执行体；stdio 形态要求"每 client 拉起一个 server 进程"，与守护模型、多 client 并接、会话表跨工具调用保持 Run 归属全部冲突。streamable HTTP 是 MCP 规范的常驻服务传输，Cursor 等主流 client 原生支持；loopback 默认与 daemon `listen` 既有安全约束一致，UDS 供本机更强隔离。M6 服务化"把 UDS 换 mTLS"只动传输（蓝图 05 §8），语义单源不变。
- **双包 vs 单包 vs 并入 `internal/cognition`**——选双包。语义层（agenttools）必须独立于传输层（mcpserver）才能兑现"MCP/REST 双面单源 + M6 gRPC 只换传输"；单包会让 MCP SDK 类型渗进工具语义单元，静态校验（"agenttools 零协议依赖"）不可判定。并入 cognition 被否决：该包冻结文件密集（adapters change 以"冻结面零 diff"守护），混入监听/协议/工具面会摧毁守护边界；且 inbound 工具面依赖 orchestrator/registry/batch，会把 cognition 从"认知契约"膨胀为全能力汇聚点（依赖倒挂）。
- **`search_skills` 检索实现：registry 枚举（ADDED requirement）+ agenttools 内存匹配 vs registry 内建 FTS vs agenttools 自建索引 vs LLM 语义检索**——选枚举 + 内存匹配。v1 本地技能量级（数十到数百）下枚举 + 确定性关键词打分毫秒级完成，且把"检索语义"（匹配/排序/返回形状）留在工具层、registry 只补最小只读枚举（向后兼容扩展，蓝图 05 §5 本就把技能检索归本地存储职责）；FTS 下推是规模化优化，留到量级证明需要时（schema 可移植约束下 SQLite FTS5 属引擎专有能力，引入需独立论证）；自建索引制造第二真理源并绕过"存储经接口访问"约束，否决；LLM 语义检索直接违反 I-4/I-6（检索必须 0 Token），否决——语义理解本就归 Agent 侧（Skills 模式：Agent 按 `description`/`when_to_use` 判断，蓝图 06 §3），底座提供确定性候选集即可。
- **错误升级语义的承载：工具返回值内的结构化语义码信封 vs MCP 协议级 error code**——选结构化信封。`NEEDS_HUMAN`/`TIER_ESCALATED` 等不是协议错误而是**业务状态**（调用本身成功地报告了一个需要 Agent 决策的局面），塞进协议 error 会丢结构化字段（`run_id`/`reason`/`from`/`to`）且 REST 面无法同构；信封作为返回 payload 的一部分，双面单源映射、语义码可枚举可编程。协议级 error 保留给真正的协议/参数错误。
- **`run_skill` 的阻塞语义：同步等待终态（progress 通知）+ 升级点显式返回 vs 异步返回 run_id 轮询**——选同步 + 显式升级返回。MCP 工具调用是请求-响应模型，Agent 生态的消费习惯是"调用返回即结果"（蓝图 06 §4 样例均为同步形状）；长任务经 MCP progress 通知保活，`ctx` 取消传播到 Run 收尾；命中审批点不空等——立即以 `NEEDS_HUMAN`/`NEEDS_APPROVAL` + `run_id` 返回，处置回环经 `approve`。异步轮询姿势需要新增 Run 查询工具（蓝图 06 工具表无此项）且把状态机复杂度推给每个 Agent，v1 否决；审批恢复后的结果取回路径留 Open Question（与 M4 observability 的 MCP 查询面对齐）。
- **配置落点：消费 `adapters` 占位段 vs 新增 `mcp` 顶层段（MODIFIED config）**——选消费占位段。M0 config spec 明文 `adapters` 是"inbound 适配器占位段"——正是为本 change 预留的落点；沿用既定模式（cognition 段之于 agent-adapter-contract、vault 段之于 orchestration-governance），零 config spec 变更、零"未知顶层字段"冲突。段内形状（`adapters.mcp.enabled`/`listen` 等）由本 change 的 mcp-server spec 拥有。

### Quality Attributes

- **安全（I-5）**：监听默认 loopback/UDS（非本机监听留 M6 连同 mTLS 一起做，不提前开洞）；工具入参机密扫描复用 skill-package I-5 守护的特征模式（单源，不第二套启发式）；全出口（返回值/日志/错误串）只见 `%vault:...%` 占位；`mcpserver`/`agenttools` 零 Vault 解引用调用边（静态守护）。
- **可靠性**：MCP server 故障域隔离——组件启动失败按 daemon 既有语义中止（配置可修的确定性错误），运行期单会话/单调用失败不影响其它会话与确定性组件；会话表并发安全 + 容量有界；`Stop` 幂等收尾（在场会话终结、低层会话按放弃语义释放浏览器资源）。
- **性能**：工具层是薄封装（微秒级映射），瓶颈在底层能力本身；`search_skills` 枚举 + 内存匹配在 v1 量级毫秒级，量级增长的 FTS 下推路径已在 D7 预留；`observe` 大载荷（截图）经 MCP 内容块传输，不额外拷贝。
- **可观测性**：工具调用结构化日志（工具名/耗时/语义码/`run_id`，脱敏）；`cost`/`heal_events` 的呈现消费既有计量（interpreter `token_cost`、cognition `AuditEntry`），不新增计量真理源；服务器状态经 REST 状态查询与 `/statusz` 组件项呈现。
- **可测试性**：`agenttools` 全部工具以 fake 依赖离线单测（fake ExploreService 接缝/内存 registry/fake batch/fake Run Manager）；`mcpserver` 以 in-proc MCP client 回环 + `httptest` 双面测试；SC6 e2e 以真实链路收口；不变量守护（I-4/I-5/I-6）沿用 `test/invariants` 静态 + 运行时断言模式。
- **可维护性/可演进性**：新增工具 = agenttools 新语义单元 + 注册表新条目（双面自动获得）；M6 服务化 = 语义层之上加 gRPC/mTLS 传输，零工具语义变更。

### Complexity and Exceptions

- 新增两个包属**当前真实复杂度**：13 工具契约是蓝图 06 §2 的明文清单、SC6 是 M5 验收本体，非投机设计。控制方式：`mcpserver` 零业务逻辑、`agenttools` 零协议依赖、全部工具薄封装既有能力（零本体逻辑复制），导出面限定为构造器/注册表/会话表句柄。验证方式：静态校验（调用边约束）+ 契约测试 + SC6 e2e。回滚方式：装配点一行还原到 `MCPServerStub` 即回 M0 语义（详见 Migration Plan）。
- 第三方依赖零新增论证负担：MCP Go SDK 与 `agent-driver-adapters` D2 是同一依赖的既定论证（"一次引入两处复用"），本 change 是第二消费方；REST 面走标准库 `net/http`；不新增持久化实体、不新增 config 顶层段、不新增 proto。

## Decisions

- **D1：双包落位——`internal/mcpserver/`（协议/监听/会话表/信封/REST）+ `internal/agenttools/`（工具语义单源），依赖方向 `mcpserver → agenttools → 既有能力`，`mcpserver` 零业务调用边、`agenttools` 零协议依赖。** 替代：单包——否决，双面单源与静态守护不可判定；并入 `internal/cognition`——否决，摧毁冻结面守护且依赖倒挂。
- **D2：MCP 协议复用官方 Go SDK（与 `agent-driver-adapters` D2 同一依赖单次引入），SDK 类型封装在 `mcpserver` 包内不出导出面；SDK 不兼容时回退手写最小 server（initialize + tools/list + tools/call + 取消/进度）。** 替代：手写为首选——否决，理由同其 D2（协议状态机维护成本），且两 change 共用 SDK 使协议行为一致。
- **D3：传输默认 loopback streamable HTTP、可配 UDS；stdio 不作为 daemon 形态；M6 服务化只换传输（mTLS），工具语义单源不变。** 替代：stdio 子进程——否决，与守护进程模型、多 client 并接、会话表 Run 归属全部冲突。
- **D4：`explore_task` 实现为 `agent-tools` 内的零决策认知泵——每步动作 1:1 源自经 `Router.Dispatch` 取得的结构化决策（attached 回发起会话 / detached `default_explorer`），泵零启发式；explore 原语与其 spec 零修改。** 替代：MODIFIED explore 让编排层承载循环——否决，原语行为无变化、消费方语义不上提；只建 Run 让 Agent 自驱——否决，不满足蓝图 06 高层签名且与低层姿势重复。
- **D5：会话表为 `mcpserver` 拥有的进程内状态，实现 `CallerSessionSource` + 满足 `CallbackSessionSource` 双接口；`CallbackSessionSource` 定义权归 `agent-driver-adapters`（其接口以实现期冻结为准，接线任务显式 gate）；`mcpstub.go` 文件零修改保留为 cognition 包内测试 fixture，仅 `cmd/praxisd` 装配点替换。** 替代：删除桩——否决，破坏 M0 归档代码与 adapters 的冻结面守护；会话表持久化——否决，在场性本质是进程内会话生命周期，持久化制造假在场。
- **D6：cognition-port 以 MODIFIED 落"骨架桩 requirement"（header 不变，正文改写为真实会话表 + 工具面落地 + 无会话等价语义）。** 替代：ADDED 新 requirement 并存——否决，既有 requirement 的"MUST NOT 实现任何具体 MCP 工具"禁令与本 change 直接矛盾，不改则归档后 spec 自斥；与 adapters D4 情形相反（那里抽象契约文本零变化）。
- **D7：`search_skills` = skill-registry 只读枚举接口（ADDED delta，向后兼容扩展 `Registry`）+ `agenttools` 确定性关键词匹配与 `trust_score` 排序；语义理解归 Agent（Skills 对齐）。** 替代：registry 内建 FTS——留规模化演进（引擎专有能力需独立论证）；agenttools 自建索引——否决，第二真理源 + 绕过存储接口约束；LLM 语义检索——否决，违反 I-4/I-6。
- **D8：错误与升级语义以六语义码结构化信封承载于工具返回 payload，双面单源映射；升级点立即显式返回（附 `run_id`）不空等，回环经 `approve`；协议级 error 只留给协议/参数错误。** 替代：塞 MCP error code——否决，丢结构化字段且 REST 面无法同构。
- **D9：`run_skill`/`explore_task`/`run_batch` 为同步语义 + MCP progress 保活 + `ctx` 取消传播；审批点显式返回而非阻塞等待。** 替代：异步 run_id 轮询——否决，需要蓝图外新工具且状态机复杂度外溢给每个 Agent。
- **D10：配置消费 M0 预留的 `adapters` 占位段（`adapters.mcp` 子段：`enabled` 缺省 true、`listen` 缺省 loopback），段内 schema 归 mcp-server spec 拥有；不新增顶层段、不 MODIFIED config。** 替代：新增 `mcp` 顶层段——否决，占位段本就是为 inbound 预留的落点，另开段违背 M0 预留意图。

## Risks / Trade-offs

- [Cursor 等 client 对 server→client 反向认知请求（sampling 类）的支持面不确定，`explore_task` 的 attached 泵送与 outbound 回调都依赖它] -> 能力未声明时结构化降级：attached 泵送对该会话等价"无驱动"（返回结构化错误指引低层姿势或配置 `default_explorer`），outbound 侧 Router 按既有语义降级；与 adapters D3 同一取舍，SC6 旅程 A 的 Cursor 姿势以低层工具为保底路径（低层姿势不依赖反向请求）。
- [长时工具调用（分钟级回放/更长探索）撞上 client 超时或连接断开] -> progress 通知保活 + `ctx` 取消传播到 Run 放弃/收尾语义（不留幽灵 Run）；会话断开触发会话表注销（后续认知按 detached）；审批点不空等（D9）。
- [会话表 `run_id → 会话` 映射无界增长（长驻进程大量 Run）] -> 容量上界 + Run 终态/会话关闭双路径清理；逐出仅意味着该 Run 后续认知按 detached 处理（安全侧偏移，不失败）。
- [跨 change 实施 gate 面广（orchestration/batch 未实现、CallbackSessionSource 未冻结）] -> 工具语义以注入接缝 + fake 先行（探索/检索/低层工具仅依赖已实现能力，可先行闭环）；`run_skill`/`approve`/批量双工具与双接口接线按 gate 逐项解锁（tasks 显式标注）；SC6 e2e 收口在全部 gate 满足后。
- [关键词检索命中质量有限（非语义检索）] -> Skills 对齐的设计本意即"底座给确定性候选、Agent 做语义判断"（`description`/`when_to_use` 面向 Agent 撰写）；空结果显式指引 `explore_task`；量级/质量证明需要时按 D7 预留路径下推 FTS。
- [`explore_task` 泵的"零决策"边界随迭代被侵蚀（悄悄加启发式）] -> spec 级禁令 + 静态审计（泵单元是唯一 `Router.Dispatch` 调用点）+ 契约测试（每 act 回溯到一条结构化决策）三重守护；任何"底座代判"需求回 explore/cognition 的 change 流程。
- [双面（MCP/REST）语义漂移] -> 单一注册表 + 单一 dispatch 层（传输只做编解码），双面一致性以同一用例集在两面各跑一遍的契约测试守护。

## Migration Plan

全新能力，无存量迁移。随 `praxisd` 二进制包含两个新包；行为由 `adapters.mcp` 配置段驱动——`enabled: false` 即运行级关闭（确定性能力零影响，I-6）。回滚：运行级——置 `adapters.mcp.enabled: false`；代码级——`cmd/praxisd` 装配点还原为 `cognition.NewMCPServerStub()` 并移除两个新包与 `Registry` 枚举方法，即回 M0 骨架桩语义——无持久化副作用、无 proto 变更、cognition 冻结文件与 explore/interpreter 本体全程零修改（回滚不触碰）。`Registry` 枚举扩展为纯增量只读方法，移除不影响既有调用方。

## Open Questions

- 审批恢复后的结果取回路径：`approve` 是否提供可选的"等待 Run 终态并返回 result"语义，或依赖 M4 observability 的 MCP 查询面（蓝图 05 §6"本地看板 / MCP 查询"）——实施期与 orchestration-governance 对齐后冻结，不阻塞本变更（`approve` 的恢复/终止语义已定）。
- `adapters.mcp` 子段字段集（`enabled`/`listen`/UDS 路径/会话容量上界）与 config 既有 `adapters` 段宽松解析形状的对齐，实施首任务冻结缺省值。
- MCP SDK 的 server→client 反向请求与能力协商细节以 `agent-driver-adapters` 实施期实测为准（其 Open Question 同源）；不支持时本 change 的降级语义已定（等价不在场）。
- `open_session` 的 `domain` 入参是否隐含初始导航（自动 navigate 到该域首页）——实施期与 explore 原语的 CreateRun/act(navigate) 语义对齐，倾向显式导航（Agent 首个 act 自行 navigate）以保持工具面零隐式动作。
- `explore_task` 泵的认知调度节律（`plan` 一次性拆解 + 逐步 `decide_step` + 关键点 `validate` 的触发时机与重规划条件）以 cognition 信封既有语义在实施期定型；泵的步数上限/超时护栏缺省值同期冻结。
