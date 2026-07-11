# self-heal Specification

## Purpose
分级自愈能力（`internal/selfheal`，蓝图 02 §5）：回放定位漂移发生时，按"成本递增、能低成本解决绝不升级、修复必回写"编排 L1 本地重定位（0 Token 束外恢复）→ L2 单步重定位（经 Cognition Port）→ L3 子流程重规划（patch 事务性应用）→ 升级人工的分级修复，实现 `replay-interpreter` 冻结的 `SelfHealHook` 挂载点，修复成果经 `skill-registry` 唯一写入口回写升版并留审计痕，机器强制 I-2/I-4/I-5/I-6 的自愈半边（M2 里程碑 SC7 的直接载体）。
## Requirements
### Requirement: SelfHealHook 实现与注入

`self-heal` SHALL 实现 `replay-interpreter` 冻结的 `SelfHealHook` 挂载点语义契约，并以注入方式接入解释器：断言 `on_fail=heal` 或节点定位器束全部 miss 时，解释器把失败步的意图、定位器束与可用多模态上下文移交本能力，本能力返回修复后的定位器/判据供解释器重试该步。接入 MUST NOT 修改解释器主体，MUST NOT 改变解释器"构造期不接受任何 LLM/Cognition 依赖"的编译期隔离（I-4）。接口签名以 M1 实现期冻结为准；本能力若需调整签名，MUST 回 `replay-interpreter` 的 change 流程论证，不得单方面变形。Run 内的分级自愈状态（当前级别、已耗预算、L3 次数、修复历史）MUST 由自愈协调器拥有，解释器对分级状态 MUST 无感知——它只见"移交失败、接回修复、重试该步"。本能力未注入时，解释器行为保持 M1 语义（`heal` 退化 `fail`），MUST NOT 因本能力缺席而改变。

#### Scenario: heal 分流进入自愈协调器

- **WHEN** 已注入 `SelfHealHook` 实现的回放中，某节点断言 `on_fail=heal` 失败
- **THEN** 解释器把该步意图、定位器束与可用多模态上下文移交自愈协调器，协调器按分级流程处理并把修复后的定位器/判据交回解释器重试该步

#### Scenario: 分级状态归协调器、解释器无感知

- **WHEN** 一次自愈从 L1 推进到 L2
- **THEN** 级别推进、预算消耗与次数计数全部记录在协调器的 Run 内自愈状态中，解释器不持有也不感知任何 L1/L2/L3 状态

#### Scenario: 未注入时保持 M1 退化语义

- **WHEN** 未注入本能力的解释器遇到 `on_fail=heal` 断言失败
- **THEN** 回放按 M1 契约以失败中止（等价 `fail`），不发生任何自愈尝试

### Requirement: L1 本地重定位（0 Token 束外恢复）

L1 SHALL 是纯本地、确定性的束外恢复（蓝图 02 §5 / 12 §5）：定位器束内按 rank 依序尝试已由解释器完成并全部 miss，L1 MUST NOT 重复束内尝试，而是——(1) 经 `multimodal-sensing` 的确定性融合重定位原语（AX role/name 语义匹配 + OCR 文本邻近 + 相对包围盒锚点交叉印证）在新的对齐快照中重找候选；(2) 结合 DOM/AX 子树 diff 查找"移动/改名"后的等价元素。L1 候选 MUST 经实际定位与该步断言验证通过才算修复成功。L1 MUST 受毫秒级时间预算与候选尝试上限约束；预算/上限耗尽、融合结果置信不足或携带模态冲突标注时 MUST 判 L1 失败并升级 L2。L1 全程 MUST 零 LLM 调用、零 Cognition Port 调用（I-4），MUST NOT 以任何 Agent 驱动在场为前提（I-6）。

#### Scenario: 改 class/id 后 L1 恢复

- **WHEN** 页面元素的 class/id 被人为修改导致 css/xpath 定位器全 miss，但元素的 AX role/name 与相对位置未变
- **THEN** L1 经融合重定位原语找回该元素，验证断言通过，修复成功且未发起任何认知请求

#### Scenario: L1 全程零 Token

- **WHEN** 一次仅经 L1 即修复成功的自愈完成
- **THEN** 该次自愈的 LLM/Cognition Port 调用次数为 0，heal token 计量为 0

#### Scenario: 无 Agent 驱动时 L1 照常可用

- **WHEN** `cognition.adapters` 为空且无任何 LLM 密钥，回放触发自愈
- **THEN** L1 本地重定位完整执行，不产生任何外部依赖错误

#### Scenario: 置信不足升级 L2

- **WHEN** 融合重定位原语返回的最高置信候选低于 L1 判定阈值，或结果携带模态冲突标注
- **THEN** L1 判失败，协调器升级 L2，不以低置信候选强行重试

### Requirement: L2 单步重定位（Agent 侧单步修复）

L2 SHALL 经 `cognition.Router.Dispatch` 发送 `Relocate` 信封，仅针对失败的这一步请求 Agent 重选元素/改判据（蓝图 02 §5 / 10 §7）：`multimodal_ctx` MUST 由 `multimodal-sensing` 的认知上下文打包器构造（含 artifact 引用、脱敏、AgentCaps 裁剪）；`failed_locators` MUST 经 `locator-repository` 的唯一翻译层正向映射（不私写映射）；`constraints.budget_tokens` MUST 显式携带每步预算上限。返回的 `LocatorBundle` MUST 经 `locator-repository` 归一化（别名归一、非法候选剔除与结构化报告），归一化后的候选 MUST 逐个经实际定位与该步断言验证，命中才算修复成功。归一化后为空、全部候选验证不通过、路由返回 `NeedsHuman` 或认知请求失败时，MUST 判 L2 失败并升级 L3。

#### Scenario: 文案改动后 L2 修复

- **WHEN** 目标控件文案与形态改变导致 L1 融合印证失败，L2 发出携带 multimodal_ctx 与 failed_locators 的 `Relocate` 信封且 Agent 返回合法 `LocatorBundle`
- **THEN** 返回束经归一化与验证后命中新元素，该步重试成功

#### Scenario: 返回束必须归一化并验证

- **WHEN** Agent 返回的 `LocatorBundle` 含 `strategy: "aria"` 别名与一个未知 strategy 候选
- **THEN** 束经 `locator-repository` 归一化（`aria → ax`、未知候选剔除并报告）后逐个验证，未经归一化与验证的候选 MUST NOT 被接受为修复结果

#### Scenario: L2 失败升级 L3

- **WHEN** L2 返回束的全部候选验证不通过（或归一化后为空）
- **THEN** 协调器判 L2 失败并升级 L3，不重复发起 L2 请求

### Requirement: L3 子流程重规划（patch 事务性应用）

L3 SHALL 经 `cognition.Router.Dispatch` 发送 `RepairSubflow` 信封（失败子流程引用 + 结构化错误 + multimodal_ctx），接回 `ActionGraphPatch`。patch MUST 应用于技能包的内存副本，应用产物 MUST 通过 `skillpkg` 全量校验（结构/语义/I-2/I-5 守护、交互节点 ≥2 种定位器、断言必备）后才被接受；校验失败 MUST 拒绝该 patch、不产生任何版本写入或部分修改（事务性：无半写版本），并判 L3 失败。被接受的 patch MUST 先经修复子流程的实际重试执行验证（断言通过）再进入回写。L3 MUST 受每 Run 自愈 Token 总预算与每 Run L3 次数上限约束；超限 MUST 直接升级人工，不再发起认知请求。

#### Scenario: 流程多一步时 L3 修复

- **WHEN** 站点在原流程中新增一个确认步骤导致单步重定位无法修复，L3 发出 `RepairSubflow` 且 Agent 返回插入一个新节点的合法 `ActionGraphPatch`
- **THEN** patch 应用产物通过 `skillpkg` 全量校验，修复后的子流程重试执行成功

#### Scenario: 非法 patch 被拒绝且无半写版本

- **WHEN** Agent 返回的 patch 应用后违反 `skillpkg` 校验（如交互节点仅剩 1 种定位器，或引入时序字段）
- **THEN** patch 被整体拒绝，注册表不产生任何新版本、技能包文档无任何部分修改，本次 L3 判失败

#### Scenario: L3 次数上限触发升级人工

- **WHEN** 同一 Run 内 L3 已达次数上限后再次出现需要 L3 的失败
- **THEN** 协调器不再发起 `RepairSubflow`，直接进入升级人工路径

### Requirement: 成本递增与预算护栏

自愈 MUST 严格按 L1 → L2 → L3 → 升级人工的成本递增顺序推进（蓝图 02 §5"能低成本解决就绝不升级"）：L1 失败才允许 L2，L2 失败才允许 L3，MUST NOT 跳级或并行发起多级。预算护栏 MUST 机器强制（蓝图风险 R3）：L2 每步认知请求 MUST 在信封 `constraints.budget_tokens` 显式携带每步上限（取值来自 `cognition.default_healer.budget_tokens_per_step` 配置）；每 Run 自愈 Token 总预算与每 Run L3 次数上限 MUST 在发起认知请求前检查，超限时 MUST 跳过认知请求直接升级人工。

#### Scenario: 严格逐级推进不跳级

- **WHEN** 某步定位失败触发自愈
- **THEN** 协调器先执行 L1；仅当 L1 失败才发起 L2；仅当 L2 失败才发起 L3；任何情况下不得未经 L1 直接发起认知请求

#### Scenario: 每 Run 预算耗尽直接升级人工

- **WHEN** 本 Run 已耗尽自愈 Token 总预算后又出现需要 L2 的失败
- **THEN** 协调器不发起认知请求，直接进入升级人工路径并留下含超限原因的审计记录

#### Scenario: L2 信封携带每步预算

- **WHEN** 协调器发起任一 L2 `Relocate` 请求
- **THEN** 信封 `constraints.budget_tokens` 等于配置的每步预算上限（非零），适配器必须把预算传递给 Agent

### Requirement: 升级人工与 Deprecated 处置

L3 失败（含 patch 校验拒绝、修复重试失败）或护栏耗尽时，本能力 MUST 升级人工：经 cognition 的人工升级路径（`HumanEscalationAdapter` / Router human fallback）产生结构化 `EscalationEvent`（含 run_id、失败步引用、升级原因），并经 `skill-registry` 状态机把该技能版本标记 `deprecated`（`published → deprecated`，版本保留可查，蓝图 02 §1"Deprecated 不等于删除"）。未配置任何 Agent 驱动适配器时，L2/L3 认知需求 MUST 直接升级人工——不阻塞、不崩溃、不产生任何 LLM 调用，且 L1 仍完整可用（I-6）。

#### Scenario: 三级皆败标记 Deprecated 并升级人工

- **WHEN** 某技能回放中 L1、L2、L3 全部修复失败
- **THEN** 产生结构化 `EscalationEvent`，该技能版本被标记 `deprecated` 且仍可按 `skill_ref + version` 查回完整文档与 diff，回放以失败结束

#### Scenario: 无驱动时 L2 需求直接升级人工

- **WHEN** `cognition.adapters` 为空时 L1 修复失败
- **THEN** 协调器经 human fallback 直接升级人工并留审计记录，全程无 LLM 调用、进程不崩溃

### Requirement: 回写升版与审计

修复成功 MUST 回写升版（蓝图 02 §5"修复必回写"/§7）：L1 成功把验证命中的定位器经 `locator-repository` 构造 `PromotionPlan`（束内提升 rank）或 `ReplacementPlan`（束外新表达加入束），产出 patch 版本；L2 成功经 `ReplacementPlan`（替换/新增定位器）产出 patch 版本；L3 成功按接受的 `ActionGraphPatch` 产出节点增删改版本，版本号递增档位 MUST 依 `skillpkg.RequiredBump`（节点增删/args 变化 = minor，必填输入或 output_schema 变化 = major）。全部回写 MUST 经 `registry.RegisterVersion` 作为唯一写入口，MUST NOT 绕过注册表直写技能包文档。新版本 `provenance.heal_history` MUST 追加 `HealRecord{at, step, level, change, version}`，其中 `level` 取值 MUST 为枚举 `L1 | L2 | L3` 之一（本能力是该字段的唯一生产者）。回写产生的节点级 skill diff MUST 经 registry 持久化可查（供人类 Review/回滚）。回写完成后 MUST 把本次自愈中各定位器的步级结果（束内定位器 miss、修复定位器 hit）异步知会 `locator-repository` 的 `RecordHit`/`RecordMiss`——上报语义 MUST 为步级结果而非底层重试次数（防自愈期反复尝试污染计数），馈入失败 MUST NOT 影响自愈与回放结果。

#### Scenario: L1 修复回写 patch 版本

- **WHEN** L1 修复成功且命中定位器属于既有束
- **THEN** 经 `PromotionPlan` 产出 patch 版本并由 `RegisterVersion` 写入，`heal_history` 新增 `level: "L1"` 条目，diff 仅含该节点定位器 rank 变化

#### Scenario: L3 修复按 RequiredBump 升版

- **WHEN** L3 接受的 patch 为动作图插入一个新节点（必填输入与 output_schema 不变）
- **THEN** 新版本相对前版为 minor 递增，diff 的 added 列表含新节点，`heal_history` 新增 `level: "L3"` 条目

#### Scenario: level 取值枚举化

- **WHEN** 本能力构造任一 `HealRecord`
- **THEN** 其 `level` 为 `L1`、`L2`、`L3` 之一，不出现其它取值

#### Scenario: 统计知会为步级语义且失败不影响结果

- **WHEN** 一次 L2 修复中协调器对某候选做了 3 次底层重试后命中，回写完成后知会统计，且统计存储此刻不可用
- **THEN** 该候选按步级结果上报一次 hit（原束 miss 的定位器各上报一次 miss），馈入失败被降级忽略，自愈与回放产出不受影响

### Requirement: 回写版本状态处置

回写版本的状态处置 MUST 经 `skill-registry` 既有状态机与门禁完成，MUST NOT 绕过 `TransitionStatus` 或自建状态字段：patch 级修复版本（L1/L2）SHALL 以本次修复成功且后续断言全部通过的 Run 作为影子回放等价凭据完成 `draft → trialing → published` 迁移，使技能立即可被下次 0 Token 回放命中（SC7）；L3 产生的 minor/major 结构性变更版本 MUST 经 `shadow-replay` 门禁（用探索期/本次输入做一次 0 Token 确定性回放）通过后才 `published`，门禁失败时该版本回退 `trialing → draft` 并升级人工，原 published 版本不受影响。

#### Scenario: patch 版本以修复 Run 为凭据发布

- **WHEN** L1 修复成功、Run 剩余节点断言全部通过，回写 patch 版本
- **THEN** 该版本以本次 Run 为凭据（全部断言通过）完成状态迁移至 `published`，下次回放解析到该版本

#### Scenario: L3 版本须过影子回放门禁

- **WHEN** L3 回写的 minor 版本请求发布
- **THEN** 必须先经一次 `shadow-replay` 确定性回放且全部断言通过才迁移 `published`；影子回放失败时版本回退 `draft` 并升级人工，原 published 版本仍可回放

### Requirement: Token 计量边界（I-4）

回放路径的 `token_cost` 计量 MUST 不被自愈污染：无论自愈是否发生、发生到哪一级，解释器回放路径自身的 `token_cost` MUST 恒为 0（LLM 调用点只存在于 hook 外侧的协调器经 Cognition Port 的路径上）。L2/L3 的 Token MUST 只发生在 Agent 侧并经 cognition `AuditEntry` 计量（适配器归一化上报 `TokenUsage`）。本能力 MUST 单独累计本次 Run 的 heal token（自 cognition `Result.Usage` 汇总）并提供可断言机制：仅经 L1 修复的 Run，heal token MUST == 0 且可断言；未触发自愈的 Run，heal token MUST == 0。

#### Scenario: L1-only 修复全程 0 Token 可断言

- **WHEN** 一次回放触发自愈且仅经 L1 即修复成功、回写、继续完成
- **THEN** 解释器 `token_cost == 0`、heal token == 0，两项断言均通过

#### Scenario: L2 Token 计在 Agent 侧且不污染回放计量

- **WHEN** 一次回放经 L2 修复成功，适配器上报了非零 `TokenUsage`
- **THEN** 该用量出现在 cognition `AuditEntry` 与 heal token 计量中，而解释器回放路径的 `token_cost` 仍为 0

### Requirement: 在场性路由复用

L2/L3 认知请求 MUST 经 `cognition.Router.Dispatch` 发起，本能力 MUST NOT 自建路由、MUST NOT 直连任何 Agent 适配器或 LLM（蓝图 10 §3/§7）：Run 由某 Agent 经 inbound 发起且会话在场（attached）时请求回发起 Agent；无 Agent 在场（detached）时 `relocate`/`repair_subflow` 按 healer 类路由到 `cognition.default_healer`（模型可配置，缺省 `fable-5`）；路由、能力裁剪、脱敏、schema 校验、写动作护栏与审计全部复用 Router 既有编排，本 change 不重写。

#### Scenario: attached 回发起 Agent

- **WHEN** Agent A 经 inbound 发起的 Run 在回放中触发 L2 且 Agent A 会话在场
- **THEN** `Relocate` 请求经 Router 路由回 Agent A 对应适配器，而非 default_healer

#### Scenario: detached 走 default_healer

- **WHEN** 批量/定时触发的 Run（无 Agent 在场）触发 L3
- **THEN** `RepairSubflow` 请求路由到 `default_healer` 配置的适配器，生效模型为配置值（缺省 `fable-5`）

### Requirement: 回放期拟人不变（I-2）

自愈 MUST 只改"选哪个元素/判据"——修复产物限于定位器、断言判据与动作图结构（L3）。修复后的重试与后续回放 MUST 经解释器既有执行路径由 `BehaviorSynthesizer` 重新采样轨迹/时序执行，MUST NOT 因自愈引入任何逐帧复刻或固定时序。自愈回写产物（计划应用结果、patch 应用结果、新版本文档）MUST 通过 `skill-package` 的 I-2 校验——不得引入任何轨迹/时序类字段。

#### Scenario: 修复重试经行为合成重采样

- **WHEN** 自愈用修复后的定位器重试失败步
- **THEN** 该次交互经 `BehaviorSynthesizer` 重新采样执行，与首次尝试不是逐帧相同的固定序列

#### Scenario: 含时序字段的回写被拒绝

- **WHEN** L3 patch 应用产物意外携带 `delay_ms` 等时序字段
- **THEN** `skillpkg` 校验拒绝该产物，回写不发生

### Requirement: 自愈上下文脱敏（I-5）

发往 Agent 的自愈上下文（L2/L3 信封的 `multimodal_ctx`、`failed_locators`、错误描述）MUST 脱敏：打包经 `multimodal-sensing` 打包器的脱敏管线构造，Router 侧 Sanitizer 作为第二道防线；`%vault:...%` 占位 MUST NOT 被解析为明文，凭据输入框内容 MUST 被遮罩。`HealRecord.change`、`EscalationEvent`、审计条目等自愈留痕 MUST NOT 含任何明文机密。

#### Scenario: 自愈信封无明文机密

- **WHEN** 失败步涉及 `%vault:site.password%` 引用且触发 L2
- **THEN** 发往适配器的信封全部文本通道只见 `%vault:...%` 占位，凭据输入框 value 已遮罩

#### Scenario: 自愈留痕脱敏

- **WHEN** 一次涉及机密步骤的自愈完成回写与升级记录
- **THEN** `heal_history` 条目、`EscalationEvent` 与审计条目中不出现任何解引用后的明文

### Requirement: M2 里程碑验收（SC7 三级自愈闭环）

本能力 SHALL 满足 M2 里程碑验收（蓝图 SC7）：对同一技能人为制造三类 DOM 漂移，各级修复回写升版后，下次回放 MUST 0 Token 直接命中（不再触发自愈）。连同 `multimodal-sensing` 的复杂页采集支撑（canvas/shadow DOM），构成 SC11 验收的自愈侧半边。

#### Scenario: 改 class/id → L1 修复 → 下次回放 0 Token 命中

- **WHEN** 人为修改目标元素 class/id 后回放（触发 L1 修复并回写 patch 版本），随后对新版本再次回放
- **THEN** 第二次回放按包内定位器直接命中、不触发自愈，`token_cost == 0` 且 heal token == 0

#### Scenario: 控件换形态/文案改 → L2 修复 → 下次回放 0 Token 命中

- **WHEN** 人为替换控件形态与文案后回放（L1 失败、L2 修复并回写 patch 版本），随后再次回放
- **THEN** 第二次回放使用回写后的新定位器直接命中、不触发自愈，`token_cost == 0`

#### Scenario: 流程多一步 → L3 修复 → 下次回放 0 Token 命中

- **WHEN** 人为在流程中插入一个新步骤后回放（L1/L2 失败、L3 patch 修复并回写 minor 版本、过影子回放门禁），随后再次回放
- **THEN** 第二次回放按新动作图 0 Token 完成全部节点，不触发自愈

