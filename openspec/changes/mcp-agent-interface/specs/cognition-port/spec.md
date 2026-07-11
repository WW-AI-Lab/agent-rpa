## MODIFIED Requirements

### Requirement: inbound MCP server 骨架桩仅提供接口占位

inbound MCP server SHALL 不再是接口占位（骨架桩）：本变更把 M0 冻结的组件位置与会话标识约定落地为完整实现——`mcp-server` capability 提供 MCP 工具面（`explore_task`/`run_skill` 等，见 `mcp-server` 与 `agent-tools` spec）与**真实会话表**。`CallerSessionSource` MUST 由真实会话表实现：由在场 MCP 会话发起的 Run，`SessionForRun(runID)` MUST 返回可路由的 `CallerSession`（`CallerID` 为发起会话标识、`AdapterName` 为该会话对应的 `mcp-server-inbound` 类型适配器注册名、`Present: true`），使 attached 路由自此对真实会话生效；发起会话已结束或 Run 未经任何会话发起时 MUST 返回 not found / `Present: false`（detached 语义与 M0 一致）。会话对象 MUST 同时满足 `agent-driver-adapters` 拥有的 outbound `CallbackSessionSource` 消费接口（同一在场会话既供路由查询、也供反向回调执行）。M0 冻结的 `CallerSession`/`CallerSessionSource` 类型（`internal/cognition/session.go`）MUST 零修改；无任何 MCP 会话在场时，路由可观察行为 MUST 与骨架桩时代等价（一切按 detached，0 Token 确定性路径不受影响，I-6）。

#### Scenario: 真实会话表使 attached 路由生效

- **WHEN** Agent 经 MCP 会话发起的 Run 触发认知需求，且该会话仍在场
- **THEN** 路由器经 `SessionForRun` 查得 `Present: true` 的 `CallerSession`，把认知请求路由回发起 Agent 对应的适配器，而非默认驱动

#### Scenario: 无会话时保持骨架桩等价语义

- **WHEN** 无任何 MCP 会话在场（批量/定时/程序化触发的 Run）触发认知需求
- **THEN** `SessionForRun` 返回 not found，路由按 detached 处理，与 M0 骨架桩行为逐一等价，0 Token 路径不受影响

#### Scenario: 会话对象满足双接口

- **WHEN** 对同一会话对象分别以 `CallerSessionSource`（inbound 路由查询）与 `CallbackSessionSource`（outbound 回调执行）接口消费
- **THEN** 两个接口均得到满足：在场性查询与回调通道句柄指向同一条 inbound 会话，且 M0 冻结类型定义零修改
