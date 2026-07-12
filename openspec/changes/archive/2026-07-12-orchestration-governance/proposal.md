# Proposal: orchestration-governance

## Why

蓝图 05 定义的**编排与数据面**是 Agent-RPA 从"能跑通一次回放"走向"可治理、可恢复、可审计的生产底座"的关键一跃：一次执行统一收敛为一个 **Run**（探索/回放同构），经准入门（Policy）、工作队列、Vault 机密治理、Run 留痕与告警形成闭环。M0/M1/M2 已把这一层的**素材**逐一备齐但无人编排：M1 `replay-interpreter-zero-token` 冻结了进程内 `RunContext`（`token_cost` 计量、`SelfHealHook`/`VaultResolver` 挂载点）却明言"RUN/HEAL_EVENT 持久化留给 M4 orchestration-governance"；M2 `self-heal-tiered` 把 HEAL_EVENT 完整持久化、护栏配置化、trust_score 计算三项**显式让渡给本 change**（其 design D5/D8）；M2 `multimodal-sensing` 的截图 artifact 只做最小本地存储、把配额/清理/远端治理让渡给本 change；`skill-registry` 的 `trust_score` 只落"存取"、把"计算策略"预留给后续 change；`session-pool` 已有按域并发/速率护栏但缺一个站点策略权威来源。没有本 change，这些能力各自为战：Run 无生命周期与崩溃恢复（SC5 落空）、护栏无准入权威与审批回环（SC8 落空）、机密无集中治理（I-5 无落点）、回放 `token_cost` 无守门告警（I-4 的可观测抓手悬空）。

同时，两条架构不变量的**治理半边**必须由本 change 机器强制而非靠约定：**I-4**——本 change 是 `token_cost` 守门员的最终落点（蓝图 05 §6），回放/批量 Run 的 `token_cost` 恒为 0 且一旦出现 `token_cost>0` 立即告警排查（触发了自愈或误配）；**I-5**——本 change 拥有 Vault 与 Secret Broker，机密只进加密静态存储、`%vault:...%` 占位只解引用注入运行内存、技能包/日志/留痕/审计只见占位。此外蓝图 05 的责任使用护栏（站点速率上限、禁行区、高风险动作许可、预算、并发上限）与审批点（NeedsHuman/approve）要求准入门与人类确认回环在能力定义期就成为可验证约束（SC8）。本 change 属 **M4 编排治理与批量**，验收 SC5（生命周期/崩溃恢复）与 SC8（护栏/机密/审批）。

## What Changes

- **新增 Run 模型与持久化（`run-model`）**（`internal/runmodel/`）：定义 Run 记录字段（`run_id`/`mode(explore|replay)`/`skill_ref`/`inputs`/`tier`/`identity`/`token_cost`/`status`/`artifacts`/`heal_events`/`escalations`）与 Run 状态机（`Queued → Admitted|Rejected → Running → Healing|NeedsHuman → Succeeded|Failed`，蓝图 05 §2）；接管 M2 `self-heal-tiered` 让渡的 **HEAL_EVENT 完整持久化**与 **ESCALATION 持久化**；提供 trust_score 计算所需的 RUN 数据面（连续成功回放数、近期自愈频率）。存储为本地 SQLite（复用 `skill-registry` 同一数据库）+ 文件系统 artifacts，schema 经 Go 接口抽象与版本化迁移，为服务化换 Postgres 预留而不实现（蓝图 05 §8）。
- **新增编排与调度（`orchestrator`）**（`internal/orchestrator/`）：**Run Manager** 驱动 Run 走完状态机（含崩溃后从检查点恢复未完成 Run，SC5）；**Scheduler** 支持手动/cron/事件/Webhook 四类触发（蓝图 05 §7）；**Work Queue** 提供批量/参数化回放的工作队列基础设施（item `{skill_ref, inputs, priority}`、业务键幂等去重、指数退避重入队、身份分片，蓝图 05 §3）供 M4 `batch-parameter-template` 消费；与 `session-pool`（申请隐身会话）、`replay-interpreter`（发起 0 Token 回放）的调度衔接。既有 `internal/orchestrator/` 的探索编排（explore/observe/act/extract）保持不变，本 change 在其上叠加 Run Manager/Scheduler/Work Queue。
- **新增护栏策略引擎（`policy`）**（`internal/policy/`）：**Policy Engine** 作为准入门（Admission）——校验站点速率上限、禁行区、高风险动作许可、预算上限、并发上限，通过则 `Admitted`、不过则 `Rejected`（责任使用护栏落点，蓝图 05 §2）；**Site Policy** 模型（按域可配置）；与 `session-pool` 既有按域并发/速率护栏协调——Policy 是策略权威，session-pool 在会话层执行，二者计数不重复不泄漏。
- **新增 Vault 与 Secret Broker（`vault`）**（`internal/vault/`）：**Vault** 加密静态存储凭据/身份画像/代理资产（蓝图 05 §4）；**Secret Broker** 解引用 `%vault:...%` 仅注入运行内存、日志/留痕默认脱敏（实现 M1 冻结的 `interpreter.VaultResolver` 接口，I-5）；OTP/2FA TOTP 种子托管或人工回填审批点（不把二次验证自动绕过为对抗手段，蓝图 00 §6/N3）。本 change 把 `internal/vault` 从占位 Service 升级为真实实现。
- **新增可观测性与审计（`observability`）**（`internal/observability/`）：**Run Store** 留痕（关键帧截图/动作级 Trace/网络摘要，默认脱敏）；**Metrics/Trace**；**回放 `token_cost=0` 守门告警**（I-4 守门员，蓝图 05 §6）——回放 Run 出现 `token_cost>0` 即告警；**自愈频发/被拦升档告警**；**审批点回环**（NeedsHuman/approve 的内部机制与待批可见性，配合 orchestrator 的 Run Manager 恢复）；**trust_score 计算**（经 `registry.SetTrustScore` 既有写路径写入，消费 run-model 的 RUN/HEAL_EVENT 数据）；接管 `multimodal-sensing` 让渡的 **artifact 完整治理**（配额/清理/保留期）。本 change 把 `internal/observability` 从占位 Service 升级为真实实现。
- **修改配置结构（`config`）**：`config` 能力的"未知顶层字段报错"约束（`openspec/specs/config/spec.md`）要求新增顶层配置段必须先在 config spec 注册，否则启动即失败。本 change 为 `orchestrator`/`policy`/`observability` 注册三个可省略、有默认值的顶层配置段（宽松映射透传，各段详细 schema 与语义校验由对应 capability 自有 spec 拥有，沿用 `agent-adapter-contract` 细化 `cognition` 段的既定模式）；既有 `vault` 占位段由本 change 的 `vault` capability 消费为真实 schema（无需改 config spec，同上模式）。这是 `self-heal-tiered` design D5 显式让渡到 M4 的"护栏配置化"落点。
- 明确不做（Non-Goals，边界见 design）：参数模板生成与批量执行本体（属 M4 `batch-parameter-template`，本 change 只提供 Work Queue/Run 基础设施供其消费）；MCP 工具面含 `approve`/`run_batch` 等（属 M5 `mcp-agent-interface`，本 change 只提供内部 approve/resume 机制）；服务化多节点与 Postgres/对象存储（属 M6 `service-mode-multinode`，本 change 保持本地 SQLite+文件、schema 为服务化预留但不实现）；隐身档位选择与 SiteMemory 更新策略（属 M3 `stealth-ladder-tiers`）；认知路由/适配器本体（复用 `cognition-port`，本 change 是其消费方）；自愈 L1/L2/L3 编排本体（复用 `self-heal-tiered`，本 change 只接管其让渡的持久化与护栏配置化）。
- 无破坏性变更：`config` 的顶层段追加为向后兼容（新段可省略、缺省即未配置，守 I-6）；`daemon-runtime` 的组件装配点与组件名集合（含 orchestrator/policy/vault/observability）已由 M0 冻结并预期"后续变更以替换实现的方式接入"，本 change 只把占位实现替换为真实实现，不改生命周期机制；不改任何 proto、不扩 `Registry`/`Port`/`Router` 接口。

## Capabilities

### New Capabilities

- `run-model`: Run 模型与持久化——Run 记录字段（含 `token_cost`）、Run 状态机（`Queued/Admitted/Rejected/Running/Healing/NeedsHuman/Succeeded/Failed`）、RUN + HEAL_EVENT + ESCALATION 持久化（接管 self-heal 让渡）、崩溃恢复检查点、trust_score 计算数据面、存储 schema 可移植（本地 SQLite+文件、服务化 Postgres 预留）。机器强制 I-4 的 `token_cost` 记录抓手。
- `orchestrator`: Run Manager 生命周期编排 + Scheduler（手动/cron/事件/Webhook 触发）+ Work Queue（item/幂等/退避/身份分片，供 batch 消费）+ 与 session-pool/interpreter 的调度衔接 + 崩溃恢复（SC5）+ 审批点恢复（NeedsHuman/approve 的 Run 生命周期回环）。
- `policy`: Policy Engine 准入门（站点速率/禁行区/高风险动作许可/预算/并发上限）+ Rejected 路径 + Site Policy 按域模型 + 与 session-pool 既有护栏协调（策略权威 vs 会话层执行）。落地 SC8 护栏侧。
- `vault`: Vault 加密静态存储（凭据/身份画像/代理资产）+ Secret Broker（`%vault:...%` 解引用仅注入运行内存、日志脱敏，实现 `interpreter.VaultResolver`）+ OTP/2FA 托管或人工回填审批点。机器强制 I-5。落地 SC8 机密侧。
- `observability`: Run Store 留痕（截图/动作 Trace/网络摘要，脱敏）+ Metrics/Trace + 回放 `token_cost=0` 守门告警（I-4 守门员）+ 自愈频发/被拦升档告警 + 审批点可见性 + trust_score 计算（经 registry 既有写路径）+ artifact 完整治理（接管 multimodal-sensing 让渡）。落地 SC8 审计侧。

### Modified Capabilities

- `config`: `配置结构与默认值` requirement 修改——注册 `orchestrator`/`policy`/`observability` 三个可省略、有默认值的顶层配置段（宽松映射透传，各段详细 schema 由对应 capability 拥有），使这些段不再被"未知顶层字段"约束拒绝；既有 `vault` 段的语义由本 change 的 vault capability 消费（占位 → 真实），其 schema 定义在 vault spec、不改 config spec。取舍论证见 design D6。

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `daemon-runtime`（M0，已归档）：组件装配点与 `Component` 接口（`Name/Start/Stop`）已冻结且组件名集合已含 orchestrator/policy/vault/observability；本 change 以"替换占位实现"方式接入，spec 已预期此模式（`SHALL NOT 要求修改生命周期机制`），故**不 MODIFIED daemon-runtime**。
  - `config`（M0，已归档）：新增顶层段必须经其"配置结构与默认值"注册（否则触发"未知顶层字段"快速失败），故本 change **MODIFIED config**（唯一 modified capability）；per-section 详细校验归各 capability 自有 spec（沿用 agent-adapter-contract 模式）。
  - `replay-interpreter`（M1，已提案）：Run Manager 经其发起 0 Token 回放并读取其 `RunContext.TokenCost()`；vault 实现其 `VaultResolver` 挂载点；本 change 是回放/token 计量的持久化与治理消费方，不改解释器主体。
  - `skill-registry`（M0，已归档）：run-model 复用其 SQLite 数据库承载 RUN/HEAL_EVENT/ESCALATION 表（新表经 `internal/runmodel` 自有迁移，不改 SKILL/SKILL_VERSION/SITE_MEMORY 表与 `Registry` 接口）；trust_score 计算经其既有 `SetTrustScore` 写路径写入（该 spec 已把"计算策略"预留给后续 change），故**不 MODIFIED skill-registry**（论证见 design D7）。
  - `session-pool`（M1，已归档）：policy 与其"按域并发与速率护栏" requirement 协调——policy 提供站点策略权威，session-pool 在会话创建/复用/回收时执行；本 change 不改 session-pool spec（协调经既有护栏参数，不改其行为契约）。
  - `cognition-port`（M0，已归档）：观测/审批消费其 `EscalationEvent`/`AuditEntry`/`TokenUsage` 计量与 detached 路由；本 change 是其消费方，不改其契约。
  - `self-heal-tiered`（M2，已提案）：本 change 接管其让渡的 HEAL_EVENT 完整持久化、每 Run 护栏配置化与 trust_score 计算（其 design D5/D8）；self-heal 的进程内 `HealRecord`/`EscalationEvent` 由 observability/run-model 持久化采集。
  - `multimodal-sensing`（M2，已提案）：observability 接管其让渡的 artifact 完整治理（配额/清理/保留期），沿用其冻结的 `artifact://run_<id>/step<N>.png` URI 契约、只替换存储后端治理。
- **接口边界（为下游 change 预留）**：Work Queue 与 Run 记录/查询接口是 M4 `batch-parameter-template` 的直接上游（批量把每行入队为工作项、复用幂等/退避/身份分片）；internal approve/resume 机制是 M5 `mcp-agent-interface` 的 `approve` 工具的落点；存储 schema 的可移植接口是 M6 `service-mode-multinode` 换 Postgres/对象存储的边界。
- **数据模型**：新增 RUN / HEAL_EVENT / ESCALATION / SITE_POLICY / VAULT_SECRET 持久化实体（蓝图 05 §5 ER 的 RUN/HEAL_EVENT + SITE_POLICY），复用 skill-registry SQLite 库、经 Go 接口与版本化迁移管理；artifacts 落文件系统（治理接管 multimodal-sensing）；机密加密静态存储、明文只驻运行内存。
- **代码位置**：`internal/runmodel/`（Run 记录/状态机/持久化）、`internal/orchestrator/`（叠加 Run Manager/Scheduler/Work Queue，探索编排保留）、`internal/policy/`（Policy Engine/Site Policy，替换占位）、`internal/vault/`（Vault/Secret Broker，替换占位）、`internal/observability/`（Run Store/Metrics/告警/trust_score/artifact 治理，替换占位）、`internal/config/`（三段注册与解析）。
- **测试模式**：纯逻辑单测（状态机迁移/准入判定/退避与幂等/脱敏/trust_score 公式/token_cost 守门判定）+ 不变量守护测试（I-4 回放 token_cost=0 断言与告警、I-5 Vault 脱敏否定用例）+ 契约测试（Run 记录与 self-heal `HealRecord`/cognition `EscalationEvent` 采集闭环、config 段解析）+ 集成（崩溃恢复续跑、准入门 Rejected、审批回环，对齐 SC5/SC8）。

## Impact

- 新增代码：`internal/runmodel/`（Run 记录/状态机/持久化/迁移及单测）、`internal/orchestrator/`（Run Manager/Scheduler/Work Queue 及单测，叠加于既有探索编排）、`internal/policy/`（Policy Engine/Site Policy）、`internal/vault/`（Vault/Secret Broker/OTP）、`internal/observability/`（Run Store/Metrics/告警/trust_score/artifact 治理）。
- 修改代码：`internal/config/config.go`（三段强类型或宽松映射与默认值）+ `internal/config/validate.go`（段级生成校验入口，语义校验委派 capability）；`internal/daemon` 装配层把占位 Service 替换为真实实现（不改 `Component` 接口与注册机制）。
- 依赖：加密静态存储所需的对称加密走 Go 标准库（`crypto/*`），OTP 走成熟 TOTP 库（选型在 design 论证）；不新增控制面认知/LLM 依赖（守 I-4/I-6）；不新增数据库引擎（复用 SQLite）。
- 下游解锁：`batch-parameter-template`（M4，消费 Work Queue/Run 基础设施）、`mcp-agent-interface`（M5，`approve` 落点 + Run 查询）、`service-mode-multinode`（M6，存储 schema 可移植接口）。
- 无破坏性变更：config 段追加向后兼容；daemon 组件为占位替换；不改 proto 与既有归档契约接口。
