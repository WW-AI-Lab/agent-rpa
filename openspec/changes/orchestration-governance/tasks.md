## 1. run-model 数据面（共享 gate，主 agent 顺序先行）

- [ ] 1.1 建 `internal/runmodel/` 包骨架与 Run 记录类型：`Run{run_id, mode(explore|replay), skill_ref, inputs, tier, identity(profile/seed), token_cost, status, artifacts[], heal_events[], escalations[]}`，全部字段以 `%vault:...%` 占位承载机密（不含明文，I-5）；上下文输入：design D2、spec run-model「Run 记录字段与统一承载」；完成标准：`go build ./internal/runmodel/...` 通过，包不 import 任何驱动库与 Agent 适配器。作为其余切片的共享契约，不并发。
- [ ] 1.2 实现 Run 状态机：`Queued→Admitted|Rejected→Running→Healing|NeedsHuman→Succeeded|Failed`，拒绝非法迁移与终态复活，记录迁移时刻/原因；上下文输入：design D2、spec run-model「Run 状态机」；完成标准：准入通过/拒绝/非法迁移/可恢复中间态 四组 scenario 单测通过。
- [ ] 1.3 实现 RUN 持久化与迁移：复用 skill-registry SQLite 库，`internal/runmodel` 自有版本化迁移建 RUN/HEAL_EVENT/ESCALATION 表（不触 SKILL/SKILL_VERSION/SITE_MEMORY），Go 接口抽象读写，按 run_id/skill_ref/status/mode/时间范围查询；上下文输入：design D13、spec run-model「RUN 持久化与存储可移植」、`internal/registry/migrate.go` 迁移模式；完成标准：写入回查一致/接口不泄漏引擎细节/迁移幂等且不触 registry 表 三组单测通过（内存 SQLite）。依赖 1.1。
- [ ] 1.4 实现 HEAL_EVENT / ESCALATION 持久化：接管 self-heal 让渡，复用 `cognition.EscalationEvent` 语义与 `skillpkg.HealRecord` 的 `level ∈ L1|L2|L3` 枚举落库，关联 run_id/失败步，写入失败降级告警不阻塞；上下文输入：design D8、spec run-model「HEAL_EVENT 完整持久化」「ESCALATION 持久化」；完成标准：L1 事件落库/level 取值受约束/持久化失败不影响回放 三组单测通过。依赖 1.3。
- [ ] 1.5 实现 trust_score 数据面与崩溃恢复检查点：按 skill_ref 聚合连续成功回放数/近期自愈频率（只读派生，不写 trust_score）；枚举非终态 Run 的恢复检查点、排除终态；上下文输入：design D5/D7、spec run-model「trust_score 计算数据面」「崩溃恢复检查点」；完成标准：聚合成功数/聚合自愈频率/崩溃枚举未完成/终态不误判 四组单测通过。依赖 1.3。可由 sub-agent 独立完成。

## 2. orchestrator 编排与调度（并发切片 A，依赖 1 的 gate）

- [ ] 2.1 实现 Run Manager 生命周期：创建 Queued Run→请 policy 准入→Admitted 后经 session-pool 申请会话、经 replay-interpreter 发起 0 Token 回放→依结果迁移状态机；编排层零 Cognition 调用；上下文输入：spec orchestrator「Run Manager 生命周期编排」、design D3、`internal/interpreter/engine.go` 回放入口、`internal/orchestrator/component.go` 的 Service/Option 装配模式；完成标准：准入到执行/准入拒绝不申请会话/编排层零 LLM 三组单测通过（fake policy/session/interpreter）。
- [ ] 2.2 实现崩溃恢复续跑：经 run-model 检查点枚举未完成 Run，可续跑者从检查点恢复（不重复已完成步）、不可续跑者安全收尾为 Failed；上下文输入：spec orchestrator「崩溃恢复续跑」、design D5、spec run-model「崩溃恢复检查点」；完成标准：从检查点续跑/不可恢复安全收尾 两组单测通过。依赖 2.1、1.5。
- [ ] 2.3 实现 Scheduler：手动/cron/事件/Webhook 四类触发送入 Run Manager，全部经 policy 准入门，触发可枚举可停用；上下文输入：spec orchestrator「Scheduler 多触发排程」、蓝图 05 §7；完成标准：cron 经准入/事件串联上游/触发可停用 三组单测通过。依赖 2.1。可由 sub-agent 独立完成。
- [ ] 2.4 实现 Work Queue：item{skill_ref,inputs,priority,业务键}、业务键幂等去重、指数退避重入队、连续失败健康信号、身份分片并行消费（每身份内串行）；消费经 Run Manager 过准入门；不实现参数模板/CSV 导入本体（batch 边界）；上下文输入：spec orchestrator「Work Queue 批量基础设施」、design Risks（batch 边界）、蓝图 05 §3；完成标准：幂等去重/退避重入队/身份分片/连续失败信号 四组单测通过。依赖 2.1。可由 sub-agent 独立完成。
- [ ] 2.5 实现审批点恢复回环与 session-pool 衔接：NeedsHuman 暂停并产生 ESCALATION、approve 迁回 Running/reject 迁 Failed、处置结果回写 ESCALATION；申请/释放会话经 session-pool 传身份与档位、Run 终态回收配额；上下文输入：spec orchestrator「审批点恢复回环」「与 session-pool 的调度衔接」、design D4；完成标准：审批通过恢复/拒绝终止/按身份复用/终态回收配额 四组单测通过。依赖 2.1、1.4。

## 3. policy 护栏（并发切片 B，依赖 1 的 gate）

- [ ] 3.1 实现 Site Policy 模型与存储：SITE_POLICY 实体（domain 主键：速率/并发/禁行区/高风险许可/默认预算）、按域读写、内置保守默认策略、复用可移植存储；上下文输入：spec policy「Site Policy 按域模型」、design D13；完成标准：按域读取/无策略走保守默认 两组单测通过。可由 sub-agent 独立完成。
- [ ] 3.2 实现 Policy Engine 准入门：校验速率/禁行区/高风险许可/预算/并发，Admitted|Rejected 判定与结构化拒绝原因，对所有触发类型一致生效；上下文输入：spec policy「Policy Engine 准入门」、蓝图 05 §2；完成标准：全护栏通过/超预算拒绝/禁行区拒绝/所有触发过门 四组单测通过。依赖 3.1。
- [ ] 3.3 实现高风险动作许可与 session-pool 护栏协调：未授权高风险动作导向审批点（与 cognition `allow_write_actions` 语义一致）、已授权放行；每域上限作为 session-pool 护栏参数、计数一致不重复；上下文输入：spec policy「高风险动作许可与审批引导」「与 session-pool 护栏协调」、`openspec/specs/session-pool/spec.md`「按域并发与速率护栏」；完成标准：未授权导向审批/已授权放行/策略上限驱动会话池/计数一致 四组单测通过。依赖 3.1。

## 4. vault 机密治理（并发切片 C，依赖 1 的 gate）

- [ ] 4.1 实现 Vault 加密静态存储：VAULT_SECRET 实体加密落盘（对称加密，主密钥进程外注入）、凭据/身份画像/代理资产三类、明文不落任何持久化、Go 接口抽象；上下文输入：spec vault「Vault 加密静态存储」、design D9/Open Questions（加密算法选型）；完成标准：机密加密落盘/身份画像作为机密/库文件直读不得明文 单测通过。可由 sub-agent 独立完成。
- [ ] 4.2 实现 Secret Broker 与 VaultResolver：实现 `interpreter.VaultResolver` 接口，`%vault:...%` 按需解引用仅注入运行内存、解引用失败错误只含占位、占位是留痕唯一可见形态；上下文输入：spec vault「Secret Broker 解引用与注入」、`internal/interpreter/ports.go`（VaultResolver 契约）、`internal/interpreter/secrets.go`（既有消费方）；完成标准：占位解引用仅入内存/解引用失败不泄漏明文 单测通过。依赖 4.1。
- [ ] 4.3 实现日志脱敏与 OTP/2FA：经 Broker 的机密不出现在日志/留痕/审计/statusz、页面回显机密主动擦除；TOTP 种子托管生成一次性码/无法自动时暴露人工回填审批点、硬挑战一律升级人工不自动对抗；上下文输入：spec vault「日志与留痕脱敏」「OTP/2FA 托管与人工回填审批点」、蓝图 00 §6/N3、`internal/interpreter/runcontext.go` 的 `Redact` 内存防线；完成标准：日志不含明文/页面回显擦除/TOTP 生成/硬挑战升级人工 四组单测通过。依赖 4.2。

## 5. observability 观测审计（并发切片 D，依赖 1 的 gate）

- [ ] 5.1 实现 Run Store 留痕：动作级 Trace（定位器命中/耗时/断言）、关键帧截图、网络摘要（脱敏），关联 run_id、可按 run_id 回看，全出口脱敏；上下文输入：spec observability「Run Store 留痕」、`internal/interpreter/runcontext.go`（Journal/NodeRecord 数据源）；完成标准：Trace 可回看/网络摘要脱敏 两组单测通过。可由 sub-agent 独立完成。
- [ ] 5.2 实现回放 token_cost=0 守门告警（I-4）：断言 mode=replay Run 的回放路径 token_cost==0，非零告警并附 heal_events 区分自愈与真违规；上下文输入：spec observability「回放 token_cost=0 守门告警（I-4）」、design D10、`internal/interpreter/runcontext.go`（TokenCost）；完成标准：纯回放无告警/非零告警/自愈来源可区分 三组单测通过。依赖 5.1。
- [ ] 5.3 实现告警与审批可见性：自愈频发/被拦升档阈值告警（阈值可配）、列举待处理 ESCALATION、处置结果反映审计；上下文输入：spec observability「自愈频发与被拦升档告警」「审批点可见性」；完成标准：自愈频发告警/升档告警/列举待批/处置反映审计 四组单测通过。依赖 5.1、1.4。可由 sub-agent 独立完成。
- [ ] 5.4 实现 trust_score 计算与 Metrics：消费 run-model 派生数据 + 断言覆盖率按公式算 trust_score∈[0,1] 经 `registry.SetTrustScore` 写入（不绕过 registry）、低分产生复核信号；Metrics/Trace 可移植采集；上下文输入：spec observability「trust_score 计算」「Metrics 与 Trace 可移植留痕」、design D7、`internal/registry/registry.go`（SetTrustScore）；完成标准：依数据算并写入/低分复核信号/不绕过 registry/指标可移植 四组单测通过。依赖 1.5。
- [ ] 5.5 实现 artifact 治理：接管 multimodal-sensing 让渡，沿用 `artifact://run_<id>/step<N>.png` URI 契约、配额/保留期/清理、保护未终态 Run 与未处置审批点引用的 artifact；上下文输入：spec observability「artifact 治理」、design D11、multimodal-sensing spec「截图 artifact 最小本地存储」；完成标准：保留期到期清理/引用中不被清理 两组单测通过。可由 sub-agent 独立完成。

## 6. config 与 daemon 装配（主 agent 顺序）

- [ ] 6.1 实现 config 三段注册：`orchestrator`/`policy`/`observability` 顶层段注册为合法 key 并解析透传（宽松映射或强类型 + 默认空）、`vault` 段由 vault 消费，空段不报错；上下文输入：spec config（MODIFIED）「配置结构与默认值」、`internal/config/config.go`（既有 Cognition/Adapters/Vault/Runtime 宽松映射模式）；完成标准：空配置全默认/占位段保留/新段被识别为合法 key/空治理段不报错 四组 scenario 单测通过。
- [ ] 6.2 daemon 装配层替换占位：把 `internal/policy`/`internal/vault`/`internal/observability` 的占位 `New()` 替换为真实实现、`internal/orchestrator` 注入 Run Manager/Scheduler/Work Queue，注入 run-model/registry/session-pool/interpreter/cognition 依赖；不改 `daemon.Component` 接口与注册机制；上下文输入：design D12、`internal/daemon/registry.go`、`openspec/specs/daemon-runtime/spec.md`「组件注册装配点」；完成标准：`go build ./...` 通过、组件按序启动、`/statusz` 呈现真实组件状态。依赖 2/3/4/5 各切片主体与 6.1。

## 7. Parallelization Plan

- [ ] 7.1 主 agent 顺序完成第 1 节（run-model）作为**共享 gate**：Run 记录类型（1.1）、状态机（1.2）、持久化接口与迁移（1.3）、HEAL_EVENT/ESCALATION（1.4）是 orchestrator/policy/observability 四切片的共同依赖契约；gate 未冻结前不并发四切片。1.5（trust_score 数据面 + 检查点）gate 通过后可并入 sub-agent。
- [ ] 7.2 gate 通过后并发派发四个独立切片：sub-agent A = 第 2 节（orchestrator，内部 2.1→2.2/2.3/2.4/2.5）、sub-agent B = 第 3 节（policy，内部 3.1→3.2/3.3）、sub-agent C = 第 4 节（vault，内部 4.1→4.2→4.3）、sub-agent D = 第 5 节（observability，内部 5.1→5.2/5.3/5.4/5.5）；共享上下文文件：proposal.md、design.md、specs/{run-model,orchestrator,policy,vault,observability,config}/spec.md、`internal/runmodel/*`（gate 冻结产物）、`internal/interpreter/ports.go`+`runcontext.go`、`internal/registry/registry.go`、`internal/cognition/audit.go`、`openspec/specs/{session-pool,skill-registry,cognition-port,config}/spec.md`、上游 M2 两个 change 的 specs；允许编辑范围：A 限 `internal/orchestrator/*`（探索编排文件只读）、B 限 `internal/policy/*`、C 限 `internal/vault/*`、D 限 `internal/observability/*`，均禁止改 1.1–1.4 冻结的 run-model 契约（需改先回主 agent 决策）；预期产出：实现 + 对应 scenario 单测（fake/stub 依赖）；主 agent 汇总方式：合并后统一 `go build ./... && go test ./internal/...` 解决冲突。
- [ ] 7.3 config 与 daemon 装配（第 6 节）由主 agent 顺序完成：6.1 config 可在 gate 后与四切片并行（独立文件），6.2 daemon 装配依赖四切片主体落地，必须最后由主 agent 汇总（涉及跨包依赖注入与 `/statusz` 验证，不并发）。
- [ ] 7.4 测试矩阵与不变量守护用例枚举（状态机迁移矩阵 × 触发类型、准入护栏边界用例、崩溃恢复用例分类、脱敏否定用例、token_cost 守门用例）可由 sub-agent 先行起草，主 agent 审核后纳入各切片与第 8 节。

## 8. Architecture Verification

- [ ] 8.1 不变量 I-4 静态校验：lint/static check 断言 `internal/runmodel`/`internal/policy`/`internal/observability`/`internal/orchestrator`（编排路径）不 import 任何 Agent 适配器与 LLM SDK；orchestrator 对 Agent 的调用点仅经 `cognition.Router`（升级/审批路径），回放编排路径无 Cognition import；对应 design D10、spec orchestrator「Run Manager 生命周期编排」。可由 sub-agent 并发实现。
- [ ] 8.2 不变量 I-4 守门测试（token_cost）：纯回放 Run 断言 `token_cost==0` 且 observability 无告警；回放 Run 因自愈产生非零时 observability 产生告警并附 `heal_events` 区分自愈与真违规；批量（Work Queue）正常路径 token_cost 全为 0；对应 spec observability「回放 token_cost=0 守门告警（I-4）」、spec run-model「Run 记录字段」。
- [ ] 8.3 不变量 I-5 守护测试（Vault 脱敏否定用例）：含 `%vault:...%` 与密码输入框的 Run 触发留痕/审计——Run 记录、Run Store 留痕、HEAL_EVENT/ESCALATION、artifacts、`/statusz` 全部只见占位、无明文；Vault 库文件直读不得明文；页面回显机密被擦除；对应 spec vault「日志与留痕脱敏」「Secret Broker 解引用与注入」、spec observability「Run Store 留痕」。
- [ ] 8.4 不变量 I-6 守护测试：`cognition.adapters` 为空且无 LLM 密钥环境——Run 创建/准入/0 Token 回放/Vault 解引用/留痕全部完整可用；L2/L3 认知需求经 human fallback 升级人工（ESCALATION 产生、进程不崩溃、LLM 调用为 0）；持久化写入失败降级告警不阻塞回放；对应 spec run-model「HEAL_EVENT 完整持久化」持久化失败 scenario、design Risks。
- [ ] 8.5 准入门与审批回环验证（SC8）：准入 Rejected 路径（超预算/禁行区/超并发）不申请会话；未授权高风险动作导向审批点；审批 approve 恢复运行 / reject 终止并回收会话；对应 spec policy「Policy Engine 准入门」「高风险动作许可与审批引导」、spec orchestrator「审批点恢复回环」。可由 sub-agent 并发实现。
- [ ] 8.6 崩溃恢复验证（SC5）：注入进程崩溃——未完成 Run 从检查点续跑不重复已完成写动作步、不可恢复 Run 安全收尾为 Failed、按域并发计数无泄漏；Work Queue 业务键幂等防重复副作用；对应 spec orchestrator「崩溃恢复续跑」「Work Queue 批量基础设施」、design D5。
- [ ] 8.7 契约测试（跨 change 采集闭环）：self-heal `HealRecord` → HEAL_EVENT 持久化闭环（level 枚举一致）、cognition `EscalationEvent` → ESCALATION 持久化闭环、`RunContext.TokenCost/Journal` → Run 记录/留痕闭环、`registry.SetTrustScore` 写路径闭环（不绕过 registry）、multimodal-sensing `artifact://` URI 回读闭环；对应 design D7/D8/D10/D11。可由 sub-agent 并发实现。
- [ ] 8.8 存储可移植与不侵入验证：RUN/HEAL_EVENT/ESCALATION/SITE_POLICY/VAULT_SECRET 迁移不触 skill-registry 既有表、读写不出现 SQLite 专有 API、迁移幂等；对应 spec run-model「RUN 持久化与存储可移植」、design D13、蓝图 05 §8。可由 sub-agent 并发实现。
- [ ] 8.9 config 与 daemon 装配验证：三新段解析/默认/空段不报错、非法段值启动期快速失败（各 capability 语义校验）、daemon 占位替换后组件按序启动且 `/statusz` 呈现真实状态、回滚为占位后 `go build ./...` 与既有测试全绿；对应 spec config（MODIFIED）、design D12/Migration Plan。
- [ ] 8.10 回滚验证：还原四 Component 为占位 + 撤 `internal/runmodel/` + 移除 config 三段后 daemon 回 M0/M1 语义、无 proto/接口/registry 表变更、已写 RUN/HEAL_EVENT 按存储契约保留可查；对应 design Migration Plan。
