# Proposal: locator-repository

## Why

M2 里程碑（蓝图 SC7 自愈闭环 + SC11 复杂页面）需要三个组件协同：多模态采集（`multimodal-sensing`）、分级自愈编排（`self-heal-tiered`）与一个共享的定位器底座。当前三方契约对定位器各说各话：`pkg/skillpkg` 用 `LocatorKind`（`ax/css/xpath/attr/visual/text`），`api/proto/browsernode.proto` 用 `LocatorModality`（`SEMANTIC/ATTRIBUTE/CSS/XPATH/VISUAL`，无 text），`api/proto/cognition.proto` 的 `Locator.strategy` 是自由字符串且注释明言"由 locator capability 定义细化"——这一契约承诺至今无人兑现。若无统一翻译层，M2 另两个 change 只能各自私写映射，同义异名（`aria`/`semantic`/`ax`）会在自愈回沉时产生重复定位器与不可比的 rank。同时，蓝图 03 §6 要求的"回放命中率反馈 → 动态重排（自学习）"与蓝图 12 §3 的"融合成果回沉定位器仓库、回放期 0 Token 复用"没有归属组件：哪种定位器命中、哪种在漂移后仍有效，这些运行事实无处沉淀，定位失败只能反复付出高成本自愈/重探索的 Token——定位器仓库正是"减少因定位失败而触发的高成本重探索"的经济性组件（蓝图 03 §6）。

本组件机器强制两条不变量的关键半边：**I-4/I-6**——回放正常路径按技能包内静态 rank 执行，MUST NOT 依赖本仓库（无仓库、无 Agent 时 0 Token 回放照跑）；仓库只在回放之后异步接收统计、在自愈时被查询，重排建议必须经回写固化为 patch 版本后才影响后续回放，"自学习"不把不确定性引入确定性回放路径。同时技能包 JSON 保持定位器唯一真理源（`skill-package-schema` 的 design.md 预留的演进点），仓库是可全量重建的派生索引——索引损坏不损失任何契约数据。

## What Changes

- **新增定位器统一模型与三方映射**（`internal/locator/`）：以 `skillpkg.LocatorKind` 为规范源，冻结 ↔ proto `LocatorModality` 与 ↔ cognition `Locator.strategy`（定义规范取值集合 + 别名归一如 `aria → ax`，兑现 cognition.proto 注释的委托）的双向映射与非法值处理。这是 M2 三个 change 共享的唯一翻译层：`multimodal-sensing` 与 `self-heal-tiered` MUST 经本层转换，不得私写映射。
- **新增韧性排序初始梯度与命中率自学习**（`internal/locator/`）：初始梯度 `ax ≥ attr > css/xpath > visual/text`（与 crystallizer 一致，蓝图 03 §6 / 07 §4）；`RecordHit`/`RecordMiss` 接收回放/自愈命中反馈，`Rerank` 产出确定性、有界 [0,1]、可复现的 rank 重排建议——建议不直接生效，经 `self-heal-tiered` 回写 patch 版本后才影响后续回放。
- **新增仓库索引与统计存储**（`internal/locator/`）：复用 `internal/registry` 的 SQLite 数据库新增定位器索引表与命中统计表（技能包 JSON 仍是定位器真理源，索引可从注册表全量重建）；支持节点级查询（按 kind/value 检索哪些技能/节点使用某定位器）。
- **新增回沉与变更计划构造**（`internal/locator/`）：把自愈/融合产出的新定位器束构造为 `PromotionPlan`（rank 重排）/ `ReplacementPlan`（替换/新增），产出与 `skillpkg.Diff` 兼容的节点级变更描述——只构造计划不执行回写，回写升版编排归 `self-heal-tiered`（经 skill-registry）。
- 不含：自愈 L1/L2/L3 分级编排（属 M2 `self-heal-tiered`）；多模态采集与融合重定位原语（属 M2 `multimodal-sensing`）；技能包版本写入与状态迁移（属 `self-heal-tiered` 经 `skill-registry`）；统计治理与参数可配置化（M4）；定位器查询 MCP 工具（M5）。
- 无破坏性变更（全新能力；不改任何 proto、不触碰既有存储表与 `Registry` 接口）。

## Capabilities

### New Capabilities

- `locator-repository`: 定位器仓库——定位器统一模型（以 `skillpkg.LocatorKind` 为规范源）与 ↔ `browsernode.LocatorModality` / ↔ `cognition.Locator.strategy` 的三方双向映射（M2 唯一翻译层，含别名归一与非法值处理）；韧性初始梯度先验与命中率自学习重排（确定性、有界 [0,1]、可复现）；复用 registry SQLite 的派生索引与统计存储（技能包 JSON 为真理源、索引可全量重建、节点级查询）；`PromotionPlan`/`ReplacementPlan` 回沉计划构造（`skillpkg.Diff` 兼容、只构造不回写）。机器强制 I-4/I-6 的回放零依赖半边：回放正常路径不依赖仓库，统计异步馈入，重排经回写固化才影响后续回放。

### Modified Capabilities

（无。`skill-package` schema 不变——本变更不新增技能包字段；`skill-registry` requirements 不变——新增索引/统计表经 `internal/locator` 自有接口与版本化迁移脚本落在同一 SQLite 数据库，不触碰 SKILL / SKILL_VERSION / SITE_MEMORY 表与 `Registry` 接口，`skill-package-schema` 的 design.md 已预留"节点级查询届时再建索引表也不破坏现有 schema"；`cognition-port` 契约不变——`Locator.strategy` 本就是自由字符串且注释显式把取值集合的定义权委托给 locator capability，本变更是兑现该委托而非修改契约。）

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `skill-package`（M0 已实现）：消费 `LocatorKind`/`Locator`/`rank` 语义与 `Diff`/`NodeModification`/`LocatorChange`/semver 规则；计划构造 MUST 与 `ComputeDiff`/`RequiredBump` 兼容（定位器重排/替换 = patch）。
  - `skill-registry`（M0 已实现）：复用其 SQLite 数据库承载索引/统计表；经 `ListVersions`/`GetVersion` 读取技能包文档做索引构建与重建。不扩 `Registry` 接口。
  - `browsernode-contract`（M0 冻结）：映射目标之一（`LocatorModality`/`Locator`/`LocatorBundle`/`Resolve`）；只读消费，不加方法不加枚举值。
  - `cognition-port`（M0 冻结）：映射目标之一（`Locator.strategy`）；本变更定义其规范取值集合与归一化规则，不改 proto。
  - `crystallizer`（M1 已提案）：初始梯度与其"按韧性梯度初始化 rank"约定一致，先验常量供其复用，杜绝双份梯度定义。
- **接口边界**：`internal/locator` 对外暴露映射纯函数、先验/重排纯函数、仓库存储接口（索引/统计/重建）与计划构造函数。`internal/interpreter` 与本包 MUST 无 import 边（I-4/I-6 守护）；`self-heal-tiered` 与 `multimodal-sensing` 是主要消费方。
- **数据模型**：新增 LOCATOR_INDEX（派生索引：skill_ref/version/node_id/kind/value/rank）与 LOCATOR_STATS（运行统计：定位器身份 → 滑动窗口命中/尝试计数）两类表。索引是派生数据可重建；统计是运行事实不可重建（重建索引不清统计）。
- **代码位置**：`internal/locator/`（规范模型与映射、梯度先验与重排、SQLite 索引/统计存储与迁移、计划构造）。
- **测试模式**：纯逻辑单测（映射、归一化、重排算法、计划构造、索引重建）+ contract 测试（映射往返无损、计划与 `ComputeDiff` 一致）+ 不变量守护（interpreter 不依赖本包的静态校验、无仓库回放可跑、索引可重建、重排确定性）。

## Impact

- 新增代码：`internal/locator/`（统一模型与三方映射、先验与重排、SQLite 索引/统计存储与迁移脚本、`PromotionPlan`/`ReplacementPlan` 构造）。
- 依赖：复用 `modernc.org/sqlite`（registry 已引入）；不新增第三方依赖。
- 下游解锁：`self-heal-tiered`（M2：L1/L2 产物归一化与回沉计划构造）、`multimodal-sensing`（M2：融合产物经映射归一回沉）、`batch-parameter-template` / 治理（M4：统计消费与参数化）、`mcp-agent-interface`（M5：定位器查询工具）。
- 无破坏性变更。
