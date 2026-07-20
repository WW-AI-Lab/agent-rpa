## ADDED Requirements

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
