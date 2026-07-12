## MODIFIED Requirements

### Requirement: 版本状态机与影子回放发布门禁

SKILL_VERSION 的 `status` MUST 遵循状态机：`draft → trialing → published → deprecated`；MUST 拒绝非法迁移（如 `draft → published` 跳级）。`trialing → published` 迁移 MUST 要求提供影子回放通过凭据（记录影子回放 run 引用与“全部断言通过”结果）；无凭据或凭据为失败结果时 MUST 拒绝发布。成功的 `trialing → published` 迁移 MUST 在同一事务内持久化最小 evidence summary，至少包含 `run_ref`、`all_assertions`、脱敏 `summary` 与记录时刻，并允许经 Registry 接口按 `skill_ref + version` 只读查询。状态更新与 evidence 写入 MUST 原子成功或原子回滚。

失败、缺失或不适用于该迁移的 evidence MUST NOT 被持久化为“通过”凭据。`trialing` 影子回放失败 SHALL 允许回退 `trialing → draft`（回结晶）。`deprecated` 版本 MUST 保留可查（供 diff/审计/触发重探索），MUST NOT 物理删除；其已持久 evidence summary 也 MUST 保留可查。旧数据没有 evidence 时查询 MUST 明确返回 absent，而不得合成历史凭据。

Evidence summary 属治理审计元数据，不是 Run 结果正文。Registry MUST NOT 解引用 Run artifact、Vault 或日志；`summary` 写入前必须经过调用方提供的脱敏边界或 Registry 的安全校验，且存储 schema/接口必须同时适用于 SQLite 与 Postgres。

#### Scenario: 影子回放通过后原子发布并记录 evidence

- **WHEN** 某版本处于 `trialing` 且附带影子回放通过凭据请求迁移到 `published`
- **THEN** 注册表在同一事务内把版本状态改为 `published` 并持久化对应 evidence summary，随后可按技能版本读回

#### Scenario: evidence 写入失败时状态不变

- **WHEN** 状态更新可执行但 evidence 持久化因存储错误失败
- **THEN** 整个迁移事务回滚，版本仍为 `trialing`，不存在半完成的 published 状态

#### Scenario: 跳过影子回放的发布被拒绝

- **WHEN** 某版本处于 `draft` 且直接请求迁移到 `published`
- **THEN** 注册表拒绝迁移，指明必须先经 `trialing` 并通过影子回放，且不持久化 evidence

#### Scenario: 影子回放失败凭据拒绝发布且不落通过记录

- **WHEN** 某 `trialing` 版本以断言失败的影子回放结果请求发布
- **THEN** 注册表拒绝迁移，版本可回退到 `draft`，查询不到通过 evidence summary

#### Scenario: deprecated 版本与 evidence 保留可查

- **WHEN** 某个已带通过 evidence 的 published 版本被标记 `deprecated` 后按 `skill_ref + version` 查询
- **THEN** 注册表返回完整版本记录、diff 与原 evidence summary，不物理删除任一审计事实

#### Scenario: 旧版本无 evidence 时不合成

- **WHEN** 迁移前已存在的 published 版本没有 evidence 列值
- **THEN** Registry 查询明确返回 evidence absent，调用方不得据状态反推或合成 run_ref
