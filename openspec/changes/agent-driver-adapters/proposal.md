# Proposal: agent-driver-adapters

## Why

M5 里程碑的验收主线是 SC9——"底座无内置 Agent，认知可插拔且自愈可换驱动：不配任何 Agent 时 0 Token 回放/批量仍成功；分别用 Cursor/Codex/Claude/openclaw 完成一次 outbound 自愈"（蓝图 00 §5 / 10 §5）。M0 `cognition-port-contract` 已把全部"插座"做完并归档为两份 spec：`cognition-port`（七操作 Port、统一信封、Router 三分支路由 + 脱敏 → 能力裁剪 → Invoke → schema 校验 → 写动作护栏 → 审计的单点编排）与 `agent-adapter-contract`（`Adapter` 五方法抽象接口、能力协商、配置模型与启动校验、Vault 占位强制、契约测试套件、`HumanEscalationAdapter` 内置兜底）。但插座上至今只有两个非厂商实现——契约测试的 `FakeAdapter` 与人工兜底。M2 `self-heal-tiered`（已提案）的 L2/L3 经 `Router.Dispatch` 发出的 `Relocate`/`RepairSubflow` 信封，在 detached 模式下没有任何真实 Agent 驱动可路由，只能全部降级人工；无人值守批量（M4）与"自愈可换驱动"（SC9）因此都停在契约层。缺的正是蓝图 10 §5 的各具体适配器：把统一信封翻译成各家 Agent 的调用形态（MCP 工具调用 / HTTP API / CLI 守护交互），再把返回归一化为 `return_schema` 声明的结构化类型并上报 `TokenUsage`。

同时，多条架构不变量的"适配器半边"必须由本 change 机器强制：**I-6**——适配器是配置项而非代码依赖，缺省不配任何驱动时底座照常启动、0 Token 回放/批量不受影响、L2/L3 优雅升级人工（本 change 的核心承诺：提供可插拔适配器且缺省仍可运行）；**I-5**——适配器凭据只经 `%vault:...%` 占位引用，解析后的明文只存在于出站调用构造的瞬间，日志/审计/错误信息只见占位符；**I-4**——Token 只发生在外部 Agent 侧，适配器 MUST 归一化上报 `TokenUsage` 供审计计量。蓝图风险 R10（各家 Agent 接口/能力差异大 → 适配器碎片化）要求信封翻译与返回归一化收敛为单源共享基建，"新增 Agent 只写一个适配器"；R11（openclaw 历史 CVE、系统级权限）要求沙箱声明与隔离约束在适配器实现期机器强制，不能留给运维自觉。

## What Changes

- **新增共享翻译基建（envelope codec）**（`internal/cognition/adapters/`）：统一信封 → 提示词/结构化输出请求的渲染、六种 `return_schema` 返回类型的 JSON 形状单一定义与严格解码（解码失败即报错，不做启发式修补——自由文本兜底已被 `cognition-port` 契约禁止）、各家 usage 字段 → `TokenUsage` 的归一化。全部厂商适配器 MUST 复用该单源，防碎片化（R10）。
- **新增 MCP client 适配器（Codex 缺省档）**（`internal/cognition/adapters/`，type `mcp-client`）：以 MCP client 身份拉起/连接 `codex mcp-server`（stdio），经 `codex`/`codex-reply` 工具对话，保存 run → `threadId` 映射维持会话上下文（同一 Run 的多次修复请求带完整历史）；`approval-policy`/`sandbox` 以保守值受控下发（适配器只要"认知答案"，不放权 Codex 本地执行）；工具名/会话续写参数可经 params 覆写，其它 MCP 形态的 Agent 复用同一实现。
- **新增 Cursor outbound 回调适配器**（`internal/cognition/adapters/`，type `mcp-server-inbound`）：attached 专属——Cursor 经 inbound MCP 驱动底座（inbound 本体属 M5 `mcp-agent-interface`），outbound 时底座经**同一条 inbound 会话的 MCP 反向通道**（server → client 请求）把认知请求回给发起的 Cursor 会话。本 change 定义适配器侧消费的会话回调接口并以 fake 会话完成实现与测试；真实会话接线 gate 在 `mcp-agent-interface`。attached 专属适配器 MUST 不得担任 detached 默认驱动（启动校验拒绝）。
- **新增 OpenAI 兼容 HTTP 适配器**（`internal/cognition/adapters/`，type `openai-compatible`）：Chat Completions 缺省 dialect，覆盖通用/本地模型（Ollama/vLLM 等）；`anthropic-messages` dialect 承载 Claude Messages API（蓝图 10 §5 B 类），dialect 经 params 切换、冻结的 `AdapterType` 枚举不动。结构化输出经 JSON 输出约束强制；`base_url`/`api_key`（`%vault:...%`）/`model` 经 params 配置。
- **新增 openclaw CLI 适配器与沙箱强制**（`internal/cognition/adapters/`，type `cli`）：对接本地守护/gateway（模型无关，可接本地模型）；**R11 机器强制**——`sandbox: isolated` 未声明时 `Configure` 拒绝装配，endpoint 仅接受 loopback/UDS，适配器绝不本地执行 Agent 返回的动作建议（写动作建议仍走 Router 护栏）。
- **新增能力声明构造（`Capabilities()` 落地）**（`internal/cognition/adapters/`）：按接入类型给出保守基线（如 MCP 类全能力、HTTP 类结构化输出必真、视觉随模型而定），经 params 显式覆写（`vision`/`tool_use`/`long_context`）；声明 MUST 如实——无视觉后端不得声明 `vision=true`，否则截图会发给"盲"模型。Router 据此裁剪的逻辑复用既有 `router_caps.go`，不重写。
- **新增凭据解析端口（SecretResolver）**（`internal/cognition/adapters/`）：适配器持有的 `%vault:...%` 占位只在出站调用构造瞬间经注入的 resolver 解析；vault 本体属 M4 `orchestration-governance`，本 change 只定义消费端口并提供开发用最小实现；解析失败按适配器调用失败处理（Router 降级人工），明文不落任何日志/审计/错误串（I-5）。
- **新增装配与注册**（`internal/cognition/adapters/` + `internal/cognition` 装配接线）：`AdapterRegistry` 的内存实现、`AdapterConfig.Type → 构造器`工厂、`cognition.Service` 组件 Start 期完成 ParseConfig → Validate → 工厂构造 → `Configure` → 注册 → `NewRouter` 装配（sanitizer/validator/audit/sessions 全部复用既有实现）、Stop 期逐一 `Close()`；`human` 恒注册（复用既有 `HumanEscalationAdapter`，不重写）；启动期 `Probe` 失败降级为告警而非崩溃（I-6：无驱动/坏驱动都不影响确定性能力）。
- **契约测试套件向后兼容扩展**（`internal/cognition/contracttest/`）：`RunAdapterContract` 增加可选的适配器自有合法配置注入（既有 fake/human 调用点语义不变），使每个厂商适配器都能以"自身合法配置 + 本地 fake 后端"跑完同一套准入断言（零真实网络、零 LLM）。
- 不含（Non-Goals）：inbound MCP 工具面（`explore_task`/`run_skill`/`observe`/`act` 等属 M5 `mcp-agent-interface`，本 change 不定义任何 inbound 工具）；Cognition Port 接口/Router/Sanitizer/ReturnValidator/写动作护栏/审计本体（`cognition-port` 已实现且冻结，本 change 只实现被其调用的适配器）；自愈分级编排（属 `self-heal-tiered`，其 L2/L3 是本 change 适配器的消费方）；vault 本体与凭据治理（M4，本 change 只消费 resolver 端口）；服务化多节点（M6）。
- 无破坏性变更（不改任何 proto、不扩 `Port`/`Adapter`/`Router`/`AdapterRegistry` 冻结接口、不新增持久化实体；新增一个 MCP 协议级第三方依赖，取舍在 design 论证）。

## Capabilities

### New Capabilities

- `agent-adapters`: 各具体 Agent 驱动适配器——共享 envelope codec（信封翻译/返回严格解码/usage 归一化单源，R10）；MCP client 适配器（Codex 缺省档：stdio、`codex`/`codex-reply`、`threadId` 会话保持、approval-policy/sandbox 受控）；Cursor outbound 回调适配器（attached 专属、经 inbound 会话反向通道、不得任 detached 默认驱动）；OpenAI 兼容 HTTP 适配器（chat-completions 缺省 + `anthropic-messages` dialect 承载 Claude，覆盖本地模型）；openclaw CLI 适配器（沙箱声明强制、loopback 限定、不本地执行建议，R11）；能力声明真实性（类型基线 + params 覆写）；凭据解析边界（SecretResolver 端口、明文只在出站瞬间，I-5）；TokenUsage 归一化上报（I-4）；装配与注册（工厂/注册表/Router 接线、human 恒注册、零配置照常启动与 Probe 失败降级，I-6）；全部适配器过 cognition contracttest 同一套准入断言（可替换性）。落地 SC9 的驱动侧半边。

### Modified Capabilities

（无。`agent-adapter-contract` 不改——它是抽象契约且已显式把落地委托给本 change（其"CLI 类适配器声明沙箱要求"requirement 明文"具体沙箱实现属于 M5 `agent-driver-adapters`"）；本 change 是该契约的具体实现方，消费其既有自由度：adapters 命名表本就按名注册任意实现、`type` 四枚举已覆盖全部接入形态、dialect/工具名/能力覆写全部走契约冻结的自由 `Params`，与 `locator-repository` 兑现 `Locator.strategy` 委托、`self-heal-tiered` 生产者侧枚举化 `HealRecord.level` 同构。"attached 专属不得任 detached 默认驱动"是新增校验规则而非修改既有校验语义，以 ADDED requirement 落在本 change 自身 spec（取舍见 design 决策 D4）。`cognition-port` 不改——`Port`/`Adapter`/`Router`/信封/返回类型全部冻结（`internal/cognition/port.go` 注释明文"不得扩此接口"），本 change 是其预期实现方与被调方。`config` 不改——cognition 占位段的细化已由 `agent-adapter-contract` 完成，本 change 不新增顶层配置段。）

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `agent-adapter-contract`（M0，已实现归档）：本 change 是其具体实现方——实现冻结的 `Adapter` 五方法接口（`Configure`/`Probe`/`Invoke`/`Capabilities`/`Close`）；复用其配置模型（`AdapterConfig`/`AdapterTypes`/`SandboxIsolated`/启动校验含明文机密拒载与 CLI 沙箱约束）与契约测试套件（`internal/cognition/contracttest`，向后兼容扩展 config 注入）；`HumanEscalationAdapter` 直接复用不重写。
  - `cognition-port`（M0，已实现归档）：适配器被 `Router.Dispatch` 调用（脱敏/裁剪/校验/护栏/审计全在 Router 单点，适配器零重复实现）；信封与六种返回类型是翻译目标；`DriverRef.Model` 缺省 `fable-5` 语义复用；attached 路由的 `CallerSessionSource` 会话约定复用（M0 冻结）。
  - `self-heal-tiered`（M2，已提案）：主要消费方——其 L2/L3 经 Router 发 `Relocate`/`RepairSubflow`，detached 时落到本 change 的 default_healer 适配器（蓝图 10 §7 时序）；本 change 不含自愈编排。
  - `mcp-agent-interface`（M5，尚未提案）：Cursor 适配器的真实会话回调与 `CallerSessionSource` 真实会话表归其实现；本 change 定义适配器侧消费接口并以 fake 先行，接线留 gate。
  - `orchestration-governance`（M4，尚未提案）：SecretResolver 的生产实现（vault 本体）归其提供；本 change 冻结消费端口。
- **接口边界**：`internal/cognition/adapters/`（新子包）对上实现 `cognition.Adapter`，被 `cognition.Router` 经注册表调用；对下出站到外部 Agent（MCP stdio 子进程 / HTTPS / 本地 gateway）。**无调用边**：适配器 → `internal/interpreter`/`internal/selfheal`/浏览器驱动（适配器只做认知翻译）；`internal/cognition` 冻结文件（`port.go`/`router*.go`/`sanitize.go`/`schema.go`/`envelope.go`/`returns.go`/`audit.go`/`session.go`）零修改。
- **数据模型**：不新增持久化实体；`threadId` 映射与 HTTP 连接池为进程内状态，`Close()` 释放；审计沿用既有 `AuditEntry` 面。
- **配置**：完全复用 `cognition` 段既有 schema（`adapters` 命名表 + `default_healer`/`default_explorer` + `fallback`），厂商差异全部走 `Params` 自由字段；不新增顶层段。
- **代码位置**：`internal/cognition/adapters/`（codec、四个厂商适配器、caps 构造、SecretResolver 端口、注册表实现、工厂）；`internal/cognition/component.go`（占位组件补装配，非冻结面）；`internal/cognition/contracttest/suite.go`（向后兼容扩展）。
- **测试模式**：沿用 M0 确立的契约测试模式——每适配器以本地 fake 后端（in-proc MCP server、`httptest.Server`、fake 本地 gateway）跑 contracttest 全套断言；不变量守护测试（I-5 明文否定用例、I-6 零配置/坏驱动降级、I-4 usage 归一化）；静态校验（适配器包不泄漏厂商类型到导出面、冻结文件零 diff）。

## Impact

- 新增代码：`internal/cognition/adapters/`（共享 codec、MCP client/Cursor 回调/OpenAI 兼容/openclaw CLI 四适配器、caps 构造、SecretResolver 端口与最小实现、注册表与工厂、装配辅助及其单测与 fake 后端）。
- 修改代码：`internal/cognition/component.go`（占位组件 → 装配接线）、`internal/cognition/config.go`（`validateDriverRef` 追加 attached 专属类型校验，既有校验语义不变）、`internal/cognition/contracttest/suite.go`（config 注入的向后兼容扩展）。
- 依赖：新增 MCP 协议级 Go 依赖（官方 `modelcontextprotocol/go-sdk`，协议实现而非厂商 SDK，封装在 adapters 包内不外泄；取舍与回退方案见 design 决策 D2）；HTTP 适配器只用标准库 `net/http`。
- 下游解锁：M5 里程碑验收（SC9 驱动侧半边，连同 `mcp-agent-interface` 构成完整 SC9/SC6）；`self-heal-tiered` detached 自愈获得真实 healer；`batch-parameter-template`（M4）无人值守批量自愈可用；`orchestration-governance`（M4）接管 SecretResolver 生产实现。
- 无破坏性变更。
