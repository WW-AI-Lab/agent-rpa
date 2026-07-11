## Context

M2 里程碑要求自愈闭环（SC7）与复杂页面攻克（SC11），其公共底座是定位器仓库（蓝图 03 §6：多模态定位器束、韧性排序自学习；蓝图 12 §3：融合成果回沉、回放期 0 Token 复用）。当前契约现状：`pkg/skillpkg` 已冻结 `LocatorKind`（`ax/css/xpath/attr/visual/text`）、`Locator{Kind, Value, Rank, Scope}` 与 `Diff/NodeModification/LocatorChange`/semver 规则；`browsernode.proto` 冻结 `LocatorModality`（五值，无 text）与 `LocatorBundle → Resolve`；`cognition.proto` 的 `Locator.strategy` 为自由字符串，注释显式把取值集合的定义权委托给 locator capability；`internal/registry` 已有 SQLite 参考实现（SKILL / SKILL_VERSION / SITE_MEMORY）。`internal/locator` 目前为空白占位，本变更从零设计该包的接口面。

约束（不可违背）：

- **I-4**：回放/批量期底座零 LLM 调用；本仓库自身 0 Token（纯确定性算法），且不得成为回放路径的依赖。
- **I-6**：无 Agent、无仓库时底座仍能完成确定性回放；仓库故障不伤害回放。
- **I-1**：映射消费 `BrowserNode` 契约的 proto 类型，不感知具体驱动库。
- **I-5**：定位器 `value` 不承载机密；索引/统计/日志不出现明文机密（定位表达式本身即非机密面，校验由 skill-package 承担）。
- **I-2**：仓库只存"做什么"层面的定位知识（kind/value/rank/统计），不存任何轨迹/时序。

stakeholders / 下游：`self-heal-tiered`（M2：L1/L2 产物经本层归一化、构造回沉计划后经 registry 回写）、`multimodal-sensing`（M2：融合重定位原语的产物经本层归一）、`crystallizer`（M1：复用初始梯度先验常量）、M4 治理（统计消费与参数配置化）、M5 MCP 工具（定位器查询）。本变更的映射与计划契约质量直接决定 M2 另两个 change 能否零返工接入。

## Goals / Non-Goals

**Goals:**

- 冻结以 `skillpkg.LocatorKind` 为规范源的三方双向映射（↔ proto `LocatorModality`、↔ cognition `Locator.strategy` 含别名归一与非法值处理），作为 M2 唯一翻译层。
- 提供韧性初始梯度先验（与 crystallizer 一致）与命中率自学习重排：`RecordHit`/`RecordMiss` 统计接收、`Rerank` 确定性/有界/可复现的重排建议。
- 在复用 registry SQLite 的同一数据库中落地派生索引（可全量重建）与运行统计（分离存储），支持节点级查询。
- 提供 `PromotionPlan`/`ReplacementPlan` 回沉计划构造，与 `skillpkg.Diff` 兼容且只构造不回写。
- 机器强制回放正常路径对仓库零依赖（静态隔离 + 无仓库回放守护）。

**Non-Goals:**

- 不实现自愈 L1/L2/L3 分级编排与预算护栏（属 `self-heal-tiered`）。
- 不实现多模态采集、融合打分与交叉印证原语（属 `multimodal-sensing`）。
- 不执行技能包版本写入、状态迁移与 `heal_history` 记录（属 `self-heal-tiered` 经 `skill-registry`）。
- 不修改 `browsernode.proto` / `cognition.proto`（不加方法、不加枚举值、不加字段）。
- 不做统计治理、参数配置化与跨技能统计聚合（M4）；不做 MCP 查询工具（M5）。

## Architecture Assessment

### Existing Design Reuse

- **`skill-package`（`pkg/skillpkg`，M0 已实现）**：直接复用 `LocatorKind`/`Locator` 类型作为规范模型（不另造平行类型）；复用 `Diff`/`NodeModification`/`LocatorChange` 作为计划的变更描述语义；复用 `ComputeDiff`/`RequiredBump`/`Validate` 作为计划的契约校验闭环（计划应用 → ComputeDiff → 与计划一致且 bump=patch → Validate 通过）。
- **`skill-registry`（`internal/registry`，M0 已实现）**：复用其 SQLite 数据库承载索引/统计表（`skill-package-schema` 的 design.md 预留的演进点）；复用 `ListVersions`/`GetVersion` 读取版本文档做索引构建与全量重建；复用 `modernc.org/sqlite`（纯 Go，不新增依赖）与"版本化迁移脚本"模式。
- **`browsernode-contract` / `cognition-port`（M0 冻结）**：只读消费其 proto 类型作为映射目标；cognition 侧是兑现契约注释已预留的"strategy 由 locator capability 细化"委托，不构成契约修改。
- **`crystallizer`（M1 已提案）**：其"按韧性梯度 `ax ≥ attr > css/xpath > visual/text` 初始化 rank"的约定由本变更的先验常量承载，实现期由 crystallizer 复用，消除双份梯度定义。
- **测试模式**：沿用 AGENTS.md 纯逻辑单测约定（映射、归一化、重排、计划构造必须有单测）、内存 SQLite（`:memory:`）测试模式与不变量守护测试模式。

无法复用、需本变更新建的：三方映射函数、梯度先验与重排算法、定位器索引/统计存储（新表 + 自有接口）、计划构造器——这些是定位器仓库的本体，蓝图无既有实现。

### Boundaries and Ownership

- **capability 归属**：`locator-repository`，代码位置 `internal/locator/`（映射、先验/重排、存储、计划构造同包分文件）。
- **调用关系**：`self-heal-tiered` / `multimodal-sensing` → `locator-repository`（映射/归一、查询、计划构造）；编排方（回放完成后）→ `RecordHit`/`RecordMiss`（异步馈入）；`locator-repository` → `skill-registry`（只读 `ListVersions`/`GetVersion` 做索引重建）+ 同库自有表读写。**无调用边**：`internal/interpreter` ↔ `internal/locator`（I-4/I-6 静态隔离）；`internal/locator` → `internal/cognition`（本包 0 Token，只处理 cognition 的数据类型，不发认知请求）。
- **数据/状态所有权**：技能包文档（定位器真理源）归 `skill-registry`；LOCATOR_INDEX（派生索引）与 LOCATOR_STATS（运行统计）归本包，经自有 Go 接口访问；版本序列与 `heal_history` 的写权归 `self-heal-tiered`（经 registry），本包只产出计划。
- **失败/降级/并发/资源释放**：统计写失败降级为丢弃（fire-and-forget，不重试阻塞调用方）；索引查询失败返回错误由自愈调用方降级处理（回放不受影响）；索引漂移经 `RebuildIndex` 恢复；SQLite 并发写经 busy_timeout 与小事务控制；存储句柄由构造方注入或本包打开、`Close` 释放。

### Options and Rationale

- **存储选址：复用 registry 的 SQLite 同库新表 vs 独立存储**——选择**同库新表**。理由：架构指导复用优先；索引行以 `skill_ref + version + node_id` 引用注册表实体，同库才能保证引用一致性与联合查询（如"查某定位器在哪些 published 版本使用"）；免第二个存储文件的备份/一致性/运维负担。接入方式为 `internal/locator` 自有 Go 接口 + 自有版本化迁移（独立迁移版本域），**不扩 `Registry` 接口**——该接口是 `skill-registry` spec 的冻结面，扩它需要 MODIFIED delta 且会把定位器语义泄漏进注册表职责。替代：独立 SQLite 文件——否决（跨库无引用一致性、重建需跨库协议）；嵌入式 KV（bbolt 等）——否决（新增依赖，且节点级多维查询天然是 SQL 问题）。
- **映射唯一入口 vs 各 change 自带映射**——选择**唯一入口**。三个 M2 change 都要在 skillpkg/proto/cognition 三种定位器表示间转换，各自私写会产生别名漂移（`aria` vs `ax`）与 rank/confidence 语义分叉，回沉时同一定位器被判为两个身份。唯一入口 + 共享测试向量使映射语义只有一份真理。
- **重排建议生效方式：直接生效 vs 经回写固化**——选择**只产建议、经 `self-heal-tiered` 回写 patch 版本后生效**。直接生效等于让仓库拥有第二条修改回放行为的路径，绕过 semver/diff/审计（违背蓝图 02 §7"修复必回写、diff 可审计"），且使回放行为依赖仓库可用性（违背 I-4/I-6）。
- **回放期是否实时查仓库取最新 rank**——否决。回放正常路径按包内静态 rank 执行：仓库故障不伤害 0 Token 回放，回放行为由版本化技能包唯一决定（确定性、可影子回放验证）。

### Quality Attributes

- **可测试性**：映射、先验、重排、计划构造均为纯函数，可离线单测；存储用内存 SQLite 测试；契约闭环（计划→应用→ComputeDiff→Validate）可自动化。
- **可复现性/确定性**：重排是统计快照的纯函数（无时间/随机依赖），快照本身可持久化供离线重放审计。
- **可靠性**：仓库整体是"可失去"组件——索引可重建、统计丢失仅使建议退化为初始梯度，回放路径零依赖保证核心价值（0 Token 回放）不受仓库故障影响。
- **性能**：统计馈入为回放后异步小事务；节点级查询走索引表（kind+value、skill_ref+node_id 两个查询面建索引）；映射为无 IO 纯计算。
- **安全（I-5）**：索引/统计只存定位表达式与计数；技能包入库时 skill-package 校验已拒绝含明文机密的包，索引来源即安全面。
- **可维护性**：映射表、别名表、先验常量、窗口参数集中单处定义；proto 枚举新增值时映射函数以显式穷举 + 未知值报错的方式暴露不一致。

### Complexity and Exceptions

- 新增两张表（LOCATOR_INDEX / LOCATOR_STATS）与一个存储接口属**当前真实复杂度**：节点级查询与命中统计是蓝图 03 §6 的明文要求，且 M2 self-heal 立即消费。控制方式：表结构最小面（索引 6 列、统计以定位器身份为键的窗口计数）；验证方式：迁移幂等测试 + 既有表结构不变断言 + 重建一致性测试；回滚方式：删除两表与 `internal/locator` 包，registry 数据零影响。
- 不新增第三方依赖、不新增跨进程协议、不新增后台常驻任务（重建与校验均为显式调用入口，自动触发留 M4 治理）。

## Decisions

- **D1：以 `skillpkg.LocatorKind` 为规范源，三方映射唯一入口收敛在 `internal/locator`。** skillpkg 是技能包（定位器真理源）的类型系统，六 kind 是三方中的超集且已被 diff/semver/校验消费。替代方案：以 proto `LocatorModality` 为规范源——否决，proto 无 text 且枚举面向传输而非知识沉淀；各 change 自带映射——否决，同义异名与 rank 语义分叉不可控。
- **D2：`text` kind 映射到 `LOCATOR_MODALITY_SEMANTIC` 并以 `value` 前缀 `text=` 编码。** `text` 的本质是"按可见文本语义匹配"，与 AX name 匹配同属语义通道，驱动可用 DOM/AX 文本检索低成本实现；前缀使逆映射无损且与 `ax`（value 形如 `role=...`）不混淆。替代方案：映射到 `VISUAL`——否决，会迫使驱动为纯文本匹配走截图+OCR 重通道（蓝图 12 §6 要求 OCR 按需局部化，不应被映射放大）；扩 proto 枚举加 `TEXT`——否决，`browsernode-contract` 为 M0 冻结面，M2 唯一显式预留的修改点（NetworkSignal 细化）归 `multimodal-sensing`，为一个可无损编码的 kind 修改冻结契约、并要求全部驱动同步实现，成本收益不成比例；无前缀由驱动侧启发式识别——否决，把规范决策下放到每个驱动，违背唯一翻译层且 `text` 与 `ax` 表达式无可靠区分特征。
- **D3：复用 registry 的 SQLite 数据库，locator 自有表 + 自有接口 + 独立迁移版本域，不扩 `Registry` 接口。** 理由与替代见 Options and Rationale「存储选址」。连接策略（同 DSN 独立连接配 busy_timeout，或构造注入共享 `*sql.DB`）为实现细节，接口不变，实现期择一并以并发测试验证。
- **D4：rank 自学习算法 = 滑动窗口命中率 + 先验伪计数混合：`rank' = (K·r0 + hits_w) / (K + attempts_w)`。** 其中 `r0` 为该 kind 的梯度先验，`hits_w`/`attempts_w` 为窗口 `N` 内命中/尝试计数，`K` 为先验伪计数。**确定性**：输入仅整数计数与常量，纯函数；**有界性**（可证明）：`0 ≤ hits_w ≤ attempts_w` 且 `r0 ∈ [0,1]` ⇒ 分子 `≤ K + attempts_w` = 分母 ⇒ 结果 ∈ [0,1]，无需截断兜底；**可复现**：统计快照即完整输入，可离线重放。窗口 `N` 使旧样本自然遗忘、对近期漂移敏感；`K` 抑制小样本抖动（首个 miss 不会把高韧性定位器打到谷底）。并列决胜：kind 梯度序 → `value` 字典序，保证全序确定。替代方案：EWMA 指数滑动平均——保留（同样确定/有界），但窗口计数对"最近 N 次"语义更可解释、审计更直观，实现期若窗口存储成本超预期可切换；Beta 后验/UCB——否决，引入超出需求的统计机器且收益不明确。
- **D5：索引是派生数据、统计是运行事实，分离存储。** 索引可由 `RebuildIndex` 从注册表文档全量重建（损坏/漂移即重建，一致性校验以文档为准）；统计以定位器身份为键、不引用索引行，重建不触统计。替代方案：索引与统计合表——否决，重建索引会连带清统计，把不可再生的运行事实与可再生的派生数据绑死。
- **D6：只构造 `PromotionPlan`/`ReplacementPlan`，不执行回写。** 版本序列的写入者必须唯一（`self-heal-tiered` 经 `registry.RegisterVersion`）：若本包也直写，两个写入者会竞争同一 semver 序列、`heal_history` 归属与审计源（双写冲突）。计划以 `skillpkg.Diff` 兼容语义表达，使"计划 → 应用 → ComputeDiff 一致 → bump=patch → Validate 通过"成为可契约测试的闭环。替代方案：locator 直接写 registry——否决，理由如上；计划用自由格式描述——否决，无法与 diff/审计对账。
- **D7：回放正常路径对仓库零依赖，统计异步馈入。** `internal/interpreter` 与 `internal/locator` 无 import 边（静态校验守护）；统计由编排方在回放结束后从 RunContext 命中记录提取、fire-and-forget 馈入，失败丢弃。替代方案：回放期实时查仓库——否决，引入运行时依赖与非确定性，仓库故障将伤害 0 Token 回放（违背 I-4/I-6）。

## Risks / Trade-offs

- [滑动窗口参数（N/K）标定不当导致重排建议抖动或迟钝] -> 参数集中常量定义并用保守默认值；重排仅是建议、生效必经 self-heal 回写门禁；M4 治理再做配置化与标定。
- [同库双连接的 SQLite 锁竞争（registry 写版本 vs locator 写统计）] -> busy_timeout + 统计写为最小事务；统计失败降级丢弃不重试阻塞；实现期并发测试覆盖。
- [索引与真理源漂移（调用方注册新版本后未调 `IndexVersion`）] -> 提供一致性校验与 `RebuildIndex` 显式入口；spec 固定"以技能包文档为准"；自动触发（注册后钩子/定时校验）留 M4 治理。
- [映射层被绕过（其他 change 私写 kind↔modality 字面量映射）] -> spec 明文 MUST 经本层；映射测试向量导出供 `multimodal-sensing`/`self-heal-tiered` 契约测试复用；代码评审关注 `internal/locator` 之外出现 `LocatorModality` 字面量映射。
- [统计被污染（自愈期对同一定位器反复底层重试导致计数偏斜）] -> `RecordHit`/`RecordMiss` 的上报语义在 spec 固定为步级结果而非底层重试次数；at-least-once 馈入的少量计数偏差只影响建议强度，不影响回放正确性（建议经回写门禁生效）。
- [`text=` 前缀与用户定位表达式冲突（ax value 恰以 `text=` 开头）] -> `ax` 规范表达式形如 `role=...`（蓝图 07 §4 示例），映射层对正向映射的 `ax` value 做前缀冲突检测并报错，杜绝歧义进入 proto 边界。

## Migration Plan

- 部署：随 `praxisd` 二进制包含 `internal/locator/`；首次启动（或显式初始化）执行 locator 自有迁移脚本，在既有 registry SQLite 库上新增 LOCATOR_INDEX / LOCATOR_STATS 两表（幂等/版本化，不触碰既有表）；存量技能经 `RebuildIndex` 一次性建立索引。
- 回滚：删除两张 locator 表与 `internal/locator` 包。SKILL / SKILL_VERSION / SITE_MEMORY 数据零影响；索引是派生数据无损失；统计丢失可接受（重排建议退化为初始梯度先验）；下游 `self-heal-tiered` 在本包缺席时按 I-6 语义降级（L1 用包内静态束，无归一化/回沉计划能力）。

## Open Questions

- 窗口大小 `N` 与先验伪计数 `K` 的默认值标定（实现期以保守常量冻结，如 N=20、K=5；M4 治理做配置化与数据驱动标定），不阻塞本变更。
- `extract` 字段级 `LocatorRef` 与 `loop.over` 是否纳入索引：M2 先只索引交互节点 `target_locators`（自愈主战场），字段级按 M4 批量/治理需求再扩展。
- 跨技能同 `(kind, value)` 定位器的统计聚合（站点级先验）是否反哺初始 rank：留 M4+，需先有足够运行数据评估收益。
- 统计馈入的去重键（run_id 维度的幂等）依赖 M4 RUN 模型定型；M2 接受 at-least-once 的轻微计数偏差。
