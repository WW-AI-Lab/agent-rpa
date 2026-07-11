## 1. 规范模型与三方映射（纯逻辑）

- [x] 1.1 建 `internal/locator/` 包骨架：规范模型（复用 `skillpkg.LocatorKind`/`Locator`，不另造平行类型）、韧性梯度先验常量表（`ax ≥ attr > css/xpath > visual/text`，∈ [0,1]，单处定义）、映射结构化错误类型；上下文输入：design D1/D4、spec「韧性初始梯度先验」；完成标准：`go build ./internal/locator/...` 通过，先验梯度不等式单测通过。
- [x] 1.2 实现 skillpkg ↔ proto `LocatorModality` 双向映射：五 kind 直映 + `text` 的 `text=` value 前缀规则 + rank↔confidence 等值传递（越界截断/NaN 拒绝）+ 束序保持（rank 降序 → `candidates[0]` 韧性最高）+ `LOCATOR_MODALITY_UNSPECIFIED`/越界枚举拒绝 + `ax` value 的 `text=` 前缀冲突检测；上下文输入：spec「定位器统一模型与三方映射」「text 种类的 proto 映射」「非法与未知取值处理」、design D2；完成标准：六 kind 往返无损单测 + text/ax 区分单测 + 非法值单测通过。可由 sub-agent 独立完成。
- [x] 1.3 实现 cognition `Locator.strategy` 归一化：规范取值集合（六 kind）、别名表（`aria/semantic → ax`、`data-testid/testid → attr`）、大小写与首尾空白不敏感、confidence 缺省取梯度先验、未知 strategy 剔除并结构化报告（含原始值与位置）、全束非法返回错误；上下文输入：spec「cognition strategy 规范取值集合与别名归一」「非法与未知取值处理」；完成标准：对应 scenario 单测通过。可由 sub-agent 独立完成。

## 2. 韧性排序与命中率自学习（纯逻辑，依赖 1.1）

- [x] 2.1 实现统计模型纯类型：定位器身份（`skill_ref + node_id + kind + value`）、滑动窗口命中/尝试计数快照与窗口滚动语义（超容量淘汰最旧样本）；上下文输入：design D4/D5、spec「命中率统计接收」；完成标准：窗口淘汰单测通过。
- [x] 2.2 实现 rank 计算纯函数 `rank' = (K·r0 + hits_w) / (K + attempts_w)`（N/K 以保守常量冻结，design Open Questions）；完成标准：确定性（同输入两次输出逐字段一致）与有界性（边界用例 `hits=0`、`hits=attempts`、`attempts=0` 全部 ∈ [0,1]，无截断兜底触发）单测通过。可由 sub-agent 独立完成。
- [x] 2.3 实现 `Rerank` 重排建议：对束内各定位器算新 rank、产出全序（并列按 kind 梯度序 → value 字典序决胜）、无统计样本者保持现有 rank、不修改输入束与任何存储；对应 spec「命中率自学习确定性重排」；完成标准：提升/确定性/无统计保持/不直接生效 四个 scenario 单测通过。可由 sub-agent 独立完成。

## 3. 仓库索引与统计存储（依赖 1.1；registry 为 M0 已实现，无实施 gate）

- [x] 3.1 定义 `internal/locator` 存储 Go 接口（`IndexVersion` / 按 kind+value 查使用方 / 按 skill_ref+node_id 列定位器与统计 / `RecordHit` / `RecordMiss` / `RebuildIndex` / 一致性校验 / `Close`）与 SQLite 迁移脚本：在 registry 同一数据库新增 LOCATOR_INDEX（skill_ref/version/node_id/kind/value/rank，双查询面建索引）与 LOCATOR_STATS（定位器身份 → 窗口命中/尝试计数）两表，独立迁移版本域，幂等可重复执行；上下文输入：design D3/D5、spec「定位器派生索引与节点级查询」；完成标准：空库与既有 registry 数据库上迁移均通过，SKILL / SKILL_VERSION / SITE_MEMORY 表结构与数据不变（结构 diff 断言）。
- [x] 3.2 实现 `IndexVersion` 与节点级查询：从 registry 读取版本文档解析交互节点 `target_locators` 入索引；按 `(kind, value)` 查 `(skill_ref, version, node_id)`、按 `(skill_ref, node_id)` 列定位器与统计（无统计计数为零）；完成标准：spec 对应三个 scenario 在内存 SQLite 单测通过。依赖 3.1，可由 sub-agent 独立完成。
- [x] 3.3 实现 `RecordHit` / `RecordMiss` 持久化：步级上报语义（接口注释固定）、最小事务写入、存储不可用时降级返回可忽略结果（不 panic、不阻塞、不影响调用方）；完成标准：累积/窗口滚动/不可用降级 三个 scenario 单测通过。依赖 3.1，可由 sub-agent 独立完成。
- [x] 3.4 实现 `RebuildIndex` 与一致性校验：从 `registry.ListVersions` 全量文档重建索引、重建不触统计表、校验发现索引与文档漂移时以文档为准；对应 spec「技能包真理源与索引可重建」；完成标准：删索引重建一致 + 统计保留 + 漂移以文档为准 三个 scenario 单测通过。依赖 3.1/3.2。

## 4. 回沉与变更计划构造（纯逻辑，依赖 1.x/2.x）

- [x] 4.1 实现 `PromotionPlan` 构造：把命中/验证过的定位器确定性提升为节点内最高优先级（重排函数保证 [0,1] 有界、全序无并列），产出 `skillpkg.LocatorChange`（`rank_changed`）语义的节点级变更描述与计划应用函数；上下文输入：design D6、spec「回沉与变更计划构造」；完成标准：应用计划后 `skillpkg.ComputeDiff` 的 `LocatorChanges` 与计划一致且 `RequiredBump == patch` 单测通过。
- [x] 4.2 实现 `ReplacementPlan` 构造：归一化新定位器加入/替换失效者（新增无可信 confidence 时 rank 取梯度先验）、构造期校验应用产物（交互节点 ≥2 种不同 kind、rank ∈ [0,1]、同 kind+value 不重复、`skillpkg.Validate` 通过），违反约束拒绝构造并返回结构化错误；本包不调用 `RegisterVersion`/状态迁移/`heal_history`；完成标准：added/removed 与 diff 一致 + bump=patch + 违反 ≥2 kind 拒绝 + 构造后 registry 无新版本 四个 scenario 单测通过。依赖 4.1 的应用函数，可与 4.1 同 owner 顺序完成。

## 5. Parallelization Plan

- [x] 5.1 主 agent 顺序完成 1.1（包骨架、先验常量、错误类型是全部切片的共享契约），作为并发 gate；不并发。实施注：gate 扩为 1.1+2.1——滑动窗口类型（stats.go）是重排切片 B 与存储切片 C 的共享契约，由主 agent 一并冻结；crystallizer 的梯度常量已切换为复用本包 `PriorRank`（消除双份定义，spec MUST）。
- [x] 5.2 gate 通过后并发派发三个独立切片：sub-agent A = 1.2 + 1.3（三方映射与归一化）、sub-agent B = 第 2 节（统计模型与重排）、sub-agent C = 第 3 节（存储与索引，内部按 3.1→3.2/3.3→3.4 顺序）；共享上下文文件：proposal.md、design.md、specs/locator-repository/spec.md；允许编辑范围各自限定到对应实现与测试文件，禁止改 1.1 冻结的常量与错误类型（需改先回主 agent 决策）；预期产出：实现 + 对应 scenario 单测；主 agent 汇总方式：合并后统一 `go build` + 全量单测，冲突由主 agent 解决。
- [x] 5.3 第 4 节（计划构造）依赖映射（A）与重排（B）语义，由主 agent 在 A/B 合并后顺序完成（或派发单一 sub-agent），不与 A/B 并发。实施注：计划构造只消费 1.1 冻结的先验/错误契约与 skillpkg 公开 API，与 A/B 无文件交集，主 agent 在派发后并行完成，A/B 合并时统一回归。
- [x] 5.4 跨 change 实施 gate（如实标注）：本 change 主体（映射/重排/存储/计划均基于 M0 已实现的 skillpkg 与 registry）**无 M1 实施依赖，可立即动工**；仅第 6.2 的"无仓库回放可跑"运行时守护测试 gate 在 M1 `replay-interpreter-zero-token` 实现落地之后（当前 `internal/interpreter` 为占位），落地前先以 6.1 静态校验守护；`self-heal-tiered` / `multimodal-sensing` 的消费接线在各自 change 内进行，本 change 只需保证映射测试向量（6.3）与计划契约（6.6）就绪。
- [x] 5.5 测试矩阵起草（映射往返向量、重排边界用例、迁移幂等用例枚举）可由 sub-agent 先行完成，主 agent 审核后纳入各切片。实施注：矩阵由主 agent 起草并直接嵌入各切片的派发说明（映射往返向量含 rank {0,1} 边界与 cognition 缺省语义、重排边界统计用例、迁移幂等/结构不变/回滚用例），随切片实现落地。

## 6. Architecture Verification

- [x] 6.1 不变量 I-4/I-6 静态校验：lint/static check 断言 `internal/interpreter/**` 不 import `internal/locator`，且 `internal/locator/**` 不 import `internal/cognition`（本包 0 Token、只处理数据类型）；对应 design D7；可由 sub-agent 并发实现。
- [x] 6.2 不变量 I-4/I-6 运行时守护测试（gate：M1 `replay-interpreter` 实现落地后）：locator 表不存在/数据库不可用时确定性回放照常完成且 `token_cost == 0`；统计馈入失败不改变回放产出；对应 spec「回放正常路径零依赖」。实施注（2026-07-11）：gate 在实施期间解锁（`replay-interpreter-zero-token` 已实现归档），`test/invariants/locator_replay_independence_test.go` 落地三个 scenario——无 locator 表回放 0 Token、统计馈入失败（存储关闭）不改变回放产出、未回写的 Rerank 建议不影响回放（回放首个尝试仍是包内静态最高 rank 的 ax，registry 无新版本）。
- [x] 6.3 映射往返无损 contract 测试：六 kind × 边界 rank {0, 1} 的 skillpkg → proto → skillpkg 与 skillpkg → cognition → skillpkg 往返逐字段还原、别名归一与非法值处理全覆盖；测试向量以可导出形式沉淀，供 `multimodal-sensing` / `self-heal-tiered` 契约测试复用（唯一翻译层的语义单源）；可由 sub-agent 并发实现。
- [x] 6.4 索引可重建测试：注册多技能多版本 → 清空索引表 → `RebuildIndex` → 索引与文档全量一致且统计未清；漂移注入（篡改索引行 rank）后校验判定漂移、重建以文档为准；对应 design D5。
- [x] 6.5 重排确定性测试：固定统计快照多次 `Rerank` 输出逐字段一致；输出 rank 全部 ∈ [0,1]（含边界统计用例）；并列决胜稳定（kind 梯度序 → value 字典序）；对应 design D4。
- [x] 6.6 计划-Diff 兼容 contract 测试：`PromotionPlan` / `ReplacementPlan` 应用后 `ComputeDiff` 与计划描述一致、`RequiredBump == patch`、产物过 `skillpkg.Validate`；构造过程零回写（registry 版本数与状态不变）；对应 design D6。
- [x] 6.7 迁移兼容与回滚验证：在含存量 registry 数据的库上执行 locator 迁移（既有表结构与数据不变断言）；回滚验证——删除 LOCATOR_INDEX / LOCATOR_STATS 两表与 `internal/locator` 包后，registry 全部功能与数据不受影响（对应 design Migration Plan）。
