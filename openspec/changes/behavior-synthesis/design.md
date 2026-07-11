## Context

蓝图 03 §5 定义了行为合成器的核心思想：反机器人已进入行为生物特征层，动作动力学必须像人，且"记录做什么、重合成怎么做"——回放期从模型重采样而非复刻探索轨迹。M1/M2 已把这条能力的两个接缝冻结但都只填了占位：

- **控制面接缝**：`replay-interpreter-zero-token` 在 `internal/interpreter/ports.go` 冻结 `BehaviorSynthesizer interface { Perform(ctx, client browsernode.BrowserNodeClient, target Target, act Action) error }`；`Action` 只含 `Type/Intent/Hint/Text/SecretRef/Option`，类型层面无任何轨迹/时序字段。`synth.go` 的 `placeholderSynthesizer` 从 `behavior_hint` 档位采样 `tremor/wpm` 两参、每次 `Perform` 独立采样、经契约拟人原语执行；`engine.go` 的 `NewInterpreter(synth, ...)` 在 `synth == nil` 时回落 `NewPlaceholderSynthesizer(-1)`。
- **驱动面接缝**：`transport-driver-cdp-t2` 在 `drivers/driver-cdp/driver_cdp/behavior.py` 冻结 `BehaviorSynthesizer` Protocol（`sample_pointer_path`/`sample_typing`/`sample_scroll`）与 `PointerSample`/`KeySample`/`ScrollSample` 采样点类型，并提供 `FallbackSampler`（非零位移 + 非零时延 + 每次重采样，不追求生物力学精度）；`humanize.py` 消费该接缝经 CDP `Input.dispatchMouseEvent`/`insertText` 注入（保底路径）。其 spec「拟人执行经行为合成接口」明文"具体生物力学算法由后续 `behavior-synthesis` 提供"。
- **契约面**：`api/proto/browsernode.proto` 的 `BehaviorParams { optional hand/tremor/wpm/scroll_style }` 已足以承载采样约束；`HumanClick`/`HumanType`/`HumanScroll` 是仅有的输入原语（无裸 Click/Type/Scroll）。`browsernode-contract` 的「只暴露拟人原语」requirement 已强制"MUST NOT 携带轨迹/时序"。
- **身份来源**：`profile` capability 提供 `(profile, seed)` 稳定身份库与 `IdentitySpec`；蓝图 03 §4 的关系型派生 DAG 把"行为参数(hand/tremor/wpm)"列为从 `(profile, seed)` 派生的一个面（`BEH` 节点），DAG 本体归 `fingerprint-coherence`。

本变更把这两个接缝从占位替换为生物力学本体，横跨控制面（Go，派生 + 采样 + 重要性 dwell）与驱动面（Python，Bezier/Fitts/lognormal/惯性 + OS 级注入），`BehaviorParams` 是两层之间的唯一线缆。

约束（不可违背）：

- **I-2（核心）**：契约与 `Action` 只承载"做什么"；每次 `Perform` 从身份风格分布**新鲜采样**轨迹/时序，绝不复刻探索期/历史回放的逐帧数据。自愈修复后的重试同样经本合成器重采样。
- **I-3**：行为风格从单一 `(profile, seed)` 确定性派生、与指纹面同源自洽、同身份稳定/异身份有别，不逐面随机。
- **I-1**：合成只经 `HumanClick`/`HumanType`/`HumanScroll` 与 `BehaviorParams` 表达；控制面不 import 具体驱动库。
- **I-4**：合成是确定性本地采样、零 LLM，运行在 0 Token 回放路径内，不使 `token_cost` 偏离 0。
- **I-5**：键入机密经 `secret_ref` 在驱动内解引用，明文不过边界、不入采样日志。
- **I-6（行为半边）**：无任何 Agent 驱动时合成照常可用。

stakeholders / 下游：M3 里程碑验收（SC3 多站抗检测行为半边、SC4 硬目标边界与行为一致性自检）；`fingerprint-coherence`（M3，收纳行为面 seed 派生为其 DAG 单节点）；`stealth-ladder-tiers`（M3，按档位选注入路径 + 消费行为一致性判据）；`self-heal-tiered`（M2，其「回放期拟人不变」requirement 依赖本合成器的重采样执行）；`replay-interpreter`（M1，接口冻结方，本 change 提供实现并注入）。

## Goals / Non-Goals

**Goals:**

- 实现 `internal/behavior/` 控制面合成本体并注入解释器：从 `IdentitySpec{profile, seed}` 确定性派生身份风格分布；每次 `Perform` 新鲜采样 `BehaviorParams` 并按 `behavior_hint.importance` 调制；经契约拟人原语落地；不改接口签名与解释器主体。
- 实现驱动侧生物力学（替换 `FallbackSampler`）：鼠标三次 Bezier + overshoot/correction + Fitts 时长 + Gaussian 抖动；键入 lognormal digraph + 偶发错字回删 + 空格后停顿；滚动惯性减速 + 阅读停顿。
- 实现重要性缩放停顿：控制面 macro dwell，由语义档位驱动，不新增契约字段，每次重采样。
- 实现 OS 级输入注入路径（替换 `humanize.py` 的 CDP 保底），无能力时诚实降级。
- 实现行为面 seed 派生并设计为可被 `fingerprint-coherence` DAG 收纳的单节点（同一 seed，不重播种）。
- 暴露行为一致性自检判据（同身份稳定 + 非瞬移/人类量级），供 `stealth-ladder-tiers`/`SelfCheck` 消费。

**Non-Goals:**

- 不实现 `(profile, seed)` 指纹派生本体与跨面一致性关系型 DAG（属 `fingerprint-coherence`，本 change 只拥有行为面派生节点并协调同源）。
- 不实现隐身档位选择、闸门探针、升级记忆（属 `stealth-ladder-tiers`）。
- 不实现自愈分级编排（属 `self-heal-tiered`；本 change 只保证其修复重试经重采样）。
- 不演进任何 proto、不改 `BrowserNode` 14 方法与 `BehaviorParams` 字段集、不改 `BehaviorSynthesizer` 接口签名、不改解释器主体。
- 不新增持久化表、不新增 config 顶层段、不引入控制面第三方依赖。

## Architecture Assessment

### Existing Design Reuse

- **`replay-interpreter`（M1）**：`BehaviorSynthesizer` 挂载点、`Action`/`Target` 契约、`NewInterpreter(synth, ...)` 注入点、`synth == nil` 退化占位语义全部复用；本 change 只提供 `Perform` 实现并在 daemon 装配注入。解释器的控制流/断言求值不动（随机只在时序层，不影响判定，`synth.go` 注释已锁定该边界）。
- **`driver-cdp`（M1）**：复用 `behavior.py` 的 `BehaviorSynthesizer` Protocol 与 `PointerSample`/`KeySample`/`ScrollSample` 采样点类型、`params_from_proto` 转换、`humanize.py` 的原语执行骨架；本 change 替换 `FallbackSampler` 实现体与 `Input.*` 保底注入路径，接缝不变故 `humanize` 上层对接不改（其 spec 已保证"替换实现时 humanize 不改"）。
- **`browsernode-contract`（M0）**：复用 `BehaviorParams{hand, tremor, wpm, scroll_style}` 与三个拟人原语；无需任何契约演进。
- **`profile`（M1）**：复用 `IdentitySpec{profile, seed}` 作为派生输入；不改身份库。
- **`skill-package`（M0）**：复用 `BehaviorHint{Importance}`（类型层面已禁止数值时序，`invariant_i2.go` 的 `behavior_hint` 数值拒绝规则守护）；合成不回写技能包。
- **测试模式**：沿用 M0/M1 的纯逻辑单测、不变量守护测试（静态 import 校验 + 运行时断言）、driver-cdp 契约测试与 in-memory fake 驱动。

无法复用、需本变更新建的：控制面身份风格派生与采样引擎、重要性 dwell、`interpreter.BehaviorSynthesizer` 实现；驱动侧 Bezier/Fitts/lognormal/惯性生物力学与 OS 级注入——这些是"行为合成本体"，代码库中只有占位（`placeholderSynthesizer`/`FallbackSampler`）。

### Boundaries and Ownership

- **capability 归属**：`behavior-synthesis`，横跨两层——控制面 `internal/behavior/`（派生、采样、dwell、合成器实现）与驱动面 `drivers/driver-cdp/driver_cdp/`（`behavior.py` 生物力学、`humanize.py` OS 级注入）。
- **调用关系**：`internal/interpreter`（engine）→（`BehaviorSynthesizer.Perform` 接口）→ `internal/behavior` →（`HumanClick`/`HumanType`/`HumanScroll` + `BehaviorParams`，经 gRPC）→ `driver-cdp` humanize →（`behavior.py` 采样 → OS 级/CDP 注入）→ 系统 Chrome。**无调用边**：`internal/behavior` → 具体驱动库（只经契约，I-1）；`internal/behavior` → `internal/cognition`/LLM（合成零 token，I-4；且解释器编译期隔离不被破坏）。
- **两层职责切分（load-bearing）**：控制面拥有"这个身份是谁"（从 `(profile, seed)` 派生风格分布，I-3 稳定）与"这次动作多重要"（`behavior_hint` → 采样域调制 + macro dwell）；驱动面拥有"这一次具体怎么动"（从 `BehaviorParams` 采样出 Bezier/lognormal/惯性的具体轨迹与时序，并 OS 级注入）。`BehaviorParams` 是唯一线缆，只过采样约束不过轨迹（I-2 在两层各自重采样：控制面重采样参数、驱动重采样轨迹）。
- **数据/状态所有权**：身份风格分布由 `(profile, seed)` 确定性派生，进程内、会话/Run 结束即释放，无持久化、无缓存失效问题；`token_cost` 归解释器 RunContext（本包不触碰）；`last_pointer` 等注入态归驱动会话。
- **失败/降级/资源**：目标元素中心重解析失败时驱动侧回落视口中心（既有 `_target_center` 行为，不因缺元素使 RPC 失败）；OS 级注入无能力经 `Capabilities` 声明降级 CDP 保底；控制面派生纯内存、无 IO 失败面；合成不引入并发状态（每次 `Perform` 独立）。

### Options and Rationale

- **控制面合成本体的落点：新包 `internal/behavior/` vs 就地扩 `internal/interpreter/synth.go`**——选择**新包**。派生 + 采样 + dwell 是内聚且可独立单测的模型本体，放进 `interpreter` 会把行为模型耦进回放引擎包、模糊"引擎只拥有接口与装配"的边界；新包实现 `interpreter.BehaviorSynthesizer` 接口（单向 import `internal/interpreter` 取 `Action`/`Target`/接口类型，解释器不反向 import，无环），与 `self-heal`/`sensing`/`locator` 的"一能力一包"惯例一致，且注入即替换、撤注入即回 M1 占位（回滚零成本）。`synth.go` 的 `placeholderSynthesizer` **保留**为 `synth == nil` 兜底与测试默认（不删，守回滚与 M1 语义）。
- **生物力学落点：驱动侧 vs 控制面**——**强制在驱动侧**。真实轨迹注入必须发生在持有 Chrome 会话的驱动进程；而 I-2 禁止契约承载轨迹点，故控制面无法（也不应）传逐帧轨迹。结论：控制面只传 `BehaviorParams` 采样约束，驱动从约束采样具体轨迹并注入。这同时使生物力学天然按档位差异化（T0 无鼠标、T1 patchright、T2 OS 级），符合 I-1"传输是接口"。
- **重要性缩放停顿落点：控制面 macro dwell vs 新增 `BehaviorParams` 字段传给驱动**——选择**控制面 dwell**。停顿是"动作前迟疑"的宏观节奏，可在 `Perform` 内于发起原语前 sleep 实现（每次重采样时长），无需驱动感知；新增 `BehaviorParams.hesitation_ms` 类字段会把数值时序塞进契约、逼近 I-2 红线且需 MODIFIED `browsernode-contract`。控制面 dwell 收益相同、影响面最小、不动契约。停顿只影响宏观时序，不影响断言/控制流（spec 明确）。
- **OS 级注入依赖：CDP-Patches 类 Python 库 vs 自研**——**优先 CDP-Patches 类既有库**，经 `Caps` 协商，无能力降级既有 CDP `Input.*` 保底。落驱动侧 Python 生态与 driver-cdp 的语言选型一致（蓝图 04 §4.1），不污染控制面 Go 依赖；具体库与许可在实施期评估（对齐 R2 许可纪律）。降级路径保证 I-6/诚实边界（不谎称已过第③层）。
- **行为面 seed 派生归属：本 change 拥有行为面节点 vs 等 `fingerprint-coherence` 一并做**——**本 change 拥有行为面派生本体**，设计为 `fingerprint-coherence` DAG 可收纳的单节点（同一 `IdentitySpec.seed`、不自带第二套 seed）。理由：本 change 在 roadmap DAG 中先于/并行于 `fingerprint-coherence`（二者都是 `stealth-ladder-tiers` 的上游），行为合成此刻就需要身份稳定的风格；把"行为面怎么从 seed 派生"留给 `fingerprint-coherence` 会阻塞本 change。这与 `self-heal` 在生产者侧定义 `HealRecord.level` 枚举、`locator-repository` 兑现 `Locator.strategy` 委托同构——消费既有自由度而非动契约。`fingerprint-coherence` 落地后以其 DAG 结果为准、本 change 行为契约不变（seam 已按同源设计）。
- **派生确定性 vs 采样非确定性的调和**——`(profile, seed)` 确定性派生**分布参数**（风格：`tremor` 的 μ/σ、`wpm` 均值、`hand`、`scroll_style`、错字率），每次 `Perform` 用**新鲜熵**从该分布采样**具体值**。故"同身份稳定"（分布稳定，I-3）与"每次重采样"（样本变化，I-2）不矛盾且必须共存——固定分布是身份签名的正向价值，固定样本才是回放机器人的负向签名。
- **随机源边界**——沿用 `synth.go` 既有边界：随机只出现在行为时序/轨迹，不进控制流/断言求值。控制面采样用独立 RNG（分布由 seed 定、样本用系统熵）；驱动侧 `FallbackSampler` 已确立"无固定种子、每次实例/进程从系统熵、调用间持续推进"的重采样纪律，生物力学实现继承之。

### Quality Attributes

- **安全（I-5）**：键入 `secret_ref` 在驱动内解引用（`humanize.py` 既有纪律：明文只局部变量、用后清除、不记录），本 change 生物力学采样 MUST NOT 把明文纳入采样观测或日志；否定用例守护。
- **可靠性/可用性（I-6）**：合成零外部依赖，无 Agent 时照常；OS 级注入无能力降级 CDP 保底而非失败；目标缺失回落视口中心。
- **性能**：控制面派生为一次性纯内存计算（可按身份缓存分布参数于进程内）；采样为轻量数值运算；`humanize.py` 的 `_TIME_SCALE` 既有机制保证"非零、有序"节奏又不拖垮回放，本 change 保留该压缩策略（时序统计性质在缩放前判定，见 tasks 验证）。
- **可测试性**：控制面派生/采样/dwell 与驱动侧几何/统计性质均为纯逻辑，可离线单测（fake `BrowserNodeClient` 记录 `BehaviorParams` 与调用序列；驱动侧直接对采样序列断言几何/统计）；不变量转守护测试（见 tasks Architecture Verification）。
- **可观测性**：合成器可暴露最近采样序列（类比 `synth.go` 的 `SampledTimings` 观测口）供"重采样非复刻"守护与行为一致性自检；注入路径（OS 级/CDP 降级）对上层可见。
- **可维护性**：控制面（派生/采样/dwell）与驱动面（三类生物力学）各自独立，`BehaviorParams` 线缆稳定；未来增风格维度或档位只加派生项，不动接缝。

### Complexity and Exceptions

- 新增 `internal/behavior/` 一个 Go 包 + 驱动侧替换属**当前真实复杂度**：SC3/SC4 的行为半边是 M3 验收本体，非投机设计。控制方式：控制面只做派生/采样/dwell（不做注入、不做技能回写、不做档位选择）；公开面限定为合成器构造器 + 行为一致性判据查询。回滚方式：撤 daemon 注入即回 M1 `placeholderSynthesizer`；驱动侧改回 `FallbackSampler`；无 proto/接口/持久化变更。
- 新增依赖仅在**驱动侧 Python**（OS 级注入库），经 `Caps` 协商、有降级路径、许可实施期评估（R2）；**控制面零新第三方依赖**。
- 不新增持久化表、不新增跨进程协议、不新增配置顶层段、不改任何契约。

## Decisions

- **D1：控制面合成本体落 `internal/behavior/` 新包并实现 `interpreter.BehaviorSynthesizer`，经 daemon 装配注入替换占位；`synth.go` 占位保留为兜底。** 替代：就地扩 `synth.go`——否决，耦合行为模型进回放引擎包、模糊边界、回滚更难。
- **D2：生物力学（Bezier/Fitts/lognormal/惯性）强制落驱动侧，`BehaviorParams` 为唯一线缆只过采样约束不过轨迹。** 替代：控制面生成轨迹——否决，注入必须在驱动进程且 I-2 禁止契约承载轨迹点。
- **D3：重要性缩放停顿在控制面实现为 macro dwell（发起原语前的重采样 sleep），不新增 `BehaviorParams` 字段、不动契约。** 替代：新增 `BehaviorParams.hesitation_ms`——否决，把数值时序塞进契约、逼近 I-2 红线且需 MODIFIED `browsernode-contract`，收益相同影响面更大。
- **D4：`(profile, seed)` 确定性派生风格分布参数，每次 `Perform` 用新鲜熵采样具体值。** 同身份稳定（I-3）来自固定分布，每次重采样（I-2）来自样本变化，两者共存。替代：固定分布也固定样本——否决，固定样本即回放机器人签名，直接违反 I-2。
- **D5：行为面 seed 派生本体归本 change，设计为 `fingerprint-coherence` DAG 可收纳的单节点（同一 `IdentitySpec.seed`、不自带第二套 seed）。** 替代：等 `fingerprint-coherence` 一并做——否决，阻塞本 change 且二者在 DAG 中并行；生产者侧拥有行为面派生与 `self-heal` 的 `HealRecord.level` 枚举化同构。
- **D6：OS 级注入优先经 CDP-Patches 类 Python 库、经 `Caps` 协商，无能力诚实降级既有 CDP `Input.*` 保底。** 替代：自研 OS 注入——否决，超出本 change 范围且重复既有生态；无降级——否决，破坏 I-6 与诚实边界。
- **D7：`behavior-synthesis` 为 New capability、零 Modified capability。** `browsernode-contract` 的 `BehaviorParams` 字段集已够、"MUST NOT 携带轨迹/时序"正是本 change 的前提，无 spec 级变化；`driver-cdp` 的「拟人执行经行为合成接口」已把生物力学算法显式留给本 change 并提供可注入接口 + 保底采样，替换 `FallbackSampler` 属填充预留扩展点而非改契约，其 spec 级行为（重采样/非瞬移/非零时延/OS 级注入优先）不变；`replay-interpreter` 接口签名冻结归 M1，本 change 只实现。替代：MODIFIED `driver-cdp`——否决，牵动 M1 已归档契约且收益为零（其 requirement 已预期本 change 为填充方）。
- **D8：派生的标定常量（风格分布区间、错字率、Fitts 系数、lognormal σ、dwell 档位倍率、`_TIME_SCALE`）以包内保守常量冻结，配置化留 M4 治理。** 替代：立即开 `behavior` config 顶层段——否决，`openspec/specs/config/spec.md` 顶层段是冻结面（未知 key 报错），为 M3 期无需用户调节的标定动配置契约不成比例；随 M4 配置治理统一开段。

## Risks / Trade-offs

- [生物力学标定不当：过度拟真拖垮回放性能，或不足以过行为检测] -> 标定常量集中保守取值；`humanize.py` 的 `_TIME_SCALE` 压缩保"非零有序"又不拖慢；统计性质在缩放前判定；把"过哪层行为检测"做成可复跑基准纳入 CI（对齐 SC3/SC4、蓝图验收表）。
- [OS 级注入库（CDP-Patches 类）许可/维护风险或平台缺失] -> 经 `Caps` 协商 + 降级 CDP 保底（I-6）；库选型与许可实施期评估（R2 纪律）；降级不谎称已过第③层（诚实边界）。
- [行为面 seed 派生与 `fingerprint-coherence` 落地后不一致（各自一套派生）] -> 本 change 以 `IdentitySpec.seed` 为唯一种子、不自带第二套 seed，seam 按"可被 DAG 收纳的单节点"设计；契约测试锁定"种子唯一来自 IdentitySpec.seed"；落地后以其 DAG 结果为准、行为契约不变（见 Open Questions 交接项）。
- [重采样引入的时序随机被误用于控制流/断言，破坏 I-4 的确定性回放] -> 沿用 `synth.go` 既有随机源边界（随机只在时序/轨迹）；守护测试断言多次回放控制流/断言/产出结构一致，仅微观时序不同。
- [驱动侧 Python 生物力学与控制面 Go 采样约束语义漂移] -> `BehaviorParams` 为单一线缆、字段语义以 proto 注释为单源；driver-cdp 契约测试覆盖采样接缝；`params_from_proto` 既有转换复用。
- [自愈重试若绕过合成器直接注入会破坏 I-2] -> `self-heal` 的「回放期拟人不变」requirement 已约束修复重试经 `BehaviorSynthesizer`；本 change 的重采样守护测试对自愈重试路径同样断言（gate 同 self-heal/M1 落地）。

## Migration Plan

全新能力 + 填充 M1 预留接缝，无存量迁移。随 `praxisd` 二进制包含 `internal/behavior/`；注入解释器的装配在 daemon 装配层完成（不注入即回 M1 `placeholderSynthesizer` 语义）。驱动侧随 `driver-cdp` 子进程更新（`behavior.py` 生物力学替换 `FallbackSampler`、`humanize.py` OS 级注入路径）。回滚：撤 daemon 注入 + 驱动侧改回 `FallbackSampler`/CDP `Input.*` 保底——控制面回 M1 占位、驱动回 M1 保底，无 proto/接口/持久化/配置变更，行为一致性判据停用不影响既有回放。

## Open Questions

- 风格分布区间、Fitts 系数、lognormal σ、错字率、dwell 档位倍率的保守初值，实施期以行为检测基准（BioCatch/NuData 类公开测点或自建）校准后冻结为常量，不阻塞本变更。
- OS 级注入的具体库（CDP-Patches 或等价）与其许可/平台覆盖，实施首任务评估并确定降级判定（经 `Caps` 的哪个能力位声明）。
- 行为面 seed 派生与 `fingerprint-coherence` DAG 的对接契约（行为面节点的输入是原始 `seed` 还是 DAG 提供的中间派生值、派生函数由谁持有），需与 `fingerprint-coherence` 提案期对齐；本 change 先以"唯一种子来自 `IdentitySpec.seed`、不重播种"的 seam 兜底，落地后按其 DAG 收敛。
- `behavior_hint.importance` 的语义档位取值集合（目前占位用 `high`）与 `submit`/`pay`/`confirm` 类动作的映射，需与 `explore-record-crystallize`/`skill-package` 的档位约定对齐，实施首任务确认。
