## Context

蓝图 05 定义了 Agent-RPA 的**编排与数据面**——对应传统 RPA 的 Orchestrator：运行调度、工作队列、机密/资产、观测审计、存储模型，定位为本地优先的单守护进程 `praxisd`、但数据模型与接口为将来服务化预留。M0/M1/M2 已把这一层的素材逐一冻结但无人编排：

- M1 `replay-interpreter-zero-token`：进程内 `RunContext` 已实现 `token_cost` 计量、`SelfHealHook`/`VaultResolver`/`BehaviorSynthesizer` 挂载点与脱敏（`Redact`/`RedactValue`/`Secret` 包装），但明言"RUN/HEAL_EVENT 持久化留给 M4 orchestration-governance"（其 design Non-Goals、`runcontext.go` 注释）。
- M2 `self-heal-tiered`：把 **HEAL_EVENT 完整持久化**、**每 Run 护栏配置化**、**trust_score 计算**三项显式让渡给本 change（其 design D5/D8、Non-Goals），M2 只做进程内 `HealRecord` 与保守常量护栏。
- M2 `multimodal-sensing`：截图 artifact 只做最小本地文件存储，把配额/清理/远端治理让渡给本 change（其 spec「截图 artifact 最小本地存储」、design D5），URI 契约 `artifact://run_<id>/step<N>.png` 已冻结。
- M0 `skill-registry`：`trust_score` 只落"存取"，其 spec 明言"信任分的计算策略由后续 change 实现，但字段与接口 MUST 预留其可写路径"（`SetTrustScore`）。
- M0 `cognition-port`：`EscalationEvent`/`AuditEntry`/`TokenUsage` 计量与 detached 路由已实现，`router_guard.go` 注释明言"完整审批流属 M4 orchestration-governance，本处只落 EscalationEvent 事件形状"。
- M1 `session-pool`：按域并发/速率护栏已实现，但缺一个站点策略权威来源。
- `internal/orchestrator/` 已有探索编排（explore/observe/act/extract + component.go）；`internal/policy`、`internal/vault`、`internal/observability` 为占位 Service（`Start`/`Stop` 立即成功）；`internal/config` 顶层为 `Daemon` 强类型 + `Cognition/Adapters/Vault/Runtime` 宽松映射占位。

本 change 从零设计控制面治理骨架：把上述能力编排为 SC5（生命周期/崩溃恢复）、SC8（护栏/机密/审批）闭环，并成为 I-4 `token_cost` 守门员（蓝图 05 §6）与 I-5 Vault/Secret Broker 的所有者。

约束（不可违背）：

- **I-4**：回放/批量期底座零 LLM 调用。本 change 语境的准确表述：Run Manager 编排的回放路径零 Cognition 调用，回放 Run 的 `token_cost` 恒为 0；observability 作为守门员断言 `mode=replay` Run 的 `token_cost==0`，非零即告警（自愈的 Agent 侧 heal token 计在 heal 账目、经 `heal_events` 区分）。
- **I-5**：本 change 拥有 Vault 与 Secret Broker。机密只进加密静态存储；`%vault:...%` 占位只解引用注入运行内存；技能包/日志/Run 留痕/审计/artifacts 只见占位。
- **I-6**：无任何 Agent 驱动时，Run 生命周期、准入、Vault、留痕、0 Token 回放/批量仍完整可用；认知只经 Cognition Port 委托，本 change 不直连适配器/LLM。
- **I-3**：Run 的 `identity`（profile/seed）是隐身会话与身份轮换的派生来源标识；身份画像作为机密由 Vault 治理。
- **I-1**：会话经 `session-pool`/`BrowserNode` 契约申请，本 change 不感知具体驱动库。
- **I-2**：本 change 不触碰回放期拟人（行为合成归 M3），Run 记录不含轨迹/时序字段。

stakeholders / 下游：M4 里程碑验收（SC5/SC8 直接载体，SC10 的工作队列/批量基础设施供 `batch-parameter-template` 消费）；`batch-parameter-template`（M4，消费 Work Queue/Run 记录）；`mcp-agent-interface`（M5，`approve` 工具与 Run 查询）；`service-mode-multinode`（M6，存储 schema 可移植）；`self-heal-tiered`/`multimodal-sensing`（M2，其让渡的持久化/治理由本 change 接管）。

## Goals / Non-Goals

**Goals:**

- 定义 Run 记录字段与 Run 状态机（探索/回放同构），持久化 RUN/HEAL_EVENT/ESCALATION（接管 self-heal 让渡），提供 trust_score 计算数据面与崩溃恢复检查点。
- 实现 Run Manager 生命周期编排（含崩溃恢复续跑，SC5）、Scheduler（手动/cron/事件/Webhook）、Work Queue（幂等/退避/身份分片，供 batch 消费）、审批点恢复回环。
- 实现 Policy Engine 准入门（速率/禁行/高风险许可/预算/并发）、Site Policy 按域模型、与 session-pool 护栏协调。
- 实现 Vault 加密静态存储与 Secret Broker（实现 `VaultResolver`、日志脱敏、OTP 托管/人工回填），机器强制 I-5。
- 实现 Run Store 留痕、Metrics/Trace、回放 `token_cost=0` 守门告警（I-4 守门员）、自愈频发/被拦升档告警、审批可见性、trust_score 计算、artifact 治理接管。
- MODIFIED config 注册 `orchestrator`/`policy`/`observability` 三个顶层段（护栏配置化落点）。

**Non-Goals:**

- 不做参数模板生成与批量执行本体（属 M4 `batch-parameter-template`，本 change 只提供 Work Queue/Run 基础设施）。
- 不做 MCP 工具面（`approve`/`run_batch`/`run_skill` 等属 M5 `mcp-agent-interface`，本 change 只提供内部 approve/resume 机制与 Run 记录）。
- 不做服务化多节点、Postgres/对象存储（属 M6 `service-mode-multinode`，本 change 保持本地 SQLite+文件、schema 为服务化预留）。
- 不做隐身档位选择与 SiteMemory 更新策略（属 M3 `stealth-ladder-tiers`）；不做认知路由/适配器本体（复用 `cognition-port`）；不做自愈 L1/L2/L3 编排（复用 `self-heal-tiered`）。
- 不改任何 proto、不扩 `Registry`/`Port`/`Router`/`Component`/`SelfHealHook`/`VaultResolver` 接口签名；不改 `session-pool`/`skill-registry`/`daemon-runtime` 的 spec 契约。

## Architecture Assessment

### Existing Design Reuse

- **`daemon-runtime`（M0 已归档）**：`Component` 接口（`Name/Start/Stop`）与注册装配点复用；其 spec「组件注册装配点」已把 orchestrator/policy/vault/observability 列为注册组件并预期"后续变更以替换实现的方式接入，SHALL NOT 要求修改生命周期机制"。本 change 把这四个占位 Service 替换为真实实现（run-model 是被 orchestrator/observability 消费的库能力，不单独注册为 Component），不改注册机制。
- **`replay-interpreter`（M1）**：Run Manager 经其发起 0 Token 回放、读取 `RunContext.TokenCost()`/`Journal()` 作为留痕与 token_cost 守门数据源；vault 实现其 `VaultResolver` 挂载点（`ports.go` 已冻结）；`RunContext` 的 `Secret` 脱敏包装与 `Redact*` 是 I-5 的既有内存防线，本 change 的持久化出口复用其脱敏语义。
- **`skill-registry`（M0）**：run-model 复用其 SQLite 数据库承载 RUN/HEAL_EVENT/ESCALATION/SITE_POLICY 表（经 `internal/runmodel` 自有迁移，不改 SKILL/SKILL_VERSION/SITE_MEMORY 表与 `Registry` 接口）；trust_score 计算经其既有 `SetTrustScore`（该 spec 已预留计算策略给后续 change）；`ShadowReplayEvidence`/`TransitionStatus`/`GetDiff` 供审计消费。SQLite 迁移与"存储 schema 可移植"模式沿用其既定实现（`internal/registry/migrate.go` 与 locator-repository 复用同库的先例）。
- **`session-pool`（M1）**：Run Manager 经其申请/释放会话（暖复用、按域护栏）；policy 提供护栏参数（每域上限），session-pool 执行——复用其"按域并发与速率护栏" requirement，不改其行为。
- **`cognition-port`（M0）**：observability/run-model 消费其 `EscalationEvent`（升级事件形状）、`AuditEntry`/`TokenUsage`（Agent 侧 heal token 计量）；detached 路由与 human fallback 复用，本 change 不重写路由。
- **`self-heal-tiered`（M2）/`multimodal-sensing`（M2）**：接管其显式让渡的 HEAL_EVENT 持久化、护栏配置化、trust_score 计算、artifact 治理；沿用其冻结的 `HealRecord`（`level ∈ L1|L2|L3`）与 `artifact://` URI 契约。
- **测试模式**：沿用 M0/M1/M2 的纯逻辑单测、不变量守护测试（静态 import 校验 + 运行时断言）、内存 SQLite、fake 依赖注入。

无法复用、需本 change 新建的：Run 状态机与记录/持久化本体、Run Manager 生命周期编排与崩溃恢复、Scheduler 触发、Work Queue（幂等/退避/身份分片）、Policy Engine 准入判定与 Site Policy 模型、Vault 加密存储与 Secret Broker、Run Store 留痕与告警、trust_score 计算、artifact 治理——这些是"控制面治理"的本体，代码库中除占位 Service 外无既有实现。

### Boundaries and Ownership

- **capability 归属与代码位置**：
  - `run-model` → `internal/runmodel/`（Run 记录/状态机/持久化/迁移，库能力，非 Component）。
  - `orchestrator` → `internal/orchestrator/`（Run Manager/Scheduler/Work Queue，叠加于既有探索编排；Component）。
  - `policy` → `internal/policy/`（Policy Engine/Site Policy；Component，替换占位）。
  - `vault` → `internal/vault/`（Vault/Secret Broker/OTP；Component，替换占位）。
  - `observability` → `internal/observability/`（Run Store/Metrics/告警/trust_score/artifact 治理；Component，替换占位）。
- **调用关系**：`orchestrator.RunManager` →（`run-model` 状态机/持久化）+（`policy` 准入）+（`session-pool` 会话）+（`replay-interpreter` 回放）；`vault` 实现 `interpreter.VaultResolver` 被回放注入；`observability` 消费 `run-model`（RUN/HEAL_EVENT 派生）+ `cognition`（AuditEntry/EscalationEvent）+ `registry.SetTrustScore`（写 trust_score）。**无调用边**：任一治理组件 → Agent 适配器/LLM（认知只经 cognition Router，I-6）；orchestrator 编排层 → Cognition Port（回放路径零 LLM，I-4）。
- **数据/状态所有权**：Run 记录/状态/检查点、HEAL_EVENT、ESCALATION 归 `run-model`（持久化于复用 SQLite）；Site Policy 归 `policy`；机密加密存储归 `vault`（主密钥进程外）；Run Store 留痕/Metrics/artifacts 治理归 `observability`；`trust_score` 字段所有权仍在 `skill-registry`（本 change 经其写路径写入，不新建并行存储）；`token_cost` 单次回放计量仍归解释器 `RunContext`（本 change 只读取并持久化）。
- **失败/超时/取消/并发/资源释放**：Run 级失败依状态机迁移（`Failed`/`Rejected`）；崩溃恢复经检查点续跑或安全收尾（幂等边界依 Work Queue 业务键 + 步进度检查点）；会话超时/取消经 ctx 传递给 session-pool/interpreter；持久化写入失败（RUN/HEAL_EVENT/留痕）降级为告警、MUST NOT 影响回放/自愈执行结果（守 I-4/I-6，与 self-heal/ locator 的"馈入失败不影响结果"同构）；Run 内顺序执行、多 Run 并发经各自 Run 实例隔离，按域并发受 policy/session-pool 护栏约束。

### Options and Rationale

- **五个 capability 合为一个 change vs 拆分**——选择**合为一个 change**。见 Complexity and Exceptions：蓝图 05 是一个内聚的治理边界（Run/队列/机密/观测/存储互为前提），五个 capability 共享同一存储库、同一 Run 记录中枢与同一组不变量（I-4/I-5），拆分会制造大量跨 change 的接口 gate 与循环依赖（orchestrator 依赖 run-model、observability 依赖 run-model、policy 被 orchestrator 消费）。控制复杂度靠内部按 capability 切分并发切片（见 tasks Parallelization），而非切成五个 change。
- **Run 状态机与持久化归 run-model（库能力）vs 归 orchestrator（编排组件）**——选择**归 run-model**。状态机与记录是被 orchestrator（驱动）、observability（消费）、batch（M4 消费）共同依赖的数据中枢；把它放在 orchestrator 会让 observability 反向依赖编排组件、并把"数据模型"与"生命周期驱动"耦合。run-model 作为无副作用的库能力（不注册为 Component）职责最纯，符合"数据面"定位（蓝图 05 标题）。
- **orchestrator 叠加于既有探索编排 vs 新建包**——选择**叠加于 `internal/orchestrator/`**。既有 `ExploreService`（explore/observe/act/extract）已是"运行调度"的一部分（其 `component.go` 注释即"负责运行调度"），Run Manager/Scheduler/Work Queue 是同一编排边界的扩展；新建包会割裂"探索 Run"与"回放 Run"的统一承载（蓝图 05 §2 明言二者同构）。既有 `Service`/`Option` 装配模式（`WithExplore`）天然支持追加 `WithRunManager` 等选项。
- **policy 作为策略权威 vs 复制 session-pool 护栏**——选择**policy 为权威、session-pool 为执行者**，不 MODIFIED session-pool。session-pool 的"按域并发与速率护栏"requirement 已是会话层执行机制且参数可配；policy 提供每域上限作为其护栏参数，避免两处各维护上限导致计数冲突。否决"policy 自建会话层计数"：与 session-pool 重复、且 policy 不该感知会话生命周期。
- **config MODIFIED 最小面 vs 每段完整强类型 schema 进 config**——选择**config 只注册顶层段 + 宽松映射透传，per-section schema/校验归各 capability spec**。这对称于 `agent-adapter-contract` 细化 `cognition` 段的既定模式（config 保持"顶层结构 + 通用校验"，语义校验下沉消费方）与既有 `runtime` 宽松映射先例（`internal/transport.ParseRuntimeConfig`）。见 D6 对"是否新增顶层段"的完整论证（对称于 self-heal D5）。
- **trust_score 计算归 observability，经 registry 既有写路径 vs MODIFIED skill-registry**——选择**observability 计算 + `registry.SetTrustScore` 写入**，不 MODIFIED skill-registry。见 D7：skill-registry 的"trust_score 存取"requirement 已明言计算策略留给后续 change 且预留可写路径，实现计算是兑现该预留、非改契约（同构于 self-heal D6 生产者侧枚举、locator-repository 消费预留接口）。
- **崩溃恢复的幂等边界**——选择**Work Queue 业务键 + Run 步进度检查点**双层。写动作类步骤的重放风险靠工作项业务键去重（同一业务键不重复执行）+ Run Manager 恢复时跳过已完成检查点步骤；不引入分布式事务（本地单机，超出 M4 范畴）。否决"崩溃后一律重跑整个 Run"：会重复下单类副作用，违反蓝图 05 §3 幂等要求。

### Quality Attributes

- **安全（I-5）**：机密加密静态存储（主密钥进程外）+ Secret Broker 只注入运行内存 + 全出口脱敏（复用解释器 `Secret`/`Redact` 内存防线 + vault 落盘前遮罩），以否定用例守护（留痕/审计/artifacts 无明文）。硬挑战一律升级人工（不自动对抗，N3）。
- **可靠性（SC5）**：崩溃恢复检查点 + 幂等边界 + 持久化失败降级告警（不阻塞执行）；Run 状态机拒绝非法迁移与终态复活；会话配额在 Run 终态正确回收。
- **可观测性（I-4/SC8）**：Run Store 全量留痕 + Metrics/Trace + token_cost 守门 + 自愈/升档告警 + 审批可见性；每次治理事件结构化留痕、供 M4 batch 与 M5 MCP 查询消费。
- **可测试性**：状态机迁移、准入判定、退避/幂等、脱敏、trust_score 公式、token_cost 守门判定均为纯逻辑，可 fake 依赖离线单测；不变量转守护测试（见 tasks Architecture Verification）。
- **可维护性 / 可部署性（服务化预留）**：存储经 Go 接口 + 版本化迁移，本地 SQLite/文件、服务化换 Postgres/对象存储不改 schema（蓝图 05 §8）；五个 capability 独立子组件、共享 Run 记录中枢，M6 服务化只换存储与传输、不改能力边界。

### Complexity and Exceptions

- **五个 capability 合为一个 change 属当前真实复杂度**：蓝图 05 是一个内聚的治理边界——Run 模型是队列/护栏/观测的共同中枢，Vault 与观测共享脱敏纪律，五者共用同一可移植存储库并共同承载 I-4 守门与 I-5 机密治理。若拆成五个 change，会产生密集的跨 change 接口 gate（orchestrator↔run-model↔observability↔policy 互为前后置）与循环提案依赖，规格随上下文漂移的风险远高于收益。控制方式：本 change 只做**治理编排与数据面本体**，不含认知路由（复用 cognition）、不含自愈分级（复用 self-heal）、不含批量本体（让渡 batch）、不含隐身档位（让渡 M3）；对外接口面限定为 Run 记录/查询、Work Queue 入队/消费、准入判定、`VaultResolver` 实现、审计查询。验证方式：不变量守护测试（I-4 token_cost 守门、I-5 脱敏否定用例）+ 与上游/让渡方的契约测试 + SC5/SC8 集成。回滚方式：把四个 Component 还原为占位 Service、撤除 `internal/runmodel/`、移除 config 三段——daemon 回到"占位启动"语义，无 proto/接口变更，已写 RUN/HEAL_EVENT 数据按存储契约保留可查。
- 不新增跨进程协议；不新增数据库引擎（复用 SQLite）；新增第三方依赖限于 Go 标准库 `crypto/*`（对称加密）与一个成熟 TOTP 库（OTP 生成，选型在 Open Questions 收敛），均在 design 论证范围内。

## Decisions

- **D1：五个 capability（run-model/orchestrator/policy/vault/observability）合为一个 change，内部按 capability 切并发切片。** 替代方案：拆五个 change——否决，蓝图 05 是一个内聚治理边界，拆分制造密集跨 change gate 与循环依赖、规格漂移风险高；合一 + 内部并发切片兼顾内聚与并行。
- **D2：Run 状态机与 RUN/HEAL_EVENT/ESCALATION 持久化归 `run-model` 库能力（不注册为 Component），orchestrator 是其唯一驱动者。** 替代方案：状态机归 orchestrator——否决，会让 observability/batch 反向依赖编排组件并耦合数据模型与生命周期驱动。
- **D3：orchestrator 叠加于既有 `internal/orchestrator/` 探索编排，复用其 Service/Option 装配模式。** 替代方案：新建编排包——否决，割裂探索 Run 与回放 Run 的统一承载（蓝图 05 §2）。
- **D4：policy 为站点速率/并发护栏的策略权威，session-pool 为会话层执行者；不 MODIFIED session-pool。** 替代方案：policy 自建会话层计数——否决，与 session-pool 重复且造成计数冲突。
- **D5：崩溃恢复以 Work Queue 业务键幂等 + Run 步进度检查点为幂等边界，不引入分布式事务。** 替代方案：崩溃后重跑整个 Run——否决，重复写动作副作用违反蓝图 05 §3 幂等。
- **D6：MODIFIED config 只注册 `orchestrator`/`policy`/`observability` 三个顶层段（宽松映射透传），per-section schema/校验归各 capability spec；`vault` 段复用既有顶层 key、由 vault capability 消费，不为其单独改 config。** 论证（对称于 self-heal D5）：`openspec/specs/config/spec.md` 的"配置文件定位与解析"对**未知顶层 key** 施加快速失败，故新增顶层段**必须**经 config 注册——这与 self-heal D5 的处境相反：self-heal 拒绝开段，因其两个数值在 M2 无需用户调节、为之动 config 契约不成比例，且明言"配置化留 M4"；本 change **正是 M4**，护栏/保留期/触发排程/加密后端等是用户必须可调的治理旋钮，开段是兑现 self-heal 的让渡承诺。最小化影响面：config 只做"注册顶层 key + 结构透传"（沿用 `agent-adapter-contract` 细化 `cognition` 与 `runtime` 宽松映射的既定模式），语义校验下沉各 capability，避免把治理 schema 焊进 M0 config 契约、也避免未来每次调段都要改 config spec。替代方案：把完整强类型 schema 塞进 config——否决，config 会成为所有治理段的耦合点，违反"消费方拥有自己 schema"的既定模式；不开段而复用 `runtime`/`vault` 塞进所有治理配置——否决，语义错配（runtime 是会话池/传输、vault 是机密库），且 `orchestrator`/`policy`/`observability` 无合适既有宿主。
- **D7：trust_score 计算归 observability，经 `registry.SetTrustScore` 既有写路径写入；不 MODIFIED skill-registry。** 论证：skill-registry「trust_score 存取」requirement 已明言"信任分的计算策略……由后续 change 实现，但字段与接口 MUST 预留其可写路径"——本 change 实现计算是**兑现该预留**而非改契约，同构于 self-heal D6（生产者侧定义取值不改 schema）与 locator-repository（消费预留接口）。替代方案：MODIFIED skill-registry 加计算 requirement——否决，牵动 M0 归档契约、把计算职责错置进存储能力，而计算输入（RUN/HEAL_EVENT 派生）根本不在 registry。
- **D8：HEAL_EVENT/ESCALATION 持久化接管 self-heal 让渡，复用 `cognition.EscalationEvent` 结构语义落库、`skillpkg.HealRecord` 的 `level ∈ L1|L2|L3` 枚举。** 替代方案：本 change 另定义升级/自愈事件类型——否决，与 cognition/self-heal 既有形状分叉，采集需双向翻译。
- **D9：Vault 主密钥来自进程外（OS keychain/环境注入），机密对称加密静态存储；Secret Broker 实现 `interpreter.VaultResolver`、明文只入运行内存。** 替代方案：主密钥入配置/库——否决，直接违反 I-5（机密只进 Vault、不落配置/库）。
- **D10：observability 为 I-4 `token_cost` 守门员——断言 `mode=replay` Run 的回放路径 `token_cost==0`，非零即告警并附 `heal_events` 区分自愈与真违规。** 替代方案：守门归解释器——否决，解释器 `RunContext` 是单次进程内计量、无跨 Run 告警与持久化视角，守门是治理面职责（蓝图 05 §6）。
- **D11：artifact 完整治理接管 multimodal-sensing 让渡，沿用其 `artifact://run_<id>/step<N>.png` URI 契约、只扩展存储后端与清理策略。** 替代方案：另立 artifact URI 方案——否决，破坏 multimodal-sensing 与适配器的回读契约。
- **D12：不 MODIFIED daemon-runtime——四个 Component 为占位替换，run-model 为库能力不注册。** 论证：daemon-runtime「组件注册装配点」已冻结组件名集合并预期"替换实现方式接入，SHALL NOT 要求修改生命周期机制"，本 change 正是其预期的替换方。替代方案：MODIFIED daemon-runtime——否决，无 requirement 行为变化，纯实现替换。
- **D13：RUN/HEAL_EVENT/ESCALATION/SITE_POLICY/VAULT_SECRET 复用 skill-registry SQLite 库，经 `internal/runmodel`（及各 capability）自有版本化迁移管理，不改 registry 既有表/接口。** 替代方案：新建独立数据库文件——否决，蓝图 05 §8 与 locator-repository 先例均复用同一 SQLite，跨表关联（RUN↔SKILL_VERSION）在同库更自然、服务化换 Postgres 一致迁移。

## Risks / Trade-offs

- [崩溃恢复重放导致写动作重复副作用（下单/支付）] -> Work Queue 业务键幂等去重 + Run 步进度检查点跳过已完成步 + 高风险动作默认经审批点（policy）；不可幂等判定的步骤恢复时保守收尾为 `Failed` 并升级人工，而非盲目重放。
- [Vault 主密钥管理是 I-5 的单点——密钥泄漏即全库泄漏] -> 主密钥强制进程外（OS keychain/环境注入），MUST NOT 落配置/库/日志；加密后端经接口抽象，M6 服务化可换 KMS；否定用例守护"库文件直读不得明文"。
- [config 新增三顶层段扩大配置面，误配可能静默弱化护栏] -> 各段默认空 = 保守未配置（policy 无显式站点策略走保守默认、observability 守门默认开启）；per-section 语义校验在启动期由各 capability 执行、非法即快速失败（沿用 config「配置校验」逐项列错模式）。
- [trust_score 公式标定不当（连续成功数/自愈频率/断言覆盖率权重）导致误判技能健康] -> 公式集中单处定义、保守初值，输入数据（RUN/HEAL_EVENT）完整持久化可回溯重算；低分只产生"建议复核"信号而非自动 deprecate（deprecate 仍归 self-heal/人工）。
- [Run Store/artifacts 无限增长耗尽本地存储] -> artifact 治理提供配额/保留期/清理（本 change 接管 multimodal-sensing 让渡）；清理保护未终态 Run 与未处置审批点引用的 artifact；Metrics/留痕保留期可配。
- [持久化写入失败（磁盘满/锁冲突）若阻塞回放会破坏 I-4/I-6 的"底座可独立运行"] -> RUN/HEAL_EVENT/留痕写入为异步/降级语义——失败记告警、不影响回放与自愈执行结果（同构 self-heal/locator 的"馈入失败不影响结果"）。
- [与 batch-parameter-template 的 Work Queue 边界若划不清会导致职责重叠] -> 本 change 只提供队列/消费/结果汇聚基础设施与 Run 记录；参数模板生成、CSV/XLSX 导入校验、结果导出本体全部归 batch（明确写入 Non-Goals 与 orchestrator spec「Work Queue」requirement 的边界句）。
- [五 capability 单 change 篇幅大、实现期切片冲突] -> tasks Parallelization 以 run-model 为共享 gate 先行冻结记录/状态机/存储接口，再并发派发 orchestrator/policy/vault/observability 四切片，编辑边界按包隔离、共享接口改动需回主 agent。

## Migration Plan

全新治理能力 + 占位替换，无存量数据迁移。部署随 `praxisd` 二进制包含 `internal/runmodel/` 与四个升级后的 Component；run-model/policy/observability 的新表经版本化迁移在复用 SQLite 上幂等初始化（不触 registry 既有表）；config 三个新段可省略（缺省即未配置，守 I-6）。装配在 daemon 装配层把占位 `New()` 替换为真实实现（注入 run-model/registry/session-pool/interpreter/cognition 依赖）。

回滚：把 `internal/policy`、`internal/vault`、`internal/observability` 还原为占位 Service、`internal/orchestrator` 撤除 Run Manager/Scheduler/Work Queue 叠加（保留探索编排）、移除 `internal/runmodel/` 与 config 三段——daemon 回到 M0/M1 的"占位启动 + 探索/回放"语义，无 proto/接口/既有表变更；已写 RUN/HEAL_EVENT/ESCALATION 数据按存储契约保留可查（不损坏，仅停止产生新记录）。

## Open Questions

- Vault 对称加密算法与主密钥注入方式（OS keychain vs 环境变量 vs 启动交互）的初值：实现期按本地优先场景选保守默认（如 AES-GCM + 环境注入主密钥），M6 服务化换 KMS 时复核，不阻塞本 change。**实现期已定**：AES-256-GCM（Go 标准库 `crypto/aes` + `cipher.GCM`，随机 nonce 前置、GCM AAD 绑定存储 key），主密钥经 `PRAXIS_VAULT_KEY` 环境变量注入（hex/base64 编码 32 字节，`KeyProvider` 接口抽象供 M6 换 keychain/KMS）。
- TOTP 库选型（`github.com/pquerna/otp` 等成熟库）与许可评估：实现首任务确认，落 design 依赖清单。**实现期已定**：`github.com/pquerna/otp v1.5.0`（MIT 许可，RFC 6238 成熟实现，无 LLM/驱动传递依赖），已加入 `test/invariants` 依赖白名单并附论证。
- trust_score 计算公式的具体权重与滑动窗口大小：实现期以构造 Run 序列校准后冻结为单处常量，与 self-heal 的自愈频率窗口对齐。
- 崩溃恢复检查点的落点粒度（每状态迁移 vs 每 N 步）与写放大权衡：实现期按 SC5 注入崩溃用例标定，保守取"每状态迁移 + 每写动作步前"。
- Scheduler 的 cron/Webhook 触发定义是入 config 段还是入库管理（本地优先下二者皆可）：M5 MCP 接口定型触发管理工具前，本 change 先支持 config 段声明的静态触发 + 库存动态触发的接口，具体以实现期与 batch/MCP 的边界对齐为准。
