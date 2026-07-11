# locator-repository Specification

## Purpose
TBD - created by archiving change locator-repository. Update Purpose after archive.
## Requirements
### Requirement: 定位器统一模型与三方映射（唯一翻译层）

`locator-repository` SHALL 以 `skillpkg.LocatorKind`（`ax | css | xpath | attr | visual | text`）为定位器种类的规范源，并提供与 proto `LocatorModality`（`browsernode.proto`）及 cognition `Locator.strategy`（`cognition.proto`）的双向映射。skillpkg ↔ proto 的种类映射 MUST 为：`ax ↔ LOCATOR_MODALITY_SEMANTIC`、`attr ↔ LOCATOR_MODALITY_ATTRIBUTE`、`css ↔ LOCATOR_MODALITY_CSS`、`xpath ↔ LOCATOR_MODALITY_XPATH`、`visual ↔ LOCATOR_MODALITY_VISUAL`（`text` 见下一 requirement）。`rank` 与 `confidence` MUST 双向等值传递：skillpkg → proto 时 `confidence = rank`；proto → skillpkg 时 `rank = confidence` 截断至 [0,1]。定位器束映射 MUST 保持有序语义：按 `rank` 降序的 `target_locators` 映射为 `LocatorBundle` 后 `candidates[0]` 韧性最高。本映射 MUST 是 M2 各组件唯一的定位器翻译入口：`multimodal-sensing` 与 `self-heal-tiered` MUST 经本 capability 转换，MUST NOT 私自定义映射表。`scope` 是回放期相对容器绑定语义，MUST 在进入映射前由调用方消解，映射层不承载（蓝图 03 §6 / 12 §3）。

#### Scenario: skillpkg 定位器映射为 proto Locator

- **WHEN** 将 `{kind: "ax", value: "role=button,name~=搜索", rank: 0.9}` 映射为 proto `Locator`
- **THEN** 产出 `modality = LOCATOR_MODALITY_SEMANTIC`、`value` 不变、`confidence = 0.9`

#### Scenario: 映射往返无损

- **WHEN** 对全部六种 `kind` 的合法定位器执行 skillpkg → proto → skillpkg 往返映射
- **THEN** 每个定位器的 `(kind, value, rank)` 三元组逐字段还原，无信息丢失

#### Scenario: 定位器束映射保持韧性排序

- **WHEN** 将某节点按 `rank` 降序排列的 `target_locators` 映射为 `LocatorBundle`
- **THEN** `candidates` 顺序与 `rank` 降序一致，`candidates[0]` 是韧性最高的候选

### Requirement: text 种类的 proto 映射

`text` 定位器映射到 proto 时 SHALL 使用 `LOCATOR_MODALITY_SEMANTIC` 并在 `value` 前添加规范前缀 `text=`；逆映射时 `LOCATOR_MODALITY_SEMANTIC` 且 `value` 携带 `text=` 前缀 MUST 还原为 `kind = text` 并剥离前缀，无该前缀的 `SEMANTIC` MUST 还原为 `kind = ax`。前缀规则 MUST 保证 `text` 与 `ax` 表达式不混淆、往返无损。本 capability MUST NOT 为此扩展 proto 枚举或修改 `browsernode-contract`（取舍论证见 design D2）。

#### Scenario: text 定位器正映射带前缀

- **WHEN** 将 `{kind: "text", value: "搜索", rank: 0.3}` 映射为 proto `Locator`
- **THEN** 产出 `modality = LOCATOR_MODALITY_SEMANTIC`、`value = "text=搜索"`、`confidence = 0.3`

#### Scenario: text 定位器逆映射恢复

- **WHEN** 对 `modality = LOCATOR_MODALITY_SEMANTIC`、`value = "text=搜索"` 的 proto `Locator` 执行逆映射
- **THEN** 还原为 `kind = text`、`value = "搜索"`，不误判为 `ax`

#### Scenario: ax 逆映射不受前缀规则影响

- **WHEN** 对 `modality = LOCATOR_MODALITY_SEMANTIC`、`value = "role=button,name~=搜索"`（无 `text=` 前缀）的 proto `Locator` 执行逆映射
- **THEN** 还原为 `kind = ax` 且 `value` 不变

### Requirement: cognition strategy 规范取值集合与别名归一

本 capability SHALL 定义 cognition `Locator.strategy` 的规范取值集合为 `LocatorKind` 的六个值：`ax | css | xpath | attr | visual | text`（兑现 `cognition.proto` 注释"由 locator capability 定义细化"的委托）。归一化 MUST 忽略大小写与首尾空白，并 SHALL 至少支持别名归一：`aria → ax`、`semantic → ax`、`data-testid → attr`、`testid → attr`。skillpkg → cognition 方向 MUST 输出规范值本身作为 `strategy`，`confidence = rank`。cognition → skillpkg 方向 MUST 确定性赋 `rank`：`confidence ∈ (0, 1]` 时 `rank = confidence`；`confidence` 缺省（未设或为 0）时 `rank` 取该 kind 的韧性梯度先验。

#### Scenario: aria 别名归一为 ax

- **WHEN** 归一化 cognition 返回的 `{strategy: "ARIA", value: "role=button,name~=提交", confidence: 0.8}`
- **THEN** 产出 `{kind: "ax", value: "role=button,name~=提交", rank: 0.8}`

#### Scenario: 规范值往返无损

- **WHEN** 对全部六种 `kind` 的合法定位器执行 skillpkg → cognition → skillpkg 往返映射
- **THEN** 每个定位器的 `(kind, value, rank)` 三元组逐字段还原

#### Scenario: confidence 缺省时 rank 取梯度先验

- **WHEN** 归一化 `{strategy: "attr", value: "[data-testid=submit]"}` 且 `confidence` 未设置
- **THEN** 产出的 `rank` 等于 `attr` 的韧性梯度先验值

### Requirement: 非法与未知取值处理

映射 MUST 对非法输入返回结构化错误而非静默丢弃或猜测：cognition `strategy` 不在规范集合且不在别名表时，该候选 MUST 被剔除并记入结构化报告（含原始 `strategy` 值与候选位置）；一束候选归一化后为空时 MUST 返回错误；proto `LOCATOR_MODALITY_UNSPECIFIED` 或越界枚举值 MUST 被拒绝；`confidence` 为 NaN 或负值时该候选 MUST 被拒绝并报告，大于 1 时截断为 1。

#### Scenario: 未知 strategy 剔除并结构化报告

- **WHEN** 归一化一束含 `{strategy: "vision-llm", ...}` 与 `{strategy: "css", ...}` 的 cognition 候选
- **THEN** `css` 候选正常归一，`vision-llm` 候选被剔除且报告中含其原始值与位置，调用方可审计

#### Scenario: 全部候选非法时返回错误

- **WHEN** 一束 cognition 候选的 `strategy` 全部不可归一
- **THEN** 映射返回结构化错误而非空束，不得让调用方误以为归一成功

#### Scenario: UNSPECIFIED 模态被拒绝

- **WHEN** 对 `modality = LOCATOR_MODALITY_UNSPECIFIED` 的 proto `Locator` 执行逆映射
- **THEN** 映射返回结构化错误，指明非法模态值

### Requirement: 韧性初始梯度先验

本 capability SHALL 提供按 `kind` 的初始 `rank` 先验常量，满足韧性梯度 `ax ≥ attr > css/xpath > visual/text`（与 `crystallizer` 的"按韧性梯度初始化 rank"约定一致，蓝图 03 §6 / 07 §4）。先验值 MUST ∈ [0,1] 且集中于单处常量定义，供结晶初始化、cognition 归一缺省与 `ReplacementPlan` 新增定位器复用；其他组件 MUST NOT 另行定义梯度常量。

#### Scenario: 先验满足韧性梯度不等式

- **WHEN** 读取六种 `kind` 的初始梯度先验
- **THEN** 满足 `prior(ax) ≥ prior(attr) > prior(css) = prior(xpath) > prior(visual)` 且 `prior(visual)` 与 `prior(text)` 同为兜底档，全部 ∈ [0,1]

#### Scenario: 新增定位器按先验赋 rank

- **WHEN** `ReplacementPlan` 为某节点新增一个无可信 `confidence` 来源的 `attr` 定位器
- **THEN** 该定位器的初始 `rank` 取 `attr` 的梯度先验值

### Requirement: 命中率统计接收（RecordHit / RecordMiss）

本 capability SHALL 提供 `RecordHit` / `RecordMiss` 接口，按定位器身份（`skill_ref` + `node_id` + `kind` + `value`）累积滑动窗口内的命中/尝试计数（蓝图 03 §6"回放命中率反馈"）。上报语义 MUST 为步级结果（一次回放/自愈中该定位器在该步命中与否），而非底层重试次数。统计馈入 MUST 为异步非阻塞语义：仓库不可用或写入失败 MUST NOT 影响调用方（回放/自愈）的执行结果与返回值（守 I-4/I-6）。统计是运行事实，MUST 与派生索引分离存储——索引重建 MUST NOT 清除统计。

#### Scenario: 命中反馈被累积

- **WHEN** 对定位器身份 `(search@ecom-x, n2, ax, "role=combobox,name~=搜索")` 连续调用 `RecordHit` 三次
- **THEN** 该身份的窗口内命中计数与尝试计数各增加 3

#### Scenario: 仓库不可用时馈入失败不影响调用方

- **WHEN** 统计存储不可用（如数据库文件被移除）时调用方在回放后馈入命中统计
- **THEN** 馈入返回可忽略的降级结果，调用方的回放产出与状态不受任何影响

#### Scenario: 滑动窗口淘汰旧样本

- **WHEN** 某定位器身份累计的尝试样本数超过窗口容量
- **THEN** 最旧样本被淘汰，命中率仅由窗口内样本计算

### Requirement: 命中率自学习确定性重排（Rerank）

本 capability SHALL 提供 `Rerank`：输入某节点的定位器束与其统计快照，输出 `rank` 重排建议。重排算法 MUST 确定性（同一输入必产出同一输出，不依赖时间、随机数或迭代序）、有界（输出全部 `rank ∈ [0,1]`）、可复现（给定统计快照即可离线重放验证）。重排 MUST 产出全序：`rank` 并列时按 kind 梯度序、再按 `value` 字典序决胜。无统计样本的定位器 MUST 保持技能包内现有 `rank` 不变（无证据不重排）。重排产出是建议，MUST NOT 直接修改技能包或注册表——生效仅经 `self-heal-tiered` 回写 patch 版本（蓝图 02 §5 回写策略、03 §6 韧性排序自学习）。

#### Scenario: 高命中定位器获得提升建议

- **WHEN** 某节点 `css` 定位器窗口内 10 次尝试全 miss、`attr` 定位器 10 次尝试全命中，执行 `Rerank`
- **THEN** 建议中 `attr` 的 `rank` 高于 `css`，且两者均 ∈ [0,1]

#### Scenario: 重排确定性可复现

- **WHEN** 对同一定位器束与同一统计快照连续执行两次 `Rerank`
- **THEN** 两次输出的 `rank` 序列逐字段一致

#### Scenario: 无统计时保持现有 rank

- **WHEN** 对一个所有定位器均无统计样本的节点执行 `Rerank`
- **THEN** 建议与技能包内现有 `rank` 完全一致，不产生变更

#### Scenario: 重排建议不直接生效

- **WHEN** `Rerank` 产出一份提升 `attr` 的重排建议
- **THEN** 注册表中该技能不产生新版本，技能包文档不被修改；后续回放仍按包内静态 `rank` 执行

### Requirement: 定位器派生索引与节点级查询

本 capability SHALL 在复用 `skill-registry` 的同一 SQLite 数据库中维护定位器索引表：来源为注册表中技能包文档的交互节点 `target_locators`，索引行含 `skill_ref`、`version`、`node_id`、`kind`、`value`、`rank`。SHALL 提供 `IndexVersion(skill_ref, version)` 入口把指定版本文档纳入索引。SHALL 支持节点级查询：按 `(kind, value)` 检索使用该定位器的全部 `(skill_ref, version, node_id)`；按 `(skill_ref, node_id)` 列出定位器及其命中统计。索引与统计表 MUST 经 `internal/locator` 自有 Go 接口与版本化迁移脚本管理，MUST NOT 修改 SKILL / SKILL_VERSION / SITE_MEMORY 表结构或 `Registry` 接口。

#### Scenario: 按 kind/value 检索使用方

- **WHEN** 两个技能的节点都使用 `{kind: "css", value: "button[type=submit]"}` 且均已入索引，按该 `(kind, value)` 查询
- **THEN** 返回两条记录，各含 `skill_ref`、`version`、`node_id`

#### Scenario: 版本入索引后节点级可见

- **WHEN** 对注册表中新写入的版本调用 `IndexVersion` 后按 `(skill_ref, node_id)` 查询
- **THEN** 返回该节点全部 `target_locators` 的 kind/value/rank 与对应统计（无统计时计数为零）

#### Scenario: 不触碰既有注册表结构

- **WHEN** 在已有 registry 数据的库上执行 locator 迁移脚本
- **THEN** 仅新增 locator 自有表；SKILL / SKILL_VERSION / SITE_MEMORY 表结构与数据不变，迁移可重复执行（幂等或版本跳过）

### Requirement: 技能包真理源与索引可重建

技能包 JSON（经 `skill-registry` 持久化的版本文档）MUST 保持定位器唯一真理源；索引 MUST 是派生数据。本 capability SHALL 提供 `RebuildIndex`：从注册表全部版本文档全量重建索引，重建后索引内容与文档中的 `target_locators` 一致；重建 MUST NOT 清除统计表。索引损坏、缺失或与真理源漂移时 SHALL 以重建恢复，且索引不可用期间 MUST NOT 影响回放（回放不依赖索引，见"回放正常路径零依赖"）。索引与技能包文档不一致时 MUST 以技能包文档为准。

#### Scenario: 索引删除后全量重建一致

- **WHEN** 删除索引表全部行后执行 `RebuildIndex`
- **THEN** 索引内容与注册表中全部版本文档的 `target_locators` 逐行一致

#### Scenario: 重建保留统计

- **WHEN** 某定位器身份已有窗口统计，执行 `RebuildIndex`
- **THEN** 该身份的命中/尝试计数在重建后原样保留

#### Scenario: 漂移时以技能包为准

- **WHEN** 索引中某行的 `rank` 与注册表文档中同一定位器的 `rank` 不一致
- **THEN** 一致性校验判定索引漂移，重建后索引取文档中的值

### Requirement: 回沉与变更计划构造（PromotionPlan / ReplacementPlan）

本 capability SHALL 把自愈/融合产出的定位器信息构造为变更计划：`PromotionPlan`（rank 重排——把命中/验证过的定位器提升为节点内最高优先级，对应蓝图 02 §5"L1 成功把命中定位器提前"）与 `ReplacementPlan`（替换/新增——把 L2 等产出的归一化新定位器加入束或替换失效者，对应蓝图 12 §3 回沉）。计划 MUST 产出与 `skillpkg.Diff` 兼容的节点级变更描述（`NodeModification` / `LocatorChange` 语义）：把计划应用到源版本后，`skillpkg.ComputeDiff` 计算出的定位器变化 MUST 与计划描述一致，且 `skillpkg.RequiredBump` 为 `patch`（定位器重排/替换 = patch）。计划应用产物 MUST 仍满足 `skill-package` 校验（交互节点 ≥2 种不同 kind、`rank ∈ [0,1]`、同 kind 同 value 不重复）——构造时即校验，无法满足时 MUST 拒绝构造并返回结构化错误。本 capability MUST NOT 执行回写：不调用 `RegisterVersion`、不做状态迁移、不写 `heal_history`——版本编排归 `self-heal-tiered`（经 `skill-registry`）。

#### Scenario: PromotionPlan 与 ComputeDiff 一致

- **WHEN** 为节点 n2 构造把命中的 `attr` 定位器提升为最高优先级的 `PromotionPlan`，并把计划应用到源版本
- **THEN** `skillpkg.ComputeDiff` 产出的该节点 `LocatorChanges` 与计划描述一致（仅 `rank_changed`），且 `RequiredBump` 为 `patch`

#### Scenario: ReplacementPlan 新增定位器且 bump 为 patch

- **WHEN** 为节点 n3 构造新增一个归一化后 `ax` 定位器、移除一个失效 `css` 定位器的 `ReplacementPlan`，并把计划应用到源版本
- **THEN** `ComputeDiff` 产出 `added` 与 `removed` 各一条且与计划一致，`RequiredBump` 为 `patch`，产物通过 `skill-package` 校验

#### Scenario: 破坏 ≥2 kind 约束的计划被拒绝

- **WHEN** 请求构造一个移除后仅剩单一 kind 定位器的 `ReplacementPlan`
- **THEN** 构造被拒绝并返回结构化错误，指明违反交互节点 ≥2 种不同 kind 约束

#### Scenario: 构造计划不产生回写

- **WHEN** 构造任意 `PromotionPlan` 或 `ReplacementPlan` 完成
- **THEN** 注册表中不产生新版本、无状态迁移、无 `heal_history` 条目

### Requirement: 回放正常路径零依赖（I-4 / I-6）

回放解释器的正常路径 MUST 按技能包内静态 `rank` 执行定位尝试，MUST NOT 依赖 locator-repository：`internal/interpreter` MUST NOT import `internal/locator`；仓库不存在或不可用时确定性回放 MUST 照常完成且 `token_cost == 0`（守 I-4/I-6）。命中率统计 SHALL 由编排方在回放完成后从回放结果（RunContext 的命中定位器记录）提取并异步馈入，不在回放路径内调用。重排建议 MUST 仅在经 `self-heal-tiered` 回写固化为新 patch 版本后才影响后续回放。

#### Scenario: 无仓库时回放照常 0 Token

- **WHEN** locator 仓库表不存在（或数据库不可用）时对一个 published 技能执行确定性回放
- **THEN** 回放按技能包内静态 `rank` 完成，产出正常且 `token_cost == 0`

#### Scenario: 解释器与仓库静态隔离

- **WHEN** 静态检查 `internal/interpreter/**` 的 import 关系
- **THEN** 不存在对 `internal/locator` 的 import 边

#### Scenario: 未回写的重排不影响回放

- **WHEN** 仓库中已存在某节点的重排建议（`attr` 应高于 `ax`）但未经回写产生新版本，再次回放该技能
- **THEN** 回放仍按技能包内静态 `rank`（`ax` 优先）尝试定位，不消费仓库建议

