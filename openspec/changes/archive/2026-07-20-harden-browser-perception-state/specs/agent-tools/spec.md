## ADDED Requirements

### Requirement: 低层感知工具双面等价投影可信状态
`agent-tools` MUST 将 `observe`/`extract` 的 `PageState`、snapshot/epoch、channel status、safe candidates、blockers、diagnostics 与 provenance 通过 MCP 和 REST 等价暴露，不得在 inbound 层重新分类、丢弃安全字段或附加决策逻辑。

#### Scenario: MCP 与 REST 感知结果等价
- **WHEN** 对同一会话快照分别经 MCP 与 REST 调用 `observe` 或 `extract`
- **THEN** 两面返回相同 snapshot/epoch、semantic code、page state、candidate refs、diagnostics 与 provenance，仅传输包装不同

#### Scenario: 外部 Agent 可只依赖工具结果停止动作
- **WHEN** `observe` 返回 `NEEDS_HUMAN(reason=login_required)` 或 `blocked=true`
- **THEN** 外部 Agent 无需访问内置浏览器或 Computer Use 即可识别阻断，响应中不存在被遮罩背景的可执行候选

### Requirement: 感知工具保持确定性 Token 边界
`observe`、`extract` 及其 MCP/REST 投影 MUST 不调用 cognition/LLM；响应 MUST 提供可断言的 `token_cost=0` 或等价计量证据。

#### Scenario: 多次感知与抽取仍为零 Token
- **WHEN** 外部 Agent 在同一 session 内多次调用 `observe` 和 `extract`
- **THEN** 底座 LLM 调用计数保持为 0，Run 计量不增加认知 Token
