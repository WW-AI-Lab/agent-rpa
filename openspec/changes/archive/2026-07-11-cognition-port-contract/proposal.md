# cognition-port-contract · Proposal

## Why

Agent-RPA 蓝图的核心不变量 **I-6** 规定：底座不内置 Agent，一切"思考"（规划、单步决策、重定位、子流程修复、校验、结晶辅助）经 **Cognition Port** 委托给可插拔的外部 Agent 驱动（[`docs/blueprint/10-agent-driver-plugin.md`](../../../docs/blueprint/10-agent-driver-plugin.md)）；不变量 **I-4** 规定回放/批量期底座零 LLM 调用，Token 只发生在外部 Agent 侧且被计量。路线图（[`docs/roadmap/README.md`](../../../docs/roadmap/README.md)）把本变更列为 M0 三大地基契约之一（依赖为空）：M1 的 `explore-record-crystallize`、M2 的 `self-heal-tiered`、M5 的 `agent-driver-adapters` 都直接依赖它。

契约必须在任何"需要认知"的实现落地之前冻结，否则探索器、自愈协调器和各厂商适配器会各自发明与 Agent 的对话形态，导致底座与具体 Agent/模型耦合、I-4/I-6 无从守护。本变更只定义**契约与接口**（proto、Go 接口、请求信封、路由模型、能力协商），不实现任何具体适配器——Cursor/Codex/Claude/openclaw 适配器实现属于 M5 的 `agent-driver-adapters`。

## What Changes

- 新增 **Cognition Port 接口**（outbound 认知契约）：`Plan` / `DecideStep` / `Relocate` / `RepairSubflow` / `Validate` / `AssistCrystallize` / `Capabilities` 七个操作及其结构化返回类型（`SubTasks`、`ActionDecision`、`LocatorBundle`、`ActionGraphPatch`、`VerdictWithReason`、`NamingAndAssertions`、`AgentCaps`），落为 `api/proto/cognition.proto` 契约与 `internal/cognition` Go 接口。
- 新增**厂商无关的认知请求信封（envelope）**：统一携带 `request_type`、`run_id`、`skill_ref`、`step`、`multimodal_ctx`（占位结构，具体采集能力属于 M2 `multimodal-sensing`）、`constraints`（含 `budget_tokens`、`allow_write_actions`）、`return_schema`；不含任何厂商私有字段。
- 新增 **Agent Driver Adapter 抽象接口**：适配器生命周期（配置、连通性探测、关闭）、信封翻译职责边界、`Capabilities()` 能力协商（视觉/工具调用/长上下文/结构化输出），底座据能力声明裁剪认知请求。
- 新增 **attached / detached 路由模型**：Attached（Run 由某 Agent 经 inbound 发起且会话未结束）时认知请求回给**发起的那个 Agent**；Detached（批量/cron/Webhook）时路由到配置的默认 healer/explorer 驱动（子 Agent 模型可配置、默认 **Fable 5**）；未配置任何驱动时 L2/L3 认知需求**优雅升级人工**，0 Token 确定性回放/批量不受影响（I-6）。
- 新增 **inbound MCP server 骨架桩**：仅接口占位（供 outbound 回调 MCP 类 Agent 时对称引用），完整 MCP 工具面属于 M5 `mcp-agent-interface`。
- 新增认知调用的**计量与审计钩子约定**：每次 outbound 请求/返回记录模型、token 用量、耗时、变更（I-4 的可验证性来源）。
- 无破坏性变更（**BREAKING** 无；仓库尚无认知相关代码）。

## Capabilities

### New Capabilities

- `cognition-port`: 底座回调外部 Agent 的 outbound 认知契约——七个认知操作、厂商无关请求信封、结构化返回、预算/写权限护栏、attached/detached 路由与无驱动降级（I-4/I-6 的契约载体）。
- `agent-adapter-contract`: Agent Driver Adapter 抽象接口与能力协商——适配器注册/配置模型（`praxis.config` 的 `cognition` 段）、`Capabilities()` 声明与请求裁剪、机密经 Vault 引用、上下文脱敏与审计要求；不含任何具体厂商适配器实现。

### Modified Capabilities

（无。`openspec/specs/` 当前为空，M0 各契约变更均为新增 capability。）

## Architecture Impact

- **适配面定位**：落实蓝图 01 §1 适配面的 `Cognition Port（outbound）+ Agent Driver Adapters` 两个组件；与 inbound MCP Server 刻意对称（蓝图 10 §2），但 inbound 完整实现属于 M5 `mcp-agent-interface`，本变更只放接口桩。
- **契约位置**：`api/proto/cognition.proto` 与既有约定 `api/proto/browsernode.proto` 并列，同为 M0 冻结契约；Go 接口落在 `internal/cognition`，与 `bootstrap-praxisd-skeleton` 预留的 `internal/cognition` 装配点对接（复用其 Component 注册机制，不新发明生命周期）。
- **不变量**：I-6 由"无驱动时降级人工 + 0 Token 路径不依赖本契约"直接守护；I-4 由信封的 `budget_tokens` 与计量审计钩子守护；I-5 体现在适配器凭据只允许 `%vault:...%` 引用、发往 Agent 的上下文默认脱敏。
- **依赖与被依赖**：本变更依赖为空（M0 地基）；`explore-record-crystallize`、`self-heal-tiered`、`agent-driver-adapters` 依赖本契约，因此七个操作签名与信封字段是它们的隐性契约，冻结前需契约测试覆盖。
- **测试模式**：契约测试（fake adapter 实现全接口）+ 不变量守护测试（无适配器配置时 0 Token 路径可用、L2/L3 升级人工），沿用 `go test ./...` 基线。

## Impact

- 新增契约：`api/proto/cognition.proto`（messages + service 定义）。
- 新增代码：`internal/cognition/`（Port 接口、信封类型、路由器接口、adapter registry 接口、能力协商类型、人工升级适配器桩、inbound MCP 骨架桩）。
- 新增配置约定：`praxis.config` 的 `cognition` 段 schema（`attached_prefer_caller`、`default_healer`、`default_explorer`、`adapters`、`fallback`），扩展 `bootstrap-praxisd-skeleton` 的 config 占位段。
- 依赖：protobuf 代码生成工具链（与 `browsernode-contract` 共享）；**不引入**任何 LLM SDK 或厂商 Agent SDK（那是 M5 的事）。
- 不影响任何现有 API/系统（仓库尚无实现代码）。
