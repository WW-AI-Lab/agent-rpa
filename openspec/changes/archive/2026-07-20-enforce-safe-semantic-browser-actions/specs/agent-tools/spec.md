## ADDED Requirements

### Requirement: Agent 工具完整暴露语义动作与完成状态
`agent-tools` MUST 让外部 Agent 经 MCP/REST 提交 action_id、snapshot/epoch、click/type/select/scroll intent、deadline、wait policy 和 postcondition，并等价返回 ActionOutcome、PageState 与结构化错误；inbound 层不得丢弃 option/distance/container 或把 input complete 改写为 success。

#### Scenario: select option 双面等价
- **WHEN** 外部 Agent 分别经 MCP 与 REST 提交 `select(option.value="x")`
- **THEN** 两面传递相同语义 intent，并返回相同 selected value、input/change event、completion 和 postcondition 状态

#### Scenario: Agent 无需内置浏览器判断动作结果
- **WHEN** action outcome 为 navigation started 但 timeout、side effect unknown
- **THEN** MCP/REST 响应携带足够结构化字段让 Agent 停止自动重试，无需 Codex 内置浏览器或 Computer Use 辅助判断

### Requirement: 工具面动作错误稳定可编程
stale ref、blocked target、not actionable、focus lost、cancelled、timeout、postcondition failed 与 duplicate action MUST 具有稳定 semantic code、action_id、side_effect_state 与 observed epoch。

#### Scenario: stale ref 返回零副作用证据
- **WHEN** Agent 提交过期 epoch/ref
- **THEN** MCP 与 REST 均返回 `ACTION_STALE_REF`、当前 epoch、`side_effect_state=none` 和 input event count 0
