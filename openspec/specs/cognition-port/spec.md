# cognition-port Specification

## Purpose
TBD - created by archiving change cognition-port-contract. Update Purpose after archive.
## Requirements
### Requirement: Cognition Port 接口定义七个认知操作
系统 SHALL 在 `api/proto/cognition.proto` 与 `internal/cognition` Go 接口中定义且仅定义以下七个 outbound 认知操作，作为底座回调外部 Agent 的唯一契约面：

- `Plan(goal, page_ctx, constraints) -> SubTasks`
- `DecideStep(subtask, multimodal_ctx, candidates) -> ActionDecision`
- `Relocate(step_intent, multimodal_ctx, failed_locators) -> LocatorBundle`
- `RepairSubflow(subflow, multimodal_ctx, error) -> ActionGraphPatch`
- `Validate(goal_or_step, multimodal_ctx) -> VerdictWithReason`
- `AssistCrystallize(raw_trace) -> NamingAndAssertions`
- `Capabilities() -> AgentCaps`

底座任何组件需要认知时 MUST 经该接口发起，不得绕过 Cognition Port 直接调用任何 LLM/Agent。

#### Scenario: 契约面完整且封闭
- **WHEN** 检查 `api/proto/cognition.proto` 的 service 定义与 `internal/cognition` 的 Port 接口
- **THEN** 两者包含上述七个操作，且不包含任何厂商私有 RPC 或字段

#### Scenario: fake 适配器可完整实现契约
- **WHEN** 用不依赖任何 LLM SDK 的 fake 适配器实现该接口并运行契约测试
- **THEN** 七个操作全部可被调用并返回符合各自返回类型的结构化结果

### Requirement: 认知请求使用厂商无关的统一信封
所有认知请求 SHALL 使用统一的请求信封（envelope），至少包含字段：`request_type`（枚举：`plan | decide_step | relocate | repair_subflow | validate | assist_crystallize`）、`run_id`、`skill_ref`、`step`（含 `idx` 与 `intent`）、`multimodal_ctx`、`constraints`、`return_schema`。信封 MUST 不包含任何厂商私有字段；`multimodal_ctx` 的形状为：`screenshot_artifact`（artifact 引用）、`ax_tree`、`dom_excerpt`、`ocr`（`OcrSpan{text, bbox}`）、`candidates`（`Candidate{ref, role, name, bbox}`），其采集与打包由 `multimodal-sensing` capability 提供（不再是占位结构）。

`Candidate` SHALL 追加向后兼容的 `bbox` 字段（`[x, y, w, h]`，与 `OcrSpan.bbox` 同一截图坐标系），支撑 canvas/纯视觉控件页的坐标定位与无视觉 Agent 的文本化坐标上下文（蓝图 12 §4）。该字段为可选追加：不携带 `bbox` 的既有 `Candidate` MUST 仍合法，旧适配器忽略该字段 MUST 不影响解析与归一化。

#### Scenario: 信封字段齐备
- **WHEN** 底座构造任一 `request_type` 的认知请求
- **THEN** 信封包含 `request_type`、`run_id`、`constraints`、`return_schema` 字段，且 `request_type` 与所调用操作一致

#### Scenario: 信封不泄漏厂商细节
- **WHEN** 审查信封的 proto/Go 类型定义
- **THEN** 不存在任何特定 Agent 厂商（Cursor/Codex/Claude/openclaw 等）的专有字段；厂商差异全部由适配器在信封之外翻译

#### Scenario: Candidate 携带包围盒支撑 canvas 页
- **WHEN** `multimodal-sensing` 打包 canvas/纯视觉控件页的候选
- **THEN** `Candidate` 携带截图坐标系的 `bbox`，与 `OcrSpan.bbox` 可交叉印证同一区域

#### Scenario: bbox 字段向后兼容
- **WHEN** 旧适配器收到携带 `bbox` 的 `Candidate`，或新消费方收到不带 `bbox` 的既有 `Candidate`
- **THEN** 双向均可正常解析与归一化，不产生错误

### Requirement: 认知请求携带预算与写权限护栏
信封的 `constraints` SHALL 包含 `budget_tokens`（本次请求的 Token 预算上限）与 `allow_write_actions`（默认 `false`）。`allow_write_actions=false` 时，认知返回中的任何写动作建议 MUST 被底座拒绝执行并转入审批流程占位（NeedsHuman）。

#### Scenario: 默认禁止写动作
- **WHEN** 底座构造认知请求且调用方未显式授权写动作
- **THEN** `constraints.allow_write_actions` 为 `false`

#### Scenario: 越权写动作被拦截
- **WHEN** 适配器返回的 `ActionDecision` 或 `ActionGraphPatch` 包含写动作，而请求信封中 `allow_write_actions=false`
- **THEN** 底座 MUST 不执行该写动作，并将其标记为需人工审批

### Requirement: 认知返回必须符合声明的 return_schema
每个认知请求 SHALL 在 `return_schema` 中声明期望的结构化返回类型（`SubTasks | ActionDecision | LocatorBundle | ActionGraphPatch | VerdictWithReason | NamingAndAssertions` 之一）。底座 MUST 校验适配器归一化后的返回是否符合该 schema；不符合时视为该次认知请求失败，不得以自由文本兜底解析。

#### Scenario: 合法结构化返回被接受
- **WHEN** `Relocate` 请求声明 `return_schema=LocatorBundle`，适配器返回合法的 `LocatorBundle`
- **THEN** 底座接受该返回并可据此确定性回写技能

#### Scenario: 非法返回被拒绝
- **WHEN** 适配器返回的内容无法通过 `return_schema` 校验（如自由文本或字段缺失）
- **THEN** 底座 MUST 将该次认知请求标记为失败，并按路由模型继续降级（重试/升级人工），不得尝试启发式解析

### Requirement: Attached 模式路由回发起 Agent
当一个 Run 由某外部 Agent 经 inbound 发起且其会话未结束（attached 在场）时，该 Run 产生的认知请求 SHALL 路由回**发起的那个 Agent**（经其对应适配器），以保留其任务上下文；配置项 `cognition.attached_prefer_caller` 默认 `true`。

#### Scenario: 在场 Agent 收到自己 Run 的认知请求
- **WHEN** Agent A 经 inbound 发起的 Run 在回放中触发 L2 认知需求，且 Agent A 会话仍在场
- **THEN** 路由器将 `relocate` 请求发往 Agent A 对应的适配器，而非默认 healer

#### Scenario: 在场会话已结束则按 detached 处理
- **WHEN** 发起 Agent 的会话已关闭，同一 Run 触发认知需求
- **THEN** 路由器按 detached 模式路由到配置的默认驱动

### Requirement: Detached 模式路由到可配置的默认驱动
无 Agent 在场的认知请求（批量、cron、Webhook 触发）SHALL 路由到配置的默认驱动：自愈类请求（`relocate`/`repair_subflow`/`validate`）路由到 `cognition.default_healer`，探索类请求（`plan`/`decide_step`/`assist_crystallize`）路由到 `cognition.default_explorer`。默认驱动的 `model` 字段 MUST 可配置，缺省值为 `fable-5`。

#### Scenario: 批量回放自愈走默认 healer
- **WHEN** 批量回放（无 Agent 在场）中某步触发 L2 认知需求
- **THEN** 路由器把请求发往 `default_healer` 配置的适配器与模型

#### Scenario: 子 Agent 模型可配置且默认 Fable 5
- **WHEN** 配置未显式指定 `default_healer.model`
- **THEN** 生效的模型为 `fable-5`；显式配置其它模型时以配置为准

### Requirement: 无驱动时优雅降级且 0 Token 路径不受影响
当未配置任何 Agent 驱动适配器时，底座 MUST 仍能完成纯确定性 0 Token 回放与批量（I-6）；此时 L1 本地自愈仍可用，L2/L3 认知需求 MUST 优雅升级人工（经 `fallback: human`），不得阻塞、崩溃或产生任何 LLM 调用。

#### Scenario: 空 cognition 配置下回放照常
- **WHEN** `cognition.adapters` 为空且无任何 LLM 密钥，执行一次不触发认知需求的技能回放
- **THEN** 回放正常完成，且该 Run 的 `token_cost` 计量为 0

#### Scenario: 无驱动时 L2/L3 升级人工
- **WHEN** 无任何适配器配置，回放触发 L2（或 L3）认知需求
- **THEN** 该请求被路由到人工升级路径并留下审计记录，进程不崩溃、不重试外部 LLM

### Requirement: 每次认知调用被计量与审计
每次 outbound 认知请求与返回 SHALL 记录审计条目，至少包含：适配器标识、模型、token 用量（由适配器归一化上报）、耗时、`request_type`、`run_id`、返回是否通过 schema 校验、以及由此产生的技能变更引用。Token 消耗 MUST 只计在外部 Agent 侧账目（I-4），底座自身组件不得产生 LLM 调用。

#### Scenario: 认知调用留痕
- **WHEN** 任一认知请求完成（成功或失败）
- **THEN** 审计日志存在对应条目，含模型、token 用量、耗时与 `run_id`

#### Scenario: 底座侧 Token 恒为零
- **WHEN** 统计任意回放/批量 Run 中底座自身组件的 LLM 调用
- **THEN** 调用次数为 0；所有 token 计量均挂在经 Cognition Port 发出的请求上

### Requirement: 发往 Agent 的上下文默认脱敏
底座在把 `multimodal_ctx` 交给适配器之前 SHALL 应用脱敏规则：凭据输入框内容被遮罩、`%vault:...%` 占位符不得被解析为明文、已知机密值不得出现在截图外的文本通道（`ax_tree`/`dom_excerpt`/`ocr`）中。

#### Scenario: Vault 占位不外泄
- **WHEN** 技能步骤引用 `%vault:site.password%` 且触发认知请求
- **THEN** 发往适配器的信封中只出现占位符本身，不出现解析后的明文

#### Scenario: 文本通道遮罩凭据
- **WHEN** 认知请求的 `dom_excerpt` 覆盖含密码输入框的容器
- **THEN** 该输入框的 value 在信封中被遮罩

### Requirement: inbound MCP server 骨架桩仅提供接口占位

inbound MCP server SHALL 不再是接口占位（骨架桩）：本变更把 M0 冻结的组件位置与会话标识约定落地为完整实现——`mcp-server` capability 提供 MCP 工具面（`explore_task`/`run_skill` 等，见 `mcp-server` 与 `agent-tools` spec）与**真实会话表**。`CallerSessionSource` MUST 由真实会话表实现：由在场 MCP 会话发起的 Run，`SessionForRun(runID)` MUST 返回可路由的 `CallerSession`（`CallerID` 为发起会话标识、`AdapterName` 为该会话对应的 `mcp-server-inbound` 类型适配器注册名、`Present: true`），使 attached 路由自此对真实会话生效；发起会话已结束或 Run 未经任何会话发起时 MUST 返回 not found / `Present: false`（detached 语义与 M0 一致）。会话对象 MUST 同时满足 `agent-driver-adapters` 拥有的 outbound `CallbackSessionSource` 消费接口（同一在场会话既供路由查询、也供反向回调执行）。M0 冻结的 `CallerSession`/`CallerSessionSource` 类型（`internal/cognition/session.go`）MUST 零修改；无任何 MCP 会话在场时，路由可观察行为 MUST 与骨架桩时代等价（一切按 detached，0 Token 确定性路径不受影响，I-6）。

#### Scenario: 真实会话表使 attached 路由生效

- **WHEN** Agent 经 MCP 会话发起的 Run 触发认知需求，且该会话仍在场
- **THEN** 路由器经 `SessionForRun` 查得 `Present: true` 的 `CallerSession`，把认知请求路由回发起 Agent 对应的适配器，而非默认驱动

#### Scenario: 无会话时保持骨架桩等价语义

- **WHEN** 无任何 MCP 会话在场（批量/定时/程序化触发的 Run）触发认知需求
- **THEN** `SessionForRun` 返回 not found，路由按 detached 处理，与 M0 骨架桩行为逐一等价，0 Token 路径不受影响

#### Scenario: 会话对象满足双接口

- **WHEN** 对同一会话对象分别以 `CallerSessionSource`（inbound 路由查询）与 `CallbackSessionSource`（outbound 回调执行）接口消费
- **THEN** 两个接口均得到满足：在场性查询与回调通道句柄指向同一条 inbound 会话，且 M0 冻结类型定义零修改

