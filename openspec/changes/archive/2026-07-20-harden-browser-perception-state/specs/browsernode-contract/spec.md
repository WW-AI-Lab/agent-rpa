## ADDED Requirements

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
