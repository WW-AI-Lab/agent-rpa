## Context

`web-management-api` 已归档并落地 `/api/v1/*`、统一 envelope、cursor/ETag、CSRF、Run/Trace/Approvals/Skills/Batches/Policy/Scheduler/System handlers、持久数据面和 daemon mount。`web-management-console` 在实施任务 1.1 的真实代码/测试审计中确认 Embed gate 已满足，但 Contract/Read/Mutation gates 仍被七类不可由浏览器安全推导的契约缺口阻塞；审计结果固化在 `openspec/changes/web-management-console/api-contract-matrix.md`。

本 change 是归档 `web-management-api` 的向后兼容增量，不重新设计管理 API，也不实施 Console。它横跨 `internal/webapi` transport/projection、`runmodel`/`observability` 管理摘要、`registry` evidence 读模型、batch validation report artifact 与 `cmd/praxisd` composition root，因此必须先冻结共享 DTO/ports/迁移，再并发实现独立 handler slice。

当前工作区另有活动 change `service-mode-multinode`，正在增加 Registry Postgres backend。该 change 与本设计没有产品依赖，但会重叠 `internal/registry/registry.go`、迁移和 Postgres 文件；实施时必须把“service-mode Registry 接口/PG schema 已冻结或文件所有权已释放”作为 Registry slice 的操作 gate，禁止两个 agent 并发改同一共享契约。

约束：

- 继续遵守 I-4/I-5/I-6；新增查询、投影、ID 编解码、报告存取均为确定性本地操作，零 Cognition 调用。
- Gin 仍只存在于 `internal/webapi/**`；API 继续挂 daemon 现有 listener，不进入 MCP、不新增端口或服务。
- Web API 不直查 SQL、不持有领域状态机；需要的新读模型由正式 Store/Registry 接口提供。
- `skill_ref`、Run、Schedule、Batch 等领域主键/状态语义保持不变；新增 locator/link 只属于 transport。
- 所有新增 JSON 字段和 URL 是 additive；旧客户端与现有无 `/` 的 skill routes 继续工作。

## Goals / Non-Goals

**Goals:**

- 让 Console 无需解析内部 ref、复制 ETag 算法、猜 DTO 或依赖 mock 即可消费全部 v1 管理场景。
- 冻结 Scheduler detail ETag、artifact descriptors、安全 Run 投影、System 自描述、skill opaque locator/evidence、batch validation report download 和管理摘要的正式契约。
- 复用既有 ports、Redactor、ArtifactReader、download handler、data root、版本化迁移与 contract test 模式。
- 让 Registry 对成功发布 evidence 提供原子、可移植、最小化的持久审计事实。
- 以机器 contract fixtures 和 gate manifest 连接 API 与 Console，shape 漂移时阻断实施/发布。

**Non-Goals:**

- 不实现 React Console、前端 DTO、页面、embed handler 或浏览器 e2e。
- 不新增 API v2、OpenAPI/codegen、GraphQL、WebSocket/SSE、第二 HTTP framework、第二 listener 或远程认证/RBAC。
- 不创建/编辑 Scheduler trigger，不改变 Run/Skill/Batch 状态机，不新增浏览器私有业务状态。
- 不把 raw Run result、network body/header、完整身份画像、Vault 明文、日志或任意文件暴露给管理面。
- 不把 validation report 变成永久业务档案；它只是有界、可清理的错误下载 artifact。

## Architecture Assessment

### Existing Design Reuse

- **统一 HTTP 边界**：复用 `internal/webapi/router.go`、handler registration、`Envelope`/`APIError`/`Meta`、request ID、CSRF、strict input、ETag、Redactor 和 security middleware；不建立第二 client-facing schema 层。
- **Scheduler**：复用 `SchedulerFacade.List/SetEnabled/Fire` 与现有 `scheduleView`/`webapi.ETag`；新增 detail handler 只从同一 List 结果选择单项，不新增 scheduler store。
- **Run/Overview**：复用 `runmodel.Store`、HEAL_EVENT/ESCALATION、`observability.MetricsReader` 与 daemon Registry。Store 侧提供有界管理摘要，HTTP 侧只投影，不对页面结果 N+1 重算。
- **Artifact**：复用 `ArtifactReader` 的 ref 所有权、路径包含性、symlink/TOCTOU 校验和 `ServeDownload` 的 MIME/ETag/size 二次验证；新增 descriptor/link builder 与 allowlist inline 模式，不提供通用文件服务器。
- **System**：复用 `daemon.StatusInfo.CognitionConfigured`、component registry 和 composition root 已知的 API/data-source readiness；不读取/返回 config map。
- **Skill**：复用 Registry 作为 `skill_ref`/版本/evidence 真理源、现有状态机和 `TransitionStatus`；opaque `skill_id` 是纯 transport codec，不写入数据库。
- **Batch**：复用 batch adapter 已生成的脱敏 CSV/XLSX report bytes、统一 data root 和 download metadata validation；只补受控持久 artifact 生命周期。
- **测试**：复用 Go `httptest`、Registry SQLite/Postgres contract tests、迁移 smoke、webapi 安全否定矩阵、persistence restart integration 与 invariants。

### Boundaries and Ownership

```text
Console (future consumer)
    │ relative /api/v1 links + ETag + fixtures
    ▼
internal/webapi
    ├─ projection/link/codec       owns transport DTO, skill_id, canonical links
    ├─ handlers/middleware         owns HTTP, CSRF, ETag, inline/download policy
    └─ narrow ports                consumes domain facts only
          │
          ├─ runmodel/observability owns Run/event/metrics summaries
          ├─ registry              owns skill/version/evidence state
          ├─ batch                 owns validation semantics/report generation
          ├─ orchestrator          owns Scheduler/Run transitions
          └─ daemon composition    supplies readiness/cognition booleans
```

- `internal/webapi` owns `skill_id` codec and canonical relative link construction. Codec input/output is bounded ASCII；decode 只得到 `skill_ref` 后仍调用 Registry，不是认证或授权机制。
- Registry owns `ShadowReplayEvidenceSummary` and its persistence. Successful `trialing -> published` updates status and evidence in one transaction; other transitions never manufacture evidence.
- Run inputs/identity remain owned by runmodel. A management projection port returns or permits projection of already-persisted placeholders/aliases; webapi applies Redactor again before serialization. It never calls Vault.
- Run list management summaries must be produced by a bounded Store query/adapter, not handler-per-row calls. Cursor ordering and page semantics stay unchanged.
- Validation report store belongs to Web adapter infrastructure, not batch business state. It stores only already-redacted report bytes under the unified data root, uses random IDs, TTL/capacity cleanup, and has no listing API.
- Request cancel propagates through all read ports. Artifact streaming obeys context; report Put is atomic before returning URL. Cleanup is bounded and may run lazily on Put/Get/startup; it must not start an unowned goroutine.
- Authentication remains loopback/same-origin + CSRF for writes. Preview/download are GET but remain behind loopback/Host/Origin read security and private cache.

### Options and Rationale

**Scheduler ETag：新增 detail GET，而不是把 ETag 塞进每行或复制算法。**

选择 `GET /api/v1/schedules/{id}`，以与 PATCH 相同的 canonical `scheduleView` 生成 ETag。集合 ETag 继续表示排序后的集合。把 item ETag 写进列表字段会把 HTTP validator 混进 DTO，并在任何列表投影变化时产生歧义；让客户端复算 hash 则直接违反契约边界。

**Artifact：返回 canonical links 并复用现有 endpoint，而不是暴露 ref/parser。**

Run/Trace descriptor 提供：

```json
{
  "name": "step3.png",
  "content_type": "image/png",
  "previewable": true,
  "preview_url": "/api/v1/runs/run_1/artifacts/step3.png?disposition=inline",
  "download_url": "/api/v1/runs/run_1/artifacts/step3.png?disposition=attachment"
}
```

现有 artifact endpoint 默认 attachment 保持兼容；`disposition=inline` 只接受已验证 PNG。新增独立静态目录、data URL、file URL 或一次性 token 都扩大状态/生命周期，没有必要。

**Run/Overview：Store 产生管理摘要，而不是 handler N+1。**

为消费方定义有界 management summary port，Store adapter 用同一 page filter/cursor 在数据库侧取得 heal token、pending escalation 与异常计数；Overview 使用已有 metrics 与 daemon status 组合 section。若数据面没有趋势序列则返回 unavailable，不为满足图表造新指标表。

**System：composition root 注入布尔/版本，不注入 Config。**

`SystemSnapshot` 增加 `APIVersion`、`ManagementAPIReady`、`CognitionConfigured`。`cmd/praxisd` 已拥有这些装配事实；传递安全标量比让 webapi 读取 `config.Config` 更窄，也避免输出原文。

**Skill locator：版本化 base64url + checksum opaque ID，不收紧 `skill_ref`。**

codec 使用 `sid1.<base64url(raw skill_ref)>.<truncated sha256>`，只含 URL-safe 字符，decode 校验前缀、长度、base64、checksum 与最终 `skill_ref` 语法。checksum 用于损坏/误传检测，不是安全签名；Registry 仍是存在性真理源。新增 canonical route family：

```text
GET  /api/v1/skills/by-id/{skill_id}
GET  /api/v1/skills/by-id/{skill_id}/versions
GET  /api/v1/skills/by-id/{skill_id}/versions/{version}
GET  /api/v1/skills/by-id/{skill_id}/diff
POST /api/v1/skills/by-id/{skill_id}/versions/{version}/transition
```

清单/detail 返回 `skill_id` 与 links。替代方案是禁止 `/`，会破坏既有合法主键；catch-all route 无法稳定承载后缀；把原 ref 放 query/body 会形成与现有 REST family 平行的特殊形态。

**Evidence：在 `skill_version` 增加 nullable portable columns，不建新表。**

增加 `evidence_run_ref TEXT NULL`、`evidence_all_assertions INTEGER/BOOLEAN NULL`、`evidence_summary TEXT NULL`、`evidence_recorded_at TEXT/TIMESTAMP NULL` 的等价可移植迁移，并在 Go 类型中使用 `*ShadowReplayEvidenceSummary`。Registry 只在成功发布时写入，summary 持久化为稳定安全码（例如 `ALL_ASSERTIONS_PASSED`），不保存任意自由文本；原请求 `Summary` 只参与错误上下文且仍须脱敏。新表会增加 join/所有权，却没有一对多需求。

**Validation report：受控文件 artifact，而不是数据库 blob 或内存 map。**

report 写入 `${dataRoot}/web/reports/batch-validation/`，ID 使用 `vr1.<128-bit random>.<content-hash-prefix>.<format>`；临时文件以 `0600` 创建、fsync 后原子 rename。默认 TTL 24h、单文件不超过 upload/report limit、总容量 64 MiB，配置只允许扩展已归档实现中的扁平 `adapters.web.*`（不得引入不存在的 `params` 子层）以收紧/调整。Get 校验 ID/扩展/MIME/hash/size，下载后不自动删除；启动与 Put/Get 进行有界 TTL/容量清理。数据库 blob 增加迁移与备份负担；内存 map 无法刷新/重启恢复；纯内容 hash 可被猜测且无法表达生命周期。

**Fixtures：后端拥有的中性 testdata，而不是 Go struct 或前端复制。**

fixtures 位于 `test/contracts/webapi/v1/`，JSON 加 manifest 记录 endpoint、method、case、status、ETag/CSRF precondition 和 schema revision。Go handler 测试生成/比较，未来 Console MSW/validator 读取同一文件。运行时不 embed fixtures。

### Quality Attributes

- **安全**：所有 links 是相对 `/api/v1/*`；禁止外部 origin、file/data URL。Run/evidence/report 先脱敏，artifact inline 仅 PNG，继续 `nosniff`/private cache/CSP。opaque ID 和 report ID 有长度/字符/校验约束，所有 traversal/双编码/symlink 用例继续拒绝。
- **可靠性**：Schedule GET/PATCH 使用相同 projection；evidence 与状态原子；report 原子写、重启可读、过期显式 not found；unavailable 不伪装为 0。
- **性能**：列表摘要用 bounded store query，禁止 handler N+1；descriptor 不提前读 artifact bytes；report size/total capacity 有界，cleanup 每次扫描/删除数量有上限。
- **可维护性**：canonical link/skill codec/ETag projection 单源；SQLite/Postgres 共享 Registry contract suite；fixture 由后端 DTO projection 生成。
- **可观测性**：新增错误保持稳定 code/request_id；日志只记 route template/status/duration/report id 前缀，不记 ref 内容、inputs、evidence summary、report bytes 或路径。
- **可测试性**：每个 blocker 对应 handler contract、adapter、migration、security negative、restart 与 Console fixture consumer gate。
- **可部署性**：仍是单二进制/现有 listener；唯一数据迁移是 Registry nullable columns；report directory 可自动创建且失败时 batch report capability unavailable，不影响其它 API read family。

### Complexity and Exceptions

新增复杂度只包括：一个纯 transport `skill_id` codec、一个受控 validation-report file store、Registry 四个 nullable evidence columns、少量 management summary ports/DTO。它们分别解决已实证的路由、安全下载、审计与 N+1 问题，不用于未来投机。

不引入新外部依赖；编码、hash、随机、文件原子写和 URL 构造均使用 Go 标准库。report store 有独立生命周期但无后台 goroutine、无 listing、无跨节点承诺；若未来 service mode 需要共享对象存储，应另立 change，不在本地 Console gate 中提前引入。

## Decisions

1. **D1：所有 API 变化 additive，现有 v1 route/field 默认行为保持兼容。** 替代为 API v2 会迫使已归档能力与 Console 同时迁移，当前没有 breaking need。
2. **D2：Schedule detail 是单资源 ETag 的唯一获取入口。** 集合 ETag 不得用于 PATCH；客户端不得计算服务器 hash。
3. **D3：Artifact descriptor/link 由服务端 projection 生成，内部 ref 不作为浏览器 locator。** inline 仅限验证通过的 PNG；其它类型 attachment。
4. **D4：Run/Overview 摘要由正式 Store/metrics/daemon ports 产生，handler 禁止按行 N+1 和客户端全局推导。** 无真实趋势时 unavailable。
5. **D5：System 只注入 `api_version`、readiness、Cognition boolean 等安全标量。** 不注入/返回 Config。
6. **D6：`skill_id` 是 `sid1` 版本化 base64url + checksum transport locator，`skill_ref` 继续是唯一领域主键。** 新 canonical routes 使用 ID；旧 route 兼容保留。
7. **D7：成功发布 evidence 与 status 同事务写入 `skill_version` nullable columns。** 只持久稳定安全 summary code，不保存自由文本或 artifact。
8. **D8：validation report 使用统一 data root 下的随机 ID、原子、有 TTL/容量上限的 file artifact store。** 不用 DB blob、内存 map或外部对象存储。
9. **D9：`test/contracts/webapi/v1` 是 API/Console 共用 fixture 真理源。** runtime bundle 不包含测试 fixtures。
10. **D10：Registry slice 等待 `service-mode-multinode` 的 Registry/PG 文件所有权 gate。** 主 agent 冻结 interface/migration 后再并发；不让 sub-agent 解决共享冲突。

实施交接记录（2026-07-12）：`service-mode-multinode` 的 Registry/PG v1 slice 已在工作区实现并由其 tasks 标记完成，但尚未形成独立 Git 基线。当前没有其它 agent 持有 Registry 文件；本 change 主 agent 已先验证该 v1 baseline，并从此点起独占 `internal/registry/{registry.go,migrate.go,store.go,pg.go}` 及对应测试的 additive evidence v2 修改。Registry sub-agent 只可在主 agent 冻结公共类型/迁移后按文件边界执行，最终必须同时复跑 service-mode 的双后端契约，避免把未提交基线误写成已合并能力。

## Risks / Trade-offs

- [Additive DTO 仍可能让严格旧客户端拒绝未知字段] -> 现有 API 定义为 JSON consumer 应忽略未知字段；contract tests覆盖，必要时 links 放入可选嵌套对象。
- [base64url skill_id 可被解码，不是真正保密] -> `skill_ref` 本来就是可见领域标识；明确 ID 只 opaque/URL-safe，不作为认证，checksum 只防损坏。
- [evidence migration 与活动 Postgres work 冲突] -> Registry 实施设硬 gate，由主 agent顺序合并 SQLite/Postgres schema 和接口，sub-agent 不碰共享文件。
- [Run management summary SQL 可能破坏分页性能] -> 使用 bounded filter/cursor 查询和索引/EXPLAIN evidence；禁止 handler N+1，必要时拆独立 summary query 但仍受 page size 上限。
- [artifact inline 增加浏览器渲染面] -> 仅 `image/png`，内容 sniff + extension/MIME 一致、nosniff、CSP、private cache；SVG/HTML 永不 inline。
- [validation report 占满磁盘] -> 0600、单文件/总量/TTL 上限、原子写前容量检查、有界 cleanup、失败返回 unavailable/结构化错误。
- [report node-local 与未来多节点不一致] -> 本 change 只服务 local loopback Console；service-mode 下若请求不在 owner node，capability 必须 unavailable，后续共享 artifact storage 独立提案。
- [System cognition boolean 与动态 adapter 状态不同] -> 字段明确表示 configured，不表示 healthy；component/capability readiness 分字段呈现。
- [旧 published versions 无 evidence] -> nullable migration 返回 absent，不回填、不根据 status 猜测；Console 如实显示历史凭据不可用。
- [Fixture 手工漂移] -> Go 测试从真实 projection 对比 fixture manifest，dist/前端只消费，不拥有生成逻辑。

## Migration Plan

1. **Baseline gate**：确认归档 `web-management-api` 代码/spec 已作为稳定基线；读取 `service-mode-multinode` 当前 Registry interface/PG migration，冻结本 change 的共享 contract，禁止在混合未归属工作区直接实现。
2. **Contract-first**：先落 DTO、ports、`skill_id`/links、Schedule detail、error codes、fixture manifest 与 tests；Console 仍保持 blocked。
3. **Registry migration**：在 SQLite/Postgres 增加 nullable evidence columns，扩展 Registry 类型/接口和双后端 contract suite；旧数据保持 null。
4. **Adapter slices**：实现 Run/Overview summaries、artifact descriptors/inline、System self-description、skill canonical routes/evidence projection、validation-report store/download；逐 family 跑 targeted tests。
5. **Composition**：只在 `cmd/praxisd/web.go` 注入新增安全标量/ports/report root；不改 daemon mount、MCP listener 或领域状态机。
6. **Gate verification**：运行 webapi contract/security/invariants、Registry SQLite/Postgres、migration/restart、report cleanup、artifact traversal、I-4/I-5/I-6 与全仓门禁；更新 Console matrix，将各 blocked 项逐证据解锁。
7. **Console handoff**：本 change 归档后，`web-management-console` 才执行 TypeScript mirrors/validators 与真实 mutations；本 change 不直接改 Console checkbox（除依赖 gate 说明）。

回滚：

- HTTP 变化均 additive，可先停止返回 links/new fields并注销新增 detail/report/by-id routes；旧 v1 handlers 继续工作。
- Registry nullable columns 保留但不读写，旧代码可忽略；不得破坏性 drop columns。若 evidence 写入异常，发布迁移整体失败并保持 trialing。
- report store 可禁用并清理 `${dataRoot}/web/reports/batch-validation`；不影响 Batch/Run/Skill 数据。禁用时 error details 仍保留逐行错误，但 report capability 显式 unavailable。
- 不涉及 Console dist、daemon listener、MCP、Run/Batch 业务数据迁移或 Vault。

## Open Questions

- `service-mode-multinode` 完成后 validation report 是否必须按 owner node 路由，还是在远程管理面明确 unavailable；本地 Console gate 先按 node-local 语义验收。
- `evidence_recorded_at` 在 SQLite/Postgres 统一存 RFC3339Nano TEXT 还是使用两后端 timestamp 扫描适配；实施前由共享 migration contract 冻结，公开 DTO 始终 RFC3339。
- Overview 趋势序列是否已有可复用 observability bucket query；若没有，本 change 只返回 `trend: unavailable`，不新增指标 rollup 表。
