## Why

Praxis 已具备 Run 生命周期、审批回环、技能版本、批量、Site Policy、Scheduler 与可观测数据面，但这些能力目前只存在于进程内 Go 接口或 Agent 工具规划中，缺少面向人类管理界面的稳定 HTTP 契约。结果是人工 Review/审批、运行诊断、技能版本检查和批量治理无法在本地 Web 控制台完成；已有 `/healthz`、`/statusz` 也不足以承载分页查询、写操作安全与统一脱敏。

现在补齐独立的 Web Management API，可以在不改变底座“Agent 外接、回放 0 Token”边界的前提下，把已实现或已提案的数据面安全地暴露给后续 Web Console。API 与 MCP REST 分工：MCP/Agent tools 面向 Agent 驱动任务，本 change 面向人类运行治理与 Review，不复制任何执行、审批、批量或状态机逻辑。

## What Changes

- 新增版本化管理 API `/api/v1/*`：统一 `{data, error, meta}` 响应、结构化错误、筛选/游标分页、`ETag` 条件读取和请求追踪。
- 新增 Overview/System 查询：组件健康、Run 指标、成功率、自愈率、Token 异常、待审批数量与近期运行。
- 新增 Run 管理查询：Run 列表/详情、状态迁移时间线、HEAL_EVENT、ESCALATION、Trace、网络摘要与受控 artifact 读取；创建 Run 必须委托 `RunManager.Submit`。
- 新增审批入口：待审批列表及 approve/reject 决策，必须委托 `RunManager.Approve/Reject`，禁止在 HTTP 层自建状态或绕过审计。
- 新增技能 Review API：技能清单、详情、版本、diff、IO schema、trust score 与合法版本状态迁移；清单枚举复用 `mcp-agent-interface` 已拥有的 `skill-registry` 增量，不直查 SQLite。
- 新增批量管理 facade：参数模板、受限上传、启动、进度、结果导出与失败行重试，严格委托 `batch-parameter-template`，不复制模板解析、队列或 BATCH 数据面。
- 新增治理 API：Site Policy 列表/更新，以及 Scheduler 列表、启停、手动触发；不新增 trigger 创建、cron 编辑或并行治理真理源。
- 补齐管理数据可用性接线：持久化 SQLite DSN/数据根目录装配、Run 终态指标、Trace/网络摘要与脱敏结果引用的生产接线，使 API 返回真实可恢复数据而非仅测试期空数据；沿用既有迁移和 Store 接口，不新增数据库引擎。
- 使用 Gin 作为 `internal/webapi/` 内部 HTTP adapter，仅负责路由组、DTO 绑定、中间件和错误映射；以 `http.Handler` 挂载现有 daemon listener，不另起端口、不替换 daemon 的 `net/http` 生命周期。
- 管理面 v1 严格 loopback/same-origin：无 CORS，校验 RemoteAddr/Host/Origin，写请求使用 CSRF、严格 JSON、请求体/上传大小限制；所有响应统一脱敏，Vault 机密值永不提供读取接口。
- 明确非目标：可视化流程设计器、远程/多用户/RBAC、WebSocket、浏览器实时接管、Vault 明文读取、daemon 原始日志、Run cancel 及未有领域语义支撑的 Scheduler 编辑。

## Capabilities

### New Capabilities

- `web-management-api`: 面向本地人类管理控制台的版本化、安全、脱敏 HTTP API；覆盖 Overview/System、Run/Trace/artifact、审批、技能 Review、批量 facade、Site Policy 与 Scheduler，并通过窄 Go ports 委托既有领域能力。

### Modified Capabilities

（无。现有 capability 的 requirement 不变；本 change 只新增 HTTP adapter、查询/命令映射与装配接线。）

## Architecture Impact

- 复用 `run-model`、`orchestrator`、`observability`、`skill-registry`、`policy`、`vault` 与 `batch-execution` 的 Go 接口；API 不持有数据库句柄，不实现领域状态机。
- 依赖 `orchestration-governance`（已归档）；完整技能清单接线依赖 `mcp-agent-interface` 对 `skill-registry` 的只读枚举增量；批量端点依赖 `batch-parameter-template` 的 Go 接口。`agent-driver-adapters` 与 `service-mode-multinode` 不是依赖。
- `internal/webapi/` 拥有 Gin router、transport DTO、安全中间件、统一 error mapper 与窄消费 ports；Gin 类型不得进入 domain/store/orchestrator 包。
- `internal/daemon.Server` 只增加可选 `http.Handler` mount 接缝，继续拥有唯一 listener、`/healthz`、`/statusz` 与生命周期；管理 API 不进入 `internal/mcpserver`。
- 不新增 config 顶层段；复用 `adapters` 宽松段表达 Web adapter 开关/限制，默认只允许 loopback。数据目录复用现有治理/daemon 配置自由度并在 design 收敛装配方式。
- 测试沿用 Go `httptest`、fake ports、契约/不变量/e2e 模式；重点验证 I-4 无 Cognition 调用、I-5 全出口脱敏、I-6 无 Agent/MCP 仍可使用，以及审批/发布/批量不绕过领域门禁。

## Impact

- 新增：`internal/webapi/`（router、middleware、DTO、handlers、ports、error mapping）与 `cmd/praxisd/web.go` 装配。
- 修改：`internal/daemon/server.go` 增加可选 handler mount；治理装配补持久化 DSN 和 observability 生产接线；必要的 Store 查询适配保持向后兼容。
- API：新增同源 `/api/v1/*`；现有 `/healthz`、`/statusz`、MCP/API 语义不变。
- 依赖：新增 Gin，锁定实施时兼容安全版本；不新增 ORM、DI 容器、第二 HTTP 框架、Swagger codegen、数据库或后台服务。
- 下游：解锁 `web-management-console`；构建/部署仍为单个 `praxisd`。
