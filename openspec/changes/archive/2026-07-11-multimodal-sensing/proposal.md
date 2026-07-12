# Proposal: multimodal-sensing

## Why

Agent-RPA 攻克复杂页面（canvas、shadow DOM、iframe、纯视觉控件）与低成本自愈的前提，是"底座采集、Agent 融合"的多模态感知层（蓝图 12 §2）。M0 已在契约层冻结形状：`browsernode.proto` 的 `MultimodalSnapshot` 与 `cognition.proto` 的 `MultimodalContext` 均已存在，且 proto 注释显式点名"采集与打包实现属于 M2 multimodal-sensing"、"NetworkSignal 细化留给 multimodal-sensing"。但至今没有任何组件负责：按成本分级触发采集、校验快照对齐性、把快照打包成脱敏后的认知上下文、以及在 0 Token 前提下做多模态交叉印证重定位。没有这一层，M2 里程碑的两条验收都无从谈起——SC11（复杂页可跑）缺采集侧支撑，SC7（自愈闭环）的 L1 缺能力来源（蓝图 12 §5"L1 就用多模态"）。

同时，多条架构不变量必须由本组件机器强制，而非靠约定：**I-4**（融合重定位原语是确定性算法，零 LLM 调用，供 L1 在 0 Token 下扩大兜底覆盖面）、**I-5**（打包给 Agent 的上下文必须脱敏，截图经 artifact 引用间接层携带且凭据区域遮罩）、**I-1**（一切采集经 `BrowserNode` 契约表达，控制面不感知驱动细节）、**I-6**（无任何 Agent 驱动时，采集与融合原语仍完整可用）。此外蓝图 12 §6 的成本护栏（默认轻通道、OCR 局部化、快照缓存、回放正常路径零多模态开销）决定了 0 Token 回放的性能底线，必须在能力定义期就写成可验证约束。

## What Changes

- **新增多模态感知编排器**（`internal/sensing/`）：控制面新包，负责——
  - **分级采集**：默认只采轻通道（AX+DOM）；截图/OCR 重通道仅在复杂情况或自愈时按需触发；OCR 只对目标区域/canvas 局部化，不整页跑（蓝图 12 §6）。
  - **能力协商与降级**：请求通道先与驱动 `Caps`（multimodal_screenshot/ax_tree/dom/ocr/coordinates/network）取交集；驱动无 OCR 能力时降级采集而非失败。
  - **对齐性校验**：消费 `BrowserNode.Snapshot` 返回的 `MultimodalSnapshot`，校验同一时刻、同一 DPR、元素↔包围盒映射齐备（蓝图 12 §2"避免截图与 DOM 不同步"）。
  - **快照缓存与失效**：缓存键 = URL 模式 + 关键容器 AX 子树 hash，容器外变化不失效（与蓝图 02 §7 缓存键一致）。
- **新增认知上下文打包器**（`internal/sensing/`）：`MultimodalSnapshot` → `cognition.MultimodalContext`；截图落盘为 `artifact://run_<id>/step<N>.png` 引用而非内联二进制；文本通道复用 `internal/cognition` 的脱敏器协作脱敏（I-5）；按 `AgentCaps` 裁剪——无视觉能力的 Agent 改发"AX + OCR 文本 + 坐标"文本化上下文（蓝图 12 §2 / 10 §5）。
- **新增截图 artifact 最小本地存储**（`internal/sensing/`）：本地文件写入 + `artifact://` URI 方案 + 解析回读；凭据输入框区域先遮罩再落盘。完整 artifact 治理（配额/清理/远端）留 M4 `orchestration-governance`。
- **新增确定性多模态融合重定位原语**（`internal/sensing/`）：0 Token 本地交叉印证打分——AX role/name 语义匹配 + OCR 文本邻近 + 相对包围盒锚点 + DOM 属性一致性 → 候选置信排序与冲突标注（蓝图 12 §3）。这是 M2 `self-heal-tiered` L1 的能力来源（蓝图 12 §5），算法无 LLM、无随机、同输入同输出。
- **新增复杂页面采集支撑约定**（SC11 采集侧，蓝图 12 §4"底座采集"半边）：`dom_summary` 通道 MUST 展平穿透 shadow DOM 并显式标注 iframe 边界；canvas 区域按需 OCR；候选携带坐标包围盒。"Agent 融合"半边不在本变更——底座只感知不判断。
- **契约 message 级演进**（`api/proto/browsernode.proto` / `api/proto/cognition.proto`）：全部为向后兼容字段追加，**不新增任何 RPC 方法**（`BrowserNode` 保持恰好 14 个方法）——
  - `SnapshotRequest` 追加可选通道选择与 OCR 区域字段，承载分级采集与 OCR 局部化；未设置时行为与既有契约完全一致。
  - `NetworkSignal` 细化（M0 注释显式预留的扩展点）：`kind` 取值集合冻结 + 追加 `phase`/`method`/`status`/`request_id`/`timestamp_ms` 字段，支撑加载完成判定与异常态感知。
  - `cognition.Candidate` 追加 `bbox` 字段（与 `OcrSpan.bbox` 同一坐标系），支撑 canvas/纯视觉控件页与无视觉 Agent 的坐标上下文。
- 不含：Agent 侧融合决策（属外部 Agent，蓝图 12 §2）、L1/L2/L3 自愈编排（属 M2 `self-heal-tiered`）、定位器存储/排序/回沉计划（属 M2 `locator-repository`）、行为合成（属 M3 `behavior-synthesis`）、artifact 完整治理与 RUN 持久化（属 M4 `orchestration-governance`）、MCP 工具面（属 M5 `mcp-agent-interface`）。
- 无破坏性变更（新能力 + 既有契约的向后兼容字段追加）。

## Capabilities

### New Capabilities

- `multimodal-sensing`: 多模态感知与打包能力——分级采集编排（轻通道默认、重通道按需、OCR 局部化）、驱动能力协商与降级、快照对齐性校验、快照缓存与失效、认知上下文打包（artifact 引用 + 脱敏 + AgentCaps 裁剪）、截图 artifact 最小本地存储、复杂页采集支撑（shadow/iframe/canvas/坐标）、确定性多模态融合重定位原语（0 Token 交叉印证打分）、回放正常路径零多模态开销。机器强制 I-1/I-4/I-5/I-6。

### Modified Capabilities

- `browsernode-contract`: `Snapshot 产出对齐的多模态包` requirement 修改——`SnapshotRequest` 支持向后兼容的按需通道选择与 OCR 区域局部化（未设置时保持既有语义）；同时新增 `NetworkSignal` 细化 requirement（字段追加，14 方法不变）。
- `cognition-port`: `认知请求使用厂商无关的统一信封` requirement 修改——`multimodal_ctx` 不再是占位结构，其采集与打包由 `multimodal-sensing` 提供；`Candidate` 追加向后兼容 `bbox` 字段。

## Architecture Impact

- **依赖（按 capability 名引用）**：
  - `browsernode-contract`（M0，已归档）：本能力经 `BrowserNode.Snapshot`/`Capabilities` 采集，是唯一的采集入口（守 I-1）；本变更对其做 message 级向后兼容演进。
  - `cognition-port`（M0，已归档）：打包器产出其 `MultimodalContext` 类型、复用其脱敏器（Sanitizer）；本变更**只构造上下文值，不发起认知调用**——调用与路由归 `self-heal-tiered` / 上层编排（守 I-4 边界）。
  - `transport-driver-cdp-t2`（M1，已实现并归档 2026-07-11）：驱动侧 Snapshot 各通道的真实采集（AX/截图/DOM 展平/OCR/网络信号）落在 driver-cdp；其基础 Snapshot（AX+截图同刻同 DPR 对齐）已落地，本变更定义的通道选择 / OCR 局部化 / DOM 展平 / NetworkSignal 细化为其上的**增量扩展**（驱动侧实施任务见 tasks 第 5 节）；契约演进与控制面逻辑可先行用 M0 的 in-memory fake 驱动验证。
- **接口边界（为下游 change 预留）**：融合重定位原语与上下文打包器是 `self-heal-tiered` 的直接上游（L1 消费融合原语、L2 消费打包器）；融合产出的候选排序经 `locator-repository` 归一化后回沉，本变更不写定位器存储。
- **数据模型**：不新增持久化实体；快照缓存为进程内结构；artifact 为本地文件（最小实现，治理留 M4）。
- **代码位置**：`internal/sensing/`（编排器、对齐校验、缓存、打包器、artifact 存储、融合原语）；`api/proto/browsernode.proto` 与 `api/proto/cognition.proto` 的 message 级追加；驱动侧采集要求落 `drivers/driver-cdp/`（实施期）。
- **测试模式**：纯逻辑单测（分级触发判定、对齐校验、缓存键与失效、打分确定性、裁剪规则）+ 不变量守护测试（I-1 静态 import 校验、I-4 融合零 LLM、I-5 脱敏否定用例、I-6 无 Agent 可用）+ 契约测试（fake 驱动扩展通道选择语义）+ 集成（真实 driver-cdp 后的 SC11 采集侧验证）。

## Impact

- 新增代码：`internal/sensing/`（编排器、打包器、artifact 存储、融合原语及其单测）。
- 修改代码：`api/proto/browsernode.proto`（`SnapshotRequest`/`NetworkSignal` 字段追加）、`api/proto/cognition.proto` 与 `internal/cognition` 手写镜像（`Candidate.bbox`）、M0 契约测试套件随 delta 扩展。
- 依赖：不新增控制面 Go 第三方依赖；OCR 引擎依赖落驱动侧 Python 生态（选型在 design.md 论证，经 `Caps.multimodal_ocr` 协商）。
- 下游解锁：`self-heal-tiered`（M2，L1 消费融合原语、L2 消费打包器）、`locator-repository`（M2，融合候选经其归一化回沉）、`orchestration-governance`（M4，artifact 治理接管）。
- 无破坏性变更：契约演进全部为可选字段追加，旧调用方与旧适配器不受影响。
