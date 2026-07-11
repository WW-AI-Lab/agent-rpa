## ADDED Requirements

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
