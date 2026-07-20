# Browser Perception State 向后兼容矩阵

## 基线盘点

BrowserNode descriptor 在变更前后都必须保持 14 个 RPC：`Capabilities`、`LaunchSession`、`Navigate`、`Snapshot`、`Resolve`、`HumanClick`、`HumanType`、`HumanScroll`、`Extract`、`Fetch`、`Assert`、`SaveState`、`CloseSession`、`SelfCheck`。不得新增裸 `Click`、`Type`、`Scroll`、DOM 执行或 driver 专用 RPC。

| 契约面 | 既有 field number | additive 扩展 | 兼容规则 |
|---|---|---|---|
| `ElementRef` | `id=1` | `snapshot_id=2`、`epoch=3`、`source_channels=4` | 旧 client 仍读 `id`；新 client 看到缺失 epoch 必须标 unknown/degraded |
| `AxNode` | `ref=1`、`role=2`、`name=3`、`box=4` | `snapshot_id=5` 起增加可见性、遮挡、viewport、disabled、actionable、modal depth、来源与安全原因 | 新 client 不得把缺失 optional safety signals 当作 `false` |
| `Screenshot` | `data=1`、`mime_type=2`、`device_pixel_ratio=3` | `snapshot_id=4`、`epoch=5` | 图片仍可被旧 client 解码；新 client 校验与 PageState 对齐 |
| `MultimodalSnapshot` | `ax_tree=1`、`screenshot=2`、`dom_summary=3`、`ocr=4`、`network=5` | `page_state=6` | 旧 client 忽略 PageState；新 client 缺 PageState 时 degraded |
| `OcrText` | `text=1`、`box=2` | `snapshot_id=3`、`epoch=4` | 新 client 校验同 epoch |
| `NetworkSignal` | `url=1` 至 `timestamp_ms=7` | `snapshot_id=8`、`epoch=9` | body/header 仍不进入消息 |
| `ExtractRequest` | `session=1`、`page=2`、`schema=3` | `snapshot_id=4`、`epoch=5` | 旧 driver 忽略绑定字段；新 client 把缺少回传状态视为 degraded |
| `ExtractResponse` | `data=1` | `status=2`、`diagnostics=3`、`provenance=4`、`page_state=5` | 旧 client 仍读 data；新 client 不把零值 status 当成功 |

## 消费方与升级动作

| 消费方 | 当前行为 | 本 change 要求 |
|---|---|---|
| `drivers/fake` | 返回 legacy Snapshot/Extract | 进入同一 contract suite，并生成完整 PageState；另保留 legacy fixture 验证新 client 降级 |
| `drivers/driver-cdp` | 采 AX/截图/可选 DOM/OCR/network；Extract 回显 schema | driver 原生维护 epoch、逐通道状态、原始 modal/safety 信号并执行受限 DSL |
| `api/proto/contracttest` | 验证 14 RPC 与基础多模态 | 增加 additive wire、旧/新双向兼容、无裸 RPC 与无机密字段守卫 |
| `internal/sensing` | Caps 裁剪、对齐重采、确定性融合排序 | 归一化 legacy 响应、校验 snapshot/epoch、blocker 分类与安全候选过滤 |
| `internal/orchestrator` | Snapshot 不传 channels；空 DOM 当降级；Extract 只解 data JSON | 真实传 channels，消费统一 PageState/diagnostics/provenance，阻断升级人工 |
| `internal/interpreter` | 直接 Snapshot/Extract，仅消费 legacy fields | 保持可编译与 legacy 读取；安全动作/stale-ref 语义留后续 change |
| `internal/agenttools` | observe/extract 输出 legacy payload | 投影 PageState、channel statuses、safe candidates、diagnostics/provenance、`token_cost=0` |
| `internal/mcpserver` REST/MCP | 共用 `callTool`，错误信封仅有既有字段 | 继续复用单一映射，增加 session/snapshot/details 语义等价 golden test |

## 未知值与错误码

- 所有新增 enum 的 field number 0 都是 `UNKNOWN`，不是成功。
- channel 缺失稳定区分 `NOT_REQUESTED`、`UNSUPPORTED`、`TIMEOUT`、`ERROR`、`UNSTABLE`。
- extraction 稳定错误码为 `REQUIRED_FIELD_MISSING`、`TYPE_CONVERSION_FAILED`、`SCHEMA_UNSUPPORTED`、`DOM_MISSING`、`SNAPSHOT_UNSTABLE`、`STALE_SNAPSHOT`、`SIZE_LIMIT`。
- additive 感知消息不得出现 cookie、header、body、password、token、secret value 或 Vault 明文；只允许已有动作请求中的 `secret_ref` 引用。
