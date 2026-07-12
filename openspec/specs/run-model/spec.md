# run-model Specification

## Purpose
Run 模型与持久化数据面（`internal/runmodel/`，蓝图 05 §2/§5/§8）：一次执行统一收敛为一个 Run（探索/回放同构），定义 Run 记录字段（含 `token_cost`，I-4 的可观测抓手）与 Run 状态机（`Queued → Admitted|Rejected → Running → Healing|NeedsHuman → Succeeded|Failed`），持久化 RUN/HEAL_EVENT/ESCALATION 实体（接管 M2 `self-heal-tiered` 让渡），提供 trust_score 计算数据面（连续成功回放数/近期自愈频率的只读派生）与崩溃恢复检查点（SC5）。复用 skill-registry 同一 SQLite 库、自有版本化迁移、Go 接口抽象存储可移植（服务化换 Postgres 不改 schema）。库能力不注册为 Component；机密全程只以 `%vault:...%` 占位承载（I-5）。

## Requirements

### Requirement: Run 记录字段与统一承载

`run-model` SHALL 定义一次执行的统一记录实体 **Run**，探索与回放同构承载（蓝图 05 §2）。Run 记录 MUST 至少包含字段：`run_id`（主键）、`mode`（枚举 `explore | replay`）、`skill_ref`、`inputs`、`tier`、`identity`（`profile` + `seed`，I-3 派生来源标识）、`token_cost`（回放期应为 0，I-4 的可观测抓手）、`status`（Run 状态机取值之一）、`artifacts`（截图/动作/网络摘要的引用集合）、`heal_events`（本 Run 内自愈事件引用集合）、`escalations`（本 Run 内升级事件引用集合）。`inputs` 与全部字段 MUST NOT 出现任何解引用后的机密明文——机密以 `%vault:...%` 占位形态记录（守 I-5）。

#### Scenario: 探索与回放共用 Run 记录

- **WHEN** 分别创建一个 `mode=explore` 与一个 `mode=replay` 的 Run
- **THEN** 两者使用同一 Run 记录结构，字段集合一致，仅 `mode` 与是否产生 `skill_ref` 等取值不同

#### Scenario: Run 记录不含机密明文

- **WHEN** 一个 Run 的 `inputs` 含指向 `%vault:site.login%` 的凭据引用
- **THEN** Run 记录中该字段只存 `%vault:site.login%` 占位，任何持久化与查询出口 MUST NOT 出现解引用后的明文

### Requirement: Run 状态机

`run-model` SHALL 定义并强制 Run 状态机（蓝图 05 §2）：`Queued → Admitted | Rejected`；`Admitted → Running`；`Running → Healing | NeedsHuman | Succeeded | Failed`；`Healing → Running`；`NeedsHuman → Running`；`Succeeded`/`Failed`/`Rejected` 为终态。状态迁移 MUST 经本能力的状态机执行，MUST 拒绝非法迁移（如 `Queued → Running` 跳过准入、`Succeeded → Running` 复活终态）。每次合法迁移 MUST 记录迁移时刻与原因，供审计与恢复消费。

#### Scenario: 准入通过进入运行

- **WHEN** 一个 `Queued` Run 通过 Policy Engine 准入
- **THEN** 状态机把 Run 迁移到 `Admitted` 再到 `Running`，并记录迁移时刻

#### Scenario: 违反站点策略被拒绝

- **WHEN** 一个 `Queued` Run 未通过准入（超预算/超并发/命中禁行区）
- **THEN** 状态机把 Run 迁移到终态 `Rejected` 并记录拒绝原因，MUST NOT 进入 `Running`

#### Scenario: 非法迁移被拒绝

- **WHEN** 请求把一个 `Queued` Run 直接迁移到 `Running`（跳过 `Admitted`）
- **THEN** 状态机拒绝该迁移并返回结构化非法迁移错误

#### Scenario: 自愈与审批为可恢复中间态

- **WHEN** 一个 `Running` Run 因回放触发自愈进入 `Healing`，或因硬挑战/高风险动作进入 `NeedsHuman`
- **THEN** 处理完成后 MUST 能迁回 `Running` 继续，两者均非终态

### Requirement: RUN 持久化与存储可移植

`run-model` SHALL 持久化 RUN 实体到本地存储（复用 `skill-registry` 的同一 SQLite 数据库，蓝图 05 §8），并提供按 `run_id` 精确查询、按 `skill_ref`/`status`/`mode` 过滤查询与按时间范围列举的接口。存储访问 MUST 经 Go 接口抽象，MUST NOT 依赖特定数据库引擎的专有能力（服务化换 Postgres 时 schema 不变）；RUN 相关表结构 MUST 经 `internal/runmodel` 自有的版本化迁移脚本管理，MUST NOT 修改 `skill-registry` 的 SKILL / SKILL_VERSION / SITE_MEMORY 表结构或 `Registry` 接口。

#### Scenario: Run 写入后可按 run_id 精确查回

- **WHEN** 一个 Run 完成并持久化后按其 `run_id` 查询
- **THEN** 返回与写入时一致的 Run 记录（含 `status`、`token_cost`、`artifacts`/`heal_events`/`escalations` 引用）

#### Scenario: 存储经接口访问不泄漏引擎细节

- **WHEN** 调用方（orchestrator/observability）读写 Run
- **THEN** 全部读写经 `internal/runmodel` Go 接口完成，调用方代码不出现 SQLite 专有 API

#### Scenario: 迁移脚本幂等初始化

- **WHEN** 在复用的 SQLite 数据库上执行 run-model 迁移
- **THEN** 产生 RUN / HEAL_EVENT / ESCALATION 表结构，迁移可重复执行（幂等或版本跳过），且不触及 skill-registry 既有表

### Requirement: HEAL_EVENT 完整持久化

`run-model` SHALL 完整持久化 HEAL_EVENT 实体（接管 M2 `self-heal-tiered` 让渡的持久化职责），每条 HEAL_EVENT MUST 关联其所属 `run_id` 与失败步引用，并至少记录：自愈级别（`L1 | L2 | L3`）、结局（成功/失败/升级）、heal token 用量（L1 为 0）、触发时刻、产生的技能变更引用（如回写升版的 diff 引用，无则空）。HEAL_EVENT 记录 MUST NOT 含任何机密明文（守 I-5）。持久化写入 MUST NOT 阻塞或改变自愈与回放的执行结果（写入失败降级为告警，守 I-4/I-6）。

#### Scenario: L1 自愈事件完整落库

- **WHEN** 一次仅经 L1 修复成功的自愈完成
- **THEN** 产生一条 HEAL_EVENT，关联 `run_id` 与失败步、`level=L1`、heal token 为 0、结局为成功，并可按 `run_id` 查回

#### Scenario: 自愈级别取值受约束

- **WHEN** 持久化任一 HEAL_EVENT
- **THEN** 其自愈级别取值为 `L1`、`L2`、`L3` 之一，不出现其它取值

#### Scenario: 持久化失败不影响回放结果

- **WHEN** HEAL_EVENT 写入时存储不可用
- **THEN** 该次自愈与回放的执行结果与产出不受影响，写入失败被降级为告警记录

### Requirement: ESCALATION 持久化

`run-model` SHALL 持久化 ESCALATION 实体，承载升级人工/审批事件（复用 `cognition.EscalationEvent` 的结构语义并落库），每条 MUST 关联其 `run_id` 与失败/审批点引用，至少记录：升级原因（硬挑战 captcha / 高风险动作待批 / 无驱动 / 护栏耗尽等）、类型（`NeedsHuman | NeedsApproval`）、产生时刻、处置结果（待处理/已恢复/已拒绝）。ESCALATION 记录 MUST NOT 含机密明文（守 I-5）。

#### Scenario: 硬挑战升级落库

- **WHEN** 一个 Run 因命中硬挑战进入 `NeedsHuman`
- **THEN** 产生一条 ESCALATION，关联 `run_id`、类型 `NeedsHuman`、原因 captcha、处置结果初始为待处理

#### Scenario: 审批恢复更新处置结果

- **WHEN** 一个待批的高风险动作经审批恢复
- **THEN** 对应 ESCALATION 的处置结果被更新为已恢复，并记录处置时刻

### Requirement: trust_score 计算数据面

`run-model` SHALL 提供 trust_score 计算所需的 RUN 派生数据（蓝图 02 §7 的信任分输入）：按 `skill_ref` 聚合**连续成功回放数**、**近期自愈频率**（滑动窗口内 HEAL_EVENT 计数/回放数）。本能力 MUST 只提供数据聚合查询，MUST NOT 自行写 trust_score（写入策略由 `observability` 经 `registry.SetTrustScore` 既有写路径承载，见 observability spec）。数据聚合 MUST 与派生索引分离——RUN/HEAL_EVENT 是运行事实，聚合是只读派生。

#### Scenario: 聚合连续成功回放数

- **WHEN** 某技能连续 5 次回放成功且无自愈
- **THEN** 该 `skill_ref` 的连续成功回放聚合为 5，供 trust_score 计算消费

#### Scenario: 聚合近期自愈频率

- **WHEN** 某技能近期滑动窗口内发生若干次自愈
- **THEN** 本能力按窗口返回自愈频率派生值，MUST NOT 越过 observability 直接写 trust_score

### Requirement: 崩溃恢复检查点

`run-model` SHALL 为处于非终态（`Queued`/`Admitted`/`Running`/`Healing`/`NeedsHuman`）的 Run 提供可恢复的检查点数据：进程崩溃重启后，MUST 能枚举全部未完成 Run 及其恢复所需状态（当前节点/步进度引用、已消耗预算），供 orchestrator 的 Run Manager 续跑或安全收尾（SC5）。检查点写入 MUST 在状态迁移与关键步进度点发生，MUST NOT 因崩溃产生"幽灵运行态"（重复计数/资源泄漏）。

#### Scenario: 崩溃后枚举未完成 Run

- **WHEN** 进程崩溃重启，存储中存在若干处于 `Running`/`Healing` 的 Run
- **THEN** 本能力枚举出这些未完成 Run 及其恢复状态，供 Run Manager 决定续跑或收尾

#### Scenario: 终态 Run 不被误判为待恢复

- **WHEN** 崩溃重启后扫描待恢复 Run
- **THEN** 处于 `Succeeded`/`Failed`/`Rejected` 终态的 Run MUST NOT 出现在待恢复集合中
