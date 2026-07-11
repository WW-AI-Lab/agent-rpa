# Proposal: self-heal-tiered

## Why

M2 里程碑的验收主线是 SC7——"漂移发生后，技能能被修复并回写，下次回放 0 Token"（蓝图 02 §5）。当前该闭环的所有素材都已就位但无人编排：M1 `replay-interpreter-zero-token` 冻结了 `SelfHealHook` 挂载点（断言 `on_fail=heal` / 定位全 miss 时移交失败上下文，未注册 healer 退化 fail）；M2 `multimodal-sensing` 提供了确定性多模态融合重定位原语（L1 的能力来源，蓝图 12 §5）与认知上下文打包器（L2/L3 的 `multimodal_ctx` 来源）；M2 `locator-repository` 提供了三方定位器映射与 `PromotionPlan`/`ReplacementPlan` 回沉计划构造（只构造不回写）；M0 `cognition-port` 的 Router 已实现 attached/detached/human-fallback 路由与审计计量。缺的正是把这些能力串成"成本递增、能低成本解决绝不升级、修复必回写"的分级自愈协调器（蓝图 02 §5）——没有它，定位漂移只能让回放失败、让技能沉淀的经济性承诺（探索一次、长期 0 Token 复用）失效于第一次站点改版。

同时，多条架构不变量的"自愈半边"必须由本组件机器强制：**I-4**——L1 是纯确定性本地算法（0 Token），L2/L3 的 Token 只发生在 Agent 侧、经 cognition 审计计量，回放路径自身的 `token_cost` 计量不被自愈污染，且 L1-only 修复全程 0 Token 可断言；**I-6**——无任何 Agent 驱动时 L1 仍完整可用，L2/L3 优雅升级人工而非阻塞或崩溃；**I-2**——自愈只改"选哪个元素/判据"，修复后的重试仍经 `BehaviorSynthesizer` 重采样执行，patch 应用产物必须过 skill-package 的 I-2 校验（不引入轨迹/时序字段）；**I-5**——发给 Agent 的自愈上下文经 Sanitizer 脱敏。此外蓝图风险 R3（自愈频繁升级导致 Token 失控）要求预算护栏（每步/每 Run 上限、L3 次数上限）在能力定义期就成为可验证约束。

## What Changes

- **新增分级自愈协调器（Self-Heal Coordinator）**（`internal/selfheal/`）：实现 M1 冻结的 `SelfHealHook` 语义契约并注入 interpreter（不改解释器主体）；拥有 Run 内自愈状态（当前级别、已耗预算、L3 次数、修复历史），解释器对分级状态无感知；严格按 L1 → L2 → L3 → 升级人工的成本递增顺序推进，禁止跳级与并行发起。
- **新增 L1 本地重定位（0 Token）**（`internal/selfheal/`）：束外本地恢复——束内依 rank 依序尝试已由解释器完成，L1 消费 `multimodal-sensing` 的确定性融合重定位原语（AX 语义 + OCR 邻近 + 相对包围盒锚点交叉印证）与 DOM/AX 子树 diff 找"移动/改名"后的等价元素；毫秒级时间预算与尝试上限；置信不足或模态冲突即判 L1 失败升 L2；无任何 Agent 依赖（I-6）。L1 成功经 `locator-repository` 构造 `PromotionPlan`（束内定位器被验证命中时提升 rank；恢复元素需新表达时以 `ReplacementPlan` 新增，均为 patch 级）。
- **新增 L2 单步重定位（Agent 侧 Token）**（`internal/selfheal/`）：经 `cognition.Router` 发 `Relocate` 信封——`multimodal_ctx` 由 `multimodal-sensing` 打包器构造（脱敏 + AgentCaps 裁剪）、`failed_locators` 经 `locator-repository` 正向映射、`constraints.budget_tokens` 显式携带每步上限；返回 `LocatorBundle` 经 `locator-repository` 归一化（别名归一、非法剔除）并逐候选验证命中后才算成功；成功构造 `ReplacementPlan`（patch 级）。
- **新增 L3 子流程重规划（Agent 侧 Token）**（`internal/selfheal/`）：经 `RepairSubflow` 发失败子流程引用与错误 → 接回 `ActionGraphPatch`；patch 应用于技能包内存副本，MUST 通过 `skillpkg` 全量校验（结构/语义/I-2/I-5 守护）才被接受，校验失败即拒绝且不产生任何半写版本（事务性）；受每 Run 自愈预算上限与 L3 次数上限约束；成功产生节点增删改（`skillpkg.RequiredBump` 决定 minor/major）。
- **新增升级人工与 Deprecated 处置**（`internal/selfheal/`）：L3 失败（或护栏耗尽、patch 校验拒绝）→ 经 cognition 的 Escalation 路径（复用 `HumanEscalationAdapter`/Router human fallback）产生结构化升级事件 + 经 `skill-registry` 状态机把技能版本标记 `deprecated`（保留可查）；无任何 Agent 驱动时 L2/L3 直接升级人工、不产生任何 LLM 调用（I-6）。
- **新增回写升版与审计留痕**（`internal/selfheal/`）：全部回写经 `registry.RegisterVersion`（唯一写入口、原子）；新版本 `provenance.heal_history` 追加 `HealRecord`，其 `level` 取值集合由本 change 枚举化为 `L1 | L2 | L3`；版本状态经既有状态机门禁处置（patch 级以修复 Run 为凭据、L3 级经 `shadow-replay` 独立门禁）；节点级 skill diff 由 registry 持久化供审计；回写完成后按步级结果语义异步知会 `locator-repository` 统计（`RecordHit`/`RecordMiss`，自愈期底层重试不重复计数）。
- **新增预算护栏与 heal token 计量**（`internal/selfheal/`）：L2 每步预算复用 `cognition.default_healer.budget_tokens_per_step` 既有配置；每 Run 自愈 Token 总预算与 L3 次数上限在 M2 以保守常量冻结（配置化留 M4）；self-heal 单独累计 heal token（从 cognition `Result.Usage` 汇总）且可断言——L1-only 修复全程 heal token == 0，解释器回放路径 `token_cost` 恒为 0 不被自愈污染（I-4）。
- 不含：行为合成本体（回放期拟人不变，自愈只改"选哪个元素/判据"，属 M3 `behavior-synthesis`）；RUN/HEAL_EVENT 完整持久化与审批流治理（属 M4 `orchestration-governance`，本 change 只做最小审计留痕）；trust_score 计算策略（数据基础在 M4 RUN 持久化，本 change 不写 trust_score）；多模态采集与融合原语本体（属 M2 `multimodal-sensing`）；定位器映射/重排/计划构造本体（属 M2 `locator-repository`）；认知路由与适配器（复用 `cognition-port`，本 change 不重写路由）；新 Agent 适配器（属 M5）。
- 无破坏性变更（全新能力；不改任何 proto、不扩 `Registry`/`Port`/`Router` 接口、不新增持久化表）。

## Capabilities

### New Capabilities

- `self-heal`: 分级自愈能力——`SelfHealHook` 实现与注入（分级状态归协调器、解释器无感知）；L1 本地重定位（0 Token 束外恢复：融合原语 + DOM/AX 子树 diff，毫秒级预算，无 Agent 依赖）；L2 单步重定位（`Relocate` 信封经 `cognition.Router`，返回束经 `locator-repository` 归一化并验证）；L3 子流程重规划（`RepairSubflow` → `ActionGraphPatch`，全量校验通过才接受的事务性应用）；成本递增与预算护栏（每步/每 Run Token 上限、L3 次数上限，对应蓝图风险 R3）；升级人工与 Deprecated（复用 cognition Escalation 与 registry 状态机，无驱动时 L2/L3 直接升级人工）；回写升版与审计（`RegisterVersion` 唯一写入口、`HealRecord.level ∈ {L1, L2, L3}`、skill diff、状态门禁、统计知会）；heal token 单独计量可断言；在场性路由复用（attached 回发起 Agent / detached 走 default_healer，模型 fable-5）；回放期拟人不变（修复重试经 `BehaviorSynthesizer` 重采样）。机器强制 I-2/I-4/I-5/I-6 的自愈半边。落地 SC7（连同 `multimodal-sensing` 的复杂页支撑构成 SC11 验收）。

### Modified Capabilities

（无。`cognition-port` 不改——L2/L3 复用既有 `Relocate`/`RepairSubflow` 契约与 Router 路由/审计，本 change 是其预期消费方而非修改方；`skill-registry` 不改——回写与状态迁移全部经既有 `RegisterVersion`/`TransitionStatus` 接口，patch 版本附带 `heal_history` 条目本就是其 semver 规则的既有要求；`skill-package` 不改——`provenance.heal_history` 的 `level` 字段在 schema 中是自由 string 且校验不约束取值，本 change 作为该字段的唯一生产者定义写入取值集合 `L1 | L2 | L3`，属生产者侧取值细化（类比 `locator-repository` 兑现 `Locator.strategy` 的委托），取舍论证见 design；`replay-interpreter` 不改——`SelfHealHook` 的接口与"未注册退化 fail"语义归 M1 拥有，本 change 只提供实现并注入；`config` 不改——不新增顶层配置段，论证见 design。）

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `replay-interpreter`（M1，提案完成、实现进行中）：本能力实现其 `SelfHealHook` 挂载点（失败步意图 + 定位器束 + 可用多模态上下文 → 修复后的定位器/判据），接口签名以 M1 实现期冻结为准；修复重试经解释器既有执行路径（`BehaviorSynthesizer` 重采样，I-2）。**实施 gate：hook 注入与 e2e 依赖 M1 实现落地**；分级状态机、护栏、patch 校验应用等纯逻辑可用 fake 依赖先行。
  - `multimodal-sensing`（M2，同期提案）：L1 消费其确定性融合重定位原语（0 Token 交叉印证候选排序 + 冲突标注）；L2/L3 消费其认知上下文打包器（`MultimodalSnapshot` → `cognition.MultimodalContext`，含 artifact 引用、脱敏、AgentCaps 裁剪）；自愈触发的重通道采集经其分级采集编排。
  - `locator-repository`（M2，同期提案）：`failed_locators` 正向映射与 L2 返回束归一化 MUST 经其唯一翻译层（不私写映射）；`PromotionPlan`/`ReplacementPlan` 由其构造（与 `skillpkg.Diff` 兼容、构造期校验）；回写后按步级结果语义知会其 `RecordHit`/`RecordMiss`。
  - `cognition-port`（M0，已实现）：L2/L3 经 `Router.Dispatch` 发 `Relocate`/`RepairSubflow` 信封（`RequestType.Category()` 已把二者归 healer 类，detached 路由 `default_healer`、模型缺省 `fable-5`）；复用其 Sanitizer（I-5 第二道防线）、`AuditEntry`（Agent 侧 token 计量）、`EscalationEvent` 与 `HumanEscalationAdapter`（人工升级兜底）。
  - `skill-package`（M0，已实现）：patch 应用产物经 `skillpkg.Validate` 全量校验；回写版本经 `ComputeDiff`/`RequiredBump`/`CheckVersionIncrement`（patch 版本必须附带 `heal_history` 条目的规则已在其 semver 实现中强制）；`HealRecord{At, Step, Level, Change, Version}` 类型直接复用。
  - `skill-registry`（M0，已实现）：`RegisterVersion` 是回写唯一入口（校验失败拒收、diff 原子持久化）；`TransitionStatus` 承载发布门禁与 `deprecated` 标记（状态机已含 `published → deprecated`）。
  - `shadow-replay`（M1，提案完成）：L3 结构性变更版本的独立发布门禁复用其能力。
- **接口边界**：`internal/selfheal` 对上实现 `SelfHealHook`（interpreter 是唯一触发方）；对下消费 sensing 原语/打包器、locator 映射/计划、cognition Router、registry。回放正常路径与本包无调用边（只有失败步才进入 hook）；本包 MUST NOT 直连 Agent 适配器、MUST NOT 直接执行浏览器动作。
- **数据模型**：不新增持久化实体——Run 内自愈状态为进程内结构；审计留痕落在既有面（cognition `AuditEntry`、技能包 `heal_history`、registry `diff_from_prev`、`EscalationEvent`）；HEAL_EVENT 完整持久化留 M4。
- **配置**：L2 每步预算复用 `cognition.default_healer.budget_tokens_per_step`（`openspec/specs/config/spec.md` 的 cognition 占位段已由 agent-adapter-contract 细化）；每 Run 预算与 L3 次数上限为代码常量（M4 配置化），不新增 config 顶层段。
- **代码位置**：`internal/selfheal/`（协调器、分级状态机、L1/L2/L3 编排、patch 应用、回写编排、护栏与计量）。
- **测试模式**：纯逻辑单测（分级状态机、护栏判定、patch 校验应用、版本号计算、HealRecord 构造）+ 不变量守护测试（I-4 L1-only token=0 与回放计量不被污染、I-6 无驱动降级、I-2 重试重采样与 patch 产物无轨迹字段、I-5 上下文脱敏否定用例）+ 契约测试（与 locator-repository 计划闭环、与 cognition contracttest 的 stub 适配器）+ e2e（人为改 DOM 三级自愈回写 → 下次回放 0 Token，对齐 SC7）。

## Impact

- 新增代码：`internal/selfheal/`（协调器与分级状态机、L1 本地恢复、L2/L3 认知编排、patch 事务性应用、回写升版编排、预算护栏与 heal token 计量及其单测）。
- 依赖：不新增第三方依赖；全部消费既有 capability 接口（sensing/locator/cognition/skillpkg/registry/interpreter hook）。
- 下游解锁：M2 里程碑验收（SC7 + 与 `multimodal-sensing` 合力的 SC11）；`orchestration-governance`（M4，HEAL_EVENT 持久化与护栏配置化接管本 change 的留痕与常量）；`batch-parameter-template`（M4，批量回放的无人值守自愈依赖本能力）；trust_score 计算策略（M4，消费 `heal_history` 自愈频率数据）。
- 无破坏性变更。
