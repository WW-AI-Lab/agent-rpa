# Proposal: mcp-agent-interface

## Why

M5 里程碑的验收主线是 SC6——"任意 Agent（含本 AI）可经 MCP/API 驱动全流程：本 AI 通过 MCP 完成 A/B/C 三旅程（探索/回放/批量）"（蓝图 00 §5 / 06）。底层素材已经齐备但没有任何 inbound 入口：M1 探索链路（`internal/orchestrator` 的探索 Run 会话模型与 observe/act/extract 原语）与 0 Token 回放（`internal/interpreter`，`RunContext` 计量 `token_cost`）已实现归档；M0 `skill-registry` 提供 get/diff 与版本状态机；M4 兄弟 `batch-parameter-template` 暴露 `generate_template`/`run_batch` 的进程内 Go 能力面（返回形状 `batch_id, summary, export_ref`，其 proposal 明文"MCP 工具面的 inbound 暴露属 M5 `mcp-agent-interface`"）、`orchestration-governance` 提供 Run Manager、内部 approve/resume 审批回环与待批可见性；M5 兄弟 `agent-driver-adapters` 备好 outbound 适配器。而 inbound 侧至今只有 `internal/cognition/mcpstub.go` 的骨架桩：`MCPServerStub` 实现 `daemon.Component`（Name `mcp-server`，Start/Stop 空）与 `CallerSessionSource`（`SessionForRun` 恒返回 not found——所有 Run 均无发起 Agent 在场），注释明文"完整 MCP 工具面与真实会话表属 M5 mcp-agent-interface"、"MUST NOT 含任何 MCP 工具实现、不监听端口"。没有本 change：任何 Agent（包括驱动本项目的本 AI）都无法发现/探索/回放/管理技能（G5 落空）；attached 认知路由因会话表恒空而永远退化 detached，`agent-driver-adapters` 的 Cursor 回调适配器没有真实会话可接（其 design"Boundaries and Ownership"显式把真实会话表 gate 在本 change）；蓝图 06 §6 的错误与升级语义（`NEEDS_HUMAN`/`NEEDS_APPROVAL` 显式回环）没有面向 Agent 的呈现面。

同时，多条架构不变量的"接口半边"必须由本 change 机器强制而非靠约定：**I-4**——`run_skill`/`run_batch` 默认 0 Token，返回 `cost > 0` 时必附 `heal_events` 说明（SC7 的可见性），`observe` 采集本身 0 Token，检索/查看/模板类工具全程零 LLM 调用；工具面中唯一花 Token 的 `explore_task`，其 Token 只发生在外部 Agent 侧且经 cognition 审计计量。**I-5**——机密永不出现在工具入参：Agent 只传业务参数，凭据在 Vault，工具入参里最多是 `%vault:...%` 引用，工具面对疑似明文机密拒绝受理，日志与留痕只见占位。**I-6**——底座不内置 Agent：MCP 是 inbound（Agent 驱动底座），思考在 Agent 侧——`explore_task` 的每一步决策经 Cognition Port 回到 Agent（attached 回发起会话 / detached 走 `default_explorer`），底座只做机械泵送、零决策启发式；无 Agent 驱动时低层工具与 `run_skill`/`run_batch` 仍可经本地程序化 API 调用。

## What Changes

- **新增 inbound MCP Server 本体（`mcp-server`）**（`internal/mcpserver/`）：把 `MCPServerStub` 替换为真实组件（组件名 `mcp-server` 不变，daemon 装配点占位替换，符合 `daemon-runtime` 的"后续变更以替换实现的方式接入"预期）——基于 MCP 协议 Go SDK 的 server（与 `agent-driver-adapters` D2 同一依赖，一次引入两处复用），默认 loopback HTTP 监听、可配 UDS，配置消费 M0 预留的 `adapters` 顶层占位段（不新增 config 段）；单一注册点注册 agent-tools 全部工具（工具名/描述/输入输出 schema 对 Agent 可发现）；统一结构化错误与升级语义信封（`SKILL_NOT_FOUND` / `SKILL_DEPRECATED` / `NEEDS_HUMAN` / `NEEDS_APPROVAL` / `TIER_ESCALATED` / `BUDGET_EXCEEDED`，升级点显式返回附 `run_id`，而非静默失败）。
- **新增真实会话表（`mcp-server`）**：MCP 会话生命周期登记 + Run 发起归属登记（经工具直接发起的每个 Run 记 `run_id → 会话`；`run_batch` 的行 Run 经队列消费创建、不登记归属，其自愈按 batch 契约走 detached），实现 M0 冻结的 `cognition.CallerSessionSource`（attached 路由据此识别发起 Agent 在场）；会话对象 MUST 同时满足 `agent-driver-adapters` 拥有的 `CallbackSessionSource` 消费接口（outbound 反向回调的执行通道，两 change 的接线 gate）；会话关闭后同 Run 认知需求回落 detached；无任何 MCP 会话时路由语义与 M0 桩等价（I-6，0 Token 路径不受影响）。
- **新增本地程序化调用面（`mcp-server`）**：与 MCP 工具同一语义单源的本地 REST API（loopback/UDS，HTTP+JSON），无任何 Agent/MCP 会话在场时程序化调用全部工具（I-6 的可验证抓手）；工具清单与服务器状态查询（不重复 `observability` 的 Run 查询本体；gRPC 承载留 M6 服务化演进，接口语义单源不变）。
- **新增高层工具（`agent-tools`）**（`internal/agenttools/`）：`explore_task`（NL 意图 → 探索 → 结晶 → 结果：机械泵送 observe → Cognition Port 决策 → act/extract 循环，全部决策经 `cognition.Router` 路由——attached 回发起会话、detached 走 `default_explorer`、无驱动返回结构化错误建议改用低层姿势；`save_as` 经既有 Complete/crystallizer/registry 链路结晶；预算超限返回 `BUDGET_EXCEEDED`；返回 `result, skill_ref, run_id, cost`）；`run_skill`（0 Token 回放：经 Run Manager 准入 → 会话 → `replay-interpreter`，返回 `result, run_id, heal_events, cost`，`cost > 0` 必附非空 `heal_events`，I-4）；`search_skills`（确定性检索：registry 枚举 + manifest `name`/`description`/`when_to_use`/`site` 关键词匹配 + `trust_score` 排序，返回 `[{skill_ref, desc, trust, io_schema}]`，与 Skills 概念对齐的语义发现入口）；`get_skill`/`diff_skill`（经 registry `GetVersion`/`GetDiff` 只读暴露，全出口脱敏只见 `%vault:...%` 占位）；`generate_template`/`run_batch`（薄封装 `batch-parameter-template` 的进程内 Go 接口：模板文件引用 / `batch_id, summary, export_ref`，正常路径 0 Token、自愈另计且经 summary 可见）。
- **新增低层工具（`agent-tools`）**：`open_session`/`close_session`（显式管理隐身会话：会话即低层探索 Run——绑定隐身浏览器会话与录制上下文；close 携带 `save_as` 走结晶、否则放弃释放）；`observe`/`act`/`extract`（`explore` 既有三原语的 inbound 暴露，不改原语本体：observe 返回多模态上下文 + 候选动作含 `%变量%` 占位且采集 0 Token、act 拟人动作白名单 + `secretRef`、extract 按 schema 0 Token）；`approve`（`NEEDS_HUMAN`/`NEEDS_APPROVAL` 的处置回环：经 `orchestration-governance` 的内部 approve/resume 机制，`decision` approve/reject → Run 恢复/终止，返回 `resumed`）。
- **技能清单枚举读接口（`skill-registry` 追加）**：registry 新增只读枚举接口（列举 SKILL 及其当前 published 版本引用，可按 `site` 过滤、可排除无 published 版本者），供 `search_skills` 在既有 Go 接口之上做确定性检索——不改既有表结构、写路径与既有 requirement。
- 明确不做（Non-Goals，边界见 design）：outbound 适配器本体与 `CallbackSessionSource` 接口定义（属 `agent-driver-adapters`，本 change 只让会话对象满足该接口）；探索/结晶/回放/批量/自愈/Policy/Vault/Run 模型本体（各归其 change，本 change 只做 inbound 工具封装）；Cognition Port/Router 本体（M0 已实现且冻结，`explore_task` 是其消费方）；服务化多节点与 mTLS gRPC（M6 `service-mode-multinode`，本 change 仅本地 UDS/loopback）；面向人类的可视化看板/UI（蓝图 00 N2）。
- 无破坏性变更：`MCPServerStub` 占位替换是其文件头注释明文预期（"可整体替换的边界"）；不改任何 proto、不扩 `Port`/`Router`/`Adapter`/`Component` 冻结接口；`Registry` 接口为向后兼容的只读扩展（新增枚举方法，既有方法与表结构零改动）；config 消费既有 `adapters` 占位段（沿用 `agent-adapter-contract` 细化 `cognition` 段的既定模式），不新增顶层段。

## Capabilities

### New Capabilities

- `mcp-server`: inbound MCP Server 本体——组件生命周期与占位替换（`mcp-server` 组件名沿用、Start 监听/Stop 释放）；MCP 协议面与工具注册单一入口（工具名/描述/io schema 可发现）；真实会话表（MCP 会话登记、Run 发起归属、`CallerSessionSource` 真实实现、与 outbound `CallbackSessionSource` 的双接口约束、会话关闭回落 detached、无会话等价 M0 桩语义）；本地 REST 程序化调用面（工具语义单源、loopback/UDS、无 Agent 可用，I-6）；统一错误与升级语义信封（六个语义码显式回环、附 `run_id`）；工具入参机密守卫（只受理 `%vault:...%` 引用、疑似明文拒绝，I-5）；配置消费 `adapters` 占位段与健康/状态查询。
- `agent-tools`: 高层 + 低层工具面——高层：`explore_task`（零决策机械泵、认知全部经 Cognition Port、attached/detached 路由、`save_as` 结晶、预算护栏与 cost 计量）、`run_skill`（0 Token 承诺、`cost > 0` 必附 `heal_events`，I-4）、`search_skills`/`get_skill`/`diff_skill`（确定性检索与只读查看、Skills 对齐发现、脱敏出口）、`generate_template`/`run_batch`（batch 能力面的 inbound 暴露、`batch_id/summary/export_ref`）；低层：`open_session`/`close_session`（隐身会话显式管理、录制上下文、可选结晶）、`observe`/`act`/`extract`（explore 原语 inbound 暴露、0 Token 采集、`%变量%` 候选、`secretRef`）、`approve`（审批/升级处置回环）；全工具面 Token 边界可断言（唯一 Cognition 调用点是 `explore_task` 泵）；无 Agent 程序化可用（I-6）。落地 SC6。

### Modified Capabilities

- `cognition-port`: "inbound MCP server 骨架桩仅提供接口占位" requirement 修改——该 requirement 明文把完整工具面与真实会话表委托给本 change；本 change 把骨架桩落地为完整 inbound MCP 工具面 + 真实会话表：`CallerSessionSource` 由真实会话表实现（在场会话可查得 `CallerID`/`AdapterName`/`Present`），attached 路由自此生效；会话对象同时满足 outbound 回调所需的 `CallbackSessionSource`；无会话/会话已关闭时仍返回 not found / `Present=false`（detached 与 I-6 语义不变）。取舍论证见 design。
- `skill-registry`: 新增"技能清单枚举读接口" requirement（ADDED delta，不修改既有 requirement）——`search_skills` 需要枚举全部技能并读取 manifest 发现字段，而既有 `Registry` 接口只有按 `skill_ref` 精确读；其"存储 schema 可移植" requirement 又禁止调用方绕过 Go 接口直查 SQLite，故枚举必须落在 registry 读接口上。只读扩展，零写路径与表结构变化。

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `cognition-port`（M0，已实现归档）：`CallerSession`/`CallerSessionSource` 类型是会话表的实现目标（M0 冻结，零修改）；`explore_task` 的认知泵经 `Router.Dispatch` 发 `plan`/`decide_step`/`validate` 信封（脱敏/裁剪/schema 校验/写动作护栏/审计全在 Router 单点，本 change 零重复）；探索 cost 汇总自 cognition 审计计量。
  - `explore`（M1，已实现归档）：`open_session`/`observe`/`act`/`extract`/`close_session` 与 `explore_task` 泵全部薄封装 `orchestrator.ExploreService` 既有原语（CreateRun/Observe/Act/Extract/MarkStep/Complete/Abandon），不改探索原语本体与其 I-6 边界 requirement。
  - `replay-interpreter`（M1，已实现归档）：`run_skill` 的 0 Token 回放执行体；`token_cost` 计量与零断言是 `cost` 字段的数据源。
  - `skill-registry`（M0，已实现归档）：`get_skill`/`diff_skill` 经 `GetSkill`/`GetVersion`/`GetDiff`/`ListVersions`；`search_skills` 经本 change 追加的枚举读接口；零写入。
  - `skill-package`（M0，已实现归档）：manifest 的 `description`/`when_to_use` 与 `io`（inputs/output_schema）是 Skills 对齐发现的数据本体，`search_skills`/`get_skill` 只读消费。
  - `orchestrator`/`run-model`/`policy`/`observability`（M4，同期提案 `orchestration-governance`）：`run_skill` 经 Run Manager（准入→会话→回放→Run 记录含 `token_cost`/`heal_events`）；`approve` 经其内部 approve/resume 回环与 ESCALATION 处置；**实施 gate：接线依赖其实现落地**，纯逻辑切片以 fake 先行。
  - `parameter-template`/`batch-execution`（M4，同期提案 `batch-parameter-template`）：`generate_template`/`run_batch` 薄封装其进程内 Go 接口（返回形状 `batch_id, summary, export_ref` 已在其 design 为本 change 预留）；**实施 gate 同上**。
  - `agent-adapters`（M5，同期提案 `agent-driver-adapters`）：Cursor 双角色协调点——Cursor 是 inbound MCP server 的 client、也是 outbound 回调的被调方；本 change 的会话对象 MUST 同时满足 `cognition.CallerSessionSource`（M0 冻结，路由查询）与其 `CallbackSessionSource`（其拥有，传输执行）；**接线 gate：`CallbackSessionSource` 接口以其实现期冻结为准**。
  - `daemon-runtime`/`config`（M0，已实现归档）：组件占位替换与 `adapters` 占位段消费均为其 spec 预期模式，两者均不 MODIFIED。
  - `service-mode-multinode`（M6，未提案）：本地 UDS/loopback → mTLS 服务化的传输演进边界——本 change 保持工具语义与传输解耦（语义单源、传输可换），是其演进的接口基础。
- **接口边界**：`internal/mcpserver`（协议/监听/会话表/错误信封/REST 面）→ `internal/agenttools`（工具语义单源）→ 既有能力（orchestrator/interpreter 经 Run Manager/registry/batch/cognition Router）。**无调用边**：`internal/agenttools` → 驱动库（I-1）、LLM SDK（I-4/I-6）；`internal/mcpserver` → 任何业务能力（只经 agent-tools）；除 `explore_task` 泵外任何工具路径 → `internal/cognition`（Token 边界单点，静态校验守护）。
- **数据模型**：不新增持久化实体——会话表与 Run 归属映射为进程内状态（`Stop`/会话关闭清理）；Run/批次/审批的持久化归 M4 各自能力。
- **配置**：消费 M0 预留的 `adapters` 顶层占位段（`adapters.mcp`：enabled/listen 等，缺省启用 loopback），不新增顶层段、不改 config spec。
- **代码位置**：`internal/mcpserver/`（server 本体、会话表、错误信封、REST 面）、`internal/agenttools/`（13 个工具的语义实现与依赖注入接缝）、`cmd/praxisd/main.go`（装配点把 `cognition.NewMCPServerStub()` 替换为真实组件）。
- **测试模式**：沿用既有模式——纯逻辑单测（错误信封映射/检索匹配排序/入参机密扫描/会话表状态机）+ 不变量守护测试（I-4 零 Token 断言与 cost/heal_events 耦合、I-5 明文入参否定用例、I-6 无 Agent 程序化全流程）+ 契约测试（`CallerSessionSource`/`CallbackSessionSource` 双接口、MCP client 侧 in-proc 回环、与 batch/orchestration 接口形状锁定）+ e2e（SC6 A/B/C 三旅程）。

## Impact

- 新增代码：`internal/mcpserver/`（MCP server、会话表、统一错误信封、REST 程序化面、状态查询及其单测）、`internal/agenttools/`（13 个工具语义、explore_task 认知泵、检索匹配排序、机密入参守卫及其单测）。
- 修改代码：`cmd/praxisd/main.go`（装配点占位替换与依赖注入）；`internal/registry/`（`Registry` 接口追加只读枚举方法与 SQLite 实现，既有方法零改动）；`internal/cognition/mcpstub.go` 按其"可整体替换"边界退役（或保留为测试 fixture，取舍见 design）。
- 依赖：MCP 协议 Go SDK（官方 `modelcontextprotocol/go-sdk`，与 `agent-driver-adapters` D2 同一依赖单次引入、两 change 复用；协议 SDK 而非厂商 SDK，类型不出导出面）；REST 面走标准库 `net/http`；不新增 LLM/认知依赖（守 I-4/I-6）、不新增数据库引擎。
- 下游解锁：M5 里程碑验收（SC6 本体；连同 `agent-driver-adapters` 构成完整 SC6/SC9）；`agent-driver-adapters` 的 Cursor 回调适配器获得真实会话（其 tasks 6.2 gate）；`service-mode-multinode`（M6）在工具语义单源之上换传输。
- 无破坏性变更。
