# multimodal-sensing Specification

## Purpose

多模态感知与打包能力（蓝图 12：底座采集、Agent 融合）：分级采集编排（轻通道默认、重通道按需、OCR 局部化）、驱动能力协商与降级、快照对齐性校验、快照缓存与失效、认知上下文打包（artifact 引用 + 脱敏 + AgentCaps 裁剪）、截图 artifact 最小本地存储、复杂页采集支撑（shadow/iframe/canvas/坐标）、确定性多模态融合重定位原语（0 Token 交叉印证打分）与回放正常路径零多模态开销。代码位置 `internal/sensing/`；机器强制 I-1/I-4/I-5/I-6。
## Requirements
### Requirement: 分级采集编排

多模态感知编排器 SHALL 按成本分级触发采集（蓝图 12 §6）：默认只请求轻通道（AX-tree + DOM 摘要）；截图/OCR 重通道 MUST 仅在调用方显式声明需要（复杂页处理、自愈、探索需视觉）时请求。OCR MUST 局部化——仅对调用方给定的目标区域或 canvas 包围盒执行，MUST NOT 整页执行。采集请求 MUST 经 `BrowserNode.Snapshot` 的通道选择字段表达，控制面 MUST NOT 依赖任何具体驱动库（守 I-1）。

#### Scenario: 默认请求只采轻通道

- **WHEN** 上层未声明重通道需求发起一次感知请求
- **THEN** 编排器构造的 `SnapshotRequest.channels` 只含 AX-tree 与 DOM 摘要通道，不含截图与 OCR

#### Scenario: 自愈触发按需重通道

- **WHEN** 自愈流程以"定位失败需交叉印证"为由发起感知请求
- **THEN** 编排器 SHALL 在请求中加入截图通道；OCR 通道仅当同时给定目标区域时加入

#### Scenario: OCR 只对目标区域执行

- **WHEN** 请求含 OCR 通道且给定 canvas 元素的包围盒
- **THEN** `SnapshotRequest.ocr_regions` MUST 只覆盖该包围盒区域，不请求整页 OCR

### Requirement: 驱动能力协商与降级

编排器 SHALL 在构造采集请求前将所需通道与驱动 `Caps` 的多模态通道声明（`multimodal_screenshot`/`multimodal_ax_tree`/`multimodal_dom`/`multimodal_ocr`/`multimodal_coordinates`/`multimodal_network`）取交集。驱动不支持某通道（如 `multimodal_ocr=false`）时，编排器 MUST 降级——去除该通道继续采集其余通道，并在采集结果中标注缺失通道；MUST NOT 因单通道缺失而整体失败。

#### Scenario: 无 OCR 能力驱动降级采集

- **WHEN** 驱动 `Caps.multimodal_ocr=false` 且感知请求含 OCR 通道
- **THEN** 编排器 SHALL 去除 OCR 通道后完成其余通道采集，并在结果中标注 OCR 通道不可用，调用不失败

### Requirement: 快照对齐性校验

编排器 SHALL 对 `BrowserNode.Snapshot` 返回的 `MultimodalSnapshot` 做对齐性校验（蓝图 12 §2"避免截图与 DOM 不同步"）：含截图通道时，AX-tree 与截图 MUST 来自同一时刻、同一 DPR（包围盒坐标系与 `Screenshot.device_pixel_ratio` 一致）；可交互 `AxNode` MUST 携带 `ElementRef` 与包围盒映射，且包围盒不超出截图坐标范围。校验不通过时 MUST 拒绝该快照并在有限次数内重采，MUST NOT 静默使用未对齐的快照。

#### Scenario: 对齐快照通过校验

- **WHEN** 快照的 AX-tree 与截图来自同一时刻同一 DPR 且元素↔包围盒映射齐备
- **THEN** 校验通过，快照可供打包与融合消费，同一元素可跨模态交叉印证

#### Scenario: 包围盒映射缺失被拒收

- **WHEN** 含截图通道的快照中存在无包围盒映射的可交互 `AxNode`，或包围盒坐标系与截图 DPR 不一致
- **THEN** 编排器 MUST 拒绝该快照并触发重采，不得把未对齐快照交给打包器或融合原语

### Requirement: 快照缓存与失效

编排器 SHALL 提供快照缓存，缓存键 = URL 模式 + 关键容器 AX 子树 hash（与蓝图 02 §7 缓存键一致）。关键容器之外的页面变化 MUST NOT 使缓存失效；关键容器 AX 子树 hash 变化时 MUST 失效并重新采集。缓存为进程内结构，不新增持久化。

#### Scenario: 容器外变化命中缓存

- **WHEN** 同一 URL 模式下页面侧边栏（关键容器之外）内容变化，关键容器 AX 子树 hash 不变
- **THEN** 编排器 SHALL 命中缓存返回既有快照，不重复采集

#### Scenario: 容器内变化失效重采

- **WHEN** 关键容器的 AX 子树 hash 发生变化
- **THEN** 编排器 MUST 判定缓存失效并重新经 `Snapshot` 采集

### Requirement: 认知上下文打包

打包器 SHALL 把 `MultimodalSnapshot` 转换为 `cognition.MultimodalContext`：截图 MUST 落盘为 `artifact://run_<id>/step<N>.png` 形式引用，MUST NOT 内联二进制；`ax_tree` 与 `dom_excerpt` 文本通道 MUST 经 `internal/cognition` 的脱敏规则处理（凭据输入框内容遮罩、`%vault:...%` 占位不解析为明文，守 I-5）；`ocr` 转为 `OcrSpan{text, bbox}`；`candidates` 从 AX 可交互节点提取并携带 `bbox`。打包器 SHALL 按 `AgentCaps` 裁剪：`vision=false` 时 MUST NOT 携带 `screenshot_artifact`，改发"AX + OCR 文本 + 坐标（candidates/ocr 的 bbox）"文本化上下文（蓝图 12 §2 / 10 §5）。打包器只构造上下文值，MUST NOT 发起任何认知调用。

#### Scenario: 截图经 artifact 引用携带

- **WHEN** 打包一个含截图通道的快照
- **THEN** `MultimodalContext.screenshot_artifact` 为 `artifact://` 引用且信封中不含图像字节

#### Scenario: 无视觉 Agent 收到文本化上下文

- **WHEN** 目标 Agent 的 `AgentCaps.vision=false`
- **THEN** 打包产物 MUST 不含 `screenshot_artifact`，且含脱敏 AX 文本、OCR 文本与候选坐标包围盒

#### Scenario: 打包内容默认脱敏

- **WHEN** 快照的 DOM 摘要覆盖含密码输入框的容器，且步骤引用 `%vault:site.password%`
- **THEN** 打包后的 `dom_excerpt` 中该输入框 value 被遮罩，全部文本通道只见 `%vault:...%` 占位而非明文

### Requirement: 截图 artifact 最小本地存储

系统 SHALL 提供截图 artifact 的最小本地文件存储：写入返回 `artifact://run_<id>/step<N>.png` 形式 URI；URI MUST 可解析回读（供有视觉能力的适配器取图）。凭据输入框区域 MUST 在落盘前遮罩（I-5：机密不落盘）。配额、清理、远端存储等完整 artifact 治理不属于本能力（留 M4 `orchestration-governance`）。

#### Scenario: 写入返回可解析引用

- **WHEN** 打包器把一张截图写入 artifact 存储
- **THEN** 返回 `artifact://run_<id>/step<N>.png` 形式 URI，且经该 URI 可回读同一图像

#### Scenario: 凭据区域先遮罩再落盘

- **WHEN** 截图覆盖含凭据输入框的区域
- **THEN** 落盘文件中该区域已被遮罩，磁盘上不存在含明文凭据像素的 artifact

### Requirement: 复杂页面采集支撑

针对复杂页面（SC11 采集侧，蓝图 12 §4"底座采集"半边），采集行为 SHALL 满足：`dom_summary` 通道 MUST 展平穿透 shadow DOM 并标注 shadow 宿主边界；iframe 内容 MUST 显式标注边界（含 frame 归属链），受限 iframe 标注为不可达而非静默缺失；canvas 区域 MAY 按需经 `ocr_regions` 局部 OCR；候选元素 MUST 可携带截图坐标系包围盒，供坐标兜底与相对锚点表达。这些要求经 `BrowserNode` 契约对驱动侧表达（守 I-1），融合决策属外部 Agent，不在本能力。

#### Scenario: shadow DOM 展平穿透

- **WHEN** 页面组件位于 shadow root 内且请求 DOM 摘要通道
- **THEN** `dom_summary` 包含该组件的展平内容并标注其 shadow 宿主边界

#### Scenario: iframe 边界显式标注

- **WHEN** 页面含跨源 iframe 且请求 DOM 摘要通道
- **THEN** `dom_summary` 显式标注 iframe 边界与 frame 归属链；无法进入的 iframe 标注为受限而非静默省略

#### Scenario: canvas 页依赖 OCR 与坐标

- **WHEN** 目标控件位于 canvas 内（无 DOM/AX 语义）且请求含该区域的 OCR
- **THEN** 快照返回该区域的 `OcrText{text, box}`，候选可用 OCR 文本 + 包围盒坐标表达

### Requirement: 确定性多模态融合重定位原语

系统 SHALL 提供 0 Token 的本地多模态融合重定位原语（蓝图 12 §3/§5）：输入为目标元素的既有特征（AX role/name、OCR 邻近文本、相对容器包围盒锚点、稳定 DOM 属性）与一份新的对齐快照，输出为按置信降序的候选列表。打分 MUST 为交叉印证：多个模态指向同一候选则提升置信；模态间冲突 MUST 降置信并在结果中标注冲突。算法 MUST 确定性——无 LLM 调用、无随机源、同输入 MUST 产生同输出（含并列时的稳定排序，守 I-4）。该原语是 `self-heal-tiered` L1 的能力来源（蓝图 12 §5"L1 就用多模态"），但本能力只提供打分与排序，不做自愈编排。

#### Scenario: 多模态一致产生高置信候选

- **WHEN** 某候选的 AX role/name 匹配、OCR 邻近文本匹配且相对包围盒锚点偏差在阈值内
- **THEN** 该候选置信高于任何仅单模态匹配的候选，排序居首

#### Scenario: 模态冲突降置信并标注

- **WHEN** AX 语义指向候选 A 而 OCR 文本与包围盒锚点指向候选 B
- **THEN** 两候选置信均被降低，且结果中携带冲突标注供上层（L1 判定或 L2 升级）复核

#### Scenario: 同输入同输出

- **WHEN** 以完全相同的目标特征与快照连续调用融合原语两次
- **THEN** 两次输出的候选顺序与置信值完全一致

#### Scenario: 融合全程零 LLM

- **WHEN** 一次融合重定位调用完成
- **THEN** 该调用未发起任何 LLM / Cognition Port 请求，token 消耗为 0（守 I-4）

### Requirement: 回放正常路径零多模态开销

回放正常路径（定位器命中、断言通过）MUST NOT 触发任何多模态采集——不调用 `Snapshot`、不截图、不 OCR（蓝图 12 §6"回放优先零多模态"）。多模态采集与融合 MUST 仅在特殊情况（复杂页探索）与自愈时按需触发。

#### Scenario: 正常回放不产生多模态采集

- **WHEN** 一次全部定位器命中、全部断言通过的确定性回放完成
- **THEN** 本能力的采集编排器与融合原语调用次数为 0，无截图/OCR 产生

### Requirement: 无 Agent 时采集与融合仍可用

在未配置任何 Agent 驱动适配器时，采集编排、对齐校验、快照缓存与融合重定位原语 MUST 完整可用（守 I-6：底座可独立完成确定性部分）。认知上下文打包器仅在存在认知请求时被调用，其可用性不以 Agent 在场为前提。

#### Scenario: 空 cognition 配置下融合原语照常工作

- **WHEN** `cognition.adapters` 为空且无任何 LLM 密钥，L1 流程调用融合重定位原语
- **THEN** 采集与融合正常完成并返回候选置信排序，不产生任何 LLM 调用与外部依赖错误

### Requirement: 跨模态阻断融合与背景候选抑制
`multimodal-sensing` MUST 在同一 snapshot 内确定性融合 screenshot、AX、DOM、OCR 与网络信号，产出 blocker/conflict/modal 分类；当 blocker 遮挡背景交互区时 MUST 在候选排序前抑制背景候选，且融合全程零 LLM。

#### Scenario: 视觉遮罩与 AX 背景冲突
- **WHEN** screenshot/OCR 表明存在全局登录遮罩而 AX 只包含背景页面控件
- **THEN** 融合结果标记 `login_required` 与 channel conflict，背景控件候选均为不可执行

#### Scenario: 缺少重通道时不乐观判定
- **WHEN** blocker 判定所需 screenshot/OCR 请求失败
- **THEN** 状态标为 `unknown/degraded` 并携带缺失通道，不推断页面无阻断

### Requirement: 候选安全分类具有确定性
对相同对齐快照与规则版本，候选的 included/excluded 结果、原因码和排序输入 MUST 字节级稳定；规则 MUST 至少考虑 viewport、bbox、visibility、occlusion、disabled、actionable role 与 modal 层级。

#### Scenario: 相同快照得到相同安全候选
- **WHEN** 以同一 snapshot 和规则版本执行两次候选安全分类
- **THEN** included refs、excluded reason counts 与安全元数据完全相同，LLM 调用为 0
