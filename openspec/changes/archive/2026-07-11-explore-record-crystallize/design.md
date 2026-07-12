# explore-record-crystallize · Design

## Context

Agent-RPA 的价值主张是"探索一次（花 Token）→ 结晶为参数化技能 → 0 Token 确定性回放"（蓝图 [01](../../../docs/blueprint/01-architecture.md)/[02](../../../docs/blueprint/02-skill-lifecycle.md)）。M0 三份地基契约（`browsernode-contract`、`cognition-port`、`skill-package`）已提案但尚未 archive，`openspec/specs/` 目前为空。本变更是 M1 垂直切片的"探索半环"，与 `replay-interpreter-zero-token`（回放半环）共同构成 M1 里程碑（单站点 explore→crystallize→shadow replay，SC1/SC2）。

关键约束来自架构不变量：
- **I-6**：底座不内置 Agent，思考经 Cognition Port 委托；无 Agent 时底座仍能完成确定性部分。本变更必须把"探索期思考在外部 Agent、底座只感知/执行/记录/结晶"的边界在代码结构上钉死。
- **I-2**：技能包只存"做什么"；本变更是"做什么"的**生产者**，是 I-2 最容易被侵蚀的地方（录制器天然有采集轨迹的冲动）。
- **I-5**：机密只以占位出现，探索期输入极可能含凭据。
- **I-4**：底座零 LLM 调用；observe/act/extract/结晶默认路径必须 0 Token。

Stakeholders：外部 Agent 驱动（消费 observe/act/extract）、`replay-interpreter-zero-token`（消费 draft 技能包）、`skill-package`（产物格式与校验的唯一真理源）、M2 `multimodal-sensing`/`self-heal-tiered`（后续增强 observe 与消费定位器/断言候选）。

## Goals / Non-Goals

**Goals:**
- 定义并实现探索期 inbound 低层原语（observe/act/extract）的底座侧契约与探索 Run 会话模型。
- 实现 Recorder：边探索边确定性采集"做什么"原料（语义动作/≥2 定位器候选/断言候选/输入来源/页面指纹/抽取 schema），零时序。
- 实现 Crystallizer：确定性四步流水线，产出经 `skill-package` validator 校验的 draft 技能包。
- 在规格与实现结构上守护 I-2（无时序）、I-5（机密占位）、I-6（无 Agent 可结晶）、I-4（0 Token 默认路径）。

**Non-Goals:**
- Planner-Actor-Validator 推理循环（外部 Agent 职责，不进底座）。
- 回放解释器、影子回放门禁、Trialing→Published 状态迁移（属 `replay-interpreter-zero-token`）。
- 分级自愈（L1/L2/L3，属 M2 `self-heal-tiered`）。
- 多模态融合/OCR/回沉定位器引擎本体（属 M2 `multimodal-sensing`，本变更按接口占位）。
- MCP 工具面封装与 `explore_task` 高层托管探索（属 M5 `mcp-agent-interface`/`agent-driver-adapters`）。
- 技能包 schema/validator/注册表存储实现本体（属 M0 `skill-package-schema`，本变更 import 复用）。

## Architecture Assessment

### Existing Design Reuse

- **`skill-package`（M0）**：结晶产物的结构与校验唯一遵循它。Crystallizer import `pkg/skillpkg` 的类型与 validator，**不自造包格式、不绕过 validator**（proposal Architecture Impact 已声明）。这是复用优先级 1（复用已有能力）。
- **`browsernode-contract`（M0）**：observe→`BrowserNode.Snapshot`；act→`HumanClick`/`HumanType`/`HumanScroll`/`Navigate`；extract→`Extract`；机密→`secretRef`。只依赖统一契约，不触碰驱动私有能力（守 I-1）。
- **`cognition-port`（M0）**：结晶辅助只经 `AssistCrystallize` 操作与厂商无关信封，复用其计量审计钩子（守 I-4/I-6）。
- **`bootstrap-praxisd-skeleton`（M0）**：复用其组件装配与 config 机制注册 Recorder/Crystallizer/探索 Run 服务，不新发明生命周期。
- **`multimodal-sensing`（M2，未提案）**：按接口占位——observe 以 `BrowserNode.Snapshot` 原始通道为最小实现，M2 落地时替换融合实现而不改 observe 对外契约。

### Boundaries and Ownership

- **capability 归属**：`explore`（原语+Run 会话，落 `internal/orchestrator` 探索侧扩展）、`recorder`（落 `internal/recorder`）、`crystallizer`（落 `internal/crystallizer`）。
- **调用关系**：外部 Agent →(inbound)→ 探索 Run → observe/act/extract → `BrowserNode`；每个成功 act/extract 同步写 Recorder；Run 结束 → Crystallizer 读录制轨迹 → 产 draft → `skill-package` validator → 注册表。
- **数据/状态所有权**：探索 Run 会话状态由 orchestrator 拥有；录制轨迹由 Recorder 拥有（Run 生命周期内）；draft 技能包所有权在产出后移交注册表（`skill-package`/`skill-registry`）。
- **失败/取消/资源释放**：Run 放弃/失败时 orchestrator 负责关闭浏览器会话、保留录制轨迹供审计、**不触发**结晶；结晶失败返回结构化错误，不产出非法包。
- **并发**：多探索 Run 可并发，每个 Run 的录制上下文隔离；Crystallizer 对单条轨迹是纯函数式流水线，无跨 Run 共享可变状态。

### Options and Rationale

- **原语归属：orchestrator 扩展 vs 新建独立服务**。选 orchestrator 扩展探索侧能力：探索 Run 本质是一种 Run 类型，复用骨架的 Run 装配点；新建独立服务会与未来回放/批量 Run 模型割裂。替代（独立 `internal/explore` 服务）保留为未来重构选项，但当前无跨 Run 复杂度支撑该抽象。
- **结晶：确定性优先 vs Agent 主导**。选确定性四步为默认、Agent 仅可选辅助，直接由 I-6 决定。替代（结晶主循环走 Agent）会让底座在无 Agent 时无法产技能，违反 I-6。
- **I-2 守护：单点校验 vs 双重守护**。选 Recorder 采集白名单 + `skill-package` validator 否定式校验双重守护。仅靠 validator 会让脏数据一路流到结晶末端才被拒；仅靠白名单则无法防御未来字段扩张。双重成本低、收益高。
- **observe 多模态：等 M2 vs 占位最小实现**。选占位最小实现（`Snapshot` 原始通道），让 M1 闭环不被 M2 阻塞；contract 稳定，M2 替换实现即可。

### Quality Attributes

- **可测试性**：结晶四步为纯逻辑，全部可单测（去噪最短路径、参数化来源分类、定位器排序、断言固化）；不变量守护测试为否定用例（无时序字段、无明文机密、无 Agent 可结晶）。
- **安全**：机密全程占位/`secretRef`，明文不过 act 入参、不进录制、不进产物、不进日志（I-5）。
- **可观测**：Cognition Port 辅助调用计量审计（I-4）；探索 Run 与结晶产物含 provenance（探索模型/时间/站点指纹）。
- **可靠性**：结晶对辅助失败/超预算/无驱动均回退确定性默认，不因外部认知失败而中止。
- **性能**：observe/act/extract/结晶默认 0 Token，探索成本仅来自 Agent 侧推理与浏览器采集。

### Complexity and Exceptions

- 本变更不新增外部依赖（复用 M0 契约与 protobuf/工具链），不新增服务/存储/协议——属 roadmap 明确规划的能力切片，非投机抽象。
- 唯一"占位引用"是 `multimodal-sensing`（M2 未提案）：以接口占位控制复杂度，最小实现走 `Snapshot`，回滚即"停用融合、退回原始通道"。

## Decisions

- **D1 探索 Run 作为 orchestrator 的一种 Run 类型**：复用骨架 Run 装配与 config，不新建独立服务。替代：独立 `internal/explore` 服务——当前无支撑其独立生命周期的复杂度，暂不采纳。
- **D2 结晶确定性四步为默认路径，Cognition Port 仅可选辅助且可回退**：由 I-6 强制。替代：Agent 主导结晶——违反 I-6，否决。
- **D3 I-2 双重守护（Recorder 采集白名单 + skill-package validator 否定式校验）**：替代：仅 validator——脏数据流转过长；仅白名单——防御面不足。采纳双重。
- **D4 observe 以 BrowserNode.Snapshot 原始通道为最小实现，融合能力按 multimodal-sensing 接口占位**：替代：阻塞等 M2——拖慢 M1 闭环，否决。
- **D5 产物一律经 skill-package validator 后入库，Crystallizer 不自造格式**：复用优先原则，保证跨组件契约一致。

## Risks / Trade-offs

- [Recorder 采集面无意中引入时序字段，侵蚀 I-2] -> 采集白名单 + validator 否定式校验双重守护 + 专门的"产物无时序字段"守护测试。
- [探索期机密明文经 act 入参泄漏] -> act 只接受 `secretRef`/`%vault:...%`，拒绝明文；录制与日志脱敏；守护测试断言全链无明文。
- [无 Agent 时结晶产出的参数命名过朴素、可用性低] -> 接受权衡：I-6 优先保证"能产技能"；命名优化留给可选 `AssistCrystallize` 与发布前人工审校（默会确认点）。
- [依赖的 M0 契约尚未 archive，签名可能微调] -> 本变更按 capability 名引用而非具体字段冻结；契约层测试用 fake `BrowserNode`/fake Cognition adapter，M0 定稿后对齐。
- [multimodal-sensing 占位与 M2 实际接口偏差] -> observe 对外契约只承诺"截图+AX+DOM 最小集"，融合为可选增强，M2 替换实现不改对外契约。
- [去噪误删有效步导致技能不完整] -> 去噪基于 Agent 步级成功标记回溯 + 保留抽取依赖链；影子回放（下游 change）作为最终门禁兜底。

## Migration Plan

- 无既有实现或数据需要迁移（仓库尚无探索链路代码，`openspec/specs/` 为空）。
- 落地顺序：先接口/类型（探索 Run、observe/act/extract 签名、录制轨迹模型）→ Recorder 采集 → Crystallizer 四步 → 产物过 validator 入库。
- 依赖 gate：契约层可用 fake `BrowserNode` 与 fake Cognition adapter 先行；真实浏览器集成测试待 `browser-runtime-lifecycle`+`transport-driver-cdp-t2`（M1 并行）就绪。
- 回滚：本变更为新增能力，无破坏性；回滚即移除 `internal/recorder`、`internal/crystallizer` 与 orchestrator 探索侧扩展，不影响其它组件。

## Open Questions

- 探索 Run 的"步级成功/失败标记"由 Agent 显式提交还是由底座从断言候选推断？倾向 Agent 显式提交（思考在 Agent 侧，I-6），底座只在缺失时用断言候选做保守回退——待与 `mcp-agent-interface`（M5）对齐工具入参时最终确认。
- `AssistCrystallize` 的辅助粒度（整包命名 vs 逐参数命名）与预算上限默认值，待 `cognition-port-contract` 定稿后对齐。
