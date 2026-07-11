## MODIFIED Requirements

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

## ADDED Requirements

### Requirement: NetworkSignal 网络信号细化

契约 SHALL 细化 `NetworkSignal` 消息（M0 显式预留给本变更的扩展点），以支撑加载完成判定与异常态感知（蓝图 12 §1/§4）。演进 MUST 为向后兼容的字段追加，不改变既有 `url`/`kind` 字段编号与语义：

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
