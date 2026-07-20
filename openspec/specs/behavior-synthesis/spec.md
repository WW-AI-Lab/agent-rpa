# behavior-synthesis Specification

## Purpose
行为合成能力（控制面 `internal/behavior/` + 驱动侧 `drivers/driver-cdp/`，蓝图 03 §5）：实现并注入 `replay-interpreter` 冻结的 `interpreter.BehaviorSynthesizer` 挂载点，替换占位成为生产合成器（不改签名、保持解释器编译期隔离）。从 `(profile, seed)` 确定性派生同身份稳定/异身份有别的行为风格分布（I-3），回放期每次 `Perform` 从分布新鲜采样、绝不复刻逐帧轨迹（I-2，自愈重试同样重采样）；驱动侧生成鼠标三次 Bezier + overshoot/correction + Fitts 时长 + Gaussian 抖动、键入 lognormal digraph + 偶发错字回删 + 空格后停顿、滚动惯性减速 + 阅读停顿的真实生物力学，并经 OS 级注入避开第③层 CDP 输入痕迹（无能力时诚实降级）。重要性缩放停顿在控制面以 macro dwell 实现（不新增契约字段）。只经 `HumanClick`/`HumanType`/`HumanScroll` 契约表达（I-1），合成全程零 LLM（I-4），机密经 `secret_ref` 不入明文（I-5），无 Agent 时照常（I-6 行为半边）。行为面 seed 派生与 `fingerprint-coherence` 同源协调，并暴露行为一致性自检判据（SC3/SC4）。机器强制 I-1/I-2/I-3/I-4/I-5 的行为半边。
## Requirements
### Requirement: BehaviorSynthesizer 本体实现与注入

`behavior-synthesis` SHALL 实现 `replay-interpreter` 冻结的 `interpreter.BehaviorSynthesizer` 挂载点语义契约（`Perform(ctx, client, target, act)`），并以注入方式在 daemon 装配层替换 `internal/interpreter/synth.go` 的 `placeholderSynthesizer` 成为生产路径合成器。实现 MUST NOT 修改接口签名（签名以 M1 实现期冻结为准；若需调整 MUST 回 `replay-interpreter` 的 change 流程论证），MUST NOT 修改解释器主体，MUST NOT 破坏解释器"构造期不接受任何 LLM/Cognition 依赖"的编译期隔离。合成器 MUST 只消费 `act` 的意图/语义档位（`Type`/`Intent`/`Hint`/`Text`/`SecretRef`/`Option`）与身份画像，MUST NOT 消费任何逐帧轨迹/时序数据。未注入本能力时，解释器 MUST 保持 M1 语义（`synth == nil` 时退化为满足 I-2 的最小占位），MUST NOT 因本能力缺席而失败。

#### Scenario: 注入后替换占位成为生产合成器

- **WHEN** daemon 装配层以本能力实现构造 `Interpreter` 并执行一次回放
- **THEN** 交互节点经本能力的 `Perform` 合成执行，而非 `placeholderSynthesizer`，且解释器主体与 `BehaviorSynthesizer` 接口签名均未改变

#### Scenario: 未注入时保持 M1 占位语义

- **WHEN** 构造 `Interpreter` 时未注入本能力（`synth == nil`）
- **THEN** 解释器回落到 M1 的最小占位合成器（每次 `Perform` 独立采样、经契约拟人原语执行），回放不因本能力缺席而失败

#### Scenario: 合成器不消费逐帧数据

- **WHEN** 检视本能力 `Perform` 的输入消费点
- **THEN** 仅读取 `Action` 的意图/语义档位与身份画像，代码中不存在对任何轨迹点数组、逐帧坐标或时序序列字段的读取（`Action`/`BehaviorParams` 类型层面亦无此类字段）

### Requirement: 行为风格从 (profile, seed) 派生（I-3）

行为风格参数 SHALL 从单一 `(profile, seed)` 确定性派生（蓝图 03 §4/§5，守 I-3）：给定同一 `IdentitySpec{profile, seed}`，派生出的风格分布参数（`hand`、`tremor` 均值/方差、`wpm` 均值、`scroll_style` 及内部倾向如错字率、overshoot 幅度）MUST 字节级稳定、可跨会话/跨进程复现；不同 `seed` MUST 产出可区分的风格（同身份行为风格稳定、异身份有别）。派生 MUST NOT 逐面随机、MUST NOT 每次会话重新掷点。派生所用的 `seed` 与哈希/派生约定 MUST 与指纹面同源，使 `fingerprint-coherence` 落地后行为面与指纹面从同一 `(profile, seed)` 自洽（不重新播种）。

#### Scenario: 同身份风格字节级稳定

- **WHEN** 对同一 `IdentitySpec{profile, seed}` 两次派生行为风格分布参数
- **THEN** 两次得到字节级一致的风格分布参数（`hand`/`tremor` 分布/`wpm` 均值/`scroll_style`），不随会话或进程变化

#### Scenario: 异身份风格可区分

- **WHEN** 对两个不同 `seed` 派生行为风格
- **THEN** 两者的风格分布参数存在可判定的差异（至少一项风格维度超过区分阈值），不出现所有身份风格趋同

#### Scenario: 派生非逐面随机

- **WHEN** 检视行为风格的来源
- **THEN** 全部风格维度均由 `(profile, seed)` 经确定性派生得到，代码中不存在与身份无关的会话级随机重掷风格的路径

### Requirement: 回放期重采样，绝不复刻轨迹（I-2）

行为合成 SHALL 是 "记录做什么、重合成怎么做" 的唯一执行者（蓝图 03 §5，守 I-2 核心）：确定性回放 MUST NOT 复刻探索期或历史回放的轨迹/时序，每次 `Perform` MUST 在已派生的身份风格分布内**新鲜采样**一组新的轨迹与时序。同一 `(身份, 语义档位, 目标)` 下的连续两次执行 MUST NOT 产生逐帧相同的轨迹/时序序列。随机性 MUST 只出现在行为时序与轨迹层面，MUST NOT 影响断言结果或控制流求值（"确定性回放" 指控制流与产出确定，非微观时序确定）。自愈修复后的重试 MUST 同样经本合成器重采样，MUST NOT 因自愈引入任何逐帧复刻或固定时序。

#### Scenario: 两次执行时序非逐帧相同

- **WHEN** 对同一元素、同一语义档位连续两次调用同类拟人原语
- **THEN** 两次合成的轨迹点/逐键时序不是逐帧相同的固定序列（每次重新采样），且各自均为合法人类量级动作

#### Scenario: 时序随机不影响控制流与断言

- **WHEN** 同一技能以固定输入回放多次（每次行为时序不同）
- **THEN** 控制流走向、断言判定结果与顶层产出结构在多次回放间一致，仅微观时序/轨迹不同

#### Scenario: 自愈重试经重采样

- **WHEN** 自愈用修复后的定位器重试某失败步
- **THEN** 该次交互经本合成器重新采样执行，与首次尝试不是逐帧相同的固定序列

### Requirement: 鼠标运动生物力学

鼠标合成 SHALL 产生贴近真人的指针动力学（蓝图 03 §5）：轨迹 MUST 为三次 Bezier 曲线（含控制点弯曲，非直线瞬移），MUST 含至少一次 overshoot 越过目标后 correction 回正；运动总时长 MUST 满足 Fitts 定律单调性（随起止距离增大而增大、随目标尺寸减小而增大）；逐点位置 MUST 叠加由 `params.tremor` 缩放的 Gaussian 抖动。合成 MUST NOT 产生瞬移点击（起止之间的中间采样点数 MUST 大于 1），末点 MUST 精确落于目标可命中区域。

#### Scenario: 指针轨迹为带 overshoot 的 Bezier

- **WHEN** 合成一次从当前位置到目标元素的指针移动
- **THEN** 轨迹是含弯曲的三次 Bezier 采样序列、包含一次 overshoot-correction，中间点数大于 1，末点落于目标可命中区域

#### Scenario: 运动时长满足 Fitts 单调性

- **WHEN** 对更远且更小的目标与更近且更大的目标各合成一次移动
- **THEN** 前者的合成运动总时长严格大于后者（Fitts 定律单调性成立）

#### Scenario: 抖动由 tremor 缩放

- **WHEN** 分别以较高与较低的 `params.tremor` 合成两次移动
- **THEN** 较高 `tremor` 的轨迹逐点抖动幅度统计上更大，且均为非零 Gaussian 抖动

### Requirement: 键入生物力学

键入合成 SHALL 产生真人式击键动力学（蓝图 03 §5）：逐键延迟 MUST 服从 lognormal 分布，其中位数由 `params.wpm` 定标（wpm 越高延迟中位数越小）；MUST 以低概率产生 "错字 → 回删 → 纠正" 序列；空格键后 MUST 追加额外停顿。当文本来源为 `secret_ref` 时，明文 MUST 只在驱动进程内解引用并注入，MUST NOT 出现在任何采样观测、日志或跨边界消息中（守 I-5）。逐键延迟 MUST 每次重新采样，MUST NOT 复刻固定节奏。

#### Scenario: 逐键延迟为 wpm 定标的 lognormal

- **WHEN** 以给定 `params.wpm` 合成一段文本的击键序列
- **THEN** 逐键延迟呈 lognormal 分布且中位数与 wpm 反相关，空格后一键的延迟包含额外停顿

#### Scenario: 偶发错字回删

- **WHEN** 合成足够长文本的击键序列
- **THEN** 出现低概率的 "错字 → 回删 → 重打" 子序列，最终注入结果与目标文本一致

#### Scenario: 机密键入明文不外泄

- **WHEN** 以 `secret_ref` 而非明文调用键入合成
- **THEN** 明文只在驱动内解引用注入，采样观测/日志/跨边界消息中只见 `%vault:...%` 占位，不含明文

### Requirement: 滚动生物力学

滚动合成 SHALL 产生惯性式滚动动力学（蓝图 03 §5）：滚动 MUST 分段推进且步长惯性减速（靠后段位移小于靠前段），MUST 依内容长度插入阅读停顿；滚动风格由 `params.scroll_style` 选择。滚动时序 MUST 每次重新采样。

#### Scenario: 惯性减速分段滚动

- **WHEN** 合成一次向下滚动
- **THEN** 滚动被分为多段、靠后段的单步位移统计上小于靠前段（惯性减速），段间含非零时延

#### Scenario: 阅读停顿随内容插入

- **WHEN** 合成一次跨越较长内容的滚动
- **THEN** 序列中插入阅读停顿（较长时延段），停顿位置与时长每次重新采样

### Requirement: 重要性缩放停顿

高风险动作前 SHALL 施加更长的人类式迟疑（蓝图 03 §5）：当 `act.Hint.Importance` 为高档位（如 `submit`/`pay`/`confirm` 类语义）时，合成器 MUST 在动作前插入比普通档位更长的 macro 停顿（dwell）。该停顿 MUST 在控制面实现（不新增任何 `BehaviorParams` 契约字段、不携带数值时序进契约），MUST 每次重新采样（非固定值）。停顿 MUST NOT 影响断言结果与控制流。

#### Scenario: 高重要性动作停顿更久

- **WHEN** 分别对高重要性档位与普通档位的同类动作合成执行
- **THEN** 高重要性动作前的 macro 停顿统计上显著长于普通档位

#### Scenario: 停顿经控制面且不进契约

- **WHEN** 检视重要性停顿的实现与发往驱动的 `BehaviorParams`
- **THEN** 停顿在控制面 dwell 实现，`BehaviorParams` 字段集不含任何数值时序/停顿字段，契约保持既有形状

#### Scenario: 停顿每次重采样

- **WHEN** 对同一高重要性动作连续两次合成
- **THEN** 两次动作前停顿时长不同（重新采样），均为人类量级

### Requirement: OS 级输入注入（第③层）

高强度档（T2）的输入 SHALL 优先经 OS 级/CDP-Patches 路径注入（蓝图 03 §1/§5），以避开可被检测的 CDP 输入指令痕迹（`Input.dispatchMouseEvent`/`Input.insertText` 等第③层泄漏）。当驱动经 `Capabilities` 声明不支持 OS 级注入能力时，合成 MUST 诚实降级到既有 CDP 输入保底路径而非失败，并使该降级对上层可观测。注入路径切换 MUST NOT 改变合成动作的生物力学性质（轨迹/时序仍由本能力采样）。

#### Scenario: 具备能力时经 OS 级注入

- **WHEN** 在支持 OS 级注入的 T2 驱动上执行拟人原语
- **THEN** 输入经 OS 级/CDP-Patches 路径注入，会话期不产生可检测的 CDP 输入指令痕迹

#### Scenario: 无能力时诚实降级

- **WHEN** 驱动经 `Capabilities` 声明不支持 OS 级注入
- **THEN** 合成降级到 CDP 输入保底路径完成拟人执行、不失败，且该降级对上层可观测（不谎称已过第③层）

### Requirement: 只经拟人原语契约执行（I-1）

行为合成 MUST 只经 `BrowserNode` 契约的 `HumanClick`/`HumanType`/`HumanScroll` 表达输入交互（守 I-1）：控制面合成器 MUST NOT 依赖或 import 任何具体驱动库，MUST NOT 调用契约以外的裸交互路径。传给契约的 `BehaviorParams` MUST 只承载采样约束（`hand`/`tremor`/`wpm`/`scroll_style`），MUST NOT 承载任何轨迹点、逐帧坐标或时序序列。

#### Scenario: 合成只走契约拟人原语

- **WHEN** 检视控制面合成器对传输的调用点
- **THEN** 只出现 `HumanClick`/`HumanType`/`HumanScroll` 调用，不出现任何具体驱动库引用或裸 Click/Type/Scroll

#### Scenario: BehaviorParams 不含轨迹时序

- **WHEN** 检视合成器构造并发往契约的 `BehaviorParams`
- **THEN** 仅设置 `hand`/`tremor`/`wpm`/`scroll_style` 采样约束，无任何轨迹/逐帧/时序字段

### Requirement: 合成零 LLM（I-4）

行为合成 SHALL 是确定性本地采样，全程零 LLM 调用、零 Cognition Port 调用（守 I-4）：合成运行在 0 Token 回放路径内，MUST NOT 产生任何 token 消耗，MUST NOT 使解释器回放路径的 `token_cost` 偏离 0。合成 MUST NOT 以任何 Agent 驱动在场为前提（无 Agent 时合成照常工作，守 I-6 的行为半边）。

#### Scenario: 合成不产生 token

- **WHEN** 一次仅含拟人交互的回放完成
- **THEN** 解释器回放路径 `token_cost == 0`，合成期间 LLM/Cognition Port 调用次数为 0

#### Scenario: 无 Agent 时合成照常

- **WHEN** `cognition.adapters` 为空且无任何 LLM 密钥的回放触发拟人交互
- **THEN** 行为合成完整执行、不产生任何外部依赖错误

### Requirement: 行为面 seed 派生与 fingerprint-coherence 协调

本能力 SHALL 拥有 "行为面" 从 `(profile, seed)` 的派生本体，并 SHALL 将其设计为可被 `fingerprint-coherence`（M3）关系型派生 DAG 收纳的单个节点：行为面派生 MUST 以 `IdentitySpec.seed` 为唯一种子输入、MUST NOT 自带独立的第二套 seed，使 `fingerprint-coherence` 落地后 UA/GPU/canvas/screen/时区等面与行为面从同一 `(profile, seed)` 派生、跨面自洽（守 I-3）。在 `fingerprint-coherence` 落地前，本能力以自身确定性派生兜底；落地后 MUST 能以其派生结果为准而不改变对上层的行为契约。

#### Scenario: 行为面以同一 seed 派生

- **WHEN** 检视行为风格派生的种子输入
- **THEN** 种子唯一来自 `IdentitySpec.seed`，不存在与指纹面不同源的第二套随机种子

#### Scenario: 可被指纹 DAG 收纳不改上层契约

- **WHEN** `fingerprint-coherence` 落地并以其 DAG 提供行为面派生结果
- **THEN** 本能力以其结果为行为风格来源，`BehaviorSynthesizer` 对解释器的行为与接口签名保持不变

### Requirement: 行为一致性自检支撑（SC3/SC4）

本能力 SHALL 暴露可断言的行为一致性判据以支撑 M3 里程碑验收（蓝图 SC3/SC4 行为半边）：判据 MUST 覆盖 "同身份行为风格稳定"（同 `(profile, seed)` 派生稳定）与 "合成动作非瞬移、时序为人类量级"（无零位移瞬点、无零时延固定节奏）。该判据 SHALL 可被 `stealth-ladder-tiers` 与会话 `SelfCheck` 消费，用于在投用前核对行为面无自动化签名。

#### Scenario: 身份风格稳定判据可断言

- **WHEN** 对同一身份运行行为一致性自检
- **THEN** 判据确认其派生风格与历史一致（同身份稳定），异身份则报告风格有别

#### Scenario: 非瞬移人类量级判据可断言

- **WHEN** 对一批合成动作运行行为一致性自检
- **THEN** 判据确认不存在零位移瞬点、不存在逐帧相同的固定节奏，时序落在人类量级区间；任一项不满足即判定行为面不可投用

### Requirement: 行为合成保留语义动作边界
BehaviorSynthesizer MUST 根据完整 select/scroll/click/type intent 和 `(profile, seed)` 风格生成非瞬时输入与动作间 dwell；MUST 保留 direction/distance/container/scroll_into_view、键入目标与重要性，MUST NOT 改写控制流、option 或 postcondition。

#### Scenario: 滚动距离语义不被固定值覆盖
- **WHEN** scroll intent 声明向下 1200 CSS px 且指定容器
- **THEN** 合成器可把运动拆为带惯性分段和阅读停顿，但实际累计方向/距离与容器满足 intent 容差

#### Scenario: 每次 attempt 重采样但不改变结果
- **WHEN** 同一合法语义动作以不同 action_id 执行两次
- **THEN** 轨迹与时序不逐帧相同，目标/option/scroll 语义与 postcondition 保持一致，LLM 调用为 0

### Requirement: 生产语义不得使用测试加速冒充人类节奏
真实能力证据中的动作时长 MUST 使用生产时间尺度和 profile 参数；仅测试可通过显式 test-only 配置加速，结果 MUST 标注不可用于人类节奏或反检测声明。

#### Scenario: production 动作拒绝隐式加速
- **WHEN** daemon 以 production 配置执行行为合成
- **THEN** 采样时延不被隐藏常量压缩，outcome/evidence 标明实际行为风格与非机密 timing summary
