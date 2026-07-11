## 1. 包骨架、分级状态机与护栏（纯逻辑，无跨 change gate，可立即动工）

- [x] 1.1 建 `internal/selfheal/` 包骨架：协调器构造器（依赖全部经接口注入：融合原语/打包器/locator 映射与计划/`cognition.Router`/`registry.Registry`/hook 回调，便于 fake 先行）、结构化错误类型、`HealRecord.level` 枚举常量（`L1 | L2 | L3`，单处定义）；上下文输入：design D1/D6、spec「SelfHealHook 实现与注入」「回写升版与审计」；完成标准：`go build ./internal/selfheal/...` 通过，包不 import 任何驱动库与具体 Agent 适配器。
- [x] 1.2 实现 Run 内分级状态机：状态（当前级别、已耗 heal token、L3 次数、每步修复记录）、严格 L1→L2→L3→人工推进（禁止跳级/并行/重入——同一步修复后再失败直接升级，design D10）、每步进入与退出的作用域语义；上下文输入：design D1/D10、spec「成本递增与预算护栏」；完成标准：逐级推进/不跳级/防振荡 scenario 单测通过。可由 sub-agent 独立完成。
- [x] 1.3 实现预算护栏与 heal token 计量：L2 每步预算取注入的 `budget_tokens_per_step`（信封显式携带）、每 Run 总预算与 L3 次数上限（保守常量，构造可注入覆盖，design D5/Open Questions 初值）、发起认知请求前的超限检查（超限跳过请求直接升级人工）、heal token 自 `Result.Usage` 累计与 `HealTokens()` 可断言查询；上下文输入：spec「成本递增与预算护栏」「Token 计量边界（I-4）」；完成标准：预算耗尽不发请求/L3 上限/信封携带每步预算/L1-only 计量为 0 四组单测通过。可由 sub-agent 独立完成。

## 2. 回写升版编排与 patch 事务性（纯逻辑 + M0 已实现依赖，可先行；计划构造消费 gate 见 5.1）

- [x] 2.1 实现 patch 事务性应用：`ActionGraphPatch` → 技能包内存副本应用（原文档不可变）→ `skillpkg.Validate` 全量校验 + `ComputeDiff`/`RequiredBump` 计算，任一失败即整体丢弃并返回结构化错误（零写入）；上下文输入：design D4、spec「L3 子流程重规划（patch 事务性应用）」；完成标准：合法 patch 应用产物过校验且 diff 与 patch 一致、非法 patch（单 kind 定位器/时序字段）被拒且 registry 零新版本 单测通过（内存 registry）。可由 sub-agent 独立完成。
- [x] 2.2 实现回写升版编排：计划/patch 应用产物 → 版本号计算（patch 级递增；L3 按 `RequiredBump` minor/major）→ `provenance.heal_history` 追加 `HealRecord{level ∈ L1|L2|L3}`（`change` 描述脱敏）→ `registry.RegisterVersion` 唯一写入口；上下文输入：design D3/D6、spec「回写升版与审计」、`pkg/skillpkg/semver.go` 的 `CheckVersionIncrement`（patch+diff 非空必附 heal_history 条目）；完成标准：L1 patch 版含 `level:"L1"` 条目、L3 minor 版 diff 含节点增删、level 枚举取值 单测通过。依赖 2.1。
- [x] 2.3 实现回写版本状态处置：patch 版以修复 Run 构造 `ShadowReplayEvidence`（RunRef + AllAssertions）经 `TransitionStatus` 走 `draft → trialing → published`；L3 版登记后触发 `shadow-replay` 门禁（经注入的门禁接口，M1 实现前用 fake），门禁失败回退 `trialing → draft` 并升级人工；上下文输入：design D7、spec「回写版本状态处置」、`internal/registry/statemachine.go`；完成标准：patch 版发布/L3 版须过门禁/门禁失败回退且原 published 版不受影响 三组单测通过。依赖 2.2。
- [x] 2.4 实现统计知会：回写完成后按步级结果语义（原束定位器各一次 miss、修复定位器一次 hit，底层重试不重复计数）异步 fire-and-forget 调用注入的 `RecordHit`/`RecordMiss`，失败降级忽略；上下文输入：spec「回写升版与审计」统计 scenario、locator-repository spec「命中率统计接收」的步级语义；完成标准：步级计数/馈入失败不影响自愈结果 单测通过。可由 sub-agent 独立完成。

## 3. L1 本地重定位（消费接口可先用 fake；真实融合原语 gate 见 5.1）

- [x] 3.1 实现 L1 编排：束外恢复——经注入的融合重定位原语（失败步既有定位特征 + 新对齐快照 → 候选置信排序 + 冲突标注）取候选，毫秒级时间预算（ctx deadline）与尝试上限内逐候选经注入的验证回调（实际定位 + 该步断言）确认；置信低于阈值/冲突标注/预算耗尽判 L1 失败；上下文输入：design D2、spec「L1 本地重定位（0 Token 束外恢复）」、multimodal-sensing tasks 4.3 的消费接口契约（L1 判定阈值归本 change）；完成标准：fake 原语下 恢复成功/置信不足升级/预算耗尽升级/全程零 Cognition 调用 单测通过。
- [x] 3.2 实现 DOM/AX 子树 diff 等价元素查找：对比失败步缓存的容器 AX 子树与新快照，识别"移动/改名"后的等价候选并入 L1 候选集（与融合原语候选合并去重、融合置信优先）；上下文输入：蓝图 02 §5 L1 框图、spec 同上；完成标准：挪位/改名构造用例找回等价元素 单测通过。依赖 3.1 的候选验证框架，可由 sub-agent 独立完成。
- [x] 3.3 实现 L1 成功的回写分流：束内定位器验证命中 → `PromotionPlan`；束外新元素 → 新定位表达经 locator 归一化 → `ReplacementPlan` 新增（rank 取梯度先验）；上下文输入：design D3、locator-repository spec「回沉与变更计划构造」；完成标准：两条分流的计划构造调用与 2.2 回写衔接单测通过（fake locator 计划构造器）。依赖 3.1、2.2。

## 4. L2/L3 认知编排与升级人工（cognition 为 M0 已实现，可用 stub 适配器先行；打包器/归一化真实接线 gate 见 5.1）

- [x] 4.1 实现 L2 编排：构造 `Relocate` 信封——`multimodal_ctx` 经注入的打包器、`failed_locators` 经注入的 locator 正向映射、`constraints.budget_tokens` 显式携带每步上限、`return_schema=LOCATOR_BUNDLE`——经 `Router.Dispatch` 发出；返回束经注入的归一化（别名归一/非法剔除）后逐候选验证命中；归一化为空/全部验证不通过/`NeedsHuman`/请求失败判 L2 失败；上下文输入：spec「L2 单步重定位」「在场性路由复用」、`internal/cognition/router.go`（调用方非零预算优先）、cognition contracttest stub 模式；完成标准：stub 适配器下 修复成功/归一化验证强制/失败升级 L3 单测通过。可由 sub-agent 独立完成。
- [x] 4.2 实现 L3 编排：构造 `RepairSubflow` 信封（`subflow_ref` + 结构化 error + multimodal_ctx）经 `Router.Dispatch`；接回 `ActionGraphPatch` 交 2.1 事务性应用；接受后经注入的重试回调执行修复子流程验证；护栏检查（每 Run 预算/L3 次数）前置于请求发起；上下文输入：spec「L3 子流程重规划」、design D4、Open Questions 的 `subflow_ref` 寻址确认（实施首任务与 M1 action_graph 约定对齐）；完成标准：stub 适配器下 修复成功/非法 patch 拒绝/次数超限不发请求 单测通过。依赖 2.1、4.1 的信封构造基建。
- [x] 4.3 实现升级人工与 Deprecated：L3 失败/护栏耗尽 → 经 Router human fallback 路径产生 `EscalationEvent`（含 run_id/失败步/原因）→ `TransitionStatus(published → deprecated)`；无驱动配置时 L2/L3 需求直接落 human fallback（复用 Router 既有降级，本包零特判分支）；上下文输入：spec「升级人工与 Deprecated 处置」、`internal/cognition/adapter_human.go`；完成标准：三级皆败 deprecated 且版本可查/无驱动直升人工且零 LLM 调用 单测通过。依赖 4.2。

## 5. Hook 注入与跨 change 集成（受实施 gate 约束）

- [x] 5.1 【跨 change 实施 gate 清单】逐项确认并记录：(a) M1 `replay-interpreter-zero-token` 实现落地（`SelfHealHook` 接口在 `internal/interpreter/ports.go` 实际冻结、失败上下文与重试路径可用——当前 `internal/interpreter` 为 22 行占位）；(b) M2 `multimodal-sensing` 的融合重定位原语与认知上下文打包器实现落地（当前 `internal/sensing` 不存在）；(c) M2 `locator-repository` 的三方映射/归一化与 `PromotionPlan`/`ReplacementPlan` 构造实现落地（当前 `internal/locator` 为占位）。gate 满足前，第 1–4 节全部以 fake/stub 依赖先行（本 tasks 已按此拆分）；5.2–5.5 逐项按其 gate 解锁。
  - 实施期确认记录（2026-07-11）：(a) 满足——`replay-interpreter-zero-token` 已归档实现，`SelfHealHook`/`HealRequest`/`HealFix` 冻结于 `internal/interpreter/ports.go`，失败分流与重试路径在 `assert.go` `tryHeal` 可用；(b) 满足——`multimodal-sensing` 已归档实现，`internal/sensing` 提供 `Fuser`（`DeterministicFuser`）与 `Packer`；(c) 满足——`locator-repository` 实现落地（`internal/locator` 映射/归一化/计划/统计俱全），契约测试向量导出于 `internal/locator/contracttest`。三项 gate 全部满足，5.2–5.5 解锁为真实接线。
- [x] 5.2 （gate: 5.1a）实现 `SelfHealHook` 接口适配：按 M1 实现期冻结的签名把协调器接到 hook（失败步意图 + 定位器束 + 多模态上下文 → 修复定位器/判据），签名与语义偏离回 M1 change 流程；在 daemon 装配层注入 interpreter，不改解释器主体与构造签名；完成标准：注入后 `on_fail=heal` 分流进协调器、未注入回 M1 退化 fail 的集成测试通过。
  - 实施记录：`internal/selfheal/hook.go`（NewHook 适配 HealRequest↔StepFailure）+ `wire.go`（sensing/locator/shadow/BrowserNode 组合面）。daemon 目前无回放 Run 入口（RUN 编排属 M4 `orchestration-governance`），装配以 wire.go 组合面 + `test/integration/selfheal_hook_test.go` 的装配形态为准，不在 main.go 留死代码；M4 接管 Run 编排时按该形态注入。计量语义按本 change spec「Token 计量边界」裁决：hook 不写 `HealFix.TokenCost`（回放 token_cost 恒 0），heal token 由协调器 `HealTokens()` 单独计量。
- [x] 5.3 （gate: 5.1b）L1/L2 接线真实 sensing：融合原语替换 fake、打包器替换 fake（含自愈触发的按需重通道采集）；完成标准：构造漂移页上 L1 真实融合恢复集成测试通过，L2 信封的 multimodal_ctx 含 artifact 引用且脱敏。
- [x] 5.4 （gate: 5.1c）L2/回写接线真实 locator：正向映射/归一化/计划构造替换 fake，契约测试复用 locator-repository 导出的映射测试向量（唯一翻译层语义单源）；完成标准：归一化契约测试与计划-回写闭环（计划 → 应用 → `ComputeDiff` 一致 → `RegisterVersion` 成功）集成测试通过。
- [x] 5.5 （gate: 5.1a+b+c 全部满足）SC7 e2e：对一个 published 技能在本地构造页人为制造三类漂移——改 class/id（L1）、控件换形态/文案改（L2，stub 或真实 healer）、流程多一步（L3）——各自触发对应级修复、回写升版、状态处置；随后对新版本再次回放断言 0 Token 直接命中；完成标准：spec「M2 里程碑验收（SC7 三级自愈闭环）」三个 scenario 全部通过（`go test -tags=integration`）。

## 6. Parallelization Plan

- [x] 6.1 主 agent 顺序完成 1.1（包骨架、注入接口面、错误类型与 level 枚举是全部切片的共享契约），作为包内并发 gate；不并发。
- [x] 6.2 gate 通过后并发派发四个独立切片：sub-agent A = 1.2 + 1.3（状态机与护栏计量）、sub-agent B = 第 2 节（回写与 patch 事务性，内部按 2.1→2.2→2.3 顺序，2.4 可插空）、sub-agent C = 第 3 节（L1，内部 3.1→3.2/3.3）、sub-agent D = 第 4 节（L2/L3/升级，内部 4.1→4.2→4.3）；共享上下文文件：proposal.md、design.md、specs/self-heal/spec.md、`internal/cognition/port.go`+`router.go`+`audit.go`、`pkg/skillpkg/diff_types.go`+`semver.go`、`internal/registry/registry.go`、上游两个 M2 change 的 specs；允许编辑范围：A 限 `internal/selfheal/state*`/`budget*`，B 限 `internal/selfheal/writeback*`/`patch*`，C 限 `internal/selfheal/l1*`，D 限 `internal/selfheal/l2*`/`l3*`/`escalate*`，均禁止改 1.1 冻结的注入接口与枚举（需改先回主 agent 决策）；预期产出：实现 + 对应 scenario 单测（fake/stub 依赖）；主 agent 汇总方式：合并后统一 `go build ./... && go test ./internal/selfheal/...` 解决冲突。
- [x] 6.3 跨 change 实施 gate（如实标注，与 5.1 对应）：本 change 的第 1–4 节纯逻辑切片**无 M1/M2 实现依赖，可立即动工**（分级状态机、预算护栏、patch 校验应用、回写编排全部基于 M0 已实现的 skillpkg/registry/cognition + fake 上游）；第 5 节按 gate 解锁——5.2 依赖 M1 `replay-interpreter` 实现、5.3 依赖 `multimodal-sensing` 实现、5.4 依赖 `locator-repository` 实现、5.5（SC7 e2e）依赖三者全部落地；gate 满足顺序不确定时按 5.3/5.4 先到先接、5.2 与 5.5 由主 agent 顺序完成（涉及 daemon 装配与 e2e 环境，不并发）。
- [x] 6.4 测试矩阵起草（漂移用例分类 × 期望级别、护栏边界用例、不变量守护用例枚举）可由 sub-agent 先行完成，主 agent 审核后纳入各切片与第 7 节。
  - 矩阵（主 agent 起草并已纳入切片任务书与第 7 节）：漂移×级别——改 class/id 且 AX 特征不变→L1 融合恢复；容器挪位/元素改名→L1 AX 子树 diff；控件换形态/文案改→L1 置信不足升 L2；流程多一步→L2 无法单步修复升 L3 patch；三级皆败→升级人工+deprecated。护栏边界——每 Run 预算耗尽不发认知请求、L3 次数上限不发 RepairSubflow、信封 budget_tokens 非零携带、实报超预算结果仍采用但止损后续请求、L1-only heal token==0。不变量——I-4（L1 零 Cognition、token_cost 恒 0、静态 import 隔离）、I-6（无驱动 L1 可用/L2 直升人工零 LLM）、I-2（patch 时序字段拒收）、I-5（信封/留痕无明文）。

## 7. Architecture Verification

- [x] 7.1 不变量 I-4 静态校验：lint/static check 断言 `internal/interpreter/**` 不 import `internal/selfheal` 与 `internal/cognition`（hook 接口反向注入，编译期隔离不被本 change 破坏）、`internal/selfheal/**` 对 Agent 的调用点仅 `cognition.Router.Dispatch`（无适配器/LLM SDK 直连 import）；可由 sub-agent 并发实现。
- [x] 7.2 不变量 I-4 守护测试（heal token 与回放计量）：L1-only 修复的 Run 断言 heal token == 0 且解释器 `token_cost == 0`（gate 同 5.2，落地前以 fake hook 环境先行）；L2 修复的 Run 断言 `TokenUsage` 只出现在 cognition `AuditEntry` 与 heal 计量、解释器 `token_cost` 仍为 0（回放路径计量不被自愈污染）；对应 spec「Token 计量边界（I-4）」。
- [x] 7.3 不变量 I-6 守护测试：`cognition.adapters` 为空且无任何 LLM 密钥环境——L1 完整可用（融合原语照常、无外部依赖错误）；L2/L3 需求经 human fallback 直接升级人工（`EscalationEvent` 产生、审计留痕、进程不崩溃、LLM 调用次数为 0）；对应 spec「升级人工与 Deprecated 处置」。
- [x] 7.4 不变量 I-2 守护测试：修复后重试经 `BehaviorSynthesizer` 重采样（两次执行非逐帧相同序列，gate 同 5.2）；L3 patch 产物含 `delay_ms`/`trajectory` 等时序字段时被 skillpkg 校验拒绝、回写不发生；对应 spec「回放期拟人不变（I-2）」。
  - 实施记录：时序字段拒收由 `patch_test.go` + `l3_test.go`（严格解码第一道防线 + skillpkg 校验第二道）覆盖；修复重试与验证/重试执行均经 `BehaviorSynthesizer.Perform`（解释器 `runActionOnce` 与 `wire.go` ContractRetrier 同一路径），重采样语义由 M1 既有守护 `TestI2TwoReplaysResampleTiming` 机器锁定，本 change 未引入任何逐帧/固定时序旁路（类型层面 HealFix/levelOutcome 无时序字段）。
- [x] 7.5 不变量 I-5 守护测试：含 `%vault:...%` 引用与密码输入框的失败步触发 L2——发往 stub 适配器的信封全部文本通道无明文（打包器 + Router Sanitizer 双防线各自独立断言）；`heal_history.change`、`EscalationEvent`、`AuditEntry` 序列化中无明文机密（否定用例）；对应 spec「自愈上下文脱敏（I-5）」。
- [x] 7.6 契约测试（跨 change 接口锁定）：hook 语义契约（移交失败上下文 → 接回修复 → 重试，未注入退化 fail）；locator 映射测试向量复用（5.4）；计划-diff-回写闭环（`PromotionPlan`/`ReplacementPlan`/patch → `ComputeDiff` 一致 → `CheckVersionIncrement` 通过 → patch 版必附 `heal_history` 条目）；cognition 信封合法性（`request_type` 与 payload/return_schema 匹配，经 `Router.Dispatch` 的 validateDispatchEnvelope）。可由 sub-agent 并发实现。
- [x] 7.7 状态处置与事务性验证：patch 版凭据发布路径（design D7）、L3 版影子回放门禁失败回退 draft 且原 published 版仍可回放、非法 patch 全流程零写入（registry 版本数不变断言）、回写失败不影响本 Run 产出（Risks 缓解验证）。
- [x] 7.8 e2e（对齐 SC7，gate 同 5.5）：人为改 DOM 三类漂移 → 三级自愈 → 回写升版 → 下次回放 0 Token 直接命中；连同 `multimodal-sensing` 的 canvas/shadow 采集集成（其 tasks 7.7）构成 SC11 验收报告。
  - 实施记录：`test/integration/selfheal_sc7_test.go` 三个 scenario 全过（`go test -tags=integration`）；multimodal-sensing 的 canvas/shadow 采集集成已随其 change 归档（`test/integration/multimodal_sensing_test.go`），两者合并构成 SC11 自愈侧验收证据。
- [x] 7.9 回滚验证：撤除 daemon 装配层的 hook 注入后，解释器回 M1 "heal 退化 fail" 语义且 `go build ./...`/既有测试全绿；移除 `internal/selfheal/` 包无持久化副作用；已回写版本与 `heal_history` 按 registry 契约保留可查（对应 design Migration Plan）。
  - 实施记录：`TestHookAbsentKeepsM1FailSemantics` 验证未注入即回 M1 退化语义且注册表零新版本；`internal/selfheal` 无自有持久化（回写只经 `registry.RegisterVersion`，统计 fire-and-forget 经 locator Store）；deprecated/回写版本保留可查由 `TestNoDriverL1WorksAndEscalatesHuman` 与 registry 既有契约测试覆盖；全仓 `go build ./...` 与既有测试全绿。
