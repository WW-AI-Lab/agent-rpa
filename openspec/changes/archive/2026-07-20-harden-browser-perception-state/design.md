## Context

当前真实 daemon 链路已能驱动 headful Chrome，但 `observe`、`extract` 和候选动作并非同一个可信页面事实：Go 层没有把 channels 传给 `SnapshotRequest`，driver-cdp 的 DOM 可为空且 `Extract` 仍是 schema 回显，1688 登录遮罩能被截图看到却未进入 AX 或候选过滤。现有 `multimodal-sensing` 已提供确定性融合和冲突标注基础，BrowserNode 已有 14 RPC、Snapshot/Extract 与稳定 `ref`，因此本设计扩展现有契约，不引入第二套感知服务。

该变更横跨 proto、driver、sensing、orchestrator 和 inbound tool，是共享契约显著变更。实现前必须先冻结 additive wire fields、Go types、枚举和 contract tests；真实站点验证只能证明相应层级，不能用 fake 或本地 fixture 冒充。

## Goals / Non-Goals

**Goals:**

- 让外部 Agent 经 MCP/REST 获得可判定、可追踪、同 epoch 的页面事实。
- 让 DOM/AX/screenshot/OCR/网络通道缺失或冲突显式可见，并确定性识别 login/challenge/modal/error 等 blocker。
- 阻断态 fail closed：不暴露被遮罩背景候选，不触发输入，必要时升级 `NEEDS_HUMAN`。
- 让 `extract` 真正按受限 schema 提取、校验类型并返回字段 provenance/diagnostics，全程 0 Token。
- 保持 BrowserNode 14 RPC、驱动可替换、Vault 边界与无内置 Agent 不变量。

**Non-Goals:**

- 不定义 stale-ref 后的动作执行、select/scroll 语义或动作完成状态；由 `enforce-safe-semantic-browser-actions` 负责。
- 不接入 self-heal、生产 ReplayRunner、Profile 池或证据包总装；由 `complete-production-agent-rpa-loop` 负责。
- 不实现 OS 原生输入、反检测承诺或行为采样算法。
- 不内置 eBay→1688 翻译、商品匹配、合规判断、利润模型或供应商评分。
- 不绕过验证码、登录或站点风控。

## Architecture Assessment

### Existing Design Reuse

- 复用 `BrowserNode.Snapshot`、`BrowserNode.Extract`、`Resolve` 与 14 RPC 契约，不新增驱动专用入口。
- 复用 `internal/sensing` 的分级采集、对齐校验、确定性融合和 artifact 引用；扩展 blocker/candidate safety 规则。
- 复用 `explore` 和 `agent-tools` 的低层原语；MCP/REST 只投影统一 domain result，不复制业务逻辑。
- 复用 `run-model` 的 `NeedsHuman`、mcp-server 统一错误信封与现有脱敏 artifact store。
- 复用 BrowserNode contract suite、fake driver、受控 `httptest` 页面和 env-gated real Chrome 测试模式。

### Boundaries and Ownership

- driver 拥有原始 DOM/AX/screenshot/URL/title 采集、页面内遮罩几何、受限 schema 取值与字段级原始 provenance。
- sensing 拥有跨通道对齐、冲突规则、blocker 聚合、候选安全分类；分类必须为确定性规则，不调用 cognition。
- orchestrator 拥有 channels 请求、缺失通道策略、结果归一化和 Run 状态升级；它不解析站点业务语义。
- agenttools/mcpserver 拥有 MCP/REST 等价投影与错误信封，不重新计算页面状态。
- snapshot `epoch` 在导航、document replacement 或 driver 判定的文档身份变化时递增；同 epoch 的 `ref` 才可被后续动作安全消费。
- 超时/取消返回结构化 incomplete 状态；失败不得留下“完整快照”假象。会话关闭仍由既有生命周期负责。

### Options and Rationale

1. **选择 additive proto fields，不新增 RPC。** 现有 Snapshot/Extract 足以承载事实；新增 RPC 会破坏 I-1、增加 driver 分叉。替代方案是仅在 agenttools JSON 拼字段，但会让 REST/MCP 与 replay 看到不同事实，拒绝。
2. **选择规则化 `page_state`，不使用 LLM 页面分类。** blocker 的安全决策必须可重复、0 Token、无 Agent 也能执行。视觉难例可标 `conflict/unknown` 并升级人工，而不是猜测。
3. **选择 driver 取原始事实、sensing 做融合。** 全放 driver 会把站点策略耦合到 Python；全放 Go 则缺少页面内几何与属性。以稳定中间结构分责。
4. **选择受限 extraction DSL，而非任意 JavaScript。** 支持 object/list/scope/text/attribute/regex/basic types/required 即可覆盖 Agent 探索与结晶；任意 JS 难审计、难跨驱动且可能泄密。
5. **选择旧 driver fail-safe。** 缺少新字段时标为 `unknown/degraded` 并禁止安全敏感动作，不根据空值推断“无阻断”。

### Quality Attributes

- 安全：阻断/冲突默认 fail closed；凭据区域先遮罩，DOM/日志不保存 secret；不自动处理验证码或登录。
- 可靠性：所有通道携带同一 `snapshot_id/epoch/captured_at`；缺失原因可区分 unsupported/timeout/error/not_requested。
- 性能：默认轻通道策略不变；重截图/OCR 仍按需采集，blocker 规则使用一次快照内数据。
- 可维护性：分类枚举、wire fields 和 extraction DSL 版本化；站点专用启发式不得散落在 inbound 层。
- 可测试性：纯规则用 hermetic fixtures；driver 用受控真实 Chrome；真实站点只作 env-gated 证据，不取代确定性回归。
- 可观测性：记录状态码、冲突与 hash，不在日志内重复完整 DOM/截图/凭据。

### Complexity and Exceptions

本 change 新增的是共享消息字段与 domain types，不新增服务、数据库或第三方依赖。协议复杂度由 contract-first、枚举未知值、旧 driver 兼容测试和静态 14 RPC 守卫控制。若 wire 兼容无法满足，必须停止实现并另提 breaking migration，不得在本 change 偷渡。

## Decisions

### D1. PageState 是同一快照的不可变事实信封

`PageState` 至少包含 `snapshot_id`、`epoch`、URL/title、document identity、channel status、blockers、modal/conflicts、candidate summary 和 capture metadata。所有子结果引用同一 id；不允许把不同时间点的 AX 和 screenshot 拼成“已对齐”。

### D2. 阻断分类与候选抑制先于候选排序

当全局 modal/login/challenge 遮挡主要交互区，背景候选标为 `occluded/blocked` 且不进入 Agent 可执行列表。可操作 modal 内候选只有在策略允许且不构成验证码绕过时才可返回；登录要求默认 `NEEDS_HUMAN(reason=login_required)`。

### D3. Extraction 返回结果、诊断和 provenance 三部分

字段结果不只含 value，还要关联 schema path、scope、locator/ref、source channel、attribute/text、转换结果和 snapshot id。required 缺失、类型转换失败、不支持 schema 均返回稳定 error code；部分结果必须显式 `partial`，不得回显 schema 作为 data。

### D4. MCP 与 REST 共享同一映射函数

两种 inbound 面对同一 domain result 必须产生相同 semantic code、page state 与 diagnostics；只允许传输包装差异。契约测试对两面执行同一 golden cases。

### D5. 能力声明与证据层级分离

fake 仅证明契约，受控页面证明真实 Chrome 行为，真实站点证明现场兼容。1688 的登录状态变化只能记录 `passed/blocked/needs-human/external-unavailable`，结构缺失、错误候选或无升级不得记为 skip。

### D6. driver 是 epoch 的单一权威，控制面只校验

driver 按 session/page 维护单调 `epoch`：首次可用 document 为 1，导航提交或采集期间检测到 `document_identity` 变化时递增；`snapshot_id` 由 `session/page/epoch/capture` 的非机密标识构成。控制面不得用本地计数补造 epoch，只验证所有通道、ref、diagnostics 与 provenance 的 `snapshot_id/epoch` 一致；旧 driver 缺字段时统一归一化为 `unknown/degraded`。这样不会出现 driver 与控制面双写 epoch 后漂移，也为后续 stale-ref change 保留单一依据。

### D7. 未知枚举值和缺失 additive 字段一律失败关闭

`PageStateStatus`、channel availability、blocker/conflict、candidate safety 与 extraction status/diagnostic 的零值均为 `UNKNOWN`。新 client 消费旧 driver 时，缺少 `snapshot_id`、`epoch` 或逐通道状态即标记 degraded，安全候选不得从 legacy AX 节点乐观推导；旧 client 消费新 driver 时只读取原有 field number，忽略 additive fields。稳定 extraction codes 冻结为 `REQUIRED_FIELD_MISSING`、`TYPE_CONVERSION_FAILED`、`SCHEMA_UNSUPPORTED`、`DOM_MISSING`、`SNAPSHOT_UNSTABLE`、`STALE_SNAPSHOT` 与 `SIZE_LIMIT`。

## Risks / Trade-offs

- [截图能看到但规则无法确认 blocker] -> 返回 `conflict/unknown` 并 fail closed，保留脱敏 artifact 供 Agent/人工判断。
- [DOM 全量采集成本与敏感性] -> 采摘要/允许作用域、大小上限和脱敏；完整 DOM 不默认落盘。
- [旧 driver 不理解 epoch] -> capability negotiation 标 degraded；安全动作后续 change 必须拒绝消费无 epoch ref。
- [站点频繁变化导致误报] -> 以几何、可见性、role、document 状态等通用规则为主；站点 fixture 只做回归样本。
- [字段 provenance 增大响应] -> 默认返回紧凑引用与 hash，详细 artifact 按需获取。

## Migration Plan

1. Gate 0：完成并归档 `browser-transport-runtime-wiring`，确认真实 daemon/driver 生命周期稳定。
2. Wave 0：冻结 proto additive fields、Go domain types、枚举、兼容规则和 contract tests；生成代码并验证 14 RPC 不变。
3. Wave 1：并行实现 driver perception/extraction 与 sensing blocker/candidate safety，目录互不重叠。
4. Wave 2：串联 orchestrator channels/result、agenttools/mcpserver 双面投影；旧字段保留一个兼容窗口。
5. Wave 3：受控 real Chrome、REST/MCP 等价和 env-gated 1688 未授权只读验证；结果交给 `live-site-e2e-acceptance` 最终验收。
6. 回滚：关闭新 capability projection 并回退到旧字段读取；任何安全敏感调用在回滚态必须报告 degraded，不得乐观执行。

## Open Questions

- DOM 摘要的默认大小与 provenance 保留粒度需要用 eBay/1688 样本测量后定阈值。
- `login_required` 是否允许站点策略声明“可由已有 profile 自动恢复”；本 change 默认升级人工，不负责 profile 恢复。
