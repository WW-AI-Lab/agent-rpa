# skill-registry Specification

## Purpose
TBD - created by archiving change skill-package-schema. Update Purpose after archive.
## Requirements
### Requirement: 技能与版本实体存储
注册表 MUST 持久化 SKILL 实体（主键 `skill_ref`，含 `site`、`trust_score`）与 SKILL_VERSION 实体（每技能多版本，含 `version`、`status`、`diff_from_prev`、完整技能包文档）。同一 `skill_ref` 下 `version` MUST 唯一。写入任一版本前，注册表 MUST 调用 skill-package 校验器，校验失败的包 MUST NOT 入库。

#### Scenario: 合法技能包入库
- **WHEN** 一个通过校验器的技能包以 `skill_ref: "search-and-compare@ecom-x"`、`version: "1.0.0"` 注册
- **THEN** 注册表创建 SKILL（如不存在）与 SKILL_VERSION 记录，并可按 `skill_ref` + `version` 精确检索出与入库时一致的技能包文档

#### Scenario: 校验失败的包拒绝入库
- **WHEN** 一个含 I-2 违规字段（如 `mouse_path`）的技能包尝试注册
- **THEN** 注册表拒绝写入并透传校验器错误，存储中不产生任何记录

#### Scenario: 重复版本拒绝写入
- **WHEN** `skill_ref` 已存在 `version: "1.0.0"` 且再次以相同版本注册
- **THEN** 注册表拒绝写入并报告版本冲突

### Requirement: semver 版本递增规则
注册表 MUST 对新版本执行 semver 递增校验：`major` 递增对应不兼容重构（`io.inputs` 必填项变化或 `output_schema` 结构变化）；`minor` 递增对应向后兼容新增（新增可选输入/新增节点）；`patch` 递增对应自愈回写（定位器重排/替换、断言微调），且 patch 版本 MUST 附带 `provenance.heal_history` 新条目。新版本号 MUST 严格大于该技能当前最大版本号。

#### Scenario: 自愈回写产生 patch 版本
- **WHEN** 在 `1.0.0` 基础上提交仅含定位器 rank 重排的新版本 `1.0.1`，且 heal_history 含对应条目
- **THEN** 注册表接受该版本

#### Scenario: 输出 schema 变化要求 major 递增
- **WHEN** 新版本的 `output_schema` 相对上一版发生结构变化，但版本号仅从 `1.0.1` 递增到 `1.1.0`
- **THEN** 注册表拒绝写入，指明该变化要求 major 递增

#### Scenario: 版本号回退被拒绝
- **WHEN** 当前最大版本为 `1.2.0`，新提交版本为 `1.1.5`
- **THEN** 注册表拒绝写入

### Requirement: 节点级结构化 diff
注册表 MUST 在写入新版本时计算并持久化与上一版本的结构化 diff（`diff_from_prev`）：节点级 `add / remove / modify` 列表，以及每个 modify 节点内的定位器变化（增删/rank 变化）与断言变化列表。diff MUST 可按 `skill_ref` + 版本对查询，供人类 Review 与回滚（后续 `diff_skill` 接口的数据基础）。首个版本的 `diff_from_prev` MUST 为空。

#### Scenario: 定位器重排的 diff
- **WHEN** 版本 `1.0.1` 相对 `1.0.0` 仅把节点 n2 的 ax 定位器 rank 提到 css 之前
- **THEN** `diff_from_prev` 含一条 modify 记录：节点 n2、定位器变化列表体现 rank 重排、断言变化为空

#### Scenario: 节点增删的 diff
- **WHEN** 新版本相对上一版新增节点 n7 并移除节点 n6
- **THEN** `diff_from_prev` 的 add 列表含 n7、remove 列表含 n6

#### Scenario: 跨版本 diff 查询
- **WHEN** 查询 `skill_ref` 在 `1.0.0` 与 `1.0.1` 之间的 diff
- **THEN** 注册表返回持久化的节点级结构化 diff

### Requirement: trust_score 存取
注册表 MUST 为每个 SKILL 持久化 `trust_score`（0–1 浮点）并提供读写接口；写入越界值 MUST 被拒绝。本变更 SHALL 仅落地存取与数据模型，信任分的计算策略（连续成功回放数、近期自愈频率、断言覆盖率）由后续 change 实现，但字段与接口 MUST 预留其可写路径。

#### Scenario: trust_score 读写
- **WHEN** 将某技能的 `trust_score` 更新为 `0.94`
- **THEN** 后续查询该技能返回 `trust_score = 0.94`

#### Scenario: 越界 trust_score 被拒绝
- **WHEN** 尝试写入 `trust_score = 1.2`
- **THEN** 注册表拒绝写入并报告取值区间 [0,1]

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

### Requirement: SiteMemory 关联
注册表 MUST 持久化 SITE_MEMORY 实体（主键 `domain`，含 `best_tier`、`best_identity`），并支持按技能的 `manifest.site` 关联查询该站点记忆。技能的 `default_tier` SHALL 可由 SiteMemory 的 `best_tier` 更新回填（站点档位记忆跨 Run 复用）。本变更 SHALL 仅落地数据模型与存取接口，档位探测与更新策略由 M3 `stealth-ladder-tiers` 实现。

#### Scenario: SiteMemory 写入与按域查询
- **WHEN** 写入 `{domain:"ecom-x.example", best_tier:"T2", best_identity:"profile-7"}` 后按 `domain` 查询
- **THEN** 注册表返回该记录

#### Scenario: 按技能站点关联查询
- **WHEN** 查询 `skill_ref: "search-and-compare@ecom-x"`（`site: "ecom-x.example"`）的站点记忆
- **THEN** 注册表返回 `ecom-x.example` 对应的 SITE_MEMORY 记录（如存在）

### Requirement: 存储 schema 可移植
注册表存储 schema MUST NOT 依赖特定数据库引擎的专有能力（本地 SQLite 起步，服务化换 Postgres 时 schema 不变，蓝图 05 §8）；存储访问 MUST 经由 Go 接口抽象，SQLite 为本变更的参考实现。数据库结构变更 MUST 以带版本号的迁移脚本管理。

#### Scenario: 存储实现经接口访问
- **WHEN** 注册表调用方（如后续 crystallizer/interpreter）读写技能版本
- **THEN** 全部读写经由注册表 Go 接口完成，调用方代码不出现 SQLite 专有 API

#### Scenario: 迁移脚本初始化 schema
- **WHEN** 在空数据库上执行迁移
- **THEN** 产生 SKILL / SKILL_VERSION / SITE_MEMORY 全部表结构，且迁移可重复执行（幂等或版本跳过）

### Requirement: 技能清单枚举读接口

注册表 SHALL 提供只读的技能清单枚举接口：列举全部 SKILL 实体（`skill_ref`、`site`、`trust_score`）及各自当前 published 版本引用（如存在），SHALL 支持按 `site` 过滤与"仅含存在 published 版本者"的筛选。枚举 MUST 经既有 `Registry` Go 接口的向后兼容扩展提供（新增只读方法），MUST NOT 改变既有方法签名、写路径、状态机语义与 SKILL / SKILL_VERSION / SITE_MEMORY 表结构；调用方（如 `agent-tools` 的 `search_skills`）MUST 经该接口枚举，MUST NOT 绕过接口直查存储（沿用"存储 schema 可移植"既有约束）。枚举为纯读操作，MUST NOT 产生任何 LLM 调用。

#### Scenario: 枚举返回技能与 published 版本引用

- **WHEN** 注册表中存在若干技能（部分有 published 版本、部分仅 draft）且调用方请求枚举
- **THEN** 返回全部 SKILL 的 `skill_ref`/`site`/`trust_score`，有 published 版本者附其版本引用；按"仅含 published"筛选时无 published 版本的技能被排除

#### Scenario: 按 site 过滤枚举

- **WHEN** 以 `site: "ecom-x.example"` 过滤枚举
- **THEN** 只返回该站点的技能条目

#### Scenario: 枚举不绕过接口且零写入

- **WHEN** 审查 `search_skills` 的实现调用路径与本次扩展的 diff
- **THEN** 枚举全部经 `Registry` Go 接口完成、调用方无 SQLite 专有 API；既有写路径方法与表结构零改动

