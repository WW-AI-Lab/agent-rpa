# cognition-port-contract · Design

## Context

蓝图 [`10-agent-driver-plugin.md`](../../../docs/blueprint/10-agent-driver-plugin.md) 规定：底座无内置 Agent（I-6），一切认知经 Cognition Port（outbound）委托给可插拔 Agent 驱动；Token 只发生在外部 Agent 侧且被计量（I-4）。本变更是 M0 地基契约，处于路线图 DAG 的根部：`explore-record-crystallize`（M1）、`self-heal-tiered`（M2）、`agent-driver-adapters`（M5）均直接依赖它。当前仓库无认知相关代码；`bootstrap-praxisd-skeleton`（并行 M0 变更）提供 `internal/cognition` 组件装配点与 `praxis.config` 的 `cognition` 占位段；`browsernode-contract`（并行 M0 变更）确立了 "proto 契约 + 契约测试" 的既定模式。

约束：本变更**只定义契约**（proto、Go 接口、信封、路由模型、能力协商、配置 schema、兜底桩），不实现任何厂商适配器；不得引入 LLM SDK；产出必须让"无适配器配置"成为一等公民状态。

## Goals / Non-Goals

**Goals:**
- 冻结 `api/proto/cognition.proto`：七个认知操作 + 厂商无关信封 + 六种结构化返回类型 + `AgentCaps`。
- 冻结 `internal/cognition` 的 Go 接口面：`Port`、`Adapter`、路由器接口、adapter registry、会话标识（供 attached 路由）。
- 定义 attached/detached 路由模型与无驱动降级语义（L2/L3 → human，0 Token 路径零依赖）。
- 定义 `praxis.config` `cognition` 段 schema 与启动校验规则（含 Vault 引用、CLI sandbox）。
- 提供 fake adapter + Human Escalation adapter + 适配器契约测试套件，作为 M5 准入门槛。
- 提供 inbound MCP server 骨架桩（仅接口占位与会话标识约定）。

**Non-Goals:**
- 不实现 Cursor/Codex/Claude/openclaw/通用 OpenAI 兼容适配器（M5 `agent-driver-adapters`）。
- 不实现 multimodal 上下文的真实采集/打包（M2 `multimodal-sensing`），本变更只冻结 `multimodal_ctx` 的类型形状。
- 不实现 MCP 工具面（`explore_task`/`run_skill` 等，M5 `mcp-agent-interface`）。
- 不实现自愈阶梯调度逻辑（M2 `self-heal-tiered`），只提供其将调用的契约。
- 不实现审批流（NeedsHuman 完整工作流属 M4 `orchestration-governance`），只定义拦截语义与升级事件形状。

## Architecture Assessment

### Existing Design Reuse

- **组件装配**：复用 `bootstrap-praxisd-skeleton` 的 `Component`（`Start`/`Stop`）注册机制，`internal/cognition` 作为一个受装配组件挂入，不新发明生命周期。
- **配置**：复用其 config 加载框架，把 `cognition` 占位段落实为具体 schema；沿用"机密只以 `%vault:...%` 引用"的入口约束（I-5）。
- **契约模式**：复用 `browsernode-contract` 确立的模式——proto 文件置于 `api/proto/`、共享 protobuf 工具链与 codegen 约定、以契约测试冻结接口。
- **审计**：计量/审计只定义钩子接口（结构化条目类型 + 记录接口），落地存储由 M4 `orchestration-governance` 的 observability 承接。

### Boundaries and Ownership

- **capability 边界**：`cognition-port` 拥有"底座如何提出认知请求、请求长什么样、路由给谁、失败怎么降级"；`agent-adapter-contract` 拥有"适配器如何被声明、装配、探测、调用、测试"。两者同属适配面（蓝图 01 §1）。
- **调用关系**：上游调用方是未来的 Self-Heal Coordinator、探索托管循环与 Crystallizer（它们只见 `Port` 接口）；下游是 Adapter 实现（M5）。路由器居中：持有 attached 会话表、default_healer/default_explorer 配置、重试与降级策略。
- **所有权**：信封构造与脱敏由 Port 层负责（调用方给原始上下文，Port 出脱敏信封）；能力裁剪由路由器在选定适配器后执行；token 计量数据由适配器上报、Port 层记账；超时/取消经 `ctx` 由调用方发起、路由器传递、适配器响应；重试与降级（换适配器/升人工）只在路由器一层，避免多层重试放大。
- **会话标识**：inbound 骨架桩拥有 `CallerSession`（caller 身份 + 在场状态）类型定义；M5 的 MCP server 实现负责填充它。

### Options and Rationale

- **契约载体**：选 proto（gRPC 风格 message + service）+ 手写 Go 接口镜像。备选"纯 Go 接口"跨语言性差（未来适配器可能非 Go 进程）；备选"JSON Schema"缺 RPC 语义。与 `browsernode.proto` 保持同构降低认知成本。
- **七操作 vs 单一 `Ask(envelope)`**：选七个显式操作 + 信封作为公共载荷。单一泛化入口虽然更"稳定"，但会把类型安全推给运行期字符串判断，契约测试无从静态覆盖；七操作直接对应蓝图 10 §4，语义封闭。
- **路由归属**：路由器放在底座 Port 层而非适配器层。备选"每个适配器自带路由"会让 attached/detached 语义在各适配器间漂移，且无驱动降级（I-6）必须是底座自身行为。
- **兜底形态**：Human Escalation 作为"实现同一 Adapter 接口的内置适配器"而非路由器特判分支——让"无驱动"与"有驱动"共用同一条代码路径，契约测试天然覆盖降级路径。

### Quality Attributes

- **安全**：写权限默认关闭（`allow_write_actions=false`）+ 越权拦截；上下文脱敏在 Port 层集中实现；机密仅 Vault 占位；CLI 类适配器（openclaw 系）强制 `sandbox` 声明方可做默认驱动。
- **可靠性**：无驱动/适配器失败均收敛到 needs-human 结果，不阻塞回放主链路；重试单点在路由器。
- **可测试性**：全部契约可用 fake adapter 离线验证，契约测试零网络、零 LLM。
- **可观测性**：每次认知调用产生结构化审计条目（模型、token、耗时、schema 校验结果、技能变更引用），是 I-4"计量"断言的数据源。
- **性能**：契约层无热路径；0 Token 回放完全不经过本模块。

### Complexity and Exceptions

新增一份跨模块契约（`cognition.proto`）与一个抽象层（Adapter）。必要性：这正是路线图指定的 M0 冻结物，三个后续里程碑依赖它；不属于 speculative future-proofing。控制方式：接口面刻意最小（七操作 + 五方法 Adapter），`multimodal_ctx` 只冻结形状不做实现。验证方式：契约测试 + 不变量守护测试。回滚方式：M0 期间无实现依赖它，删除 `api/proto/cognition.proto` 与 `internal/cognition` 即可整体回退，无数据迁移。不引入任何新外部依赖（protobuf 工具链与 `browsernode-contract` 共享）。

## Decisions

1. **厂商无关信封为唯一输入形态**：`request_type + run_id + skill_ref + step + multimodal_ctx + constraints(budget_tokens, allow_write_actions) + return_schema`。厂商差异（MCP threadId、HTTP header、CLI stdio 帧）全部封装在适配器内。备选：允许适配器扩展信封字段——否决，会让技能修复结果依赖具体厂商，违背 I-6 的可替换性。
2. **返回强制 schema 校验、失败即降级**：不做自由文本兜底解析。备选：LLM 输出宽松解析——否决，破坏"底座确定性回写技能"的前提，且让契约测试失去判据。
3. **attached 优先回发起者，detached 按请求类别分流**：healer 类（relocate/repair_subflow/validate）→ `default_healer`；explorer 类（plan/decide_step/assist_crystallize）→ `default_explorer`；`model` 可配置、缺省 `fable-5`。备选：单一 default agent——否决，蓝图 10 §6 明确二分且两类预算量级不同（per_step vs per_run）。
4. **能力协商由路由器消费**：`AgentCaps{vision, tool_use, long_context, structured_output}`；裁剪（如去截图改 AX+OCR）发生在"选定适配器之后、Invoke 之前"。备选：适配器自行丢弃不支持的字段——否决，静默丢弃不可审计。
5. **openclaw 安全隔离入契约**：因其历史上存在 WebSocket 劫持/沙箱逃逸类 CVE（蓝图 10 §5），契约层规定 `type: cli` 未声明 `sandbox: isolated` 不得担任 detached 默认驱动，由启动校验强制。备选：留给 M5 实现自觉——否决，安全约束必须在契约期冻结，否则 M5 可绕过。
6. **inbound 桩只到"会话标识"深度**：attached 路由需要知道"谁发起、是否在场"，因此本变更定义 `CallerSession` 与注册占位；再深就侵入 M5 范围。

## Risks / Trade-offs

- [信封字段冻结过早，M2 multimodal 实现发现形状不够] -> `multimodal_ctx` 各通道均为可选字段且带 artifact 引用间接层；新增通道是向后兼容的 proto 字段追加，不破坏已冻结操作签名。
- [七操作粒度与未来自愈/探索实现不匹配] -> 契约测试以 fake adapter 演练 L2 relocate 与 detached plan 两条端到端桩路径，提前暴露签名缺口；M0 期间修订成本最低。
- [openclaw 类 CLI Agent 即使隔离仍有逃逸风险] -> 契约层三重护栏：`sandbox` 强制声明 + `allow_write_actions` 默认关 + 凭据不出 Vault；并在审计条目中标记 CLI 类调用，便于事后审查。回滚：随时可从配置移除该适配器，路由自动落到 `fallback: human`。
- [token 用量依赖适配器自报，计量可被实现失真] -> 契约测试把"上报字段存在且非负"设为准入条款；真实校准（对账 API 账单）留给 M5 各适配器任务。
- [并行 M0 变更（bootstrap/browsernode）尚未落地，装配点或 codegen 约定可能变化] -> 本变更对其只依赖"Component 接口 + config 段 + protobuf 工具链"三个窄面；tasks 中设置集成校验任务，若约定变化仅调整装配胶水。

## Migration Plan

全新代码，无迁移。部署即随 `praxisd` 编译进单二进制；`cognition` 配置段可完全省略（等效无驱动模式）。回滚：整体删除 `api/proto/cognition.proto`、`internal/cognition/`、配置 schema 中 `cognition` 段的具体校验（退回占位段），依赖它的后续变更尚未开始，无连锁影响。

## Open Questions

- `budget_tokens` 超限的裁决点：适配器自觉停止 vs 路由器事后拒绝返回——倾向双重（契约要求适配器传递预算给 Agent，路由器对超限返回记审计告警），最终语义待 M2 `self-heal-tiered` 消费时确认。
- `AgentCaps` 是否需要 `max_context_tokens` 数值型字段（而非布尔 `long_context`）——先以布尔冻结，数值化可作为兼容性字段追加。
- 升级事件的通知通道（本地日志 / webhook / MCP 通知）属 M4 观测范围，本变更只落结构化事件类型。
