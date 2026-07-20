# browsernode-contract Specification

## Purpose
TBD - created by archiving change browsernode-contract. Update Purpose after archive.
## Requirements
### Requirement: BrowserNode gRPC 服务契约

系统 SHALL 在 `api/proto/browsernode.proto` 定义单一 `BrowserNode` gRPC 服务，作为上层与浏览器传输之间唯一的接口边界。上层（回放解释器 / Actor / 池调度器）MUST 只依赖该契约，不得依赖任何具体驱动（patchright、裸 CDP、TLS-HTTP 等）的私有能力（守 I-1）。该服务 MUST 通过 gRPC 暴露；本地默认经 **gRPC over UDS** 暴露，服务化模式下 MAY 经 **gRPC over mTLS+TCP** 暴露给远程控制面。承载与鉴权的这一演进 MUST NOT 改变本服务的方法集与领域类型——14 方法与全部 request/response 消息类型逐字不变，上层对承载形态无感知（守 I-1，服务化只换承载、契约不变，蓝图 05 §8 / 01 §6）。

服务 MUST 包含且仅包含以下方法：`Capabilities`、`LaunchSession`、`Navigate`、`Snapshot`、`Resolve`、`HumanClick`、`HumanType`、`HumanScroll`、`Extract`、`Fetch`、`Assert`、`SaveState`、`CloseSession`、`SelfCheck`。

#### Scenario: 契约文件定义完整方法集

- **WHEN** 编译 `api/proto/browsernode.proto`
- **THEN** 生成的 `BrowserNode` 服务恰好暴露上述 14 个方法，且每个方法都有明确的 request/response 消息类型

#### Scenario: 上层不依赖具体驱动

- **WHEN** 检视控制面对传输的调用点
- **THEN** 所有调用只经由 `BrowserNode` 生成的 stub 完成，代码中不出现任何具体驱动库的直接引用

#### Scenario: 承载从 UDS 演进为 mTLS+TCP 不改契约

- **WHEN** 控制面在服务化模式下经 gRPC over mTLS+TCP 连接远程执行节点的 `BrowserNode`（替代本地 UDS 承载）
- **THEN** 暴露的方法集仍恰好为上述 14 个方法、领域 message 类型逐字不变，`browsernode-contract` 的契约测试无需修改即通过（守 I-1 承载可替换）

### Requirement: Profile→Session→Page 三层资源模型

契约 SHALL 定义与蓝图一致的三层资源模型消息类型：身份层 `IdentitySpec`（含 `profile`、`seed`）、会话层由 `LaunchSession` 返回 `SessionHandle`（绑定一个 `IdentitySpec` + 一个 `Tier` + 可选 `ProxySpec`）、页面层以 `PageRef` 标识标签页。元素以稳定整型 `ElementRef` 定位，不由上层手写选择器。

`Tier` MUST 为枚举，取值覆盖 `T0`/`T1`/`T2`/`T3`。除 `Capabilities` 外，所有会话内方法 MUST 携带 `SessionHandle`（涉及具体页面的方法还须携带 `PageRef`）。

#### Scenario: 会话绑定身份与档位

- **WHEN** 调用 `LaunchSession` 并传入 `IdentitySpec`、`Tier` 与可选 `ProxySpec`
- **THEN** 返回的 `SessionHandle` 唯一标识该会话，并可用于后续所有会话内方法调用

#### Scenario: 元素以稳定 ref 定位

- **WHEN** 任一交互方法（`HumanClick`/`HumanType`/`HumanScroll`）需要指向元素
- **THEN** 它接受由 `Resolve` 或 `Snapshot` 产生的 `ElementRef`，而不是接受原始 CSS/XPath 选择器字符串

### Requirement: 只暴露拟人原语

契约 MUST NOT 定义任何裸交互方法（不存在 `Click`、`Type`、`Scroll`）。所有输入交互只能经 `HumanClick`、`HumanType`、`HumanScroll` 完成，从 API 边界杜绝机器人式瞬移点击（守蓝图 03 §5）。

这些方法 MAY 接受可选的 `BehaviorParams`（如 `hand`、`tremor`、`wpm`、`scrollStyle` 等采样约束），但契约 MUST NOT 携带任何具体鼠标轨迹、逐帧坐标或时序序列——"怎么做"在回放时按身份画像重新采样（守 I-2）。

#### Scenario: 契约不含裸交互方法

- **WHEN** 检视 `browsernode.proto` 的服务方法与消息定义
- **THEN** 不存在名为 `Click`/`Type`/`Scroll` 的方法，且没有任何消息字段承载显式轨迹点数组或时序数组

#### Scenario: 行为参数仅为采样约束

- **WHEN** 调用 `HumanClick`/`HumanType`/`HumanScroll` 且不提供 `BehaviorParams`
- **THEN** 调用仍然合法，驱动按会话身份画像自行采样轨迹与时序完成拟人执行

### Requirement: 机密以 secretRef 传递

任何可能携带敏感文本的方法（至少包括 `HumanType`）MUST 通过 `oneof { text | secretRef }` 表达文本来源。当使用 `secretRef` 时，跨 gRPC 边界传输的 MUST 仅为引用（如 `%vault:...%` 占位形态），明文凭据 MUST NOT 出现在任何 request/response 消息、日志或错误信息中（守 I-5）。驱动 SHALL 在其进程内向 Vault 解引用，明文只驻留驱动内存。

#### Scenario: 使用 secretRef 输入凭据

- **WHEN** 调用 `HumanType` 且设置 `secretRef` 而非 `text`
- **THEN** 该 request 消息中不含明文凭据，只含引用；驱动在本地解引用后完成输入

#### Scenario: 明文不出现在边界

- **WHEN** 对包含凭据输入的一次会话做序列化捕获（request/response 与日志）
- **THEN** 捕获内容中不出现明文凭据，仅出现 `secretRef` 占位

### Requirement: Capabilities 能力协商

`Capabilities` 方法 SHALL 返回驱动的能力声明（`Caps`），至少包括：是否支持 JS 执行、支持的 `Tier`、是否支持多模态各通道（screenshot/AX-tree/DOM/OCR/坐标/网络）、是否支持 `Fetch`。上层 MUST 依据 `Caps` 决定可否降档或裁剪多模态上下文（例如 T0 不支持 JS 执行/复杂交互）。

#### Scenario: 声明不支持的能力

- **WHEN** 上层对一个 T0 驱动调用 `Capabilities`
- **THEN** 返回的 `Caps` 表明不支持 JS 执行/复杂交互，上层据此避免向其派发需要 JS 的动作

### Requirement: Snapshot 产出对齐的多模态包

`Snapshot` SHALL 一次采集并返回对齐的多模态上下文（同一时刻、同一 DPR），至少包含 AX-tree（精简可交互子树，携带 `ElementRef`）与截图，并可按需包含 DOM 摘要、OCR 文本、坐标包围盒、网络/加载信号。返回内容 MUST 携带元素与包围盒的映射，避免"截图与 DOM 不同步"（守蓝图 12 §2）。采集通道 MAY 按 `Capabilities` 裁剪。

`SnapshotRequest` SHALL 追加向后兼容的通道选择字段 `channels`（可选，枚举集合：AX-tree / 截图 / DOM 摘要 / OCR / 网络信号）与 OCR 区域字段 `ocr_regions`（可选，`BoundingBox` 列表），承载分级采集与 OCR 局部化（蓝图 12 §6）：

- `channels` 未设置时，`Snapshot` 行为与既有契约完全一致（至少返回 AX-tree 与截图）；设置时驱动 MUST 只采集并返回所请求的通道，其中 AX-tree 恒为必含通道，不受裁剪。
- 请求含截图通道时，返回 MUST 满足同一时刻、同一 DPR 与元素↔包围盒映射的对齐约束；未请求截图通道时（轻通道采集），返回 MAY 不含截图，对齐约束在 AX-tree 与 DOM 摘要之间保持（同一时刻采集）。
- 请求含 OCR 通道时，驱动 MUST 只对 `ocr_regions` 给定的区域执行 OCR；`ocr_regions` 为空时 MUST NOT 执行整页 OCR。
- 本演进 MUST 为 message 级字段追加：`BrowserNode` 服务保持恰好 14 个方法，不新增任何 RPC。

#### Scenario: 一次采集对齐多模态

- **WHEN** 调用 `Snapshot`
- **THEN** 返回的 AX-tree 中的 `ElementRef` 与截图/包围盒来自同一时刻同一 DPR，可交叉印证同一元素

#### Scenario: 未设置通道选择时保持既有语义

- **WHEN** 调用 `Snapshot` 且 `channels` 未设置
- **THEN** 返回至少包含 AX-tree 与截图的对齐多模态包，行为与字段追加前的契约一致

#### Scenario: 轻通道请求不采集截图

- **WHEN** 调用 `Snapshot` 且 `channels` 只含 AX-tree 与 DOM 摘要
- **THEN** 驱动只采集并返回这两个通道，不产生截图与 OCR 开销

#### Scenario: OCR 只在给定区域执行

- **WHEN** 调用 `Snapshot` 且 `channels` 含 OCR、`ocr_regions` 给定一个 canvas 包围盒
- **THEN** 返回的 `OcrText` 全部落在该区域内，驱动未执行整页 OCR

### Requirement: NetworkSignal 网络信号细化

契约 SHALL 细化 `NetworkSignal` 消息（M0 显式预留给 multimodal-sensing 的扩展点），以支撑加载完成判定与异常态感知（蓝图 12 §1/§4）。演进 MUST 为向后兼容的字段追加，不改变既有 `url`/`kind` 字段编号与语义：

- `kind` 的取值集合 SHALL 冻结为：`document | xhr | fetch | script | stylesheet | image | media | font | websocket | other`。
- SHALL 追加字段：`phase`（枚举：`request_sent | response_received | loading_finished | loading_failed`）、`method`（HTTP 方法）、`status`（响应状态码）、`request_id`（同一请求各相位的关联标识）、`timestamp_ms`（信号时间戳，与快照对齐性校验协作）。
- 只填 `url` 与 `kind` 的既有消息 MUST 仍合法；新字段零值时上层 MUST 按"信息缺失"处理，不得据零值误判。
- `NetworkSignal` MUST NOT 携带请求/响应 body 与凭据类 header 明文（守 I-5）。

#### Scenario: 追加字段向后兼容

- **WHEN** 旧驱动上报只含 `url` 与 `kind` 的 `NetworkSignal`
- **THEN** 消息仍可被解析与消费，新字段为零值且上层按信息缺失处理，不产生误判

#### Scenario: 网络信号支撑加载完成判定

- **WHEN** 驱动上报某 XHR 的 `phase=loading_finished` 与 `status=200`，`request_id` 关联其早前 `request_sent` 信号
- **THEN** 上层可确定性判定该接口加载完成且成功，无需轮询 DOM

#### Scenario: 网络信号支撑异常态感知

- **WHEN** 驱动上报 `phase=loading_failed` 或 `status>=400` 的信号
- **THEN** 上层可据此判定页面处于异常态并走 branch/wait/retry 分支（蓝图 12 §4）

#### Scenario: 网络信号不携带机密

- **WHEN** 检视 `NetworkSignal` 的消息定义与任一上报实例
- **THEN** 不存在请求/响应 body 字段与凭据类 header 明文，仅含元数据字段

### Requirement: Resolve 解析多模态定位器束

`Resolve` SHALL 接受一个 `LocatorBundle`（按韧性排序的多模态定位器，如语义/AX、稳定属性、CSS/XPath、视觉锚点），返回稳定的 `ElementRef`。上层与技能包 MUST 通过 `LocatorBundle` 表达定位意图，而非在交互方法中内联原始选择器。

#### Scenario: 通过定位器束解析元素

- **WHEN** 传入含多种模态候选的 `LocatorBundle`
- **THEN** `Resolve` 返回可用于后续交互方法的 `ElementRef`

### Requirement: Fetch 走浏览器自身

`Fetch` 方法契约 SHALL 约定旁路请求经会话所属 Chromium 发出，以保持 JA4/JA3/H2 与真实 Chrome 一致（守蓝图 03 §4）。契约 MUST NOT 提供绕过浏览器、由驱动独立 HTTP 栈发请求的语义。

#### Scenario: 旁路请求经浏览器发出

- **WHEN** 调用 `Fetch` 请求一个已知 XHR 接口
- **THEN** 契约语义要求该请求由会话所属浏览器发出，其网络指纹与该会话页面请求一致

### Requirement: 会话状态与生命周期方法

契约 SHALL 提供 `Navigate`（带 `waitPolicy`）、`Extract`（按 schema 返回结构化数据）、`Assert`（返回布尔判定）、`SaveState`（持久化 cookies/localStorage/进度，返回状态引用）、`CloseSession`、`SelfCheck`（返回一致性报告 `CoherenceReport`）。`SelfCheck` 结果 MUST 可供池在会话 Warming 阶段判定是否投用。

#### Scenario: 自检返回一致性报告

- **WHEN** 会话启动后调用 `SelfCheck`
- **THEN** 返回 `CoherenceReport`，指示指纹面是否自洽、有无 `navigator.webdriver`/HeadlessChrome 痕迹，供上层决定是否投用

#### Scenario: 保存状态供恢复

- **WHEN** 调用 `SaveState`
- **THEN** 返回可用于崩溃后重建会话的状态引用，不含明文机密

### Requirement: 契约测试保证驱动可替换

系统 SHALL 提供一套以 `BrowserNode` 契约为唯一真理源的契约测试骨架，对任意实现该契约的驱动施加同一组行为约束（守 I-1）。系统 MUST 提供一个最小 in-memory fake 驱动作为契约测试的被测基线；该 fake 不属于任何隐身档位，仅用于验证契约。契约测试 MUST 覆盖：拟人原语可调用、`secretRef` 明文不过边界、`Capabilities` 协商、`Snapshot` 多模态对齐。

#### Scenario: fake 驱动通过契约测试

- **WHEN** 对 in-memory fake 驱动运行契约测试套件
- **THEN** 全部契约断言通过，证明该驱动满足 `BrowserNode` 行为约束

#### Scenario: 契约测试可复用于任意实现

- **WHEN** 未来接入一个真实驱动（如 driver-cdp）并运行同一契约测试套件
- **THEN** 该套件无需修改即可执行，仅通过替换被测驱动即可验证其可替换性

### Requirement: LaunchSession 携带控制面派生的一致性指纹

契约 SHALL 支持在 `LaunchSession` 时可选携带一份控制面派生的 `FingerprintSpec`——`browsernode.proto` MUST 定义 `FingerprintSpec` message（承载跨面自洽的指纹面派生值：UA/UA-CH、WebGL/ANGLE、canvas/audio 噪声参数、screen/DPR/字体、时区/语言/地理），并作为 `LaunchSessionRequest` 的**可选**字段。驱动携带该字段时 SHALL 据其在 top-of-frame 注入指纹（`addScriptToEvaluateOnNewDocument` / 请求头 `Fetch.fulfillRequest`），避免源属性泄漏。

本演进 MUST 为 message 级向后兼容字段追加：`LaunchSessionRequest` 未携带 `FingerprintSpec`（字段缺省）时，`LaunchSession` 行为与既有契约完全一致（既有"绑定 `IdentitySpec + Tier + 可选 ProxySpec`"的语义不变，驱动按其占位画像处理）；`BrowserNode` 服务 MUST 保持恰好 14 个方法，不新增任何 RPC。`FingerprintSpec` MUST 只承载可观测指纹面派生值，MUST NOT 携带 cookies、localStorage 或任何凭据明文——机密身份资产（持久化 Profile/cookies）只经 Vault 以 `%vault:...%` 占位引用（守 I-5）。具体 `(profile, seed)` 派生本体属 `fingerprint-coherence` capability，本契约只冻结携带形状。

#### Scenario: 携带 FingerprintSpec 时驱动注入控制面派生指纹

- **WHEN** 控制面调用 `LaunchSession` 并在 `LaunchSessionRequest` 携带一份 `FingerprintSpec`
- **THEN** 驱动据该规格在 top-of-frame、任何页面脚本之前注入一致性指纹，而非使用其内置占位画像

#### Scenario: 未携带 FingerprintSpec 时保持既有语义

- **WHEN** 调用 `LaunchSession` 且不携带 `FingerprintSpec`（字段缺省）
- **THEN** `LaunchSession` 行为与字段追加前完全一致（绑定身份/档位/代理，驱动按占位画像处理），既有契约测试无需修改仍通过

#### Scenario: 14 方法不变且指纹规格无机密

- **WHEN** 编译演进后的 `browsernode.proto` 并检视 `FingerprintSpec` message
- **THEN** `BrowserNode` 服务仍恰好暴露 14 个方法；`FingerprintSpec` 只含指纹面派生值，无任何 cookies/localStorage/凭据字段

### Requirement: Snapshot 与元素引用携带页面 epoch
BrowserNode 契约 MUST 以向后兼容字段让 Snapshot 结果、元素 `ref`、modal/conflict 和通道状态关联 `snapshot_id/epoch`；服务方法集 MUST 继续保持 14 个 RPC，新增字段不得包含驱动实现细节或机密。

#### Scenario: additive 字段不改变方法集
- **WHEN** 生成并检查 BrowserNode descriptor
- **THEN** 仍只有既有 14 个 RPC，Snapshot/element message 可携带新增 page-state fields，旧客户端可忽略它们

#### Scenario: 旧 driver 缺少 epoch 时诚实降级
- **WHEN** driver 未返回新增 `snapshot_id/epoch` 字段
- **THEN** 上层将其标记为 `unknown/degraded`，不得推断 ref 仍安全有效

### Requirement: Snapshot 通道请求与完整性可验证
BrowserNode `SnapshotRequest` 指定的 channels MUST 被 driver 实际执行；响应 MUST 对每个 requested channel 返回 payload 或稳定的缺失原因，且所有成功通道 MUST 对齐到同一 document identity。

#### Scenario: 请求 DOM 得到 payload 或原因
- **WHEN** 控制面请求 AX 与 DOM channels
- **THEN** 响应对 AX/DOM 分别返回非空有效 payload 或明确的 unsupported/timeout/error 原因，不得用无诊断空值代替

### Requirement: BrowserNode 承载语义动作租约与 outcome
BrowserNode MUST 以 additive message fields 承载 action_id、expected snapshot/epoch、语义 select/scroll intent、deadline/wait hints 与分阶段 ActionOutcome；服务仍 MUST 保持既有 14 RPC，且契约不得暴露裸输入或逐帧轨迹。

#### Scenario: 方法集不变且语义字段可协商
- **WHEN** 检查 descriptor 与 Capabilities
- **THEN** RPC 数仍为 14，driver 可声明 action_epoch、semantic_select、semantic_scroll、action_outcome 和 injection path 支持状态

#### Scenario: 旧 driver outcome 诚实降级
- **WHEN** driver 只返回旧式空/布尔成功且不支持 action outcome
- **THEN** adapter 标记 completion `unknown/degraded`，不得提升为 stable/asserted

### Requirement: Driver 对同一 action_id 至多注入一次
BrowserNode 实现 MUST 在 session 生命周期内对 action_id 做有界去重；重复调用返回既有 outcome，CloseSession MUST 清理去重状态。

#### Scenario: 重复 action_id 不重复输入
- **WHEN** 相同 session/page/action_id 的 HumanClick 请求到达两次
- **THEN** 浏览器只收到一次点击，第二次返回首个 attempt outcome 或其进行中状态

