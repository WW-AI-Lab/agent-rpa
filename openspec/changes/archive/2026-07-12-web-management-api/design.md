## Context

Praxis 的治理能力已经形成可复用的数据面：`runmodel.Store` 提供 Run、HEAL_EVENT、ESCALATION 与检查点查询，`orchestrator.RunManager` 是提交和审批状态迁移的唯一入口，`observability.RunStore` 提供 Trace、网络摘要和指标，`registry.Registry` 提供技能版本、diff、状态迁移与 trust score，`policy`、`Scheduler`、`WorkQueue`、`vault` 也均有 Go 接口。当前缺口不是再造治理逻辑，而是缺少面向本地人类控制台的稳定、安全 HTTP adapter。

现状同时存在两个会让管理 API “有接口但无数据”的可用性缺口：`cmd/praxisd/main.go` 仍以 `:memory:` 装配治理 SQLite，重启后状态全部丢失；`observability.RecordRun`、`SaveTrace`、`RecordNetwork`、`GateCheck` 与 trust 更新尚未接入生产 Run/执行链路，当前查询可能长期为空。另有两个依赖 gate：`internal/batch` 仍是占位，完整批量端点依赖 `batch-parameter-template`；技能清单所需的 `Registry` 枚举读接口已由 `mcp-agent-interface` 的 `skill-registry` delta 规划，但尚未实现。

约束如下：管理 API 必须复用既有状态机与 Store，不得直查 SQLite 或绕过 policy/审批/发布门禁；Gin 仅允许存在于 `internal/webapi/`；API 以 `http.Handler` 挂载现有 daemon listener，不另起端口、服务或进程，也不进入 MCP REST；第一版仅支持 loopback/same-origin 单用户管理；I-4/I-5/I-6 必须可由测试机器验证。

## Goals / Non-Goals

**Goals:**

- 提供稳定的 `/api/v1/*` 管理契约，覆盖 dashboard、runs、trace/network/artifacts、approvals、skills、batch facade、policy、scheduler 与 system。
- 用窄 Go ports 和 transport DTO 将 Gin 与 domain/store 隔离，所有命令委托既有领域入口。
- 补齐持久 SQLite 与 observability 生产接线，使 API 在重启后仍有真实可查询数据。
- 提供统一筛选、游标分页、`ETag`/条件请求、结构化错误、request id 与能力可用性标识。
- 在 loopback 管理面落实 Origin/CSRF/严格 JSON/body limit/CSP/脱敏与 artifact 安全解析。
- 无 Agent、无 MCP 会话、无 LLM key 时，所有确定性管理与审批功能仍可用（I-6），且不产生任何 Cognition 调用（I-4）。

**Non-Goals:**

- 不实现 Web Console 页面、可视化流程设计器、WebSocket/SSE、浏览器实时接管或 daemon 原始日志浏览。
- 不实现远程访问、多用户、RBAC、SSO；`service-mode-multinode` 前管理面不监听非 loopback。
- 不复制 MCP tools/REST，不把人类管理查询塞入 `internal/mcpserver`。
- 不新增 Run cancel、trigger 创建/cron 编辑、Vault 明文读取等尚无领域契约支撑的写操作。
- 不重写 batch、policy、scheduler、registry、observability 的领域状态机或建立并行真理源。

## Architecture Assessment

### Existing Design Reuse

- **Run 与审批**：查询复用 `runmodel.Store.GetRun/ListRuns/ListHealEvents/ListEscalations`；创建 Run 只调用 `RunManager.Submit`；approve/reject 只调用 `RunManager.Approve/Reject`，HTTP 层不修改状态字段。
- **Trace 与指标**：复用 `observability.RunStore.Trace/NetworkSummaries/Summary`、`Monitor.PendingEscalations/EscalationAudit` 与结构化 `Alert`。API 只读这些接口，采集接线由 daemon 装配完成。
- **技能 Review**：复用 `Registry.GetSkill/GetVersion/ListVersions/GetDiff/TransitionStatus` 与既有影子回放发布门禁；列表复用 `mcp-agent-interface` 已规划的 `ListSkills` 类只读增量，不允许 API 绕过接口直查表。
- **批量**：模板、上传校验、执行、查询、导出与失败行重试均委托 `batch-parameter-template` 的 Go 能力面；gate 未满足时 system capability 返回 `unavailable`，对应端点返回结构化 `CAPABILITY_UNAVAILABLE`，不以 fake 数据伪装成功。
- **Policy/Scheduler/System**：Site Policy 经 policy service/store 接口读写；Scheduler 仅开放当前已有的列表、启停、手动触发；组件健康继续复用 daemon registry 与 `/healthz`、`/statusz` 数据，不复制组件生命周期。
- **部署与测试**：复用 daemon 单 listener/优雅关闭、Go `httptest`、fake ports、SQLite 版本化迁移、不变量静态检查与集成/e2e 测试模式。

### Boundaries and Ownership

- `internal/webapi/` 拥有 Gin router、middleware、HTTP DTO、游标/ETag、error mapper、artifact HTTP 呈现与消费方定义的窄 ports。它不得拥有领域状态、SQL、迁移、队列、重试或浏览器资源。
- `internal/daemon.Server` 仍拥有唯一 `net.Listener`、`http.Server`、`/healthz`、`/statusz` 与关闭流程；只新增可选 `http.Handler` mount 接缝，不 import Gin、webapi 或任何业务包。
- `cmd/praxisd/web.go` 是 composition root：把 runmodel、orchestrator、observability、registry、policy、scheduler、batch 与 redactor 适配为 webapi ports，再把 `*gin.Engine` 作为 `http.Handler` 交给 daemon。
- Gin 类型只允许出现在 `internal/webapi/**`。ports 参数/返回值使用领域类型或 webapi 自有中性类型；handler 先绑定严格 transport DTO，再显式映射为 `RunFilter`、`ExecRequest`、审批决定等领域输入。
- 数据所有权保持不变：Run/事件归 runmodel，Trace/指标归 observability，技能归 registry，批次归 batch，站点策略归 policy，trigger 归 Scheduler。Web API 不持有数据库句柄。
- 请求取消通过 `Request.Context()` 传入 ports；读请求设有限 deadline，Run/批量启动返回领域产生的引用而不在 HTTP handler 内自起无主 goroutine。领域重试与资源释放继续归各能力所有。

API family 收敛为：

```text
GET  /api/v1/overview
GET  /api/v1/system

GET  /api/v1/runs
POST /api/v1/runs
GET  /api/v1/runs/{run_id}
GET  /api/v1/runs/{run_id}/trace
GET  /api/v1/runs/{run_id}/network
GET  /api/v1/runs/{run_id}/artifacts/{name}

GET  /api/v1/approvals
POST /api/v1/runs/{run_id}/decision

GET  /api/v1/skills
GET  /api/v1/skills/{skill_ref}
GET  /api/v1/skills/{skill_ref}/versions
GET  /api/v1/skills/{skill_ref}/diff
POST /api/v1/skills/{skill_ref}/versions/{version}/transition

POST /api/v1/batch/templates
POST /api/v1/batches
GET  /api/v1/batches
GET  /api/v1/batches/{batch_id}
GET  /api/v1/batches/{batch_id}/export

GET  /api/v1/policies
PUT  /api/v1/policies/{domain}
GET  /api/v1/schedules
PATCH /api/v1/schedules/{id}
POST /api/v1/schedules/{id}/fire
```

集合端点采用不透明 cursor：编码稳定排序键（时间 + ID），默认 `limit=50`、最大 `200`；不得把 SQL offset 或内部主键实现暴露为协议。详情与集合响应生成 `ETag`：Run/approval/policy 由规范化资源版本（如 `updated_at` + ID）生成，skill/version 由版本与文档摘要生成，artifact 由内容摘要生成。命中 `If-None-Match` 返回 `304`；会覆盖配置的写操作要求 `If-Match`，冲突返回 `412`。Run 审批仍以状态机作为最终并发门禁，重复处置返回 `409`，不靠 ETag 伪造幂等。

### Options and Rationale

- **Gin vs `net/http` 手写路由**：选择 Gin。Go 1.26 `ServeMux` 已足够完成路由，但本 API 横跨九个 family，需要一致的 route group、严格 binding、中间件与 error mapping；Gin 是唯一新增基础框架，收益可验证。替代方案 `net/http` 依赖更少，但会重复 DTO/错误/middleware 样板。禁止同时引入第二 HTTP 框架。
- **挂现有 daemon listener vs 新端口/新服务**：选择作为 `http.Handler` 挂载现有 `ServeMux`。这样同源、无 CORS/代理、生命周期单一。新 listener 会引入端口、关闭顺序和安全配置的第二真理源，否决。
- **独立 Web API vs 扩展 MCP REST**：选择独立 `internal/webapi`。MCP REST 面向 Agent tools，且其设计明确不重复 Run 查询/看板；复用其 transport 会破坏 `mcpserver -> agenttools` 边界并让 Web 受未实现 MCP gate 阻塞。
- **窄 ports vs handler 直接依赖完整 Store/SQLite**：选择消费方定义的小接口。直接 SQL 违反可移植存储约束；依赖完整 Store 会放大 mock 和变更面。
- **cursor vs offset 分页**：选择稳定 cursor，避免 Run/事件持续写入时翻页重复或漏项。offset 仅适合静态小表，不作为公开契约。
- **轮询 vs WebSocket/SSE**：v1 选择条件 GET + `ETag` 轮询。管理面数据频率低，实时通道会增加连接治理与关闭复杂度；后续有实测需求再提案。
- **持久文件 SQLite vs 继续 `:memory:`**：选择默认 `~/.praxis/praxis.db`（数据根可由进程级 `PRAXIS_DATA_DIR` 覆盖），复用现有同库迁移。内存库仅保留测试用途；不新增数据库或服务。

### Quality Attributes

- **安全**：router 用 `gin.New()` 而非 `gin.Default()`；无 CORS；校验连接来自 loopback、Host 与 Origin 同源；写请求要求 `application/json`、自定义 CSRF header 与 `SameSite=Strict` token；JSON decoder 拒绝未知字段、尾随内容和重复敏感字段；普通 JSON、multipart 分别限额。access log 仅记录 method、route template、status、duration、request_id，不记录 body、完整 query/header。统一 CSP、`X-Content-Type-Options`、`frame-ancestors 'none'`。所有 DTO 出口经 `Redactor.RedactValue`。
- **artifact 安全**：只接受 `{run_id}` 与受控文件名，通过 resolver 把 `artifact://run_<id>/step<N>.png` 映射到配置根；使用 allowlist/clean 后的路径包含性校验，拒绝 `..`、绝对路径、symlink 逃逸与未知扩展；设置正确 MIME、`nosniff`、私有缓存与 ETag，不提供目录枚举或任意文件读取。
- **可靠性**：持久 SQLite 使用现有迁移与单连接/事务规则；观测写入失败继续按现有“告警但不改变 Run 结果”语义降级。API 对 capability gate 诚实返回 unavailable。
- **性能**：列表只返回摘要并强制 limit；Trace/网络/版本文档按需读取；artifact 流式响应；dashboard 聚合限定时间窗。禁止 handler 无界载入全部 Run 后分页，SQLite 实现需提供稳定有界查询适配。
- **可维护性/可测试性**：handler 以 fake ports 单测；同一 endpoint contract 对内存 fake 与 SQLite adapter 跑契约测试；静态检查 Gin import 边界、无 SQL/驱动/Cognition import；`httptest` 覆盖安全 middleware。
- **可部署性**：仍是单个 `praxisd`，一个 listener、一个本地数据目录；禁用 Web adapter 时既有确定性能力不受影响。

### Complexity and Exceptions

新增复杂度只有 Gin 传输依赖、daemon handler mount、稳定查询 adapter 与持久装配。Gin 被封装在单包并由静态检查限制；不引入 ORM、DI、Swagger codegen、第二数据库或后台服务。为 API 可用性补充的 SQLite DSN、Run 终态 metrics、Trace/网络采集与 trust/gate 接线属于本 capability 的支撑装配，不新增并行 capability 或数据真理源。

observability 生产接线由 composition root 完成：Run 终态 listener 生成并写入 `MetricFromRun`，执行适配层把解释器 journal 转成 `StepTrace` 并调用 `SaveTrace`，网络采集只把已裁剪的 `NetworkEvent` 送入 `RecordNetwork`；终态后运行 `GateCheck` 与 trust 更新。所有写入先脱敏，失败走结构化告警且不得反向改变 Run 终态。批量和技能列表在 gate 满足前只编译 fake/不可用 adapter，满足后替换真实 port，不改变 HTTP schema。

## Decisions

1. **D1：Gin 仅作 `internal/webapi` HTTP adapter，`*gin.Engine` 以 `http.Handler` 挂载 daemon 现有 listener。** 替代为全局改造 daemon 成 Gin 或新起 Web 服务均否决：前者污染基础生命周期，后者增加部署与安全面。
2. **D2：API 通过消费方定义的窄 ports 调用领域能力，DTO 与 domain 显式映射。** 替代为直接 SQL/完整 Store 注入均否决，以守住存储可移植性和测试边界。
3. **D3：MCP REST 与 Web Management API 语义分离。** 只共享底层 registry 枚举等 Go capability，不共享 transport/router，不以 MCP 实现作为 API 启动前提。
4. **D4：集合使用 cursor + limit，资源使用 `ETag`/`If-None-Match`，覆盖型写操作使用 `If-Match`。** 替代 offset/每次全量返回会在持续写入下不稳定且放大内存。
5. **D5：治理数据默认持久到本地 SQLite 文件，`:memory:` 仅用于测试。** 数据根默认 `~/.praxis`，可用 `PRAXIS_DATA_DIR` 覆盖；继续复用 registry/runmodel/vault/policy/observability 各自迁移。
6. **D6：观测查询开放前必须完成生产采集接线。** 不允许以空 metrics/trace 假装功能完成；写失败保持“降级告警、不改变执行结果”。
7. **D7：v1 管理面严格 loopback/same-origin，禁 CORS，mutation 叠加 Origin + CSRF + strict JSON。** 远程认证/RBAC 留 `service-mode-multinode` 或独立 change。
8. **D8：artifact 只经契约 resolver 返回。** 不暴露本地路径、不接收任意 URI、不提供通用文件服务器。
9. **D9：batch 与 skill list 为显式 gate。** `batch-parameter-template` 和 `mcp-agent-interface` 的 ListSkills 增量未落地时，system 能力表与错误如实反映，不复制实现。
10. **D10：I-4/I-5/I-6 是 API 契约。** Web handler 与确定性领域调用不得 import/use Cognition；所有出口脱敏；无 Agent/MCP/LLM 配置时 dashboard、查询、审批和已具备的确定性命令仍可用。

## Risks / Trade-offs

- [Gin 增加传递依赖与攻击面] -> 锁定兼容安全版本，只用 router/binding/middleware，`gin.New()` + 自有日志/recovery，并以静态 import allowlist 限制到 `internal/webapi/**`。
- [loopback 不等于天然免受浏览器 CSRF/DNS rebinding] -> 同时校验 RemoteAddr、Host、Origin，禁 CORS，mutation 要求 CSRF header 与 strict content type；非 loopback 配置拒绝启用管理面。
- [当前数据为空或重启丢失导致 UI 误判] -> API 上线 gate 包含文件 SQLite 与 observability 生产接线；system 返回数据源健康/能力状态。
- [cursor 在相同时间戳下不稳定] -> cursor 始终包含时间与唯一 ID，并规定确定性二级排序。
- [ETag 与领域状态并发不一致] -> ETag 只做 HTTP 条件/覆盖保护；审批、发布等最终一致性仍由领域状态机/事务判定。
- [artifact 路径穿越或机密截图泄漏] -> 契约 resolver、路径包含性与 symlink 检查、既有遮罩/脱敏生产门禁；未知文件一律 404。
- [批量/技能列表依赖尚未实现] -> capability discovery + `CAPABILITY_UNAVAILABLE`，真实 adapter 按 gate 接入；API contract 不依赖 fake 成功。
- [同步 observability listener 拉长 Run 收尾] -> 记录操作保持有界、失败降级；若实测超预算，再以有界本地队列独立提案，不在本 change 引入后台消息系统。
- [固定本地数据库文件改变开发期行为] -> 测试显式使用 `:memory:`；开发可通过临时 `PRAXIS_DATA_DIR` 隔离；迁移幂等且不删除旧表。

## Migration Plan

1. 增加 webapi ports、Gin router 与 middleware，以 fake ports 完成契约；此时不挂生产 listener。
2. 把治理 DSN 从生产 `:memory:` 切换到数据根下 `praxis.db`，启动时沿用各包迁移；内存数据无法迁移，首次升级从空持久库开始并明确记录。
3. 接入 Run 终态 metrics/gate/trust 与执行 Trace/网络摘要生产 sink，验证重启后 Run/审批/技能/指标可查且无明文。
4. 给 daemon 增加可选 `http.Handler` mount，在 loopback 下挂 `/api/v1/`；保留 `/healthz`、`/statusz` 行为不变。
5. 接入 registry ListSkills 与 batch 真实 adapter；gate 未满足时保持 unavailable，不阻塞其它 family。
6. 通过 handler 契约、安全否定用例、I-4/I-5/I-6 守护与重启恢复集成测试后，默认在 loopback 启用。

回滚时设置 `adapters.web.enabled: false` 或移除 handler mount，即恢复原 daemon HTTP 面；Gin/webapi 无领域写旁路，禁用不会影响 replay/batch。SQLite 迁移与数据文件保留不删除，旧版本可继续忽略新表；若持久装配导致启动故障，可临时把 DSN 回退到显式测试/应急内存配置并告警，不执行破坏性回滚。

## Open Questions

- `PRAXIS_DATA_DIR` 是否应在后续统一存储 change 中收敛为正式 `storage` 配置段；本 change 先保持进程级环境覆盖，避免新增顶层 config capability。
- Scheduler 当前 trigger 定义只在内存，v1 只开放列表、启停和 fire；其持久化与完整 CRUD 是否应归后续 scheduler change。
- Run 历史输出目前只在终态 listener 内存传递；本 API v1 不承诺通用结果正文，后续应由 run-model 或 observability 冻结脱敏 `result_ref` 所有权后再扩 endpoint。
