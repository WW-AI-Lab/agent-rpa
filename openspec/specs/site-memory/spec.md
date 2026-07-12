# site-memory Specification

## Purpose
TBD - created by archiving change stealth-ladder-tiers. Update Purpose after archive.
## Requirements
### Requirement: 域→最优档位/身份记忆（复用既有 SITE_MEMORY）

`site-memory` SHALL 持久化并读取域→最优档位/最优身份的升级记忆（蓝图 03 §3 / 05 §5），**复用 `skill-registry` 既有 `SITE_MEMORY{domain, best_tier, best_identity}` 实体与存取接口**——兑现 `skill-registry` 的显式让渡（其 SiteMemory requirement 声明"档位探测与更新策略由 M3 stealth-ladder-tiers 实现"）。本能力 MUST NOT 修改 `skill-registry` 的 `SITE_MEMORY` 表结构或 `Registry` 接口，MUST NOT 另建第二套记忆存储；`domain` 为主键、按 `domain` 精确读写。

#### Scenario: 写入并按域读取最优档位/身份

- **WHEN** 写入 `{domain:"ecom-x.example", best_tier:"T2", best_identity:"profile-7"}` 后按 `domain` 查询
- **THEN** 经 `skill-registry` 既有 `SITE_MEMORY` 存取接口返回该记录

#### Scenario: 复用既有实体不改 schema

- **WHEN** 检视 site-memory 的存储落点
- **THEN** 全部经 `skill-registry` 既有 `SITE_MEMORY` 存取接口完成，未新增记忆表、未修改 `SITE_MEMORY` 表结构或 `Registry` 接口

### Requirement: 升级记忆更新策略

`site-memory` SHALL 定义升级记忆的更新策略（蓝图 03 §3"升级记忆"）：一次会话成功完成后，MUST 记忆该域的 `best_tier`（本次成功的**最小够用档**）与 `best_identity`（本次成功的身份标签）；被拦升档后在更高档成功时，MUST 上调该域 `best_tier` 为成功档位（后续直接命中更高档，避免重复被拦）。更新策略 MUST 为确定性、零 Token（守 I-6/I-4）。`best_identity` MUST 只记身份标签（`profile`/`seed`），MUST NOT 写入任何凭据明文（守 I-5）。

#### Scenario: 成功后记忆最优档位与成功身份

- **WHEN** 某域一次 T2 会话成功完成
- **THEN** 记忆该域 `best_tier=T2` 与本次成功身份的 `best_identity`（身份标签）

#### Scenario: 升档成功后上调 best_tier

- **WHEN** 某域记忆为 `best_tier=T1`，本次 T1 被拦升 T2 后成功
- **THEN** 记忆上调为 `best_tier=T2`，后续该域直接以 T2 命中

#### Scenario: 记忆更新零 Token

- **WHEN** 一次成功回放触发记忆更新
- **THEN** 更新为确定性本地写入，无任何 LLM/Cognition 调用，`token_cost` 不因更新偏离 0

### Requirement: 定期重探针（快照非永久，R1 军备竞赛）

升级记忆 SHALL 被视为**快照而非永久事实**（蓝图 03 §8"目标临时换风控厂商"、风险 R1 军备竞赛）：`site-memory` MUST 提供记忆过期判定（基于新鲜度/TTL），使 `tier-selection` 在记忆过期时**重新运行闸门探针**复核而非盲信旧档位。重探针发现**更低档已够用**时 SHALL 允许下调 `best_tier`（避免记忆固化在过高档、持续付更高成本）；发现需要更高档时按升档更新。重探针触发与过期判定 MUST 为确定性、零 Token。

#### Scenario: 记忆过期触发重探针

- **WHEN** 某域记忆的新鲜度超过配置的重探针周期
- **THEN** `site-memory` 判定记忆过期，`tier-selection` 据此重新运行闸门探针复核

#### Scenario: 重探针发现更低档够用则下调记忆

- **WHEN** 重探针判定目标现在更低档即可通过（如原 `best_tier=T2`、现 T1 够用）
- **THEN** 允许下调 `best_tier=T1`，后续以更低成本档命中

### Requirement: 记忆命中供 tier-selection 且不含机密（I-5）

`site-memory` 的记忆 SHALL 供 `tier-selection` 消费以实现"命中记忆直接用档"，并 SHALL 与 `orchestration-governance` 的 `SITE_MEMORY` 数据面协调（本能力现经 `skill-registry` 存取，M4 接管数据面治理时以既有实体为单源，不改记忆语义）。记忆记录 MUST NOT 含任何机密明文——`best_identity` 只存身份标签（指向 Vault 治理的身份），任何持久化/查询出口 MUST NOT 出现解引用后的凭据（守 I-5）。

#### Scenario: 记忆供 tier-selection 直接命中

- **WHEN** `tier-selection` 处理某域会话请求
- **THEN** 经 `site-memory` 读取该域 `best_tier`/`best_identity`，命中则直接用档（跳过探针）

#### Scenario: 记忆不含机密明文

- **WHEN** 检视任一 `SITE_MEMORY` 记录与查询出口
- **THEN** `best_identity` 只为身份标签、无任何凭据明文，记录中不出现解引用后的机密

