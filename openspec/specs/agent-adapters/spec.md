# agent-adapters Specification

## Purpose
各具体 Agent 驱动适配器（`internal/cognition/adapters/`，蓝图 10 §5）：把 Cognition Port 统一信封翻译成各家 Agent 的调用形态（MCP 工具调用 / HTTP API / CLI gateway / inbound 会话反向回调），再把 Agent 输出经共享 envelope codec 严格解码归一化为 `return_schema` 声明的结构化返回并上报 `TokenUsage`。含 MCP client（Codex 会话保持）、Cursor outbound 回调（attached 专属）、OpenAI 兼容 HTTP（chat-completions + anthropic-messages 两 dialect）、openclaw CLI（R11 沙箱强制）四个厂商适配器与注册表/工厂/装配链，机器强制 I-4/I-5/I-6 的适配器半边，落地 SC9 的驱动侧（M5 里程碑）。
## Requirements

### Requirement: 共享信封翻译与返回归一化单源

全部厂商适配器 SHALL 复用同一份共享翻译基建（envelope codec）完成三件事：(1) 统一信封（`Envelope`）→ 认知提问的渲染——含 `request_type` 语义说明、step/multimodal_ctx/constraints 的文本化、以及 `return_schema` 对应 JSON 形状的输出约束声明；(2) Agent 输出 → 六种 `return_schema` 返回类型（`SubTasks | ActionDecision | LocatorBundle | ActionGraphPatch | VerdictWithReason | NamingAndAssertions`）的**严格解码**——JSON 形状单一定义、未知形状或字段缺失即返回结构化错误，MUST NOT 做启发式修补或自由文本兜底解析（`cognition-port` 既有契约的适配器侧兑现）；(3) 各家 usage 字段 → `TokenUsage` 的归一化。适配器 MUST NOT 私写第二套信封渲染或返回解析（蓝图风险 R10 的防碎片化手段：新增 Agent 只写传输差异，不重写翻译）。codec 渲染 MUST 保留信封全部调用方字段（含 `constraints.budget_tokens` 与 `allow_write_actions`），不得丢弃或改写。

#### Scenario: 各适配器共用同一解码器

- **WHEN** MCP client 适配器与 OpenAI 兼容适配器分别收到内容相同的 Agent JSON 输出（`return_schema=LocatorBundle`）
- **THEN** 两者经同一共享解码器产出相同的 `LocatorBundle` 值，且都能通过 `cognition.NewReturnValidator` 校验

#### Scenario: 非法输出严格拒绝不做修补

- **WHEN** Agent 返回自由文本或字段缺失的 JSON（如 `LocatorBundle` 缺 `locators`）
- **THEN** 解码返回结构化错误，适配器把该次 `Invoke` 判失败，不产生任何"猜测修补"后的返回值

#### Scenario: 预算与写权限约束进入提问

- **WHEN** 信封携带 `constraints.budget_tokens=4000` 与 `allow_write_actions=false`
- **THEN** codec 渲染的认知提问中包含预算上限与"禁止建议写动作"的显式约束，两字段未被丢弃

### Requirement: MCP client 适配器（Codex 会话保持）

系统 SHALL 提供 `type: mcp-client` 适配器：以 MCP client 身份按配置的 `command`/`args` 拉起（或连接）Agent 的 MCP server 子进程（缺省对齐 `codex mcp-server` stdio 形态），经其暴露的对话工具（缺省 `codex` / `codex-reply`，可经 params 覆写）承载认知请求。适配器 MUST 维护 `run_id → threadId` 的进程内会话映射：同一 Run 的首个请求经会话创建工具发起并保存返回的 `threadId`，后续请求 MUST 以 `threadId` 续写同一会话（保留修复上下文，蓝图 10 §5）；`threadId` 失效时 MUST 重建会话而非失败。适配器 MUST 以保守值受控下发 `approval-policy`/`sandbox` 参数——底座只索取结构化认知答案，MUST NOT 授权 Agent 侧本地命令执行或文件写入。`Close()` MUST 终止子进程并清空会话映射，不遗留孤儿进程；`ctx` 取消 MUST 中断进行中的 MCP 调用。

#### Scenario: 同一 Run 的多次请求续写同一会话

- **WHEN** 同一 `run_id` 先后发出两次 `Relocate` 请求
- **THEN** 第一次经会话创建工具发起并保存 `threadId`，第二次以该 `threadId` 经会话续写工具发出，Agent 侧收到带首轮上下文的追问

#### Scenario: 受控下发不放权本地执行

- **WHEN** 检查适配器发往 `codex mcp-server` 的会话参数
- **THEN** `approval-policy`/`sandbox` 为保守受控值，不含授权本地命令执行/文件写入的配置

#### Scenario: Close 不遗留孤儿子进程

- **WHEN** 适配器 `Close()` 被调用
- **THEN** MCP server 子进程被终止回收，会话映射清空，重复 `Close()` 幂等成功

### Requirement: Cursor outbound 回调适配器（attached 专属）

系统 SHALL 提供 `type: mcp-server-inbound` 适配器：承载"发起 Agent 在场时把认知请求回给发起者"的 outbound 回调（蓝图 10 §5——Cursor 经 inbound MCP 驱动底座，outbound 复用其 MCP 工具面回调）。该适配器 MUST 经**发起会话的反向回调通道**（由 inbound MCP server 会话提供，接口在本 change 冻结、真实会话由 `mcp-agent-interface` 落地）把信封交回发起 Agent，MUST NOT 另建独立出站连接。信封对应的 `run_id` 无在场会话时，`Invoke` MUST 返回结构化错误（Router 按既有降级路径处理）。该适配器为 attached 专属：启动校验 MUST 拒绝把 `type: mcp-server-inbound` 的适配器配置为 `default_healer`/`default_explorer`（detached 默认驱动必须无会话依赖）。本 requirement MUST NOT 引入任何 inbound MCP 业务工具定义（`explore_task`/`run_skill` 等属 `mcp-agent-interface`）。

#### Scenario: 在场会话收到回调

- **WHEN** Cursor 经 inbound 发起的 Run 触发 `Relocate` 且会话在场，Router 路由到本适配器
- **THEN** 请求经该会话的反向回调通道交回 Cursor，返回经共享解码器归一化为 `LocatorBundle`

#### Scenario: 无在场会话时结构化失败

- **WHEN** 信封的 `run_id` 查无在场会话（会话已关闭）
- **THEN** `Invoke` 返回结构化错误而非阻塞等待，Router 按既有逻辑降级

#### Scenario: attached 专属不得任 detached 默认驱动

- **WHEN** 配置把 `default_healer.adapter` 指向一个 `type: mcp-server-inbound` 的适配器
- **THEN** 启动校验失败并给出明确错误（detached 默认驱动不得依赖在场会话）

### Requirement: OpenAI 兼容 HTTP 适配器（含 anthropic-messages dialect）

系统 SHALL 提供 `type: openai-compatible` 适配器：经 HTTP 调用 Chat Completions 形态 API（缺省 dialect），覆盖通用 OpenAI 兼容端点与本地模型（Ollama/vLLM 等）；并 SHALL 支持 params `dialect: anthropic-messages` 切换为 Claude Messages API 形态（蓝图 10 §5 B 类），dialect 差异（路径、鉴权 header、请求/响应形状、usage 字段名）MUST 全部封装在适配器内，不出现在信封或返回类型中。`base_url`、`model`、`api_key`（MUST 为 `%vault:...%` 占位）经 params 配置。适配器 MUST 对 Agent 输出施加结构化 JSON 输出约束（经 codec 的 `return_schema` 形状声明），响应经共享解码器严格解码。HTTP 超时与取消 MUST 经 `ctx` 传递；适配器 MUST NOT 自行静默重试（重试策略归 Router）。

#### Scenario: chat-completions 缺省 dialect 完成认知请求

- **WHEN** 配置 `base_url` 指向本地 OpenAI 兼容端点（无 `dialect` 参数），发出 `Validate` 请求
- **THEN** 适配器以 Chat Completions 形状调用端点，响应严格解码为 `VerdictWithReason` 并上报归一化 `TokenUsage`

#### Scenario: anthropic-messages dialect 承载 Claude

- **WHEN** 配置 `dialect: anthropic-messages` 与 `api_key: "%vault:llm.claude%"`，发出 `Relocate` 请求
- **THEN** 适配器以 Messages API 形状（含对应鉴权 header）调用端点，`usage.input_tokens`/`output_tokens` 归一化为 `TokenUsage`，信封与返回类型不含任何 dialect 痕迹

#### Scenario: ctx 取消中断 HTTP 调用

- **WHEN** Router 取消进行中的 `Invoke` 的 `ctx`
- **THEN** HTTP 请求被中断，适配器及时返回取消错误，不遗留挂起连接

### Requirement: openclaw CLI 适配器沙箱强制

系统 SHALL 提供 `type: cli` 适配器对接 openclaw 类本地守护/gateway（模型无关，可接本地模型）。针对其历史 CVE 与系统级权限风险（蓝图 R11 / 10 §8），本适配器 MUST 机器强制三条隔离约束：(1) 配置未声明 `sandbox: isolated` 时 `Configure` MUST 拒绝装配（与既有启动校验"未隔离不得任 detached 默认驱动"叠加为双层防线）；(2) `endpoint` MUST 仅接受 loopback 地址或 UDS 路径，拒绝任何非本机地址（防止把认知请求发往失控的远程 openclaw 实例）；(3) 适配器 MUST 只把 Agent 输出经共享解码器归一化为结构化返回，MUST NOT 在本机执行 Agent 返回中的任何命令或动作建议（写动作建议照常经 Router 写动作护栏拦截）。

#### Scenario: 未声明隔离沙箱拒绝装配

- **WHEN** `type: cli` 适配器配置缺少 `sandbox: isolated` 并调用 `Configure`
- **THEN** `Configure` 返回明确错误，适配器不进入注册表

#### Scenario: 非本机 endpoint 被拒绝

- **WHEN** 配置 `endpoint: "http://10.0.0.5:8080"`（非 loopback/UDS）
- **THEN** `Configure` 拒绝该配置并给出隔离约束说明

#### Scenario: Agent 建议不被本地执行

- **WHEN** openclaw 返回的 `ActionDecision` 含一条命令式建议
- **THEN** 适配器仅将其归一化为结构化返回交给 Router，本机不发生任何命令执行

### Requirement: 能力声明真实性与覆写

每个适配器的 `Capabilities()` SHALL 返回如实的能力声明：按接入形态给出保守基线，并支持经 params（`vision`/`tool_use`/`long_context`）显式覆写以匹配实际后端模型；`structured_output` 由 codec 的严格解码强制保障，厂商适配器 MUST 声明为 `true`（声明 `false` 会被 Router 既有逻辑拒选）。声明 MUST 与实际后端一致：后端无视觉能力时 MUST NOT 声明 `vision=true`（否则截图 artifact 会发给无法消费的模型，浪费预算且降低修复质量）；对声明 `vision=false` 的适配器，Router 既有裁剪逻辑（`trimEnvelopeForCaps`）移除截图、保留文本通道——本 change MUST 复用该逻辑，不得在适配器内重复实现裁剪。

#### Scenario: params 覆写视觉能力

- **WHEN** OpenAI 兼容适配器配置 `vision: "false"`（后端为纯文本本地模型）
- **THEN** `Capabilities().Vision` 为 `false`，Router 发往该适配器的信封不含 `screenshot_artifact`，`ax_tree`/`ocr` 文本通道保留

#### Scenario: 裁剪由 Router 单点执行

- **WHEN** 审查各厂商适配器实现
- **THEN** 不存在适配器内的第二套按能力裁剪信封逻辑，裁剪只发生在 Router 的既有编排中

### Requirement: TokenUsage 归一化上报（I-4）

每次 `Invoke` SHALL 把后端实报的 token 用量归一化为 `TokenUsage{input_tokens, output_tokens}` 随 `Result` 上报（I-4 计量的适配器侧数据源）：MCP 类取会话工具响应中的 usage 信息，HTTP 类取响应 body 的 usage 字段（dialect 各自映射）。后端未提供 usage 时 MUST 上报零值，MUST NOT 以任何本地估算（如字符数换算）伪造计量——审计宁可少计不可虚计。上报值 MUST 非负（契约测试既有条款）。Token 消耗只发生在外部 Agent 侧：适配器自身 MUST NOT 发起任何额外 LLM 调用（如"用小模型修复 JSON"之类的隐性调用）。

#### Scenario: dialect usage 字段归一化

- **WHEN** anthropic-messages dialect 响应携带 `usage: {input_tokens: 1200, output_tokens: 340}`
- **THEN** `Result.Usage` 为 `{InputTokens: 1200, OutputTokens: 340}`，审计条目按该值计量

#### Scenario: usage 缺失上报零值不估算

- **WHEN** 本地模型端点的响应不含 usage 字段
- **THEN** `Result.Usage` 为零值，适配器不做字符数估算，不发起任何辅助 LLM 调用

### Requirement: 凭据解析边界（I-5）

适配器凭据 SHALL 全程以 `%vault:...%` 占位形态持有（配置校验已由既有契约强制），仅在**出站调用构造的瞬间**经注入的 SecretResolver 端口解析为明文：`Configure` MUST NOT 解析或缓存明文（避免明文长驻内存并进入 `/statusz`/日志面）；解析结果 MUST 只写入出站请求的鉴权位置（header/参数），MUST NOT 出现在任何日志、审计条目、`EscalationEvent`、错误信息或 `Result` 中。解析失败（占位符不存在、resolver 不可用）MUST 作为该次 `Invoke` 的结构化失败返回（错误信息只含占位符名，不含任何已解析片段），由 Router 按既有降级路径处理。SecretResolver 是消费端口：vault 生产实现属 M4 `orchestration-governance`，本能力只冻结端口并提供开发用最小实现。

#### Scenario: 明文只在出站瞬间存在

- **WHEN** 配置 `api_key: "%vault:llm.claude%"` 的适配器完成一次 `Invoke`
- **THEN** 明文仅出现在出站 HTTP 请求的鉴权 header 中；`Configure` 后的适配器状态、日志与审计条目中只见 `%vault:llm.claude%` 占位符

#### Scenario: 解析失败结构化降级

- **WHEN** SecretResolver 无法解析 `%vault:llm.claude%`
- **THEN** `Invoke` 返回含占位符名（无明文片段）的结构化错误，Router 按既有逻辑降级人工并留审计记录

### Requirement: 装配注册与零配置降级（I-6）

系统 SHALL 提供适配器装配链：`cognition` 组件启动期完成 `ParseConfig → Validate → 按 AdapterConfig.Type 经工厂构造 → Configure → 注册表注册 → NewRouter 装配`（sanitizer/validator/audit/sessions 全部复用 `internal/cognition` 既有实现，MUST NOT 重写）；停止期对全部已注册适配器调用 `Close()`。`human` 名下 MUST 恒注册既有 `HumanEscalationAdapter`（无论配置如何），保证 Router 的降级终点永远存在。`cognition` 段缺失或 `adapters` 为空时，装配 MUST 成功完成（仅含 human），底座照常启动，0 Token 回放/批量不受影响。启动期对各适配器的 `Probe` 探测失败 MUST 降级为结构化告警——适配器保留注册（运行期 `Invoke` 失败由 Router 既有降级兜底），MUST NOT 令 `praxisd` 启动失败或崩溃（I-6：坏驱动与无驱动都不得影响确定性能力）。

#### Scenario: 零配置照常启动且回放 0 Token

- **WHEN** 配置无 `cognition` 段，`praxisd` 启动并执行一次不触发认知需求的技能回放
- **THEN** 装配成功（注册表仅含 `human`），回放正常完成且 `token_cost` 为 0

#### Scenario: 无驱动时认知需求升级人工

- **WHEN** 注册表仅含 `human` 时 Router 收到 `Relocate` 请求
- **THEN** 请求经 human fallback 返回 needs-human 结果并留审计记录，无任何 LLM 调用、进程不崩溃

#### Scenario: Probe 失败不阻断启动

- **WHEN** 某配置适配器的后端不可达导致启动期 `Probe` 失败
- **THEN** 产生结构化告警、`praxisd` 照常完成启动，该适配器保留注册且运行期请求失败时经 Router 降级人工

#### Scenario: 停止期资源释放

- **WHEN** `cognition` 组件 Stop
- **THEN** 全部已注册适配器的 `Close()` 被调用，无孤儿子进程或挂起连接遗留

### Requirement: 适配器准入契约测试

每个厂商适配器实现 MUST 通过 `internal/cognition/contracttest` 既有契约测试套件（`agent-adapter-contract` 冻结的准入门槛）：信封翻译不丢字段、返回归一化过 `return_schema` 校验、token 上报非负、`ctx` 取消及时响应、`Close()` 幂等释放。套件运行 MUST 零真实网络、零 LLM：每个适配器配套本地 fake 后端（进程内 MCP server、`httptest` HTTP 端点、fake 本地 gateway、fake 反向回调会话）承接协议交互。为支持各适配器以自身合法配置进入套件，套件 SHALL 做向后兼容扩展（可选注入适配器自有 `AdapterConfig` 与后端 fixture），既有 fake/human 调用点 MUST 不修改仍通过。

#### Scenario: 四类适配器全部通过同一套件

- **WHEN** 对 MCP client、Cursor 回调、OpenAI 兼容、openclaw CLI 四个适配器分别以本地 fake 后端运行契约测试套件
- **THEN** 全部子测试通过，运行过程无真实网络访问与 LLM 调用

#### Scenario: 套件扩展向后兼容

- **WHEN** 套件扩展合入后重跑既有 `FakeAdapter` 与 `HumanEscalationAdapter` 的契约测试
- **THEN** 既有调用点不修改仍全部通过

### Requirement: M5 里程碑验收（SC9 驱动侧）

本能力 SHALL 满足 SC9 的驱动侧验收（蓝图 00 §5）：(1) 可替换性——同一条 detached 自愈路径（`Relocate` 信封经 `Router.Dispatch` → default_healer → `LocatorBundle` 归一化返回）分别以 MCP client（Codex 形态）、OpenAI 兼容（chat-completions 与 anthropic-messages 两 dialect）、openclaw CLI 适配器为 default_healer 完成闭环，切换只改配置不改代码；Cursor 回调适配器以 attached 路径完成同一闭环；(2) 无驱动底线——不配任何 Agent 驱动时，0 Token 回放/批量照常成功，L2/L3 需求优雅升级人工。自动化验收以"真实适配器 + 本地 fake Agent 后端"覆盖协议闭环；对接真实外部 Agent 的验证以可复跑的手动验收清单交付（外部 Agent 不纳入 CI 依赖）。

#### Scenario: 换驱动只改配置

- **WHEN** 同一自愈用例先后以 `default_healer.adapter` 指向 mcp-client、openai-compatible（两 dialect）、cli 适配器执行
- **THEN** 每次都完成 `Relocate → LocatorBundle → schema 校验通过` 闭环且留下含适配器标识/模型/TokenUsage 的审计条目，切换过程无代码改动

#### Scenario: attached 路径经 Cursor 回调闭环

- **WHEN** 以 fake 在场会话模拟 Cursor 发起的 Run 触发 `Relocate`
- **THEN** 请求经 Cursor 回调适配器交回该会话并完成同一结构化闭环，而非路由到 default_healer

#### Scenario: 不配任何 Agent 时底线成立

- **WHEN** 无任何适配器配置的环境执行回放与批量各一次，其中一次人为触发 L2 需求
- **THEN** 回放/批量正常完成且 `token_cost` 为 0，L2 需求经 human fallback 升级人工并留审计，无 LLM 调用
