## Context

蓝图 10 §5 定义了 Agent 驱动适配器的三类接入形态（MCP 类 / API 类 / CLI 进程类）与六个具体适配器（Cursor、Codex、Claude、通用 OpenAI 兼容、openclaw、Human）。M0 `cognition-port-contract` 已把"插座侧"全部实现并归档：`internal/cognition/port.go` 冻结了 `Adapter` 五方法接口（文件头注释明文"M1/M2/M5 变更以实现方式接入，不得扩此接口"）、`AdapterType` 四枚举（`mcp-server-inbound | mcp-client | openai-compatible | cli`）、`AdapterConfig`（`Params map[string]string`，机密只允许 `%vault:...%`）、`TokenUsage`/`Result`/`AdapterRegistry`/`Router` 契约；`router.go` 实现了三分支路由与「脱敏 → 能力裁剪 → Invoke → schema 校验 → 写动作护栏 → 审计」单点编排（一次失败即降级 human fallback，重试策略只在 Router）；`config.go` 实现了 cognition 段解析与启动校验（悬空引用、非法 type、明文机密拒载、CLI 未隔离不得任默认驱动、`Redacted()` 日志脱敏）；`adapter_human.go` 提供内置兜底；`contracttest/` 提供实现无关的准入套件（`RunAdapterContract` + `FakeAdapter` + 导出的 `Check*` 判据）。`session.go` 冻结了 attached 路由的 `CallerSession`/`CallerSessionSource` 约定，`mcpstub.go` 占位 inbound MCP server（恒无会话，真实会话表属 M5 `mcp-agent-interface`）。

当前注册表接口无生产实现、`cognition.Service` 组件是空占位（`component.go` 注释指明装配待接入）、`go.mod` 无任何 MCP/LLM 相关依赖、`internal/vault` 是空占位组件（vault 本体属 M4）。M2 `self-heal-tiered`（已提案）的 L2/L3 与其 design D9（"一律经 `Router.Dispatch`，零适配器感知"）是本 change 适配器的第一消费方。

约束（不可违背）：

- **接口冻结**：`Port`/`Adapter`/`Router`/`AdapterRegistry`/信封/六返回类型/`AgentCaps`/`AdapterTypes` 全部 M0 冻结，本 change 只实现、不修订；`internal/cognition` 既有文件中属冻结契约面的（`port.go`/`envelope.go`/`returns.go`/`schema.go`/`router*.go`/`sanitize.go`/`audit.go`/`session.go`/`errors.go`/`adapter_human.go`/`mcpstub.go`）零修改。
- **I-6**：适配器是配置项不是代码依赖；零配置/坏配置/后端不可达都不得影响 `praxisd` 启动与 0 Token 确定性路径；human fallback 恒可达。
- **I-5**：凭据只经 `%vault:...%` 引用；明文只在出站调用构造瞬间存在；日志/审计/升级事件/错误串只见占位符。
- **I-4**：Token 只发生在外部 Agent 侧；适配器归一化上报 `TokenUsage`，不虚计、不发起隐性辅助 LLM 调用。
- **R10**：信封翻译与返回解析必须单源共享，新增 Agent 只写传输差异。
- **R11**：openclaw 类系统级权限 Agent 的隔离约束必须机器强制。
- **边界**：inbound MCP 工具面（`explore_task`/`run_skill`/`observe`/`act`…）属 M5 `mcp-agent-interface`，本 change 不定义任何 inbound 工具；Cursor 适配器只做 outbound 回调这半边。

stakeholders / 下游：M5 里程碑验收（SC9 驱动侧）；`self-heal-tiered`（detached 自愈的真实 healer）；`batch-parameter-template`（M4 无人值守批量自愈）；`mcp-agent-interface`（M5，提供 Cursor 回调的真实会话与 `CallerSessionSource` 实现）；`orchestration-governance`（M4，提供 SecretResolver 的 vault 生产实现）。

## Goals / Non-Goals

**Goals:**

- 实现共享 envelope codec：信封 → 提问渲染（含 return_schema JSON 形状约束）、Agent 输出 → 六返回类型严格解码、usage → `TokenUsage` 归一化，单源供全部适配器复用。
- 实现四个厂商适配器：MCP client（Codex 形态，threadId 会话保持、approval/sandbox 受控）、Cursor outbound 回调（attached 专属，经 inbound 会话反向通道，fake 会话先行）、OpenAI 兼容 HTTP（chat-completions 缺省 + anthropic-messages dialect 承载 Claude，覆盖本地模型）、openclaw CLI（沙箱强制三约束）。
- 实现能力声明构造（类型基线 + params 覆写、如实声明）与 SecretResolver 凭据解析端口（出站瞬间解析、最小开发实现）。
- 实现装配链：注册表内存实现、type → 构造器工厂、`cognition.Service` Start/Stop 接线（human 恒注册、Probe 失败降级告警）、attached 专属类型的启动校验扩展。
- 契约测试套件向后兼容扩展 + 每适配器本地 fake 后端，四适配器全部过同一准入套件。

**Non-Goals:**

- 不实现 inbound MCP server 工具面与真实会话表（`mcp-agent-interface`）；不改 `mcpstub.go`。
- 不修改 Cognition Port 接口、Router、Sanitizer、ReturnValidator、写动作护栏、审计、信封/返回类型、任何 proto。
- 不实现自愈编排（`self-heal-tiered` 消费本 change）；不实现 vault 本体与凭据治理（M4）；不做适配器运行期健康巡检/熔断治理（M4 观测范畴）；不做服务化（M6）。
- 不追求覆盖各家 Agent 的全部私有功能——适配器只承载七操作认知契约，厂商特性以"能完成结构化认知问答"为限。

## Architecture Assessment

### Existing Design Reuse

- **`internal/cognition` 冻结面全部复用**：`Adapter`/`AdapterConfig`/`TokenUsage`/`Result` 是实现目标；Router 的脱敏/裁剪/校验/护栏/审计单点编排意味着适配器内**零安全逻辑重复**——适配器拿到的信封已脱敏、已按能力裁剪，返回交出去后由 Router 校验与拦截；`NewReturnValidator` 被共享解码器直接调用（判据不双轨，与 contracttest `CheckResult` 同源）；`HumanEscalationAdapter` 原样复用为恒注册兜底。
- **`config.go` 既有解析与校验复用**：`ParseConfig`/`Validate`/`Redacted` 不重写；`AdapterConfig.Params` 自由字段承载全部厂商差异（dialect、工具名、能力覆写、endpoint），这是契约期就预留的自由度；attached 专属校验以对 `validateDriverRef` 的**追加规则**落地（非冻结契约面，见 D4）。
- **`contracttest/` 准入套件复用并扩展**：`RunAdapterContract`/`Check*`/`NewEnvelope` 判据全部沿用；扩展仅增可选注入点（适配器自有合法配置 + 后端 fixture 生命周期），既有 fake/human 调用点不动。
- **`daemon.Component` 生命周期复用**：装配接线落在 `cognition.Service`（`component.go` 本就是待填充占位，非冻结面），Start/Stop 语义与其它组件一致。
- **测试模式复用**：M0 确立的"契约测试 + fake 后端 + 不变量守护 + 静态 import 校验"模式直接沿用；`httptest.Server`（标准库）承载 HTTP 类 fake 后端，进程内 MCP server 承载 MCP 类 fake 后端。

无法复用、需本变更新建的：envelope codec（提问渲染/严格解码/usage 归一化）、四个适配器的传输实现、SecretResolver 端口、注册表内存实现与工厂、装配接线——这些是"翻译与传输"的本体，代码库中无既有实现。

### Boundaries and Ownership

- **capability 归属**：`agent-adapters`，代码位置 `internal/cognition/adapters/`（新子包：codec、四适配器、caps 构造、SecretResolver、注册表、工厂分文件同包；fake 后端在 `adapters/…_test.go` 与可复用的 `adapters/adaptertest/`）。子包依赖父包 `internal/cognition` 的冻结类型，父包不依赖子包（装配经 `component.go` 注入，避免环）。
- **调用关系**：`cognition.Router` →（`AdapterRegistry.Resolve`）→ `adapters.*` → 外部 Agent（MCP stdio 子进程 / HTTPS / 本地 gateway / inbound 会话反向通道）。**无调用边**：`adapters` → `internal/interpreter`/`internal/selfheal`/`internal/transport`/驱动库（适配器只做认知翻译，不触浏览器）；`adapters` 导出面 → 任何第三方类型（MCP SDK 类型封装在包内，见 D2）。
- **数据/状态所有权**：`run_id → threadId` 会话映射归 MCP client 适配器实例（进程内，`Close()` 清空，容量有界见 Risks）；HTTP client 连接池归 HTTP 适配器实例；注册表实例归 `cognition.Service`；凭据明文不为任何组件所有——只在出站请求构造的栈上短暂存在。
- **失败/超时/取消/并发/资源释放**：超时与取消一律经 `ctx` 传递（MCP 调用中断、HTTP 请求中断、子进程 kill）；适配器一次失败即结构化返回错误，**不自行重试**（Router 契约）；`Invoke` MUST 并发安全（Router 可能并发调度不同 Run）；`Close()` 幂等，终止子进程/关闭连接/清映射；启动 `Probe` 失败降级告警（I-6），运行期失败由 Router 降级 human。
- **与 `mcp-agent-interface` 的边界（Cursor 双角色协调点）**：Cursor 对底座是"inbound 的 client、outbound 的被回调方"。inbound MCP server 本体（工具面、会话表、`CallerSessionSource` 真实实现）归 `mcp-agent-interface`；本 change 拥有 outbound 半边——定义 `CallbackSessionSource` 消费接口（按 `run_id` 取"能向该在场会话发起反向认知请求"的通道句柄）并实现 Cursor 回调适配器。`mcp-agent-interface` 实施时 MUST 让其会话对象同时满足 `cognition.CallerSessionSource`（M0 已冻结，供路由判在场）与本 change 的 `CallbackSessionSource`（供回调执行）。两接口分开：前者是路由查询（M0 拥有），后者是传输执行（本 change 拥有），避免本 change 反向修改 M0 冻结类型。

### Options and Rationale

- **代码位置：`internal/cognition/adapters/` 子包 vs 顶层 `internal/agentdrivers/` vs 平铺进 `internal/cognition`**——选子包。适配器是 Cognition Port 的实现方，蓝图 01 组件目录把认知面归 `cognition`；平铺进父包会让冻结文件与实现文件混居、静态守护（"冻结面零 diff"）不可判定；顶层新包则把"认知的半边"搬出认知目录，徒增一个包边界却无独立复用方。子包方案下父包→子包无 import（装配在 `component.go` 注入），依赖方向单一。
- **MCP 协议实现：官方 `modelcontextprotocol/go-sdk` vs 手写最小 stdio JSON-RPC client**——选官方 SDK，理由：(1) MCP 是本项目一等公民协议（inbound MCP server 是 M5 另一 change 的本体，SDK 一次引入两处复用，届时 server 侧同样需要）；(2) 协议含初始化握手、能力协商、通知、取消等状态机，手写最小实现在 Codex（stdio 子进程）与 Cursor（同会话反向请求）两种形态下要各写一遍，维护成本高于依赖成本；(3) 它是**协议 SDK 而非厂商 SDK**——`agent-adapter-contract` 的"接口不依赖厂商 SDK"约束针对的是 Adapter 接口面不泄漏厂商类型，SDK 类型全部封装在 `adapters` 包内、不出现在任何导出签名（静态校验守护，见 tasks）。替代方案（手写最小 client）保留为回退路径：若实施期发现 SDK 与 Go 1.26 或 codex mcp-server 存在不兼容，回退实现只需覆盖 initialize + tools/call + cancel 三个消息，接口面不变。AGENTS.md"新依赖先论证"的要求以本节 + Complexity and Exceptions 履行。
- **Cursor outbound 的通道：同一 inbound 会话的反向请求 vs 底座另起 MCP client 连接 Cursor**——选同会话反向请求（MCP 协议的 server→client 请求语义，即 sampling 类回调）。蓝图 10 §5"outbound 时底座作为 MCP client 回调 Cursor 暴露的工具"的实质是"把认知请求交回正在驱动底座的那个 Cursor 会话"；attached 路由的价值正在于**同一会话的任务上下文**（蓝图 10 §3）。另起独立连接的问题：Cursor 不暴露稳定的外部可连 MCP server 端点，且即使可连，新连接也不携带发起会话的上下文，attached 语义名存实亡。取舍：反向请求依赖客户端声明相应能力——会话未声明时适配器返回结构化错误、Router 降级（等价"会话不在场"），不阻塞。真实会话对象由 `mcp-agent-interface` 提供，本 change 以 fake 会话完成实现与全部测试（gate 显式标注）。
- **attached 专属校验的 spec 归属：ADDED 进 `agent-adapters` vs MODIFIED `agent-adapter-contract`**——选 ADDED。抽象契约对 `mcp-server-inbound` 只冻结了枚举值，从未定义其运行期语义；"该类型是 attached 专属、不得任 detached 默认驱动"是本 change 在定义其语义时派生的约束，归语义定义者所有——与 `self-heal-tiered` 生产者侧枚举化 `HealRecord.level`（其 design D6）同构。代码上是对 `validateDriverRef` 的追加分支（`config.go` 非冻结契约面，其既有规则与错误语义零改动）。否决 MODIFIED：抽象契约的"适配器注册与配置模型"requirement 文本与 scenarios 无一变化，强行 MODIFIED 会把实现方细节上提进抽象契约，未来每新增一条实现侧校验都要再动归档 spec。
- **Claude 接入：`openai-compatible` 的 `dialect` param vs 新增 `claude-api` AdapterType**——选 dialect param。`AdapterTypes` 是 M0 冻结枚举（改它就是动冻结契约 + MODIFIED 归档 spec）；蓝图 10 §6 的配置示例本就写 `"claude-api": { "type": "openai-compatible", … }`——契约期已把 Claude 归入 API 类。Messages API 与 Chat Completions 的差异（路径、`x-api-key` vs `Authorization`、`max_tokens` 必填、usage 字段名、content block 形状）是 HTTP 形状差异而非接入形态差异，dialect 恰好承载。本地模型（Ollama/vLLM）天然走缺省 dialect，零额外代码。
- **返回结构化的强制手段：codec 输出约束 + 严格解码 vs 各家原生 structured-output 特性**——选前者为契约、后者为增强。各家原生手段（OpenAI `response_format`、Claude tool-use 强制、MCP structured content）可用性参差；把正确性押在厂商特性上会让"哪些后端可用"碎片化（R10）。codec 在提问中声明 JSON 形状 + 解码严格拒绝，是所有后端一致的最低可靠层；dialect 实现可叠加原生特性提高首发成功率，但失败判定只看严格解码。解码失败不在适配器内重试（Router 契约：一次失败即降级），防重试放大。
- **凭据解析时机：`Invoke` 出站瞬间 vs `Configure` 期解析缓存**——选出站瞬间。`Configure` 期解析会让明文长驻适配器字段，`/statusz`、panic dump、日志任何一处疏漏都成泄漏面；且 vault 轮换后旧明文残留。出站瞬间解析 + 只写入请求鉴权位置，把明文生命周期压到最短（I-5）。代价是每次 `Invoke` 一次 resolver 调用——resolver 是本地接口（M4 vault 亦为本地组件），开销可忽略。开发用最小实现从环境变量映射解析（`%vault:llm.claude%` → 约定环境变量名），生产实现由 M4 替换注入。
- **Probe 失败的启动语义：告警降级 vs 启动失败**——选告警降级。配置校验（形状/引用/机密/沙箱）已在启动期强制失败——那是用户可修的确定性错误；Probe 探的是外部后端可达性，属运行环境瞬态，令 `praxisd` 因外部 Agent 不在线而拒绝启动直接违反 I-6（确定性能力不依赖任何 Agent）。运行期真调用失败由 Router 单次降级 human 兜底，行为可审计。

### Quality Attributes

- **安全（I-5/R11）**：明文机密生命周期最短化（出站瞬间）；错误串/审计只含占位符名（`config.go` 既有"值已隐去"风格延续）；openclaw 三重隔离约束机器强制（Configure 拒载 + loopback/UDS 限定 + 不本地执行建议）+ 既有启动校验第四重（未隔离不得任默认驱动）；写动作护栏在 Router 既有单点，适配器不放行任何执行。
- **可靠性**：适配器故障域隔离——单适配器 Invoke 失败经 Router 降级 human，不影响其它适配器与确定性路径；threadId 失效自动重建会话；子进程崩溃由下次 Invoke 的连接错误暴露并降级。
- **可测试性**：codec 是纯函数（渲染/解码/归一化），全部离线单测；四适配器各配本地 fake 后端过同一契约套件（零网络零 LLM）；SC9 协议闭环自动化，真实外部 Agent 以手动验收清单覆盖（外部依赖不进 CI）。
- **性能**：适配器在认知请求路径上（本就是秒级 Agent 交互），无回放路径开销——0 Token 回放不经过本包任何代码。
- **可观测性**：复用 Router 的 `AuditEntry`（适配器标识/模型/TokenUsage/耗时/schema 结果）；Probe 告警结构化；不新增观测面（M4 接管治理）。
- **可维护性**：新增 Agent = 新传输实现 + 复用 codec + 过契约套件（R10 的"只写一个适配器"承诺）；dialect 新增同理。

### Complexity and Exceptions

- 新增 `internal/cognition/adapters/` 子包属**当前真实复杂度**：SC9 是 M5 里程碑验收本体，四类接入形态是蓝图 10 §5 的明文清单，非投机设计。控制方式：包内只做"翻译 + 传输"，安全编排零重复（全在 Router）；导出面限定为构造器/工厂/SecretResolver 端口/`CallbackSessionSource` 接口。验证方式：契约套件 + 不变量守护 + 静态校验（冻结面零 diff、SDK 类型不出导出面）。回滚方式：`cognition` 段清空即回"无驱动"语义；移除子包与装配接线即回 M0 状态，无持久化、无协议变更。
- 新增第三方依赖一项（MCP 协议 SDK，D2 已论证：一次引入、M5 两 change 复用、有手写回退路径）；HTTP 类零新依赖（标准库）；不新增持久化表、跨进程协议、配置顶层段。

## Decisions

- **D1：适配器落 `internal/cognition/adapters/` 子包，冻结文件零修改；装配接线落非冻结的 `component.go`。** 替代：平铺父包——否决，冻结面守护不可判定；顶层新包——否决，无独立复用方徒增边界。
- **D2：引入官方 MCP Go SDK（协议级依赖），类型封装包内不出导出面；手写最小 stdio client 为回退路径。** 替代：手写——否决为首选（两种 MCP 形态 × 协议状态机的维护成本），保留为回退。
- **D3：Cursor outbound 经同一 inbound 会话的 MCP 反向请求实现；本 change 定义 `CallbackSessionSource` 消费接口 + fake 会话先行，真实会话 gate 在 `mcp-agent-interface`。** 替代：底座另起 MCP client 连 Cursor——否决，无稳定端点且丢失发起会话上下文，attached 语义失效。
- **D4：`mcp-server-inbound` 类型"attached 专属、不得任 detached 默认驱动"以 ADDED requirement 落本 change spec，代码为 `validateDriverRef` 追加分支。** 替代：MODIFIED `agent-adapter-contract`——否决，抽象契约文本零变化，实现侧语义归实现方（类比 self-heal D6）。
- **D5：Claude 经 `openai-compatible` 的 `dialect: anthropic-messages` param 承载，不新增 AdapterType。** 替代：扩枚举——否决，动 M0 冻结契约；蓝图 10 §6 配置示例已把 Claude 归 API 类。
- **D6：结构化返回以"codec 提问形状约束 + 严格解码"为统一契约，厂商原生 structured-output 仅作增强；解码失败不在适配器内重试。** 替代：依赖厂商特性——否决，可用性碎片化（R10）；适配器内重试——否决，违反 Router 单点重试契约。
- **D7：凭据在 `Invoke` 出站瞬间经 SecretResolver 解析，`Configure` 不解析不缓存；端口归本 change，vault 生产实现归 M4。** 替代：装配期解析缓存——否决，明文长驻 + 轮换残留（I-5）。
- **D8：MCP client 适配器以 `run_id → threadId` 映射维持 Codex 会话；首请求建会话、后续续写、失效重建；approval-policy/sandbox 保守受控。** 替代：每请求新会话——否决，丢失同 Run 修复上下文（蓝图 10 §5 明文 threadId 语义）。
- **D9：启动 `Probe` 失败降级为结构化告警，适配器保留注册；配置形状错误仍启动期硬失败。** 替代：Probe 失败拒启——否决，外部 Agent 可达性不得绑架确定性能力（I-6）。
- **D10：能力声明 = 接入类型保守基线 + params 显式覆写；`structured_output` 恒 true（codec 保障），`vision` 缺省保守为 false、由配置声明开启。** 替代：运行期探测模型能力——否决，各家探测面不一致且引入启动期外呼；错误声明的代价（截图发给盲模型）由"如实声明"契约 + 手动验收清单覆盖。

## Risks / Trade-offs

- [MCP SDK 与 `codex mcp-server` 协议细节漂移（工具名/参数 schema/threadId 字段随 Codex 版本变化）] -> 工具名与会话参数经 params 可覆写（不改代码适配新版本）；契约测试用进程内 fake MCP server 锁定适配器侧行为；真实 Codex 联调入手动验收清单；SDK 不兼容时回退手写最小 client（D2）。
- [弱模型/本地模型 JSON 输出不达标，严格解码高失败率] -> codec 提问含逐字段形状与示例；dialect 叠加原生 structured-output 增强；失败即降级 human 可审计（不静默重试烧 token）；模型选择本就是配置项，验收清单给出已验证模型组合。
- [`run_id → threadId` 映射无界增长（长驻进程大量 Run）] -> 映射设容量上界 + LRU 逐出（逐出仅意味着该 Run 下次请求重建会话、丢历史但不失败）；`Close()` 全清。
- [Cursor 反向请求能力依赖客户端支持，且真实会话 gate 在 `mcp-agent-interface`] -> 会话未声明能力/无会话时结构化失败 → Router 既有降级（attached 失败等价会话不在场）；本 change 全部测试以 fake 会话完成，接线任务显式 gate（tasks 6.2），SC9 的 Cursor 半边在 gate 满足后闭环。
- [SecretResolver 开发实现（环境变量映射）被误用于生产] -> 实现命名与文档显式标注 dev-only；M4 vault 落地时替换装配；审计/日志脱敏与实现无关（占位符边界在适配器层）。
- [openclaw gateway 协议面不稳定（项目演进快）] -> 适配器只依赖"文本进/文本出 + usage"最小交互面，endpoint/路径经 params 配置；隔离三约束与协议无关，先于协议细节冻结。
- [同一 Run 并发认知请求打到同一 threadId 造成会话串扰] -> M2 self-heal 契约保证单 Run 自愈顺序执行（其 design"同一时刻至多一个失败步在自愈"）；适配器仍对映射做并发安全保护，同 Run 并发请求串行化到会话上。

## Migration Plan

全新能力，无存量迁移。随 `praxisd` 二进制包含 `internal/cognition/adapters/`；行为完全由 `cognition` 段配置驱动——不配置任何 adapters 时与 M0 行为逐字节等价（仅 human 注册）。回滚：清空 `cognition.adapters` 配置即回"无驱动"模式（运行级回滚，零代码变更）；移除子包 + `component.go` 装配接线 + contracttest 扩展即回 M0 状态（代码级回滚）——无数据库 schema、无 proto 变更、无持久化副作用；`go.mod` 中 MCP SDK 依赖随包移除。

## Open Questions

- `codex mcp-server` 的 `codex`/`codex-reply` 工具参数 schema 与 threadId 字段名以实施期实测 Codex CLI 版本为准冻结缺省值（params 可覆写已留缓冲），实施首任务确认，不阻塞本变更。
- Cursor 客户端对 MCP 反向认知请求（sampling 类）的能力声明范围以 `mcp-agent-interface` 实施期实测为准；不支持时 attached 对 Cursor 退化为"降级 detached/human"，SC9 的 Cursor 项以其实际支持面验收。
- 开发用 SecretResolver 的环境变量命名约定（如 `%vault:llm.claude%` → `PRAXIS_VAULT_LLM_CLAUDE`）实施期与 M4 vault 的 key 语法对齐后冻结。
- `Capabilities().LongContext` 的布尔粒度对"按预算选驱动"是否够用，留 M4 治理期评估（M0 design 已预留数值化兼容字段追加路径）。
