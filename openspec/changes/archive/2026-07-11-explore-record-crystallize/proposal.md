# explore-record-crystallize · Proposal

## Why

Agent-RPA 的经济性来源是"Agent 探索一次（花 Token）→ 结晶为参数化技能 → 之后 0 Token 确定性回放"（蓝图 [01 §7](../../../docs/blueprint/01-architecture.md)、[02](../../../docs/blueprint/02-skill-lifecycle.md)）。M0 已提案三份地基契约（`browsernode-contract`、`cognition-port`、`skill-package`），但契约本身不产生技能：必须有一条**探索主链路**把外部 Agent 的一次成功探索，确定性地转化为可复用的技能包。路线图把本变更列为 M1 垂直切片的核心环节——没有它，`replay-interpreter-zero-token` 无技能可回放，M1 里程碑（单站点 explore→crystallize→shadow replay，SC1/SC2）无法验收。

本变更只做**底座侧**的探索期能力：多模态感知（observe）、拟人执行（act）、抽取（extract）三个低层原语的 inbound 暴露，Recorder 边探索边确定性采集，Crystallizer 四步确定性结晶产出 draft 技能包。**思考（Planner-Actor-Validator）在外部 Agent 侧，不在底座内**（不变量 I-6，蓝图 02 §2 v2 澄清）：底座是"手脚+记忆"，Agent 用 observe/act/extract 完成自己的推理循环，底座只感知、执行、记录、结晶。这条边界若不在规格层面钉死，探索器实现极易滑向"底座内嵌规划循环"，侵蚀 I-6。

## What Changes

- **新增 inbound 低层原语服务**（控制面，供外部 Agent 逐步驱动探索，蓝图 06 §1-2 低层工具）：
  - `observe`：返回多模态页面上下文（截图 + AX-tree + DOM 摘要，必要时 OCR/坐标）与带 `%变量%` 占位的候选动作；采集本身 0 Token，经 `BrowserNode.Snapshot` 获取（多模态融合的完整能力属 M2 `multimodal-sensing`，本变更按其接口占位引用）。
  - `act`：执行单步拟人动作（映射到 `BrowserNode` 的 `HumanClick`/`HumanType`/`HumanScroll`/`Navigate` 等），只接受拟人原语；机密以 `secretRef`/`%vault:...%` 引用传入，明文不过边界。
  - `extract`：按调用方给定 schema 从当前页抽取结构化数据。
  - 本变更交付的是控制面服务与 Go API（探索 Run 会话模型 + 原语实现）；完整 MCP 工具面封装属 M5 `mcp-agent-interface`。
- **新增 Recorder（录制器）**：探索 Run 内，对每个成功的 act/extract **即时**记录——语义动作（type + 意图描述 + 输入来源）、多模态定位器候选（AX ref+role/name、CSS、XPath、视觉锚点等 ≥2 种）、断言候选（URL 变化、元素出现、值相等、抽取非空…）、页面指纹（关键容器 AX 子树 hash）、抽取 schema。**只记录"做什么"，不记录鼠标轨迹/时序/节奏**（I-2）。
- **新增 Crystallizer（结晶器）**：探索结束后，把原始录制轨迹经四步**确定性**流水线结晶为技能包（蓝图 02 §3）：
  - ① 去噪：基于 Agent 标记的步级成功/失败点回溯最短成功路径，剔除试错与回退。
  - ② 参数化：把探索期具体输入提升为 `${inputs.*}` 变量并产出变量 schema；凭据类输入固化为 `%vault:...%` 占位（I-5）。
  - ③ 定位器生成：每个交互节点固化 ≥2 种定位器并按韧性梯度（ax ≥ attr > css/xpath > visual/text）初始化 rank。
  - ④ 断言/抽取固化：把断言候选与抽取 schema 写死为可执行断言（默认 `on_fail=heal`）与输出 schema。
  - 全部四步**无 Agent 时可完成**；仅"去噪歧义判断/参数命名/断言补全"可**可选**经 Cognition Port 的 `AssistCrystallize` 请 Agent 辅助，失败或未配置驱动时回退确定性默认策略（I-6）。
- **产出 draft 技能包**：结晶产物为 `status=draft` 的技能包，结构完全遵循 `skill-package` capability 定义的 schema（manifest/io/action_graph/provenance），经其 validator 校验后写入注册表；Trialing 影子回放与发布门禁属 `replay-interpreter-zero-token`，不在本变更内。
- 不含：Planner-Actor-Validator 推理循环（外部 Agent 职责）、回放解释器、自愈、MCP 工具面、多模态融合引擎本体、`explore_task` 高层托管探索（outbound 托管循环属 M5 `agent-driver-adapters`）。
- 无破坏性变更（**BREAKING** 无；全部为新增能力）。

## Capabilities

### New Capabilities

- `explore`: 探索期 inbound 低层原语——探索 Run 会话模型与 observe（多模态上下文+候选动作）/ act（拟人单步）/ extract（schema 抽取）三原语的底座侧契约；思考留在外部 Agent 侧的边界约束（I-6）。
- `recorder`: 探索期确定性录制——对每个成功动作即时采集语义动作、≥2 种多模态定位器候选、断言候选、输入来源、页面指纹与抽取 schema；不采集轨迹/时序（I-2）。
- `crystallizer`: 确定性结晶四步流水线——去噪/参数化/定位器生成/断言与抽取固化，产出符合 skill-package schema 的 draft 技能包；可选 Cognition Port 辅助但无 Agent 亦可完成（I-6），机密仅 `%vault:...%` 占位（I-5）。

### Modified Capabilities

（无。`openspec/specs/` 当前为空，M0 各契约提案尚未 archive，本变更全部为新增 capability。）

## Architecture Impact

- **依赖的契约（按 capability 引用）**：
  - `skill-package`（M0 `skill-package-schema`）：结晶产物的结构与校验唯一遵循该 schema；Crystallizer 不自造包格式，产包后必须过其 validator。
  - `cognition-port`（M0 `cognition-port-contract`）：结晶辅助只经其 `AssistCrystallize` 操作与厂商无关信封，且为可选路径。
  - `browsernode-contract`（M0）：observe/act/extract 只消费 `Snapshot`/拟人原语/`Extract`，不依赖任何驱动私有能力（I-1）。
  - `multimodal-sensing`（M2，尚未提案）：observe 的多通道融合能力按接口占位引用——本变更定义 observe 需要的多模态上下文形态并以 `BrowserNode.Snapshot` 的原始通道为最小实现，融合/OCR/回沉定位器增强在 M2 落地时替换实现、不改契约。
- **组件落位**（蓝图 01 §3 组件目录）：探索 Run 会话与原语服务落 `internal/orchestrator`（探索 Run 类型）+ `internal/recorder`、结晶器落 `internal/crystallizer`；复用 `bootstrap-praxisd-skeleton` 的组件装配与 config 机制，不新发明生命周期。
- **不变量映射**：I-2 由 Recorder 的采集白名单（无轨迹/时序字段）+ skill-package validator 的否定式校验双重守护；I-6 由"结晶四步确定性默认路径 + Cognition Port 仅可选"守护；I-5 由参数化步骤的机密占位化 + act 的 `secretRef` 传递守护；I-4 计量沿用 cognition-port 的审计钩子。
- **测试模式**：结晶去噪/参数化/定位器生成/断言固化为纯逻辑，必须有单测（AGENTS.md 测试策略）；不变量守护测试（产物无时序字段、无明文机密、无 Agent 时结晶可完成）；探索链路集成测试依赖 `browser-runtime-lifecycle` + `transport-driver-cdp-t2`（M1 并行变更），契约层用 fake `BrowserNode` 驱动先行。

## Impact

- 新增代码：`internal/recorder/`（录制轨迹模型与采集）、`internal/crystallizer/`（四步流水线）、`internal/orchestrator/`（探索 Run 与 observe/act/extract 原语服务的探索侧扩展）。
- 依赖变更：import `pkg/skillpkg`（技能包类型与 validator）、`api/proto` 生成的 `BrowserNode` stub、`internal/cognition`（Port 接口）；**不引入**任何 LLM SDK。
- 下游解锁：`replay-interpreter-zero-token`（消费 draft 技能包做影子回放）、`mcp-agent-interface`（M5，把 observe/act/extract 与 explore_task 暴露为 MCP 工具）。
- 里程碑：与 `replay-interpreter-zero-token` 共同构成 M1 验收（SC1/SC2）的探索半环。
