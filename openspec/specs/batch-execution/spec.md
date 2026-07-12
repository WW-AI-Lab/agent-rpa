# batch-execution Specification

## Purpose
TBD - created by archiving change batch-parameter-template. Update Purpose after archive.
## Requirements
### Requirement: 行到工作项映射与 Work Queue 消费边界

`batch-execution` SHALL 把每个通过导入校验的行映射为一个工作项并送入 `orchestrator` 的 Work Queue（蓝图 11 §1 / 05 §3）：工作项形状遵循其契约 `{skill_ref, inputs, priority}` + 可选业务键，`inputs` 为该行规范化后的绑定值。队列语义 MUST 复用 `orchestrator` 既有基础设施——业务键幂等去重、失败项指数退避重入队、连续失败健康信号、身份分片；本能力 MUST NOT 自建队列、重试或退避机制。工作项消费 MUST 经 Run Manager 创建 `mode=replay` 的 Run 并通过 `policy` 准入门；本能力 MUST NOT 直连 `replay-interpreter` 发起回放、MUST NOT 绕过准入门。

#### Scenario: 校验通过的行入队

- **WHEN** 一个 10 行批次全部通过导入校验并触发执行
- **THEN** 产生 10 个工作项入 Work Queue，各携带 `skill_ref`、该行 `inputs` 与（若指定）业务键

#### Scenario: 消费经 Run Manager 与准入门

- **WHEN** 某工作项被消费执行
- **THEN** 经 Run Manager 创建 replay Run、通过 policy 准入后才发起回放，本能力无直连解释器或绕过准入的路径

#### Scenario: 失败重试复用队列退避

- **WHEN** 某行回放失败且未超重试上限
- **THEN** 该行经 Work Queue 既有指数退避重入队，本能力不另行实现重试计时

### Requirement: 批次簿记与断点续跑

`batch-execution` SHALL 持久化批次簿记：BATCH 实体（`batch_id`、`skill_ref`、状态、dry-run 声明、业务键定义、创建时刻）与 BATCH_ROW 实体（`_row_id`、规范化 `inputs`、业务键值、行状态 `pending | running | success | failed | skipped`、关联 `run_id`、实际使用的技能 `version`、失败原因）。簿记存储 MUST 经 Go 接口抽象、复用与 `skill-registry` 同一 SQLite 数据库并经 `internal/batch` 自有版本化迁移管理，MUST NOT 触碰 `skill-registry`/`run-model` 既有表结构。批次 MUST 支持断点续跑（蓝图 11 §4）：进程中断/崩溃后恢复时，MUST 从簿记枚举未完成行继续执行，已达终态（`success`/`failed`/`skipped`）的行 MUST NOT 重复执行。行状态与簿记写入失败 MUST 降级为告警，MUST NOT 改变已完成回放的执行结果。

#### Scenario: 中断后从未完成行续跑

- **WHEN** 100 行批次执行到第 40 行时进程崩溃后重启并恢复该批次
- **THEN** 已终态的行不重复执行，续跑从未完成行开始，最终汇聚含全部 100 行结果

#### Scenario: 行与 Run 关联可查

- **WHEN** 某行执行完成
- **THEN** 其 BATCH_ROW 记录含关联 `run_id` 与实际使用的技能 `version`，可按 `batch_id` 查回全部行状态

#### Scenario: 迁移不触既有表

- **WHEN** 在复用的 SQLite 数据库上执行 batch 迁移
- **THEN** 产生 BATCH/BATCH_ROW 表且迁移可重复执行（幂等或版本跳过），`skill-registry` 与 run-model 既有表不被修改

### Requirement: 身份分片与速率护栏复用

批量执行 MUST 复用 `orchestrator` Work Queue 的身份分片消费（多身份并行、每身份内串行若干行，避免"同一身份瞬时百次"）与 `policy` 的按域速率/并发护栏（蓝图 11 §4）：站点速率/并发上限以 `policy` Site Policy 为权威，本能力 MUST NOT 自建独立上限或绕过护栏。批次可声明身份策略（如并行身份数），声明 MUST 仍受 policy 权威约束（取较严者）。模板含 `_identity` 列时，行的身份别名 MUST 作为该行 Run 的 `identity` 传递（解引用归 `vault`，本能力只透传别名）。

#### Scenario: 多身份并行且身份内串行

- **WHEN** 一个批次配置 3 个身份分片消费 30 行
- **THEN** 3 个身份并行消费，每身份内部按顺序串行其分到的行，无单一身份瞬时并发多行

#### Scenario: 护栏无旁路

- **WHEN** 批次声明的并发超过目标域 Site Policy 上限
- **THEN** 实际并发以 policy 权威上限生效（取较严者），超出部分排队等待，无绕过路径

#### Scenario: 行级身份别名透传

- **WHEN** 某行 `_identity` 列值为 Vault 身份别名 `acct-a`
- **THEN** 该行 Run 以 `acct-a` 对应身份执行，本能力全程只见别名、不解引用机密

### Requirement: 批量正常路径零 Token（I-4）

批量正常路径（未触发自愈的全部行）MUST 全程零 LLM 调用：每行 replay Run 的 `token_cost` MUST == 0；批次汇总 MUST 提供可断言的 Token 账目——正常路径批次的全行 `token_cost` 合计 MUST == 0 且可机器断言（SC10 "正常路径 LLM 调用=0" 的验收抓手）。某行触发自愈时，认知级自愈的 Token MUST 只发生在 Agent 侧、经 cognition 审计计量（复用 `self-heal` 的 Token 计量边界），MUST NOT 污染该行回放路径的 `token_cost` 计量；批次汇总 MUST 把 heal token 与回放 token 分账呈现。

#### Scenario: 正常路径批次全行 token 为零

- **WHEN** 一个 50 行批次执行完成且无任何行触发自愈
- **THEN** 每行 Run 的 `token_cost == 0`，批次汇总 Token 账目为 0 且断言通过

#### Scenario: 自愈 Token 分账不污染回放计量

- **WHEN** 批次中 1 行触发 L2 自愈（Agent 侧产生非零用量）
- **THEN** 该用量出现在批次 heal token 账目（源自 cognition 审计计量），全部行回放路径 `token_cost` 仍为 0

### Requirement: 批量自愈边界与预算硬上限（R12）

批量某行定位/断言失败 MUST 走 `self-heal` 既有分级路径：L1 本地重定位（0 Token）优先；需要认知级自愈（L2/L3）时，批量场景通常无 Agent 在场，MUST 经 cognition detached 路由到 `default_healer`（模型可配置，缺省 `fable-5`），本能力 MUST NOT 直连任何适配器/LLM。批量 MUST 施加自愈 Token 预算硬上限（蓝图风险 R12）：批次级自愈 Token 总预算（批次可声明，缺省保守常量）耗尽后，后续需要认知级自愈的行 MUST 直接标记 `failed`（原因为预算耗尽）、MUST NOT 再发起认知请求；每 Run 护栏经 `self-heal` 既有参数化注入点装配（本能力只改装配、不改其分级逻辑）。

#### Scenario: 脱离模式走 default_healer

- **WHEN** 无 Agent 在场的批量某行 L1 修复失败、升级 L2
- **THEN** `Relocate` 请求经 cognition detached 路由到 `default_healer` 配置的适配器（缺省模型 `fable-5`），本能力无直连调用

#### Scenario: 批次预算耗尽标记失败不烧钱

- **WHEN** 批次自愈 Token 总预算已耗尽后又有一行需要 L2 自愈
- **THEN** 该行直接标记 `failed`（原因为自愈预算耗尽），不发起任何认知请求，其余行照常执行

#### Scenario: L1 修复的行零 Token

- **WHEN** 批量某行仅经 L1 即修复成功并完成
- **THEN** 该行 heal token == 0 且 `token_cost == 0`，批次 Token 账目不增加

### Requirement: 一次修复全批受益

批量 MUST NOT 把整批 pin 死在单一技能版本上：每行 Run 创建时 MUST 解析该技能当前 `published` 版本（经 `skill-registry` 既有读接口）。某行自愈修复回写升版并发布后，尚未开始执行的行 MUST 以新版本回放（蓝图 11 §6"一次修复，全批受益"，避免每行各修一遍）；已完成行不受影响，其 BATCH_ROW 记录保留各自实际使用的 `version`（审计可见混版本批次）。同一技能的某行自愈进行中时，本能力 MUST 暂缓向队列消费下发同批后续行的执行启动，直至该次自愈终结（成功回写、失败或升级人工），防止并发行对同一漂移重复触发自愈烧钱；自愈失败时按失败隔离语义继续其余行。

#### Scenario: 回写升版后后续行用新版本

- **WHEN** 批次第 5 行触发自愈、回写 patch 版本并发布，随后第 6 行开始执行
- **THEN** 第 6 行解析到新 published 版本、直接命中不再触发同一漂移的自愈，其 BATCH_ROW 记录新 `version`

#### Scenario: 自愈进行中暂缓同批下发

- **WHEN** 某行自愈进行中且同批还有未下发的行
- **THEN** 后续行的执行启动被暂缓，自愈终结后恢复下发，不出现多行并发对同一漂移各自发起认知自愈

#### Scenario: 混版本批次审计可见

- **WHEN** 批次前半以 v1.0.0 执行、自愈升版后后半以 v1.0.1 执行
- **THEN** 每行 BATCH_ROW 记录其实际使用版本，批次汇总可呈现版本切换点

### Requirement: 失败隔离与硬风控暂停

单行失败（校验后执行失败、自愈失败、预算耗尽）MUST NOT 阻塞其余行的执行（蓝图 11 §6）：失败行标记 `failed` 并保留结构化原因，批次继续。例外：命中站点级硬风控信号（硬挑战/封禁类，经既有升级语义识别）时，本能力 MUST 暂停整批（停止下发新行，在途行按其 Run 语义收尾）并升级人工（经既有 escalation 路径产生结构化升级事件）；人工处置后批次 MUST 可从未完成行恢复（复用断点续跑）。

#### Scenario: 单行失败其余继续

- **WHEN** 100 行批次中第 10 行断言失败且自愈失败
- **THEN** 该行标记 `failed`（含原因），其余 99 行照常执行，批次以部分成功结束

#### Scenario: 硬风控暂停整批并升级人工

- **WHEN** 某行执行命中站点硬挑战（如封禁页/验证码墙）
- **THEN** 批次停止下发新行、产生结构化升级事件交人工处置，处置后可从未完成行恢复执行

### Requirement: 写动作安全（R13）

涉及写动作/副作用的技能批量执行 MUST 满足（蓝图风险 R13）：行的业务键经 Work Queue 幂等去重防重复执行（跨重试/续跑/重入队一致生效）；断点续跑与失败重试 MUST NOT 重复已完成行的副作用；高风险动作（下单/支付等）MUST 经 `policy` 高风险许可判定——站点策略未显式允许时该行 Run 进入审批点（`NeedsApproval`）等待人工决定，MUST NOT 静默批量执行。审批点挂起的行 MUST NOT 阻塞无需审批的其余行。

#### Scenario: 续跑不重复写动作副作用

- **WHEN** 含下单动作的批次在第 20 行完成后崩溃并恢复
- **THEN** 前 20 行（含已完成的下单行）不重复执行，续跑从第 21 行开始，无重复下单

#### Scenario: 高风险行导向审批点

- **WHEN** 批量执行的技能含支付动作且目标域站点策略未显式允许高风险动作
- **THEN** 涉及支付的行进入 `NeedsApproval` 等待人工审批，未获批不执行；其余无需审批的行照常执行

### Requirement: 结果汇聚统一 schema

`batch-execution` SHALL 把全部行结果汇聚为统一表格（蓝图 11 §5）：每行产出结构 MUST 与技能 `output_schema` 一致（成功行），并 MUST 附加保留列：`_row_id`（行标识）、`_status`（枚举 `success | failed | skipped`）、`_heal`（该行是否发生自愈）、`_error`（失败/跳过的结构化原因，成功行为空）、`_run_id`（关联 Run）、`_duration`（行执行耗时）。保留列名 MUST 以 `_` 前缀与 `output_schema` 字段隔离。汇聚 MUST 支持部分成功（成功/失败/跳过行共存一表）。汇聚与导出的全部出口 MUST 脱敏——只见 `%vault:...%` 占位或身份别名、无机密明文（I-5）。

#### Scenario: 汇聚含保留列且部分成功

- **WHEN** 一个批次 8 行成功、1 行失败、1 行去重跳过后汇聚
- **THEN** 汇聚表含 10 行，成功行产出符合 `output_schema`，各行带 `_row_id`/`_status`/`_heal`/`_error`/`_run_id`/`_duration`，失败与跳过行 `_error` 含结构化原因

#### Scenario: 自愈行标记 _heal

- **WHEN** 某行经自愈修复后成功完成
- **THEN** 该行 `_status == success` 且 `_heal == true`，未自愈的行 `_heal == false`

#### Scenario: 汇聚出口脱敏

- **WHEN** 含 `_identity` 身份别名的批次完成汇聚与导出
- **THEN** 全部产出只见别名或 `%vault:...%` 占位，不出现任何解引用后的机密明文

### Requirement: 导出与失败行重试模板

结果汇聚 MUST 可导出为 CSV / XLSX / JSON 三种格式（内容语义一致）。失败行 MUST 可一键导出为重试模板：格式与原参数模板同构（含表头/规则注释）、仅含 `_status == failed` 的行的输入列与业务键，MUST 可被 `parameter-template` 直接再导入形成重试批次（SC10 "部分失败可重试"）；重试批次的行沿用原业务键（幂等语义跨批次一致）。

#### Scenario: 三格式导出语义一致

- **WHEN** 对同一批次分别导出 CSV、XLSX、JSON
- **THEN** 三者行集合、产出字段与保留列取值语义一致

#### Scenario: 失败行重试模板闭环

- **WHEN** 批次含 3 个失败行，导出重试模板并直接再导入
- **THEN** 重试模板恰含 3 行（输入列+业务键，格式同参数模板），再导入通过校验形成新批次，行沿用原业务键

### Requirement: 人触发无 Agent 全流程（I-6）

批量执行 MUST NOT 以任何 Agent 在场为前提（I-6，蓝图 11 §7）：人触发（本地 API/CLI）从模板生成、填表导入、批量执行到结果导出的全流程，在 `cognition.adapters` 为空且无任何 LLM 密钥的环境中 MUST 完整可用——正常路径全部行 0 Token 完成；需要认知级自愈的行经既有 human fallback 升级人工并标记，MUST NOT 阻塞、崩溃或产生任何 LLM 调用。

#### Scenario: 无 Agent 环境批量成功

- **WHEN** 无任何 Agent 驱动与 LLM 密钥的环境中，人触发一个不触发自愈的批次
- **THEN** 全部行 0 Token 完成、汇聚导出照常，全程 LLM 调用次数为 0

#### Scenario: 无 Agent 时自愈需求升级人工不阻塞

- **WHEN** 无 Agent 环境中某行 L1 修复失败、需要认知级自愈
- **THEN** 该行经 human fallback 升级人工并标记，其余行照常执行，进程不崩溃、无 LLM 调用

### Requirement: M4 里程碑验收（SC10 批量闭环）

本能力 SHALL 与 `parameter-template` 合力满足 M4 里程碑验收（蓝图 SC10）：对一个已发布技能——生成参数模板 → 填 N 行导入 → 批量执行，正常路径 LLM 调用 MUST == 0（逐行 `token_cost == 0` 断言 + 批次 Token 账目为 0），产出 MUST 为统一 schema（`output_schema` + 保留列），且部分失败 MUST 可经重试模板闭环重跑。

#### Scenario: SC10 端到端验收

- **WHEN** 对 published 技能生成模板、填 N 行（含若干构造的非法行与重复业务键行）导入、批量执行到汇聚导出
- **THEN** 非法行被拦在导入期、重复行 skipped；执行行全部 0 Token 完成（批次 Token 账目断言为 0）；汇聚为统一 schema；人为使部分行失败后，重试模板导出→再导入→重跑成功

#### Scenario: 批量含自愈的验收变体

- **WHEN** 批量执行前人为制造一处 DOM 漂移，批次某行触发自愈修复并回写升版
- **THEN** 后续行以新版本 0 Token 直接命中，批次最终部分/全部成功，heal token 与回放 token 分账呈现且回放侧为 0
