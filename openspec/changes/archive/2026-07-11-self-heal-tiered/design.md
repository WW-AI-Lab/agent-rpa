## Context

蓝图 02 §5 定义了分级自愈的核心思想：成本递增、能低成本解决就绝不升级、修复必回写。M2 的另两个 change 与 M0/M1 已把全部素材备齐：M1 `replay-interpreter-zero-token` 冻结了 `SelfHealHook` 挂载点（触发条件、失败上下文契约、未注册退化 fail）；`multimodal-sensing` 提供确定性融合重定位原语（L1 能力来源，蓝图 12 §5）与认知上下文打包器（L2/L3 的 `multimodal_ctx` 来源）；`locator-repository` 提供三方映射唯一翻译层与 `PromotionPlan`/`ReplacementPlan` 构造（只构造不回写，版本序列唯一写入者显式让渡给本 change）；M0 `internal/cognition` 已实现 Router（attached/detached/human-fallback 三分支 + 脱敏 → 能力裁剪 → Invoke → schema 校验 → 写动作护栏 → 审计的单点编排，`RequestType.Category()` 已把 `relocate`/`repair_subflow`/`validate` 归 healer 类）、`AuditEntry`/`EscalationEvent`/`HumanEscalationAdapter`；`pkg/skillpkg` 已实现 `ComputeDiff`/`RequiredBump`/`CheckVersionIncrement`（patch 版本必附 `heal_history` 条目的规则已在 semver 实现中机器强制）与 `HealRecord{At, Step, Level, Change, Version}`（`Level` 为 string 预留）；`internal/registry` 已实现 `RegisterVersion`（唯一写入口、校验拒收、diff 原子持久化）与状态机（`draft → trialing → published → deprecated`，`trialing → published` 需影子回放凭据）。`internal/selfheal` 目前为空白占位，本变更从零设计该包的接口面，把上述能力编排为 SC7 闭环。

约束（不可违背）：

- **I-4**：回放/批量期底座零 LLM 调用。自愈语境下的准确表述：回放路径自身 `token_cost` 恒为 0 且不被自愈污染；L1 纯确定性 0 Token；L2/L3 Token 只发生在 Agent 侧、经 cognition 审计计量；heal token 单独计量且可断言（L1-only 修复全程 0 Token）。
- **I-6**：底座不内置 Agent。无任何驱动时 L1 仍完整可用，L2/L3 优雅升级人工；认知只经 Cognition Port 委托，本包不直连适配器/LLM。
- **I-2**：自愈只改"选哪个元素/判据"；修复重试与后续回放仍经 `BehaviorSynthesizer` 重采样；回写产物过 skillpkg I-2 校验（无轨迹/时序字段）。
- **I-5**：自愈上下文经打包器脱敏 + Router Sanitizer 双防线；`heal_history`/升级事件/审计留痕只见 `%vault:...%` 占位。
- **I-1**：候选验证与重试经解释器/`BrowserNode` 契约路径，本包不感知具体驱动库。
- **M1 接口冻结**：`SelfHealHook` 的接口与"未注册退化 fail"语义归 `replay-interpreter` 拥有；`internal/cognition/port.go` 注释明确"不得扩此接口"。

stakeholders / 下游：M2 里程碑验收（SC7 直接载体、SC11 自愈侧半边）；`batch-parameter-template`（M4，无人值守批量依赖 detached 自愈）；`orchestration-governance`（M4，接管 HEAL_EVENT 持久化、护栏配置化与 trust_score 计算）；`replay-interpreter`（M1，hook 的实现方）；`multimodal-sensing` / `locator-repository`（M2，被本 change 消费，其接口契约由本 change 的契约测试反向验证）。

## Goals / Non-Goals

**Goals:**

- 实现 `SelfHealHook` 并注入 interpreter：分级状态（级别、预算、L3 次数、修复历史）归自愈协调器，解释器无感知、主体零修改。
- 实现 L1 本地重定位：束外恢复（融合原语 + DOM/AX 子树 diff），毫秒级预算与尝试上限，候选经实际验证，0 Token、无 Agent 依赖。
- 实现 L2/L3 认知编排：经 `cognition.Router` 发 `Relocate`/`RepairSubflow` 信封（打包器构造 multimodal_ctx、locator-repository 映射/归一化、显式预算）；L3 patch 的事务性应用（全量校验通过才接受，无半写版本）。
- 实现回写升版编排：计划/patch → 新版本文档 → `RegisterVersion` → `HealRecord{level ∈ L1|L2|L3}` → 状态门禁处置 → skill diff 审计 → 统计知会。
- 实现预算护栏与 heal token 计量：每步/每 Run 上限、L3 次数上限、L1-only 0 Token 断言机制。
- 实现升级人工与 Deprecated：复用 cognition Escalation 路径与 registry 状态机。

**Non-Goals:**

- 不实现融合打分、采集编排、上下文打包本体（属 `multimodal-sensing`，本 change 只消费）。
- 不实现定位器映射、重排、计划构造本体（属 `locator-repository`，本 change 只消费与执行回写）。
- 不重写认知路由、适配器、脱敏、schema 校验、写动作护栏（复用 `internal/cognition` 既有实现）。
- 不做行为合成本体（M3）；不做 RUN/HEAL_EVENT 持久化、审批流、护栏配置化治理（M4）；不做 trust_score 计算与更新（M4，见 D8）；不新增 Agent 适配器（M5）。
- 不修改 `SelfHealHook` 接口、`Registry` 接口、`Port`/`Router` 接口、任何 proto。

## Architecture Assessment

### Existing Design Reuse

- **`replay-interpreter`（M1）**：`SelfHealHook` 挂载点、失败上下文契约、重试执行路径（含 `BehaviorSynthesizer` 重采样）全部复用；本 change 只提供 hook 实现。解释器的"束内依 rank 依序尝试"逻辑不动，L1 从束外接力（见 D2）。
- **`multimodal-sensing`（M2）**：L1 直接消费其融合重定位原语（其 design D4 已保证确定性与冲突标注；其 tasks 4.3 已把"L1 判定阈值由 self-heal 拥有"写入接口契约）；L2/L3 消费其打包器（脱敏、artifact 引用、AgentCaps 裁剪已在其 spec 冻结）；自愈触发的重通道采集经其"自愈触发按需重通道"既有语义。
- **`locator-repository`（M2）**：`failed_locators` 正向映射与返回束归一化经其唯一翻译层（其 spec 明文"self-heal-tiered MUST 经本 capability 转换"）；`PromotionPlan`/`ReplacementPlan` 由其构造并保证与 `ComputeDiff` 一致、bump=patch、产物过校验；其导出的映射测试向量供本 change 契约测试复用。
- **`cognition-port`（M0 已实现）**：Router 三分支路由、预算注入（调用方显式设置优先）、Sanitizer、ReturnValidator、写动作护栏、`AuditEntry` 计量、`EscalationEvent` 与 `HumanEscalationAdapter` 全部复用；`Relocate`/`RepairSubflow` 信封与返回类型是 M0 冻结契约，本 change 是其预期消费方。
- **`skill-package` + `skill-registry`（M0 已实现）**：`skillpkg.Validate`（patch 事务性校验的执行者）、`ComputeDiff`/`RequiredBump`/`CheckVersionIncrement`（升版档位与 heal_history 强制）、`HealRecord` 类型、`RegisterVersion`（原子写入）、`TransitionStatus`（状态门禁）、`ShadowReplayEvidence`（发布凭据形状）全部复用。
- **`shadow-replay`（M1）**：L3 结构性版本的发布门禁复用其"确定性回放 + 全断言通过才 published"能力，不自建第二套门禁执行。
- **测试模式**：沿用 M0/M1 确立的纯逻辑单测、不变量守护测试（静态 import 校验 + 运行时断言）、cognition contracttest 的 stub 适配器模式、内存 SQLite。

无法复用、需本变更新建的：分级状态机与协调器、L1 束外恢复编排（含 DOM/AX 子树 diff 的等价元素查找）、L2/L3 信封构造与结果验证编排、patch 事务性应用、回写升版编排、护栏与 heal token 计量——这些是"自愈编排"的本体，代码库中无既有实现。

### Boundaries and Ownership

- **capability 归属**：`self-heal`，代码位置 `internal/selfheal/`（协调器/状态机、L1、L2/L3 编排、patch 应用、回写、护栏计量分文件同包）。
- **调用关系**：`internal/interpreter` →（hook 接口）→ `internal/selfheal` → { `internal/sensing`（融合原语/打包器/采集）、`internal/locator`（映射/归一/计划）、`internal/cognition.Router`（L2/L3/升级）、`internal/registry`（回写/状态）、`pkg/skillpkg`（校验/diff/semver）}。**无调用边**：`internal/selfheal` → 具体 Agent 适配器（只经 Router，I-6）；`internal/selfheal` → 驱动库（候选验证与重试经解释器回调/BrowserNode 契约，I-1）；`internal/interpreter` → `internal/cognition`（M1 编译期隔离不变——LLM 依赖只进 selfheal，经 hook 接口与解释器解耦）。
- **数据/状态所有权**：Run 内自愈状态（当前级别、已耗 heal token、L3 次数、per-step 修复记录）归协调器，进程内、Run 结束即释放；技能版本序列与 `heal_history` 的写权归本 change（经 registry，locator-repository design D6 显式让渡）；`token_cost` 归解释器 RunContext（本包不触碰）；Agent 侧 token 账目归 cognition AuditRecorder。
- **失败/超时/取消/并发/资源释放**：L1 受时间预算（ctx deadline + 尝试上限）；L2/L3 超时经 ctx 传递给 Router/适配器；协调器任一级失败按状态机升级，全级失败以结构化错误回 hook（解释器按 fail 中止）；回写失败（RegisterVersion 拒收）不影响本次 Run 已完成的修复执行，但记入审计并降级为"修复未沉淀"告警（见 Risks）；单 Run 内自愈顺序执行（同一时刻至多一个失败步在自愈）；跨 Run 协调器实例互不共享状态。
- **一个 Run 内多次自愈**：允许（不同步各自走 L1 起点），但共享每 Run 预算与 L3 次数护栏；同一步在同一 Run 内修复后再失败不重复自愈（直接升级），防振荡。

### Options and Rationale

- **分级状态机的归属：selfheal 协调器 vs interpreter vs 独立 orchestrator**——选择**协调器（`internal/selfheal`）拥有 Run 内自愈状态**。解释器持有会破坏 M1 冻结的"解释器主体不改、构造不接受 Cognition 依赖"边界，且把 I-4 的编译期隔离搅浑；提前上收到 orchestrator 属 M4 治理范畴的 speculative 设计——M2 的自愈状态生命周期与单次 Run 严格同构，进程内结构即够。hook 的调用栈天然提供"每次失败步进入、修复或放弃后退出"的作用域，协调器在其中维护跨步累计量（预算/次数）。
- **L1 束外恢复与解释器束内尝试的职责切分**——解释器负责"束内依 rank 依序尝试"（M1 spec 已冻结该 requirement），全 miss 才进 hook；L1 因此定义为**束外恢复**：仅做既有束表达之外的重找（融合原语交叉印证 + DOM/AX 子树 diff）。否决"L1 内重放束"：重复解释器已做的事，浪费毫秒级预算且模糊两个 capability 的失败语义（束 miss 是触发条件，不是 L1 的工作项）。断言失败但定位命中的 heal（`on_fail=heal` 且元素在）同样先走 L1：此时融合原语用于判断"命中的是否已非目标元素"（漂移到同类元素），判据修复不出 L1 能力面的按需部分，无法本地判定即升 L2。
- **L1 成功的回写形态：一律 PromotionPlan vs 按候选来源分流**——按来源分流。束内定位器其实可用（如低 rank 的 visual 命中而高 rank css 失效）→ `PromotionPlan`；束外恢复出的新元素需要新定位表达 → 经 locator-repository 归一化构造 `ReplacementPlan` 新增（rank 取梯度先验）。两者均为 patch 级，与蓝图 02 §5"L1 成功把命中定位器提前"兼容且覆盖束外情形。
- **patch 应用的事务性**——三段闭环：(1) 应用于内存副本（原文档不可变）；(2) `skillpkg.Validate` 全量校验 + `ComputeDiff`/`RequiredBump` 计算，任一失败即丢弃副本、判 L3 失败，技能包与注册表零触碰；(3) 修复子流程实际重试成功后才 `RegisterVersion`——注册表本身保证"校验失败拒收且不产生任何记录"“版本写入与 diff 计算同一事务"，半写版本在两层上都不可能。否决"先写版本再验证"：验证失败需要删版本，而 registry 契约禁止物理删除（deprecated 保留），会留下垃圾版本序列。
- **预算护栏的配置面：复用 cognition 段 vs 新增 config 顶层段**——复用 + 常量。L2 每步预算即 `cognition.default_healer.budget_tokens_per_step`（`internal/cognition/config.go` 已解析落 `DriverRef.BudgetTokens`，蓝图 10 §6 原生语义就是"脱离模式 healer 每步预算"）；attached 模式下 Router 不注入驱动预算，故协调器 MUST 在信封上显式设置 `constraints.budget_tokens`（Router 尊重调用方非零值），使护栏对两种在场性一致生效。每 Run 总预算与 L3 次数上限是自愈策略而非驱动属性，塞进 cognition 段会污染其"驱动装配"语义；而 `openspec/specs/config/spec.md` 的顶层段集合是 spec 冻结面（未知顶层 key 报错），新增 `selfheal` 段需要 MODIFIED delta——为两个 M2 期不需要用户调节的数值动配置契约不成比例。故 M2 以包内保守常量冻结，配置化连同 HEAL_EVENT 治理一并留 M4（届时按 M4 的配置治理方案统一开段）。
- **L2 预算超限的判定**——预算传递给 Agent 是适配器契约（`Constraints.budget_tokens`），但 Agent 实报用量（`Result.Usage`）可能超预算。协调器在收到结果后把实报用量计入每 Run 累计；累计超限即不再发起后续认知请求。否决"超限即拒用本次结果"：结果已产生、token 已花，弃用只会再花一次，与 R3 的止损目标背道而驰。
- **HealRecord.Level 枚举化：ADDED 进 self-heal spec vs MODIFIED skill-package**——选择 **ADDED 进 self-heal 自身 spec**。`skill-package` 的 provenance requirement 只约束字段存在性（`level` 为自由 string），不约束取值；取值集合本质是"生产者写什么"，而本 change 是 `heal_history` 的唯一生产者——在生产者侧定义 `L1 | L2 | L3` 枚举与 `locator-repository` 兑现 `Locator.strategy` 委托同构（消费既有自由度而非修改契约）。否决 MODIFIED skill-package：会把校验器职责扩大到取值校验，牵动 M0 已归档 spec 与既有校验实现，且未来若增 `L0`/人工修复档还要再改 schema 契约；生产者侧枚举化收益相同、影响面最小。
- **回写版本的状态处置：修复 Run 作为 patch 版凭据 vs 一律走影子回放 vs 留 draft**——分档处置（见 spec「回写版本状态处置」）。patch 版（L1/L2）：修复成功且 Run 余下断言全过，本次 Run 就是对新版本动作图的一次全断言通过的确定性执行（patch 只改定位器优先序/表达，图不变），以其为影子回放等价凭据经 `TransitionStatus(trialing → published, evidence)` 快速发布——SC7 的"下次回放 0 Token 直接命中"依赖新版本立即可解析。L3 版（minor/major）：结构变了，"本次侥幸成功"与"可确定性复现"必须区分（蓝图 02 §1 Trialing 门禁的存在理由），MUST 过 `shadow-replay` 真门禁。否决"一律留 draft 等人工发布"：阻断 SC7 闭环，把自愈退化为建议系统。否决"patch 也跑影子回放"：多一次全量回放的时延成本，而 patch 版的图与断言与刚刚全过的 Run 完全一致，增量信息为零——保留为可选加严策略（M4 治理可配）。

### Quality Attributes

- **性能**：L1 毫秒级预算内完成（融合原语纯内存计算 + 一次按需快照采集）；正常回放路径零自愈开销（hook 只在失败步触发，与 sensing 的"回放正常路径零多模态开销"叠加成立）。
- **可测试性**：分级状态机、护栏判定、patch 应用、版本号/HealRecord 构造均为纯逻辑，可用 fake 依赖（stub 融合原语、stub Router、内存 registry）离线单测；L2/L3 编排用 cognition contracttest 的 stub 适配器模式；不变量转为守护测试（见 tasks Architecture Verification）。
- **可靠性**：任一依赖故障有明确降级——sensing 采集失败判 L1 失败升 L2；locator 归一化全非法判 L2 失败升 L3；Router 无驱动降级 human fallback；registry 回写失败不回滚已成功的修复执行（本 Run 产出不受影响），记审计告警。
- **安全（I-5）**：脱敏依赖打包器 + Router Sanitizer 双防线，本包不自建第三套规则；升级事件与 heal 留痕的脱敏以否定用例守护。
- **可观测性**：每级尝试/结果/耗时/预算消耗产生结构化记录（进程内 + AuditEntry 已有面），供 M4 HEAL_EVENT 持久化直接采集；skill diff 与 `heal_history` 提供事后审计链。
- **可维护性**：L1/L2/L3 各为独立子组件、共享同一状态机接口，未来增档（如 L0 缓存判定）只加状态不改编排骨架。

### Complexity and Exceptions

- 新增 `internal/selfheal/` 一个包属**当前真实复杂度**：SC7 是 M2 里程碑验收本体，roadmap DAG 中四个上游 change 的能力汇聚点，非投机设计。控制方式：本包只做编排，不含打分/映射/路由/存储算法本体（全部消费上游 capability）；公开接口面限定为 hook 实现构造器 + 护栏/计量查询。验证方式：不变量守护测试 + 与三个上游的契约测试 + SC7 e2e。回滚方式：撤除注入即回到 M1 "heal 退化 fail" 语义，无持久化 schema、无协议新增，已回写的版本按 registry 语义保留可查。
- 不新增第三方依赖、不新增持久化表、不新增跨进程协议、不新增配置顶层段。

## Decisions

- **D1：Run 内分级自愈状态机归 `internal/selfheal` 协调器拥有，解释器无感知。** 替代方案：解释器持有状态——否决，破坏 M1 冻结边界与 I-4 编译期隔离；上收 M4 orchestrator——否决，状态生命周期与单 Run 同构，提前上收是 speculative 设计。
- **D2：L1 定义为束外本地恢复（融合原语 + DOM/AX 子树 diff），不重放束内尝试；候选必经实际定位与断言验证。** 替代方案：L1 内重放定位器束——否决，解释器已做且 M1 spec 冻结了束内依序尝试职责，重复消耗毫秒级预算。
- **D3：L1 成功按候选来源分流回写——束内命中走 `PromotionPlan`，束外新表达经归一化走 `ReplacementPlan` 新增；均为 patch 级。** 替代方案：一律 Promotion——否决，束外恢复出的元素在束内无既有表达，无可提升对象。
- **D4：L3 patch 事务性 = 内存副本应用 → skillpkg 全量校验 → 重试执行验证 → `RegisterVersion` 原子写入；任一环失败零写入。** 替代方案：先注册后验证——否决，registry 禁止物理删除，失败会留下垃圾版本。
- **D5：L2 每步预算复用 `cognition.default_healer.budget_tokens_per_step` 且由协调器在信封显式携带（attached/detached 一致生效）；每 Run 总预算与 L3 次数上限为包内保守常量，配置化留 M4。** 替代方案：新增 `selfheal` config 顶层段——否决，需 MODIFIED config spec，为 M2 期无需用户调节的两个数值动契约不成比例；塞进 cognition 段——否决，自愈策略非驱动装配语义。
- **D6：`HealRecord.level` 取值集合 `L1 | L2 | L3` 以 ADDED requirement 定义在 self-heal 自身 spec（生产者侧枚举化），不 MODIFIED `skill-package`。** 替代方案：改 skill-package schema 校验——否决，牵动 M0 归档契约与校验器职责，收益为零（本 change 是唯一生产者）。
- **D7：回写版本状态分档处置——patch 版以修复成功的 Run 为影子回放等价凭据快速 `published`；L3 minor/major 版必过 `shadow-replay` 真门禁，失败回退 draft 并升级人工。** 替代方案：一律留 draft——否决，阻断 SC7"下次回放 0 Token 直接命中"；patch 也跑影子回放——保留为 M4 可配加严策略，M2 默认不跑（增量信息为零）。
- **D8：trust_score 联动整体留 M4，本 change 不写 trust_score。** 蓝图 02 §7 的信任分公式需要"连续成功回放数、近期自愈频率、断言覆盖率"三路输入，前两者依赖 M4 的 RUN 持久化才有可靠数据面；M2 拍一个残缺公式做"最小更新"会让 M4 背负兼容既有分值语义的负担。`heal_history`（版本内、随包持久化）已完整记录自愈事实，M4 可回溯计算，不损失任何数据。替代方案：L3/deprecated 时做一次固定减分——否决，deprecated 状态本身已表达失效，减分无消费方。
- **D9：L2/L3 一律经 `cognition.Router.Dispatch`，本包零路由逻辑、零适配器感知。** 替代方案：selfheal 直连 default_healer 适配器——否决，绕过脱敏/裁剪/护栏/审计单点编排，直接违反 I-5/I-6 与 cognition-port spec 的"MUST 经该接口发起"。
- **D10：同一步在同一 Run 内修复后再次失败不重复自愈，直接升级人工。** 替代方案：允许重入自愈——否决，修复后即失败说明页面处于自愈无法收敛的状态（A/B 抖动、风控变形），重入只会烧预算（R3），防振荡优先。

## Risks / Trade-offs

- [L1 判定阈值（置信下限、时间预算、尝试上限）标定不当：过松→误修复错误元素，过紧→L1 覆盖率低、Token 上升] -> 阈值集中常量定义、保守取值（宁可升 L2 不误点）；候选必经断言验证兜底误修复；命中率数据经 locator-repository 统计沉淀，M4 治理再标定。
- [修复 Run 作为 patch 版发布凭据弱于真影子回放（防伪与覆盖度）] -> patch 版动作图与断言与刚通过的 Run 逐字一致，风险限于"同输入侥幸"；registry 凭据防伪本就留 M4（其 design Open Questions）；M4 可配置"patch 版也过影子回放"加严。
- [Agent 返回的 patch 语义正确但破坏参数化（如把 `${inputs.query}` 写死为常量）] -> skillpkg 校验覆盖绑定语法与 io 一致性；RequiredBump 对 io 变化强制 minor/major 升档暴露该类改动；diff 供人工 Review；写死常量导致的行为收窄由影子回放门禁部分拦截，残余风险记入 M4 治理（patch 语义审查）。
- [自愈期间页面继续漂移（修复与验证之间 DOM 再变），验证结果失真] -> 每级验证前经 sensing 重新采集对齐快照；同步防振荡（D10）保证不无限追赶；最终以升级人工止损。
- [回写失败（如版本并发冲突）导致修复成果丢失] -> 修复执行结果不依赖回写（本 Run 照常完成产出）；回写失败记结构化告警，下次回放同样漂移会再次触发自愈（幂等重建），只损失一次自愈成本。
- [每 Run 常量护栏对长批量 Run 可能过紧/过松] -> 常量按"单技能单 Run"保守标定；批量场景的 Run 粒度与护栏配置化是 M4 `batch-parameter-template`/治理的显式输入，本 change 在接口上把护栏参数化（构造注入），M4 只改装配不改逻辑。
- [三个上游 change（M1 interpreter、M2 sensing/locator）实现未落地，接口衔接可能漂移] -> 纯逻辑切片全部以 fake 依赖先行（tasks 明确 gate）；hook 签名以 M1 实现期冻结为准并以契约测试锁定语义；映射语义复用 locator-repository 导出的测试向量，单源防漂移。

## Migration Plan

全新能力，无存量迁移。随 `praxisd` 二进制包含 `internal/selfheal/`；注入 interpreter 的装配在 daemon 装配层完成（不注入即回 M1 语义）。回滚：移除注入与 `internal/selfheal/` 包——解释器回到 "heal 退化 fail"，无数据库 schema 变更、无配置变更；已回写的技能版本与 `heal_history` 按 registry 契约保留可查（不损坏数据，仅停止产生新回写）。

## Open Questions

- L1 时间预算与尝试上限初值（初值：预算 ≤200ms、候选尝试 ≤3）与 L1 置信阈值，实现期以构造漂移用例校准后冻结为常量，不阻塞本变更。
- 每 Run 自愈 Token 总预算与 L3 次数上限的保守初值（初值：总预算 = 4 × budget_tokens_per_step、L3 ≤ 1 次/Run），M4 配置化时复核。
- `RepairSubflowInput.subflow_ref` 的技能包内定位语法（节点 id 区间 vs 子图引用）需与 M1 实现期的 action_graph 寻址约定对齐，实施首任务确认。
- 断言判据修复（非定位漂移、`on_fail=heal` 的断言本体过期）在 L2 的返回通道：`Relocate` 返回是 `LocatorBundle`，判据修复可能需 `Validate`/`RepairSubflow` 承载；M2 先按"判据失效 → L3 patch 断言"处理，若实施期发现高频单断言修复需求，回 change 流程评估。
