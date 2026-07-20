## ADDED Requirements

### Requirement: 动作 outcome 与副作用进入统一信封
MCP Server MUST 将动作拒绝、取消、超时、焦点漂移、postcondition failure 和 duplicate attempt 映射为统一结构化信封，保留 action_id、expected/observed epoch、阶段、side_effect_state、input path 与可重试性；MCP/REST MUST 使用同一映射。

#### Scenario: 超时不被折叠为普通错误
- **WHEN** 输入已注入且导航等待超时
- **THEN** 信封保留 input/navigation 状态与 unknown/partial side effect，`retryable=false` 或要求新 PageState，不返回无上下文 500

#### Scenario: 输入前拒绝可安全重规划
- **WHEN** 动作在 precondition 阶段以 stale/blocked 拒绝
- **THEN** 信封标记 `side_effect_state=none` 并建议重新 observe，而不是静默改用坐标 fallback
