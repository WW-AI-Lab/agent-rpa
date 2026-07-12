# Proposal: behavior-synthesis

## Why

反机器人检测已进入**行为生物特征**层（BioCatch/NuData 等，蓝图 03 §5）：仅静态指纹自洽不够，鼠标/键入/滚动的动作动力学也必须像真人，否则"瞬移点击 + 固定节奏"本身就是最强的自动化签名。M1/M2 已把这条能力的所有接缝冻结但都只填了占位：`replay-interpreter-zero-token` 冻结了控制面的 `BehaviorSynthesizer` 挂载点（`Perform(ctx, client, target, act)`，`Action` 类型层面无任何轨迹/时序字段），`internal/interpreter/synth.go` 只提供 `placeholderSynthesizer`——从 `behavior_hint` 档位采样 `tremor/wpm` 两个参数、每次 `Perform` 独立采样、经契约拟人原语执行；`transport-driver-cdp-t2` 冻结了驱动侧的可注入行为合成接口并预留扩展点（其 spec「拟人执行经行为合成接口」明文"具体生物力学算法由后续 `behavior-synthesis` 提供"），`drivers/driver-cdp/driver_cdp/behavior.py` 只提供 `FallbackSampler`（非零位移 + 非零时延，不追求生物力学精度），经 `humanize.py` 的 `Input.dispatchMouseEvent`/`insertText` 注入。缺的正是把这两个接缝填成**生物力学本体**：控制面从 `(profile, seed)` 派生**同身份稳定、异身份有别**的行为风格并按重要性调制，驱动侧生成三次 Bezier/Fitts/lognormal/惯性的真实动力学并**经 OS 级注入避开第③层 CDP 输入痕迹**。没有它，M1/M2 的隐身闭环停在"能点但像机器"，M3 的多站抗检测（SC3）与行为一致性自检（SC4）无从谈起。

同时，多条架构不变量的"行为半边"必须由本组件机器强制而非靠约定：**I-2**——行为合成是"记录做什么、重合成怎么做"的唯一执行者，回放期**每次从模型重新采样**轨迹/时序（逐帧复刻的固定节奏是"这是回放机器人"的强签名），合成器 MUST NOT 消费任何逐帧数据（`Action`/`BehaviorParams` 类型层面已无此类字段），自愈修复后的重试同样经本合成器重采样（与 `self-heal` 的「回放期拟人不变」协同）；**I-3**——行为参数从单一 `(profile, seed)` 派生、与指纹面同源自洽，不逐面随机（同身份的风格字节级稳定以累积正常声誉）；**I-1**——合成只经 `BrowserNode` 契约的 `HumanClick`/`HumanType`/`HumanScroll` 表达，不依赖任何具体驱动库；**I-4**——合成是确定性本地采样、零 LLM，运行在 0 Token 回放路径内；**I-5**——键入机密经 `secret_ref` 分支，明文不过边界、不入采样日志。此外蓝图风险 R8（视觉/行为鲁棒性）与 SC3/SC4 要求"行为一致性可自检"在能力定义期就成为可验证约束。

## What Changes

- **新增控制面行为合成本体（Behavioral Model）**（`internal/behavior/`）：实现 M1 冻结的 `interpreter.BehaviorSynthesizer` 语义契约并经 daemon 装配注入解释器（替换 `synth.go` 的 `placeholderSynthesizer` 在生产路径的角色，**不改接口签名**、不改解释器主体）；从绑定的 `IdentitySpec{profile, seed}` 确定性派生每身份的行为风格分布（`hand`/`tremor`/`wpm`/`scroll_style` 及内部倾向如错字率/overshoot 幅度），每次 `Perform` 从该分布**新鲜采样**一组 `browsernode.BehaviorParams` 并按 `act.Hint.Importance` 语义档位调制，经契约拟人原语落地。
- **新增鼠标运动生物力学**（驱动侧 `drivers/driver-cdp/`，替换 `behavior.py` 的 `FallbackSampler`）：三次 Bezier 路径 + overshoot/correction 回正 + Fitts 定律运动时长（由距离与目标尺寸决定）+ Gaussian 抖动（幅度由 `params.tremor` 缩放）。
- **新增键入生物力学**（驱动侧）：lognormal digraph 逐键延迟（由 `params.wpm` 定标）+ 偶发错字回删纠正 + 空格后停顿；`secret_ref` 分支在驱动内解引用，明文只驻内存（I-5）。
- **新增滚动生物力学**（驱动侧）：惯性减速 + 阅读停顿估计，风格由 `params.scroll_style` 选择。
- **新增重要性缩放停顿**：`submit`/`pay`/`confirm` 等高风险动作前加更长的人类式迟疑；由 `behavior_hint.importance` 语义档位驱动，在**控制面**实现为动作前 dwell（macro 停顿），避免为一个语义信号污染契约（不新增 `BehaviorParams` 字段）；停顿每次重采样。
- **新增 OS 级输入注入（第③层）**（驱动侧 `humanize.py`）：高强度档（T2）经 OS 级/CDP-Patches 路径注入输入，替换 `Input.dispatchMouseEvent`/`insertText` 的保底 CDP 路径，避开可被检测的 CDP 输入指令痕迹；驱动无该能力时诚实降级到既有 CDP 保底路径而非失败。
- **新增行为面 seed 派生与指纹一致性协调接口**：本 change 拥有"行为面"从 `(profile, seed)` 的派生本体，并把它设计为可被 `fingerprint-coherence` 的关系型派生 DAG 收纳的单节点（同一 seed、不重新播种），使 `fingerprint-coherence` 落地后行为面与指纹面同源自洽（I-3）。
- **新增行为一致性自检支撑（SC3/SC4 行为半边）**：暴露"同身份风格稳定 + 合成动作非瞬移/人类量级时序"的可断言判据，供 M3 `stealth-ladder-tiers` 与 `SelfCheck` 消费。
- 不含（归其它 change）：`(profile, seed)` 指纹派生本体与跨面一致性 DAG（M3 `fingerprint-coherence`，本 change 只消费/协调行为面派生）；隐身档位选择、升级记忆、闸门探针（M3 `stealth-ladder-tiers`）；自愈分级编排（M2 `self-heal-tiered`，本 change 只保证其修复重试经重采样）；契约演进（不改任何 proto、不改 `BrowserNode` 14 方法与 `BehaviorParams` 字段集）。
- 无破坏性变更（全新能力 + 填充 M1 预留的两个接缝；不改任何 proto、不改 `BehaviorSynthesizer`/`BrowserNode` 接口、不新增持久化表）。

## Capabilities

### New Capabilities

- `behavior-synthesis`: 行为合成能力——控制面行为合成本体（实现并注入 `interpreter.BehaviorSynthesizer`，替换占位、不改签名、保持解释器编译期隔离）；从 `(profile, seed)` 确定性派生同身份稳定/异身份有别的行为风格分布（I-3）；回放期每次 `Perform` 新鲜采样、绝不复刻逐帧轨迹（I-2 核心，自愈重试同样重采样）；鼠标三次 Bezier + overshoot/correction + Fitts 定律时长 + Gaussian 抖动；键入 lognormal digraph 延迟 + 偶发错字回删 + 空格后停顿；滚动惯性减速 + 阅读停顿；重要性缩放停顿（控制面 macro dwell，由 `behavior_hint` 语义档位驱动，不新增契约字段）；OS 级输入注入避开第③层 CDP 输入痕迹（无能力时诚实降级）；只经 `HumanClick`/`HumanType`/`HumanScroll` 契约执行（I-1）；合成全程零 LLM（I-4）；机密经 `secret_ref` 不入明文（I-5）；行为面 seed 派生与 `fingerprint-coherence` 同源协调接口；行为一致性自检支撑（SC3/SC4 行为半边）。机器强制 I-1/I-2/I-3/I-4/I-5 的行为半边。

### Modified Capabilities

（无。`browsernode-contract` 不改——`BehaviorParams{hand, tremor, wpm, scroll_style}` 字段集已足以承载本 change 的采样约束，重要性停顿在控制面实现故无需新字段，且其「只暴露拟人原语」requirement 的"MUST NOT 携带轨迹/时序"约束正是本 change 尊重的前提，无 spec 级行为变化；`driver-cdp` 不改——其「拟人执行经行为合成接口」requirement 已显式把"具体生物力学算法"留给 `behavior-synthesis` 并提供可注入接口 + 保底采样实现，本 change 是其预期填充方，替换 `FallbackSampler` 实现属填充预留扩展点而非修改契约，其 spec 级行为「回放期重采样、非瞬移、非零时延、OS 级注入优先」保持不变，取舍论证见 design；`replay-interpreter` 不改——`BehaviorSynthesizer` 接口签名与"nil 时退化占位"语义归 M1 拥有，本 change 只提供实现并注入；`profile` 不改——`(profile, seed)` 身份库为既有消费源，本 change 只读取 `IdentitySpec`；`config` 不改——不新增顶层配置段，论证见 design。）

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `replay-interpreter`（M1，提案完成、实现进行中）：本能力实现其 `internal/interpreter/ports.go` 冻结的 `BehaviorSynthesizer` 挂载点（`Perform(ctx, client, target, act)`，`Action` 只含 Type/Intent/Hint/Text/SecretRef/Option），接口签名以 M1 实现期冻结为准；修复/正常执行都经解释器既有 `HumanClick`/`HumanType`/`HumanScroll` 调用路径。**实施 gate：注入与 e2e 依赖 M1 `replay-interpreter` 实现落地**；控制面派生/采样与驱动侧生物力学纯逻辑可用 fake 依赖先行。
  - `browsernode-contract`（M0，已归档）：合成只经 `HumanClick`/`HumanType`/`HumanScroll` 与 `BehaviorParams{hand, tremor, wpm, scroll_style}` 表达（守 I-1），本 change 不演进该契约。
  - `driver-cdp`（M1，已实现并归档）：驱动侧生物力学替换 `drivers/driver-cdp/driver_cdp/behavior.py` 的 `FallbackSampler`（保留 `BehaviorSynthesizer` Protocol 与 `PointerSample`/`KeySample`/`ScrollSample` 接缝），OS 级注入替换 `humanize.py` 的 CDP `Input.*` 保底路径；均在 driver-cdp 预留的可注入接口之后，不改其契约行为。
  - `profile`（M1，已实现并归档）：读取身份库提供的 `IdentitySpec{profile, seed}` 作为行为风格派生输入（I-3 稳定来源）。
  - `skill-package`（M0，已实现）：消费 `BehaviorHint{Importance}` 语义档位（类型层面已禁止数值时序参数，I-2）；合成不产生任何回写。
- **接口边界（为下游 change 预留）**：行为面 `(profile, seed)` 派生是 `fingerprint-coherence`（M3）的直接协调点——本 change 提供可被其关系型 DAG 收纳的行为面派生节点；行为一致性判据是 `stealth-ladder-tiers`（M3）的消费点。本能力 MUST NOT 直连 Cognition/LLM、MUST NOT 触碰技能包回写、MUST NOT 感知隐身档位选择逻辑。
- **数据模型**：不新增持久化实体——行为风格分布为进程内、由 `(profile, seed)` 确定性派生，会话/Run 结束即释放；无缓存、无跨进程新协议。
- **配置**：不新增 config 顶层段——派生与采样的标定常量在包内保守冻结（配置化随 M4 治理统一开段，论证见 design）。
- **代码位置**：`internal/behavior/`（控制面派生 + 采样 + 重要性 dwell + `interpreter.BehaviorSynthesizer` 实现）；`drivers/driver-cdp/driver_cdp/behavior.py` + `humanize.py`（驱动侧生物力学与 OS 级注入）；daemon 装配层注入（`cmd/praxisd/`）。
- **测试模式**：纯逻辑单测（派生确定性/身份稳定性/异身份区分度、采样重采样方差、重要性单调性、生物力学几何/统计性质）+ 不变量守护测试（I-1 静态 import 校验、I-2 两次执行非逐帧相同 + 无轨迹字段消费、I-3 同身份稳定/异身份有别、I-4 合成零 LLM 与 token_cost 不变、I-5 机密不入采样日志的否定用例）+ 契约测试（驱动侧采样接缝与 humanize 消费）+ 集成/e2e（真实 driver-cdp 的 OS 级注入行为、SC3/SC4 行为一致性自检）。

## Impact

- 新增代码：`internal/behavior/`（控制面派生/采样/dwell/合成器及其单测）；`drivers/driver-cdp/driver_cdp/behavior.py`（生物力学采样器替换保底）与 `humanize.py`（OS 级注入路径）及其驱动侧测试。
- 修改代码：`cmd/praxisd/` 装配层（注入 `internal/behavior` 合成器替换占位）；`internal/interpreter/synth.go` 的 `placeholderSynthesizer` 降级为 nil 兜底/测试默认（不删，保回滚）。
- 依赖：不新增控制面 Go 第三方依赖；驱动侧 OS 级注入依赖落 Python 生态（CDP-Patches 类），经 `Caps` 协商与降级，选型在 design.md 论证。
- 下游解锁：`fingerprint-coherence`（M3，收纳行为面 seed 派生为 DAG 节点）、`stealth-ladder-tiers`（M3，消费行为一致性判据 + 按档位选择注入路径）；巩固 M1/M2 的隐身闭环（SC3 行为半边）。
- 无破坏性变更：填充 M1 预留接缝，契约与接口签名不变，旧调用方与占位路径可回退。
