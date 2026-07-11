# explore-record-crystallize · Tasks

## 1. 依赖对齐与骨架接入

- [x] 1.1 确认所依赖契约的引用点：`pkg/skillpkg`（技能包类型+validator）、`api/proto` 生成的 `BrowserNode` stub、`internal/cognition`（Port 接口 `AssistCrystallize`）；以 capability 名引用，不冻结未定稿字段。上下文：proposal Architecture Impact、design D5。产出：依赖清单与占位适配点。
- [x] 1.2 在 `internal/orchestrator` 复用 `bootstrap-praxisd-skeleton` 的组件装配与 config 机制，注册"探索 Run"这一 Run 类型与 Recorder/Crystallizer 组件（不新建独立生命周期，design D1）。完成标准：daemon 起停时组件被正确装配。

## 2. explore capability：Run 会话与低层原语

- [x] 2.1 实现探索 Run 会话模型：创建 Run（绑定 `BrowserNode` 隐身会话+激活录制上下文）、目标达成结束（移交 Crystallizer）、放弃（不结晶、保留轨迹、释放会话）。对应 spec `探索 Run 会话模型` 三个 scenario。
- [x] 2.2 实现 `observe`：经 `BrowserNode.Snapshot` 返回截图+AX-tree(含 ref)+DOM 摘要+带 `%变量%` 占位的候选动作；`multimodal-sensing` 缺席时降级为原始通道。对应 spec `observe 原语` 三个 scenario。
- [x] 2.3 实现 `act`：只接受拟人原语/语义动作白名单，映射到 `HumanClick`/`HumanType`/`HumanScroll`/`Navigate`；机密以 `secretRef`/`%vault:...%` 传入；拒绝非白名单动作类型；返回页面新状态摘要。对应 spec `act 原语` 四个 scenario。
- [x] 2.4 实现 `extract`：按调用方 schema 确定性抽取结构化数据，记录字段定位与 schema 进录制上下文。对应 spec `extract 原语` 两个 scenario。
- [x] 2.5 守护 I-6 边界：确保代码路径中不存在底座发起的"观察→决策→再动作"自动推理循环；无 Agent 驱动时三原语仍可用。对应 spec `思考留在外部 Agent 侧` 两个 scenario。

## 3. recorder capability：确定性录制

- [x] 3.1 定义录制轨迹数据模型，字段为**白名单**：语义动作类型、意图描述、输入来源标注、定位器候选、断言候选、页面指纹、抽取 schema；无任何时序/轨迹字段（I-2）。
- [x] 3.2 实现边探索边即时录制：每个成功 act/extract 立即追加录制条目（不延迟批量重建）。对应 spec `边探索边即时录制` 两个 scenario。
- [x] 3.3 实现多模态定位器候选采集（≥2 种，kind 与 `skill-package` 定位器 kind 集合一致），不足时标记 `insufficient_locators`。对应 spec `采集多模态定位器候选` 两个 scenario。
- [x] 3.4 实现断言候选与页面指纹采集（url_matches/element_appears/nonempty/... + 关键容器 AX 子树 hash）。对应 spec `采集断言候选与页面指纹` 两个 scenario。
- [x] 3.5 实现输入来源标注（常量/意图参数/步间数据流/机密），机密只留占位。对应 spec `标注输入来源以支撑参数化` 两个 scenario。

## 4. crystallizer capability：确定性四步流水线

- [x] 4.1 实现流水线骨架：固定顺序去噪→参数化→定位器生成→断言固化，后步以前步产物为输入；同输入产等价包（确定性）。对应 spec `确定性四步结晶流水线` 两个 scenario。
- [x] 4.2 实现 ① 去噪：基于 Agent 步级成功/失败标记回溯最短成功路径，剔除试错/回退，保留抽取依赖链。对应 spec `① 去噪回溯最短成功路径` 两个 scenario。
- [x] 4.3 实现 ② 参数化：意图参数→`${inputs.*}` + 变量 schema；步间→`${steps.<id>.out.*}`；机密→`%vault:...%`；产物无明文机密（I-5）。对应 spec `② 参数化与机密占位` 两个 scenario。
- [x] 4.4 实现 ③ 定位器生成：每交互节点固化 ≥2 种定位器并按韧性梯度初始化 rank；不足且无法确定性补足则标记待补采。对应 spec `③ 每交互节点生成 ≥2 种定位器并按韧性排序` 两个 scenario。
- [x] 4.5 实现 ④ 断言/抽取固化：交互节点默认 `on_fail=heal` 且 ≥1 条断言；抽取节点固化字段级定位/类型/正则与顶层 output_schema。对应 spec `④ 断言与抽取固化` 两个 scenario。
- [x] 4.6 实现可选 `AssistCrystallize` 辅助与回退：辅助失败/超预算/无驱动时回退确定性默认策略，调用经计量审计（I-4）；无 Agent 时四步完整完成（I-6）。对应 spec `结晶无 Agent 亦可完成` 三个 scenario。
- [x] 4.7 产物经 `skill-package` validator 校验后以 `status=draft` 写入注册表，非法包返回结构化错误不入库；Crystallizer 不自造格式。对应 spec `产出符合 skill-package schema 的 draft 技能包` 两个 scenario。

## 5. 单元测试（纯逻辑，AGENTS.md 测试策略）

- [x] 5.1 去噪最短成功路径与依赖链保留单测。
- [x] 5.2 参数化输入来源分类（常量/意图/步间/机密）单测。
- [x] 5.3 定位器生成数量与韧性排序单测。
- [x] 5.4 断言/抽取固化（on_fail=heal、output_schema 汇总）单测。
- [x] 5.5 结晶确定性单测：同一录制轨迹两次结晶产出等价包。

## 6. Parallelization Plan

- [x] 6.1 主 agent 先顺序完成 §1（依赖对齐/骨架接入）与录制轨迹数据模型（3.1）——它是三个 capability 的共享数据契约，必须由主 agent 定稿后再并发，避免同文件冲突。
- [x] 6.2 数据模型定稿后可三路并发（不同目录、边界清晰）：sub-agent A 做 `explore`（§2，`internal/orchestrator` 探索侧），sub-agent B 做 `recorder`（§3 余下，`internal/recorder`），sub-agent C 做 `crystallizer`（§4，`internal/crystallizer`）。共享上下文：proposal.md、design.md、三份 spec、录制轨迹模型定义。产出：各自 capability 实现 + 通过对应 scenario。主 agent 负责在 observe/act/extract 与 Recorder 采集点、Crystallizer 与录制模型的接缝处汇总对齐。
- [x] 6.3 单元测试（§5）可由 sub-agent 与实现并发编写（读 spec scenario 即可推导用例），主 agent 汇总跑 `go test ./...`。
- [x] 6.4 必须由主 agent 顺序处理的接缝：录制轨迹模型（3.1）、Crystallizer 产物过 validator 的入库接口（4.7）、config 段扩展（1.2）——这些跨 capability 或触碰共享契约，不并发。

## 7. Architecture Verification

- [x] 7.1 【I-2 守护测试】断言任意录制条目与结晶产物 `action_graph` 均不含时序/轨迹字段（白名单外字段被拒）；覆盖 recorder spec `只记录做什么` 与 crystallizer spec `结晶产物不含时序/轨迹`。
- [x] 7.2 【I-5 守护测试】否定用例：探索期机密全链（act 入参→录制→产物→日志）只见 `%vault:...%` 占位，无明文；validator 拒绝含明文机密的包。
- [x] 7.3 【I-6 守护测试】未配置任何 Cognition Port 驱动时：探索 Run 可创建、observe/act/extract 可用、四步结晶完整产出合法 draft 包（参数用确定性默认命名）。
- [x] 7.4 【I-4 守护测试】一次探索 Run 内 observe/act/extract 与默认结晶路径的底座侧 LLM 调用计数为 0；`AssistCrystallize` 调用被计量审计。
- [x] 7.5 【契约复用回归】Crystallizer 产物必须经 `skill-package` validator（不绕过、不自造格式）；用 fake `BrowserNode` 与 fake Cognition adapter 做契约层测试，验证只依赖统一契约（守 I-1）。
- [ ] 7.6 【集成/e2e，依赖 gate】待 `browser-runtime-lifecycle`+`transport-driver-cdp-t2` 就绪后，跑单站点 explore→record→crystallize 产出 draft 包（交由 `replay-interpreter-zero-token` 做影子回放，构成 M1/SC1/SC2 验收）。→ 本 change 归档时顺延至 M1 里程碑集成验收：真实浏览器 e2e 依赖 `replay-interpreter-zero-token`（进行中）与 orchestrator↔transport 拨号装配（当前为 `NoTransportDialer` 占位）；契约层全链已由 `test/invariants/explore_crystallize_test.go` 用 fake `BrowserNode` 先行覆盖。
- [x] 7.7 【lint/static + 回滚验证】`go vet`/`go test ./...` 通过；确认回滚仅需移除 `internal/recorder`、`internal/crystallizer` 与 orchestrator 探索侧扩展，不影响其它组件（design Migration Plan）。
