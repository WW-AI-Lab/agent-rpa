## Context

蓝图 12 的职责边界是"底座采集、Agent 融合"：一次 `snapshot()` 产出对齐的多模态包，打包成认知上下文交给外部 Agent，融合决策不在底座——但**确定性的交叉印证打分**（不判断、只排序）是底座的 0 Token 兜底能力，供 L1 自愈消费（蓝图 12 §3/§5）。M0 已冻结两端契约形状：`browsernode.proto` 的 `MultimodalSnapshot`（AX+截图必含，DOM/OCR/网络可选，`NetworkSignal` 注释显式预留细化给本变更）与 `cognition.proto` 的 `MultimodalContext`（注释显式声明"采集与打包实现属于 M2 multimodal-sensing，本契约只冻结形状"）。M1 的 `transport-driver-cdp-t2` 已实现并归档（2026-07-11）：`drivers/driver-cdp/` 的基础 Snapshot（AX+截图，一次求值同刻同 DPR 对齐）已落地，但本变更定义的通道选择、OCR 局部化、DOM 展平与 NetworkSignal 细化仍需驱动侧增量扩展；`internal/cognition` 已有实质实现（Router/Sanitizer/AuditRecorder 约 3900 行）。中间的感知编排层完全空缺，本变更填补它。

约束（不可违背）：

- **I-1**：一切采集经 `BrowserNode` 契约表达；控制面（`internal/sensing/`）不 import 任何具体驱动库。
- **I-4**：融合重定位原语零 LLM 调用、确定性（无随机）；回放正常路径零多模态开销。
- **I-5**：打包给 Agent 的上下文默认脱敏；截图落盘前遮罩凭据区域；`NetworkSignal` 不携带 body/凭据 header。
- **I-6**：无任何 Agent 驱动时，采集、对齐校验、缓存与融合原语仍完整可用。
- **14 方法冻结**：`browsernode-contract` 把 `BrowserNode` 冻结为恰好 14 个方法；本变更只做 message 级向后兼容演进。

stakeholders / 下游：`self-heal-tiered`（M2，L1 直接消费融合原语、L2 消费打包器产物）、`locator-repository`（M2，融合候选经其归一化回沉）、`transport-driver-cdp-t2`（M1，驱动侧承接采集行为要求）、`orchestration-governance`（M4，接管 artifact 治理）、外部 Agent（经 `MultimodalContext` 消费打包产物）。

## Goals / Non-Goals

**Goals:**

- 实现 `internal/sensing/` 感知编排：分级采集（轻通道默认/重通道按需/OCR 局部化）、驱动 Caps 协商与降级、快照对齐性校验、快照缓存与失效（URL 模式 + 关键容器 AX hash）。
- 实现认知上下文打包器：`MultimodalSnapshot` → `cognition.MultimodalContext`，含 artifact 引用、脱敏协作、AgentCaps 裁剪（无视觉改发文本化上下文）。
- 实现截图 artifact 最小本地存储（写入/URI/回读/落盘前遮罩）。
- 实现确定性多模态融合重定位原语：AX 语义 + OCR 邻近 + 相对包围盒锚点 + DOM 属性的交叉印证打分与稳定排序。
- 契约 message 级演进：`SnapshotRequest.channels`/`ocr_regions`、`NetworkSignal` 细化、`Candidate.bbox`——全部向后兼容字段追加。
- 定义复杂页采集行为要求（shadow 展平、iframe 边界标注、canvas 区域 OCR、坐标包围盒），经契约对驱动侧表达。

**Non-Goals:**

- 不做 Agent 侧融合决策（属外部 Agent，蓝图 12 §2"底座只感知不判断"）。
- 不做 L1/L2/L3 自愈编排与回写升版（属 `self-heal-tiered`）；本变更只提供打分原语与上下文打包。
- 不做定位器存储、韧性排序自学习、回沉计划构造（属 `locator-repository`）。
- 不做 artifact 配额/清理/远端存储等完整治理（属 M4 `orchestration-governance`）。
- 不实现驱动侧采集本体（CDP 调用、OCR 执行属 `transport-driver-cdp-t2` 实施期）；本变更定义其行为要求并用 fake 驱动验证控制面。
- 不新增 `BrowserNode` RPC 方法、不改 `CognitionPort` 七操作接口面（`internal/cognition/port.go` 注释明确"不得扩此接口"）。

## Architecture Assessment

### Existing Design Reuse

- **`browsernode-contract`（M0）**：`Snapshot`/`Capabilities` 是唯一采集入口；`MultimodalSnapshot`/`AxNode`/`BoundingBox`/`OcrText`/`Screenshot` 类型全部复用，本变更不定义平行的快照类型。M0 的 in-memory fake 驱动与契约测试套件随 delta 扩展（通道选择、OCR 区域语义），复用其"契约测试对任意驱动施加同一约束"的模式。
- **`cognition-port`（M0）+ `internal/cognition`**：打包产物直接使用其 `MultimodalContext`/`OcrSpan`/`Candidate` Go 类型；脱敏复用其 `Sanitizer`（凭据遮罩、`%vault%` 占位保持），本变更不重写脱敏规则，只在打包管线中调用；`AgentCaps` 裁剪规则与 Router 已有的"能力裁剪"语义一致——打包器按 caps 构造，Router 侧裁剪作为第二道防线不变。
- **蓝图 02 §7 缓存键**：快照缓存键（URL 模式 + 关键容器 AX 子树 hash）与技能步骤缓存键同构，直接采用同一定义，避免两套失效语义。
- **测试模式**：沿用 AGENTS.md 纯逻辑单测约定与 M1 提案确立的不变量守护测试模式（静态 import 校验 + 运行时断言）。

无法复用、需本变更新建的：分级采集编排与降级逻辑、对齐性校验、快照缓存、artifact 本地存储、融合打分算法——这些是感知能力的本体，代码库中无既有实现（`internal/` 下无任何相邻包承担此职责）。

### Boundaries and Ownership

- **capability 归属**：`multimodal-sensing`（新 capability，代码位置 `internal/sensing/`）+ `browsernode-contract`/`cognition-port` 的 message 级 delta。
- **调用关系**：上层（探索 Actor / self-heal）→ `internal/sensing`（编排/校验/缓存）→ `BrowserNode.Snapshot`（经 gRPC stub，I-1）；打包器 → `internal/cognition` 类型与 Sanitizer（只构造值，不调用 Port 的七操作——发起认知请求归 self-heal / 上层编排，本包与"是否有 Agent"彻底解耦，守 I-6）。
- **数据/状态所有权**：快照缓存为 `internal/sensing` 拥有的进程内结构；artifact 文件由 `internal/sensing` 的存储组件拥有（M4 治理接管前）；`MultimodalSnapshot` 的字段语义所有权在 `browsernode-contract`，本变更只经 delta 演进。
- **失败/超时/资源释放**：对齐校验失败→有限次重采（上限后向调用方返回结构化错误）；单通道 Caps 缺失→降级并标注，不整体失败；`Snapshot` 调用超时由调用方 context 控制；缓存无持久化、进程结束即释放；artifact 文件写失败→打包降级为无截图路径（等价 vision=false 裁剪）并报告。
- **并发**：缓存需并发安全（多 Run 共享进程）；融合原语无共享状态、天然可并发。

### Options and Rationale

- **新建 `internal/sensing/` vs 塞进既有包**：按架构指导的复用优先级逐级排查——(1) 复用已有能力：无既有能力承担采集编排；(2) 在已有模块边界内扩展：候选是 `internal/cognition`（有 Sanitizer/MultimodalContext 类型）或 `internal/transport`（22 行占位）——否决：cognition 的职责是"路由认知请求给适配器"，塞入采集会让它反向依赖 BrowserNode，打破"打包与调用解耦"（I-6 下无 Agent 时感知仍要可用）；transport 的职责是驱动子进程管理，采集编排是其消费者而非本体；且蓝图 01 组件目录已预留 `internal/` 下感知归属独立组件位。(3) 因此落到"提取小而清晰的共享能力"：`internal/sensing/` 是被 self-heal、探索 Actor、locator 回沉共同消费的共享能力，边界清晰（输入 BrowserNode 快照、输出上下文/候选排序），API 面最小。
- **NetworkSignal 细化用 ADDED 新 requirement 而非并入 MODIFIED**：选择 **ADDED**。理由：既有「Snapshot 产出对齐的多模态包」requirement 的关注点是对齐性与通道构成，`NetworkSignal` 的 kind 集合与相位/状态字段是新增关注点而非既有行为变化——OpenSpec 指令明确"如果只是增加新关注点而不改变既有行为，使用 ADDED"。`SnapshotRequest.channels`/`ocr_regions` 则确实改变该 requirement 的行为语义（通道构成可被请求方裁剪），用 MODIFIED 并复制原文修改。
- **OCR 引擎落点：驱动侧 vs 控制面**：选择**驱动侧**（driver-cdp，Python 生态）。理由：(a) OCR 与截图在同一进程完成才能保证"同一时刻"对齐（跨进程回传截图再 OCR 引入时差与二次传输）；(b) Python 生态有成熟本地 OCR（RapidOCR/PaddleOCR 系、Tesseract 绑定），Go 侧无同等质量纯 Go 实现，引入 cgo 依赖违背控制面单二进制约定（AGENTS.md 技术栈）；(c) 契约已为此预留 `Caps.multimodal_ocr` 协商位——OCR 是驱动能力而非控制面能力，T0/T1 驱动可声明不支持，控制面按能力降级（无 OCR 时融合原语退化为 AX+DOM+包围盒三模态，canvas 页标注能力受限）。具体引擎选型（默认 RapidOCR：ONNX 本地推理、无网络调用、MIT）在驱动实施任务中最终确认，不影响契约与控制面。
- **artifact 存储最小实现归 sensing vs 提前建 M4 治理**：选择**归 sensing 的最小本地文件实现**。打包器是 artifact 的唯一生产者，M2 消费方只有"适配器按 URI 取图"；提前建治理层是 speculative future-proofing。控制方式：`artifact://` URI 方案与写/读接口保持最小面，M4 接管时替换存储后端不改 URI 契约。
- **融合打分的确定性保证**：算法为加权特征打分——AX role/name 匹配度（精确/规范化后相等/编辑距离阈值）、OCR 文本邻近（候选包围盒与 OCR span 的空间距离 + 文本匹配）、相对包围盒锚点偏差（相对关键容器坐标，抗整体布局漂移，蓝图 12 §3）、稳定 DOM 属性一致性。确定性手段：权重为代码内常量（非配置、非学习）、无时间/随机源、并列置信按 `ElementRef` 升序稳定排序、浮点运算固定求值顺序。替代方案：引入轻量本地 ML 模型打分——否决，破坏可解释性与确定性验证，且 L1 的目标是"覆盖常见漂移"而非"最优匹配"，冲突场景本就该升 L2。
- **14 方法冻结下的演进方式**：全部演进走 message 级可选字段追加（proto3 向后兼容规则：新字段旧方不识别则忽略、旧消息新方读零值）。`SnapshotRequest.channels` 未设置 = 既有语义，保证 M0 契约测试不修改仍通过；替代方案：新增 `SnapshotWithOptions` RPC——否决，直接违反 14 方法冻结。

### Quality Attributes

- **性能**：轻通道默认 + OCR 局部化 + 快照缓存三道护栏控制采集成本（蓝图 12 §6）；回放正常路径零采集，性能底线不受本变更影响；融合原语为纯内存计算，毫秒级（L1 预算内）。
- **可测试性**：分级触发判定、Caps 交集降级、对齐校验、缓存键/失效、打分与排序、裁剪规则全部为纯逻辑，可用 fake 驱动与构造快照离线单测；确定性可用"同输入双跑比对"直接断言。
- **安全（I-5）**：脱敏复用 cognition Sanitizer 单一实现，避免两套规则漂移；截图落盘前遮罩；`NetworkSignal` 契约层禁止 body/凭据 header。
- **可观测性**：采集结果标注缺失通道与降级原因；融合结果携带各模态得分与冲突标注，供自愈审计与人工复核消费。
- **可维护性**：编排/校验/缓存/打包/存储/融合各为独立子组件，下游只依赖窄接口；驱动侧行为要求全部经契约表达，驱动可替换（I-1）。

### Complexity and Exceptions

- 新增 `internal/sensing/` 一个包属**当前真实复杂度**：M2 两条验收（SC7 的 L1 能力来源、SC11 的采集侧）都直接依赖，非投机设计。控制方式：包内不暴露驱动细节，公开接口面限定为"感知请求→快照/上下文"与"目标特征+快照→候选排序"两组。验证方式：不变量守护测试 + 契约测试 + 下游 self-heal 的消费验证。回滚方式：M2 下游未实施前可整体移除，无持久化 schema、无跨进程协议新增。
- 契约演进不新增服务与方法；控制面不新增第三方依赖；OCR 依赖被隔离在驱动子进程内且经 Caps 协商，不支持时全链路可降级。

## Decisions

- **D1：新建 `internal/sensing/` 承载感知编排、打包、artifact 存储与融合原语。** 替代方案：并入 `internal/cognition` 或 `internal/transport`——否决，前者造成 cognition 反向依赖 BrowserNode 且把"无 Agent 也要可用"的感知绑上 Agent 路由，后者混淆驱动管理与采集消费职责。
- **D2：`NetworkSignal` 细化以 ADDED 新 requirement 进 `browsernode-contract` delta；`SnapshotRequest` 通道选择以 MODIFIED 修改既有 Snapshot requirement。** 替代方案：全部并入 MODIFIED——否决，NetworkSignal 是新增关注点、不改变既有对齐行为，按 OpenSpec 指令用 ADDED 更准确且归档后 requirement 粒度更清晰。
- **D3：OCR 引擎落驱动侧（Python，默认 RapidOCR），经 `Caps.multimodal_ocr` 协商，控制面不引入 OCR 依赖。** 替代方案：控制面 Go 做 OCR——否决，破坏截图↔OCR 同刻对齐、引入 cgo/大依赖、且与 Caps 协商模型冲突。
- **D4：融合打分为常量权重的确定性交叉印证，无 LLM、无随机、无学习参数，并列按 `ElementRef` 稳定排序。** 替代方案：本地 ML 模型打分——否决，牺牲确定性与可解释性；命中率自学习属 `locator-repository` 的 rank 反馈，不在打分算法内。
- **D5：artifact 存储为 sensing 拥有的最小本地文件实现，URI 契约（`artifact://run_<id>/step<N>.png`）冻结，治理后端留 M4 替换。** 替代方案：提前建通用 artifact 服务——否决，speculative future-proofing，M2 只有单一生产者与单一消费路径。
- **D6：打包器只构造 `MultimodalContext` 值，不发起认知调用；发起与路由归 self-heal / 上层经 `cognition.Router`。** 替代方案：sensing 直接调 Cognition Port——否决，会把 I-4 的调用边界搅浑（sensing 成为潜在 Token 源），且违反 I-6（感知不得以 Agent 在场为前提）。
- **D7：`Candidate.bbox` 以向后兼容字段追加进 `cognition.proto` 与 Go 手写镜像，坐标系与 `OcrSpan.bbox` 一致。** 替代方案：另建 `VisualCandidate` 类型——否决，M0 契约注释已预留"新增通道以向后兼容的字段追加方式演进"，新类型徒增适配器归一化分支。

## Risks / Trade-offs

- [快照"同一时刻"在动态页面上只能近似（采集各通道有微小时差），严格校验可能频繁拒收] -> 对齐性以"同一次 Snapshot 调用内、DPR 一致、包围盒在坐标范围内"为可验证判据；驱动侧要求在单次暂停/稳定窗口内完成各通道采集；重采上限后返回结构化错误而非死循环。
- [驱动侧 OCR 能力参差（T0/T1 无 OCR），canvas 页在低档驱动上不可感知] -> Caps 协商 + 显式降级标注；canvas 页探索本就要求 T2 档（蓝图 12 §4 主用模态组合），编排器把"通道不可用"如实上报供上层决定升档。
- [融合打分权重是拍定常量，初期命中率可能不佳] -> 权重调整只是常量修订（patch 级），且冲突/低置信场景由 L1 判定阈值兜底升 L2；命中率的长期改善走 locator-repository 的 rank 自学习，不改打分算法。
- [截图遮罩依赖"凭据输入框识别"，识别漏检会导致机密像素落盘] -> 遮罩以 AX role（password/secret 类输入）+ 技能包 `%vault%` 引用步骤双信号定位；守护测试用含凭据输入框的构造页断言落盘文件无明文区域；漏检风险在 spec 中如实作为 I-5 否定用例覆盖。
- [进程内快照缓存在多 Run 并发下可能返回跨 Run 陈旧快照] -> 缓存键含 URL 模式 + 关键容器 AX hash，命中即代表关键容器未变；缓存条目带 TTL 与会话隔离维度，测试覆盖并发读写。
- [M1 driver-cdp 未实现，驱动侧采集要求可能与其实现期约束冲突] -> 实施 gate：驱动侧任务显式依赖 `transport-driver-cdp-t2` 的 Snapshot 实现完成；契约演进与控制面全部先用 M0 fake 驱动验证，冲突若出现只影响驱动任务排期不影响契约。

## Migration Plan

契约演进为 proto3 向后兼容字段追加：旧驱动/旧适配器无需改动即可与新控制面共存（新字段零值 = 信息缺失语义）。`internal/sensing/` 为全新包，随 `praxisd` 二进制发布。回滚：下游（self-heal-tiered）未实施前可整体移除 `internal/sensing/`；proto 追加字段回滚只需停止填充（字段保留不复用编号，遵循 proto 演进纪律）；artifact 本地文件可直接删除，无数据库 schema 变更。

## Open Questions

- 对齐重采上限与稳定窗口时长的默认值（初值：重采 ≤2 次、窗口 ≤500ms），待 driver-cdp 实施期用真实页面校准，不阻塞本变更。
- 融合打分各模态权重初值（AX 语义 > DOM 属性 > OCR 邻近 > 包围盒锚点的相对量化），实现期以构造用例校准后冻结为常量。
- `ocr_regions` 是否需要支持"元素引用 + 外扩边距"的表达（当前仅 `BoundingBox` 列表）；若 self-heal 实施期证明需要，按向后兼容字段追加处理。
