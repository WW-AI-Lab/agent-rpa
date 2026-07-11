## 1. 控制面包骨架与派生/采样接缝（纯逻辑，无跨 change gate，可立即动工）

- [ ] 1.1 建 `internal/behavior/` 包骨架：合成器构造器（依赖经接口注入——身份画像来源、RNG 源、行为一致性判据查询口，便于 fake 先行）、`BehaviorProfile` 风格分布类型（`hand`/`tremor` μ+σ/`wpm` 均值/`scroll_style`/错字率/overshoot 倾向）、标定常量单处定义（design D8）；上下文输入：design D1/D4、spec「BehaviorSynthesizer 本体实现与注入」；完成标准：`go build ./internal/behavior/...` 通过，包不 import 任何具体驱动库与 `internal/cognition`。主 agent 顺序完成，作为包内并发 gate。
- [ ] 1.2 实现 `(profile, seed)` 确定性派生风格分布：以 `IdentitySpec.seed` 为唯一种子、稳定哈希派生风格分布参数，同身份字节级稳定、异身份可区分；上下文输入：design D4/D5、spec「行为风格从 (profile, seed) 派生（I-3）」、`openspec/specs/profile/spec.md`；完成标准：同 seed 两次派生字节级一致、异 seed 超区分阈值、无会话级重掷路径 三组单测通过。可由 sub-agent 独立完成。
- [ ] 1.3 实现每次 `Perform` 新鲜采样：从风格分布用新鲜熵采样一组 `browsernode.BehaviorParams{hand, tremor, wpm, scroll_style}`，暴露最近采样序列观测口（类比 `synth.go` 的 `SampledTimings`）供守护测试；上下文输入：design D4/随机源边界、spec「回放期重采样，绝不复刻轨迹（I-2）」、`internal/interpreter/synth.go`；完成标准：两次采样非逐帧相同、分布参数不变而样本变化、观测口返回副本 单测通过。可由 sub-agent 独立完成。

## 2. 控制面合成器本体与重要性停顿（依赖 1.1 骨架）

- [ ] 2.1 实现 `interpreter.BehaviorSynthesizer` 本体：按 `act.Type` 分派 `HumanClick`/`HumanType`/`HumanScroll`（select 经拟人点击目标选项，与 `synth.go` 既有映射一致），`type` 分支按 `Text`/`SecretRef` 二选一设置契约 oneof，只设置 `BehaviorParams` 采样约束不设任何轨迹/时序字段；上下文输入：design D1/D2、spec「只经拟人原语契约执行（I-1）」、`internal/interpreter/ports.go`+`synth.go`；完成标准：三类原语分派正确、`secret_ref` 分支走 oneof、`BehaviorParams` 无轨迹字段 单测通过（fake `BrowserNodeClient` 记录调用）。依赖 1.3。
- [ ] 2.2 实现重要性缩放停顿（控制面 macro dwell）：`act.Hint.Importance` 高档位在发起原语前插入更长的重采样 dwell（sleep），普通档位更短，dwell 不进 `BehaviorParams`、每次重采样、不影响断言/控制流；上下文输入：design D3、spec「重要性缩放停顿」、`pkg/skillpkg/types.go` 的 `BehaviorHint`；完成标准：高档位 dwell 统计上长于普通档、`BehaviorParams` 字段集不变、两次同动作 dwell 不同 单测通过。依赖 2.1，可由 sub-agent 独立完成。
- [ ] 2.3 实现行为一致性判据查询口：暴露"同身份风格稳定"与"合成动作非瞬移/人类量级时序"的可断言判据（供 `stealth-ladder-tiers`/`SelfCheck` 消费）；上下文输入：spec「行为一致性自检支撑（SC3/SC4）」；完成标准：同身份稳定/异身份有别报告、无零位移瞬点/无零时延固定节奏判定 单测通过。依赖 1.2/1.3，可由 sub-agent 独立完成。

## 3. 驱动侧生物力学（替换 FallbackSampler；driver-cdp 已实现，可先行）

- [ ] 3.1 实现鼠标运动生物力学：替换 `behavior.py` 的 `FallbackSampler.sample_pointer_path`——三次 Bezier 路径（弯曲控制点）+ 至少一次 overshoot/correction 回正 + Fitts 定律运动时长（距离↑/目标尺寸↓ → 时长↑）+ 由 `params.tremor` 缩放的 Gaussian 抖动，中间点数 >1，末点精确落于目标；保留 `BehaviorSynthesizer` Protocol 与 `PointerSample` 接缝；上下文输入：design D2、spec「鼠标运动生物力学」、`drivers/driver-cdp/driver_cdp/behavior.py`；完成标准：Bezier+overshoot 结构、Fitts 单调性、tremor 缩放、非瞬移 采样序列单测通过。可由 sub-agent 独立完成。
- [ ] 3.2 实现键入生物力学：替换 `sample_typing`——lognormal digraph 逐键延迟（中位数由 `wpm` 反相关定标）+ 低概率错字→回删→纠正序列（最终结果与目标文本一致）+ 空格后额外停顿；上下文输入：spec「键入生物力学」、`humanize.py` 的 secret 注入纪律；完成标准：lognormal 分布性质、wpm 反相关、偶发错字回删且结果一致、空格后停顿 采样序列单测通过。可由 sub-agent 独立完成。
- [ ] 3.3 实现滚动生物力学：替换 `sample_scroll`——惯性减速分段（后段步长 < 前段）+ 依内容长度插入阅读停顿 + `scroll_style` 选择风格；上下文输入：spec「滚动生物力学」；完成标准：惯性减速单调性、阅读停顿插入、每次重采样 采样序列单测通过。可由 sub-agent 独立完成。

## 4. 驱动侧 OS 级输入注入（替换 CDP 保底路径；受注入库 gate）

- [ ] 4.1 【实施 gate】评估并确定 OS 级注入库（CDP-Patches 或等价）与其许可/平台覆盖，确定经 `Caps` 的哪个能力位声明支持（design Open Questions、R2 纪律）；完成标准：库选型与降级判定记录在案，gate 满足前 4.2 以既有 CDP 保底为默认路径。主 agent 顺序完成。
- [ ] 4.2 （gate: 4.1）实现 OS 级注入路径替换 `humanize.py` 的 CDP `Input.dispatchMouseEvent`/`insertText` 保底：具能力时经 OS 级/CDP-Patches 注入采样出的轨迹/时序，`Capabilities` 声明不支持时诚实降级 CDP 保底而非失败、降级对上层可观测；注入路径切换不改采样的生物力学性质；上下文输入：spec「OS 级输入注入（第③层）」、`drivers/driver-cdp/driver_cdp/humanize.py`；完成标准：具能力经 OS 级注入/无能力降级 CDP 不失败/降级可观测 契约测试通过（driver-cdp 契约测试套件 + fake 能力声明）。依赖 3.1–3.3。

## 5. 注入装配与跨 change 集成（受实施 gate 约束）

- [ ] 5.1 【跨 change 实施 gate 清单】逐项确认并记录：(a) M1 `replay-interpreter-zero-token` 实现落地（`BehaviorSynthesizer` 接口与 `NewInterpreter(synth, ...)` 注入点在 `internal/interpreter/` 实际冻结、`HumanClick`/`HumanType`/`HumanScroll` 调用路径可用）；(b) `fingerprint-coherence`（M3）是否已提案（决定行为面 seed 派生对接是"本 change 兜底"还是"以其 DAG 结果为准"，design D5/Open Questions）；(c) driver-cdp 会话可执行 OS 级注入的目标环境（真实 Chrome）。gate 满足前，第 1–4 节纯逻辑切片全部以 fake/stub 依赖先行；5.2–5.4 逐项按其 gate 解锁。主 agent 顺序完成。
- [ ] 5.2 （gate: 5.1a）daemon 装配层注入：在 `cmd/praxisd/` 以 `internal/behavior` 合成器构造 `Interpreter`（替换 `synth == nil` 时的 `placeholderSynthesizer` 在生产路径的角色），不改解释器主体与接口签名；`synth.go` 占位保留为兜底/测试默认；完成标准：注入后交互节点经 `internal/behavior` 合成、未注入回 M1 占位 的集成测试通过。主 agent 顺序完成（涉及装配层）。
- [ ] 5.3 （gate: 5.1b）行为面 seed 派生对接 `fingerprint-coherence`：以 `IdentitySpec.seed` 为唯一种子的 seam 与其 DAG 收纳约定对齐（种子唯一来源、派生函数持有方），落地则以其结果为风格来源、行为契约不变；上下文输入：design D5、spec「行为面 seed 派生与 fingerprint-coherence 协调」；完成标准：契约测试锁定"种子唯一来自 IdentitySpec.seed"、以 DAG 结果为准时接口签名不变 通过。主 agent 顺序完成（跨 change 协调）。
- [ ] 5.4 （gate: 5.1a+c）SC3/SC4 行为半边 e2e：真实 driver-cdp 会话执行一段含点击/键入/滚动/高重要性提交的技能回放——断言 OS 级注入生效（会话期无可检测 CDP 输入痕迹）、两次回放时序非逐帧相同、同身份风格稳定、行为一致性自检通过；上下文输入：spec「行为一致性自检支撑（SC3/SC4）」、蓝图 03 验收表；完成标准：行为一致性自检 e2e 通过（`go test -tags=integration` + 驱动侧测试）。主 agent 顺序完成（e2e 环境）。

## 6. Parallelization Plan

- [ ] 6.1 主 agent 顺序完成 1.1（包骨架、注入接口面、`BehaviorProfile` 类型与标定常量是全部切片的共享契约）与 4.1（注入库 gate）、5.1（跨 change gate 清单），作为并发 gate；不并发。
- [ ] 6.2 gate 通过后并发派发四个独立切片：sub-agent A = 1.2 + 1.3（控制面派生与采样，I-3/I-2 本体）、sub-agent B = 2.1 + 2.2 + 2.3（控制面合成器本体 + 重要性 dwell + 一致性判据，内部 2.1→2.2/2.3）、sub-agent C = 3.1 + 3.2 + 3.3（驱动侧三类生物力学，各自独立）、sub-agent D = 4.2（OS 级注入路径，依赖 C 的采样接缝）；共享上下文文件：proposal.md、design.md、specs/behavior-synthesis/spec.md、`internal/interpreter/ports.go`+`synth.go`+`engine.go`、`api/proto/browsernode.proto`、`pkg/skillpkg/types.go`+`invariant_i2.go`、`drivers/driver-cdp/driver_cdp/behavior.py`+`humanize.py`、`openspec/specs/{browsernode-contract,driver-cdp,profile}/spec.md`；允许编辑范围：A 限 `internal/behavior/derive*`+`sample*`，B 限 `internal/behavior/synth*`+`dwell*`+`selfcheck*`，C 限 `drivers/driver-cdp/driver_cdp/behavior.py`，D 限 `drivers/driver-cdp/driver_cdp/humanize.py`，均禁止改 1.1 冻结的构造器接口/`BehaviorProfile` 类型/标定常量与 M1/M0 契约（需改先回主 agent 决策）；预期产出：实现 + 对应 scenario 单测（fake/stub 依赖）；主 agent 汇总方式：合并后统一 `go build ./... && go test ./internal/behavior/...` 与驱动侧 `pytest` 解决冲突。
- [ ] 6.3 跨 change 实施 gate（如实标注，与 5.1 对应）：第 1–3 节控制面/驱动侧纯逻辑切片**无 M1 未落地依赖，可立即动工**（派生、采样、dwell、三类生物力学全部基于 M0/M1 已实现的 `browsernode` 契约 + driver-cdp 已冻结接缝 + fake 依赖）；第 4 节受注入库 gate（4.1）；第 5 节按 gate 解锁——5.2 依赖 M1 `replay-interpreter` 实现、5.3 依赖 `fingerprint-coherence` 提案进度、5.4 依赖 M1 实现 + 真实 Chrome 环境；gate 满足顺序不确定时 5.2/5.4 由主 agent 顺序完成（装配与 e2e，不并发），5.3 随 `fingerprint-coherence` 提案节奏推进。
- [ ] 6.4 测试矩阵起草（生物力学几何/统计断言用例、派生稳定性/区分度用例、重采样方差用例、不变量守护用例枚举、行为检测基准测点清单）可由 sub-agent 先行完成，主 agent 审核后纳入各切片与第 7 节。

## 7. Architecture Verification

- [ ] 7.1 不变量 I-1 静态校验：lint/static check 断言 `internal/behavior/**` 不 import 任何具体驱动库、不 import `internal/cognition`/LLM SDK，且对传输的调用点仅 `HumanClick`/`HumanType`/`HumanScroll`；断言发往契约的 `BehaviorParams` 只设 `hand`/`tremor`/`wpm`/`scroll_style`，无任何轨迹/逐帧/时序字段；对应 spec「只经拟人原语契约执行（I-1）」。可由 sub-agent 并发实现。
- [ ] 7.2 不变量 I-2 守护测试：同一 `(身份, 语义档位, 目标)` 连续两次执行的采样序列非逐帧相同（控制面参数采样 + 驱动侧轨迹采样两层各自断言）；固定输入多次回放控制流/断言/产出结构一致而微观时序不同；`Action`/`BehaviorParams` 无轨迹字段被消费（静态 + 运行时）；自愈重试经本合成器重采样（gate 同 5.2/self-heal 落地）；对应 spec「回放期重采样，绝不复刻轨迹（I-2）」。
- [ ] 7.3 不变量 I-3 守护测试：同 `(profile, seed)` 派生风格分布字节级稳定（跨会话/跨进程复现）、异 `seed` 风格超区分阈值、无会话级重掷路径；种子唯一来自 `IdentitySpec.seed`（与 `fingerprint-coherence` 同源前置）；对应 spec「行为风格从 (profile, seed) 派生（I-3）」「行为面 seed 派生与 fingerprint-coherence 协调」。
- [ ] 7.4 不变量 I-4 守护测试：仅含拟人交互的回放 `token_cost == 0` 且合成期 LLM/Cognition 调用次数为 0；`cognition.adapters` 为空 + 无 LLM 密钥时合成完整执行、无外部依赖错误（I-6 行为半边）；对应 spec「合成零 LLM（I-4）」。可由 sub-agent 并发实现。
- [ ] 7.5 不变量 I-5 守护测试：以 `secret_ref` 键入的合成——明文不出现在采样观测/最近采样序列/日志/跨边界消息（否定用例，控制面与驱动侧各自独立断言），只见 `%vault:...%` 占位；对应 spec「键入生物力学」的机密 scenario。
- [ ] 7.6 契约测试（跨层/跨 change 接口锁定）：driver-cdp 契约测试套件覆盖替换后的采样接缝（`sample_pointer_path`/`sample_typing`/`sample_scroll` 仍满足 Protocol 与 `humanize` 消费、`params_from_proto` 转换）；`BehaviorSynthesizer` 本体满足 M1 接口签名（未改签名、`synth==nil` 退化占位）；`BehaviorParams` 契约形状不变（`browsernode-contract` 14 方法与字段集不变）；对应 spec「BehaviorSynthesizer 本体实现与注入」「OS 级输入注入（第③层）」。可由 sub-agent 并发实现。
- [ ] 7.7 生物力学性质验证：鼠标 Bezier+overshoot 结构与 Fitts 单调性、键入 lognormal 分布与 wpm 反相关、滚动惯性减速单调性、重要性 dwell 单调性——均以采样序列的几何/统计断言（在 `_TIME_SCALE` 缩放前判定时序性质）；行为检测基准（BioCatch/NuData 类测点或自建）作为可复跑基准纳入 CI（对齐 SC3/SC4、蓝图 03 验收表）。
- [ ] 7.8 回滚验证：撤除 daemon 装配层注入后解释器回 M1 `placeholderSynthesizer` 语义且 `go build ./...`/既有测试全绿；驱动侧改回 `FallbackSampler`/CDP `Input.*` 保底后 driver-cdp 契约测试全绿；无 proto/接口/持久化/配置副作用；对应 design Migration Plan。
