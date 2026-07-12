# policy Specification

## Purpose
护栏策略引擎（`internal/policy/`，蓝图 05 §2，SC8 护栏侧）：Policy Engine 作为每个 Run 的准入门——校验站点速率上限、禁行区、高风险动作许可、预算上限、按域并发上限，通过判 `Admitted`、不过判 `Rejected` 并给出结构化拒绝原因，对所有触发类型一致生效；未授权高风险动作导向审批点而非直接执行或静默拒绝（与 cognition `allow_write_actions` 语义一致）；Site Policy 按域模型（domain 主键，内置保守默认兜底）持久化于可移植存储；作为站点速率/并发护栏的策略权威与 session-pool 会话层执行协调，计数不重复不泄漏。

## Requirements

### Requirement: Policy Engine 准入门

`policy` SHALL 提供 **Policy Engine** 作为每个 Run 的准入门（Admission，蓝图 05 §2）：在 Run 从 `Queued` 迁移前，校验其目标站点策略与全局护栏，全部通过则判 `Admitted`、任一不过则判 `Rejected` 并给出结构化拒绝原因。准入校验 MUST 至少覆盖：站点速率上限、禁行区（不允许的 URL/路径模式）、高风险动作许可（下单/支付等是否被站点策略允许）、预算上限（`budget_tokens`）、并发上限（按域）。准入门 MUST 对所有触发类型一致生效（手动/cron/事件/Webhook 无一例外，护栏叠加）。

#### Scenario: 全部护栏通过则准入

- **WHEN** 一个 Run 的目标站点未超速率/并发、未命中禁行区、动作在许可范围、预算充足
- **THEN** Policy Engine 判 `Admitted`

#### Scenario: 超预算被拒绝

- **WHEN** 一个 Run 声明的预算或站点策略预算已耗尽
- **THEN** Policy Engine 判 `Rejected` 并返回原因 `BUDGET_EXCEEDED`，Run 进入终态 `Rejected`

#### Scenario: 命中禁行区被拒绝

- **WHEN** 一个 Run 的目标 URL 命中站点策略的禁行区模式
- **THEN** Policy Engine 判 `Rejected` 并返回禁行原因，MUST NOT 允许该 Run 执行

#### Scenario: 所有触发类型都过准入门

- **WHEN** 一个 cron 触发与一个手动触发分别请求同一超并发站点
- **THEN** 两者都被 Policy Engine 按同一并发上限判定，无触发类型可绕过

### Requirement: 高风险动作许可与审批引导

`policy` SHALL 为高风险动作（下单/支付/不可逆写动作）提供许可判定：站点策略未显式允许时，命中高风险动作的 Run MUST 被导向审批点（`NeedsHuman`/`NeedsApproval`）而非直接执行或静默拒绝（蓝图 00 §6 责任使用、06 §6）。许可判定 MUST 与 `cognition-port` 的写动作护栏（`allow_write_actions`）语义一致——默认不允许，需站点策略显式授权。

#### Scenario: 未授权高风险动作导向审批

- **WHEN** 一个 Run 将执行下单动作而站点策略未显式允许高风险动作
- **THEN** policy 把该动作判为需审批，Run 进入 `NeedsApproval` 等待人类决定，MUST NOT 直接执行

#### Scenario: 已授权高风险动作放行

- **WHEN** 站点策略显式允许该域的支付动作
- **THEN** policy 放行该动作，无需审批点拦截

### Requirement: Site Policy 按域模型

`policy` SHALL 定义并持久化 **Site Policy** 实体（主键 `domain`，蓝图 05 §5 ER 的 SITE_POLICY），至少含：速率上限、并发上限、禁行区模式集合、高风险动作许可开关、默认预算。Site Policy MUST 可按 `domain` 读写查询，MUST 支持一个内置默认策略（无显式站点策略时兜底，取保守值）。Site Policy 存储 MUST 经 Go 接口抽象并复用可移植存储（与 run-model 一致，服务化不改 schema）。

#### Scenario: 按域读取站点策略

- **WHEN** 为目标域 `ecom-x.example` 准入且已配置其 Site Policy
- **THEN** Policy Engine 读取该域策略并据其速率/并发/禁行/许可/预算判定

#### Scenario: 无显式策略走保守默认

- **WHEN** 目标域没有显式 Site Policy
- **THEN** Policy Engine 应用内置默认策略（保守速率/并发、默认禁止高风险动作）判定

### Requirement: 与 session-pool 护栏协调

`policy` SHALL 是站点速率/并发护栏的**策略权威**，`session-pool` 既有的"按域并发与速率护栏"是其**会话层执行者**：policy 判定的每域上限 MUST 作为 session-pool 护栏参数生效，二者 MUST NOT 各自维护冲突的独立上限。协调 MUST 保证计数一致——同一域的并发/速率在准入门与会话池不重复计数、不相互泄漏配额。

#### Scenario: 策略上限驱动会话池护栏

- **WHEN** 某域 Site Policy 的并发上限为 3
- **THEN** session-pool 对该域的会话并发护栏以该上限生效，policy 不在会话层重复实现计数

#### Scenario: 准入与会话层计数一致

- **WHEN** 某域已达并发上限，一个新 Run 请求准入
- **THEN** Policy Engine 与 session-pool 对该域的并发判定一致（同为已满），新 Run 按策略排队或 `Rejected`，无双重计数
