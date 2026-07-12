# orchestrator Specification

## Purpose
编排与调度能力（`internal/orchestrator/`，蓝图 05 §2/§3/§7）：Run Manager 作为 Run 生命周期唯一驱动者（经 run-model 状态机、policy 准入、session-pool 会话、replay-interpreter 0 Token 回放，编排路径零 Cognition/LLM 调用守 I-4）；崩溃恢复续跑（检查点恢复不重复副作用步，SC5）；Scheduler 手动/cron/事件/Webhook 四类触发（全部过准入门无旁路）；Work Queue 批量基础设施（业务键幂等/指数退避/身份分片/健康信号，供 M4 batch-parameter-template 消费）；审批点恢复回环（NeedsHuman 暂停 → ESCALATION → approve/reject 处置，内部机制，MCP 工具面属 M5）。叠加于既有探索编排（探索/回放 Run 统一承载）。

## Requirements

### Requirement: Run Manager 生命周期编排

`orchestrator` SHALL 提供 **Run Manager**，作为 Run 生命周期的唯一驱动者：接受回放/探索请求 → 创建 `Queued` Run（经 `run-model`）→ 请 `policy` 准入 → `Admitted` 后申请隐身会话（经 `session-pool`）并发起执行（回放经 `replay-interpreter`）→ 依执行结果驱动 Run 走完状态机直至终态。Run Manager MUST 经 `run-model` 状态机迁移状态、MUST NOT 自建状态字段；MUST 在每次状态迁移与关键步进度点写检查点（供崩溃恢复）。Run Manager 发起的回放 MUST 复用 `replay-interpreter` 的 0 Token 路径，MUST NOT 在编排层引入任何 LLM/Cognition 调用（守 I-4）。

#### Scenario: 回放请求走完准入到执行

- **WHEN** Run Manager 收到一个 `run_skill` 回放请求
- **THEN** 依次创建 `Queued` Run、请 policy 准入、`Admitted` 后申请会话并经 `replay-interpreter` 执行，按结果迁移到 `Succeeded`/`Failed`，全程状态经 `run-model` 状态机

#### Scenario: 准入拒绝不申请会话

- **WHEN** 某回放请求被 policy 判定 `Rejected`
- **THEN** Run Manager MUST NOT 申请任何隐身会话或发起回放，Run 迁移到终态 `Rejected`

#### Scenario: 编排层零 LLM 调用

- **WHEN** Run Manager 编排一次纯确定性回放
- **THEN** 编排路径 MUST NOT 发起任何 Cognition Port / LLM 调用，该 Run 的 `token_cost` 为 0

### Requirement: 崩溃恢复续跑

`orchestrator` SHALL 在进程重启时经 `run-model` 的崩溃恢复检查点枚举全部未完成 Run，并对每个 Run 决定：可安全续跑者从检查点恢复执行；不可续跑者（会话已不可恢复/超时/资源不足）安全收尾迁移到 `Failed` 并记录原因（SC5）。恢复过程 MUST NOT 重复执行已完成的副作用步骤（幂等边界依 Work Queue 业务键与步进度检查点），MUST NOT 造成并发计数泄漏或重复计数。

#### Scenario: 从检查点续跑未完成 Run

- **WHEN** 进程崩溃后重启，存在一个执行到中途的 `Running` Run 且其会话可重建
- **THEN** Run Manager 从检查点恢复该 Run 的执行，不重复已完成的步骤

#### Scenario: 不可恢复 Run 安全收尾

- **WHEN** 重启后某 `Running` Run 的会话无法重建
- **THEN** Run Manager 把该 Run 安全迁移到 `Failed` 并记录不可恢复原因，不留幽灵运行态

### Requirement: Scheduler 多触发排程

`orchestrator` SHALL 提供 **Scheduler**，支持四类触发把执行请求送入 Run Manager（蓝图 05 §7）：**手动**（Agent/人经 API 触发）、**定时**（cron 式，如每日抓价）、**事件**（上游 Run 输出/文件落地）、**Webhook**（外部回调）。所有触发产生的 Run MUST 同样经 `policy` 准入门（护栏叠加，无触发类型可绕过准入）。Scheduler 的触发定义 MUST 可枚举与可停用，MUST NOT 在未准入前占用会话资源。

#### Scenario: cron 触发经准入门

- **WHEN** 一个 cron 触发到点，产生一个回放请求
- **THEN** 该请求同样经 policy 准入门后才可执行，与手动触发一致，无旁路

#### Scenario: 事件触发串联上游输出

- **WHEN** 配置某触发以"上游 Run 成功输出"为条件
- **THEN** 上游 Run 达成终态 `Succeeded` 后 Scheduler 据其输出产生下游执行请求

#### Scenario: 触发可停用

- **WHEN** 停用某已注册的 cron 触发
- **THEN** 该触发到点不再产生执行请求

### Requirement: Work Queue 批量基础设施

`orchestrator` SHALL 提供 **Work Queue** 作为批量/参数化回放的工作队列基础设施（蓝图 05 §3），供 M4 `batch-parameter-template` 消费。工作项 MUST 至少含 `{skill_ref, inputs, priority}` 与可选**业务键**；队列 MUST 支持：按**业务键幂等去重**（避免重复执行副作用，尤其写动作）、失败项按**指数退避重入队**、连续失败超阈值时产生"技能健康"信号（供 trust_score/重探索消费）、**身份分片**（多身份并行消费，每身份内串行若干项以贴近真人）。工作项消费 MUST 经 Run Manager 创建 Run 并过准入门。本能力只提供队列/消费/结果汇聚基础设施，参数模板生成与 CSV/XLSX 导入本体不在本能力（属 `batch-parameter-template`）。

#### Scenario: 业务键幂等去重

- **WHEN** 两个工作项携带相同业务键入队
- **THEN** 队列只保留/执行一次，第二项被去重，避免重复副作用

#### Scenario: 失败项指数退避重入队

- **WHEN** 某工作项回放失败且未超重试上限
- **THEN** 队列按指数退避延迟后把该项重入队重试

#### Scenario: 身份分片并行消费

- **WHEN** 一批工作项配置多身份分片消费
- **THEN** 多身份并行消费队列，每身份内部按顺序串行其分到的项，不出现"同一身份瞬时百次"

#### Scenario: 连续失败产生健康信号

- **WHEN** 某技能的工作项连续失败超过阈值
- **THEN** 队列产生一个技能健康下降信号，供后续 trust_score 计算或重探索消费，MUST NOT 静默丢弃

### Requirement: 审批点恢复回环

`orchestrator` SHALL 提供审批点的 Run 生命周期回环：Run 因硬挑战或高风险动作进入 `NeedsHuman` 时，Run Manager MUST 暂停该 Run（保留会话或检查点）、产生 ESCALATION（经 `run-model`），并在收到审批决定（approve/reject）后经状态机把 Run 从 `NeedsHuman` 迁回 `Running`（approve）或迁到 `Failed`（reject）。本能力提供内部 approve/resume 机制，MCP `approve` 工具面不在本能力（属 M5 `mcp-agent-interface`）。审批决定 MUST 被记录进 ESCALATION 处置结果（供审计）。

#### Scenario: 审批通过恢复运行

- **WHEN** 一个 `NeedsHuman` Run 收到 approve 决定
- **THEN** Run Manager 经状态机把 Run 迁回 `Running` 续跑，并更新对应 ESCALATION 处置结果为已恢复

#### Scenario: 审批拒绝终止运行

- **WHEN** 一个 `NeedsHuman` Run 收到 reject 决定
- **THEN** Run Manager 把 Run 迁移到 `Failed`，记录拒绝，并释放其占用的会话资源

### Requirement: 与 session-pool 的调度衔接

`orchestrator` SHALL 经 `session-pool` 既有接口申请与释放隐身会话，MUST NOT 自行管理浏览器进程或绕过会话池的按域并发/速率护栏。Run Manager 申请会话时 MUST 传入 Run 的 `identity`（profile/seed）与目标档位，使 session-pool 的暖复用与护栏计数准确；Run 结束（含 `Rejected`/`Failed`/审批拒绝）MUST 释放其会话，使并发配额正确回收。

#### Scenario: 按身份申请会话复用

- **WHEN** Run Manager 为一个指定身份的 Run 申请会话且池中有同身份可复用会话
- **THEN** 经 session-pool 暖复用该会话，orchestrator 不新建浏览器进程

#### Scenario: Run 结束释放会话配额

- **WHEN** 一个 Run 到达终态
- **THEN** orchestrator 经 session-pool 释放其会话，对应域的并发配额被正确回收
