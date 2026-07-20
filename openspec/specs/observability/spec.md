# observability Specification

## Purpose
可观测性与审计能力（`internal/observability/`，蓝图 05 §6，SC8 审计侧）：Run Store 留痕（动作级 Trace/关键帧截图引用/网络摘要，全出口脱敏）；回放 `token_cost=0` 守门告警（I-4 守门员——`mode=replay` Run 非零即告警并附 `heal_events` 区分自愈与真违规）；自愈频发/被拦升档阈值告警（阈值经 observability 配置段可配）；审批点可见性（列举待处理 ESCALATION、处置结果反映审计）；trust_score 计算（消费 run-model 派生数据，只经 `registry.SetTrustScore` 既有写路径写入，低分产生复核信号）；artifact 治理（接管 multimodal-sensing 让渡：配额/保留期/清理，URI 契约不变，保护未终态与待批引用）；Metrics/Trace 可移植采集。
## Requirements
### Requirement: Run Store 留痕

`observability` SHALL 提供 **Run Store**，为每个 Run 采集并持久化可审计留痕（蓝图 05 §6）：动作级 Trace（每步定位器命中/耗时/断言结果）、关键帧截图、网络摘要（域/状态码，默认脱敏）。真实回放路径 MUST 在动作图遍历前通过 BrowserNode network-only snapshot 显式启用会话级网络元数据监视，并在遍历结束后读取同一会话的 `NetworkSignal`，按 `request_id` 聚合为网络事件后交 Run Store；采集失败 SHALL fail-open 并如实留下空集，不得改变回放业务结局。留痕 MUST 关联其 `run_id`，MUST 支持按 `run_id` 回看整段执行（会话回放式 Review）。全部留痕出口 MUST 脱敏——只见 `%vault:...%` 占位、无机密明文（守 I-5，与 vault 脱敏协同）。截图/artifacts 落文件系统，其存储治理见"artifact 治理"requirement。

#### Scenario: 动作级 Trace 可回看

- **WHEN** 一个 Run 执行完成后按 `run_id` 查询其 Trace
- **THEN** 返回每步的定位器命中、耗时与断言判定，可据此回看整段执行

#### Scenario: 真实回放网络信号被采集

- **WHEN** 支持 network snapshot 的真实 BrowserNode 完成一次含导航的回放
- **THEN** 回放器 SHALL 在动作前启用监视、动作后读取信号并经 `ReplayTelemetry` 交 Run Store，使该 Run 的网络摘要非空

#### Scenario: 网络采集失败不改变回放结局

- **WHEN** BrowserNode 不支持 network snapshot 或采集返回错误
- **THEN** 回放业务结局保持由动作图执行决定，网络留痕为空且不得伪造事件

#### Scenario: 网络摘要默认脱敏

- **WHEN** Run Store 记录某步的网络摘要
- **THEN** 只记录域与状态码等元数据，不含 URL path、请求/响应 body 与凭据类 header 明文

### Requirement: 回放 token_cost=0 守门告警（I-4）

`observability` SHALL 作为 I-4 的 `token_cost` 守门员（蓝图 05 §6）：对每个 `mode=replay` 的 Run，MUST 断言其 `token_cost == 0`；一旦某回放 Run 出现 `token_cost > 0`，MUST 产生结构化告警（指明 `run_id`、非零用量与最可能原因——触发了自愈或误配），供排查。守门 MUST 区分"回放路径自身计量"（恒为 0）与"自愈经 Cognition Port 的 Agent 侧 heal token"（可非零，计在 heal 账目）——回放 Run 的 `token_cost>0` 当且仅当发生了自愈，告警 MUST 附带该 Run 的 `heal_events` 引用以区分自愈与真违规。

#### Scenario: 纯回放 token_cost=0 无告警

- **WHEN** 一个未触发自愈的回放 Run 完成，`token_cost == 0`
- **THEN** 守门断言通过，不产生告警

#### Scenario: 回放出现非零 token 告警

- **WHEN** 一个回放 Run 的 `token_cost > 0`
- **THEN** observability 产生结构化告警，附 `run_id`、非零用量与 `heal_events` 引用，指明需排查自愈或误配

#### Scenario: 自愈导致的非零可被区分

- **WHEN** 一个回放 Run 因 L2 自愈产生非零 heal token
- **THEN** 告警标注其来源为自愈（附 `heal_events`），与"回放路径被误接 LLM"的真违规相区分

### Requirement: 自愈频发与被拦升档告警

`observability` SHALL 监测并告警两类健康异常（蓝图 05 §6）：**自愈频发**——某技能近期滑动窗口内自愈频率超阈值时告警（提示主动重探索或人工复核）；**被拦升档**——某域被反自动化拦截并触发传输档位升档（如 T1→T2）频繁时告警。阈值 MUST 可配置（经 observability 配置段），告警 MUST 结构化且不含机密明文。

#### Scenario: 自愈频发触发告警

- **WHEN** 某技能近期自愈频率超过配置阈值
- **THEN** observability 产生自愈频发告警，附 `skill_ref` 与频率数据，建议重探索/人工复核

#### Scenario: 被拦升档频繁触发告警

- **WHEN** 某域短期内多次被拦并升档
- **THEN** observability 产生被拦升档告警，附域与升档次数

### Requirement: 审批点可见性

`observability` SHALL 提供待审批点（`NeedsHuman`/`NeedsApproval`）的可见性：MUST 能列举全部待处理的 ESCALATION（含 `run_id`、类型、原因、产生时刻），供人类或 Agent 发现并处置；审批决定被 orchestrator 处置后，其结果 MUST 反映在对应 ESCALATION 的处置结果中（供审计闭环）。本能力提供可见性与审计，审批的 Run 生命周期恢复机制归 `orchestrator`，MCP `approve` 工具面属 M5。

#### Scenario: 列举待处理审批点

- **WHEN** 存在若干处于 `NeedsHuman`/`NeedsApproval` 的 Run
- **THEN** observability 列举其待处理 ESCALATION（含 run_id/类型/原因/时刻）

#### Scenario: 处置结果反映在审计

- **WHEN** 某审批点经 orchestrator 处置（approve/reject）
- **THEN** 对应 ESCALATION 的处置结果与时刻被更新，可经 observability 审计查回

### Requirement: trust_score 计算

`observability` SHALL 计算并更新技能信任分（蓝图 02 §7，接管 M2 `self-heal-tiered` 让渡的计算职责）：消费 `run-model` 的 RUN 派生数据（连续成功回放数、近期自愈频率）与断言覆盖率，按定义的策略计算 `trust_score ∈ [0,1]`，经 `skill-registry` 既有的 `SetTrustScore` 写路径写入（该字段与写路径由 skill-registry 预留给后续 change）。本能力 MUST NOT 绕过 registry 直写 trust_score、MUST NOT 修改 registry 的存取契约；`trust_score` 低于阈值时 MUST 产生"建议重探索/人工复核"信号。

#### Scenario: 依 RUN 数据计算并写入 trust_score

- **WHEN** 某技能积累了若干成功回放与少量自愈
- **THEN** observability 依 run-model 派生数据计算 `trust_score` 并经 `registry.SetTrustScore` 写入，越界值不产生

#### Scenario: 低信任分产生复核信号

- **WHEN** 某技能计算出的 `trust_score` 低于配置阈值
- **THEN** observability 产生建议重探索/人工复核的信号

#### Scenario: 不绕过 registry 写路径

- **WHEN** observability 更新 trust_score
- **THEN** 写入 MUST 经 `registry.SetTrustScore`，MUST NOT 直改 SKILL 表或新建并行存储

### Requirement: artifact 治理

`observability` SHALL 接管 M2 `multimodal-sensing` 让渡的 artifact 完整治理：沿用其冻结的 `artifact://run_<id>/step<N>.png` URI 契约，提供配额、保留期与清理策略（按 Run 终态/年龄/总量），MUST NOT 改变 URI 契约（只替换/扩展存储后端治理，使 multimodal-sensing 与适配器无需改动即可回读）。清理 MUST 保证不删除仍被非终态 Run 或未处置审批点引用的 artifact；机密区域遮罩由生产侧（multimodal-sensing/vault）保证，本能力不落明文。

#### Scenario: 保留期到期清理

- **WHEN** 某终态 Run 的 artifacts 超过配置保留期
- **THEN** observability 按策略清理其 artifacts，URI 契约不变，其它 Run 的 artifacts 不受影响

#### Scenario: 引用中的 artifact 不被清理

- **WHEN** 清理触发时某 artifact 仍被一个未处置审批点引用
- **THEN** 该 artifact MUST NOT 被删除，直到其引用 Run 到达终态且过保留期

### Requirement: Metrics 与 Trace 可移植留痕

`observability` SHALL 提供 Metrics/Trace 的结构化采集（Run 计数、耗时分布、成功率、自愈率、token 计量等），并复用可移植存储（本地 SQLite/文件，服务化不改 schema，蓝图 05 §8）。Metrics/Trace MUST 经 Go 接口抽象，MUST NOT 依赖特定数据库引擎专有能力，MUST NOT 含机密明文。

#### Scenario: 采集 Run 级指标

- **WHEN** 一批 Run 执行完成
- **THEN** observability 采集其计数/耗时/成功率/自愈率/token 计量指标，可查询汇总

#### Scenario: 指标存储可移植

- **WHEN** 调用方读写 Metrics/Trace
- **THEN** 全部经 Go 接口完成，不出现引擎专有 API，服务化换存储后端 schema 不变
