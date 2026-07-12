## Why

`web-management-api` 已归档并提供大部分管理端点，但 `web-management-console` 在实施前复核出七类浏览器无法安全推导的契约缺口：Scheduler 更新需要单项 `ETag` 却没有可取得它的读契约；Run/Trace 只返回内部 artifact ref 而非受控同源 URL；Run Detail 缺少脱敏 inputs/identity 投影；System 缺少 API 版本与 Cognition 配置状态；技能版本不保留可 Review 的影子回放凭据摘要；合法 `skill_ref` 可含 `/` 而现有 path parameter 只能匹配单 segment；batch validation `report_ref` 没有可恢复的下载对象。

这些缺口会迫使前端复制服务端哈希、解析内部引用、猜测字段或假装 mutation 可用，违反 `web-management-api` 的单一契约边界、I-5 机密隔离和 Console 的 Contract/Read/Mutation gates。现在先补齐服务端契约与必要读模型，才能继续实现 Console，而不把 mock 或不安全推导带入生产。

## What Changes

- 为 Scheduler 增加单项读取契约并返回单资源 `ETag`，使 `PATCH /schedules/{id}` 的 `If-Match` 可由浏览器合法取得；集合 `ETag` 继续只代表集合。
- 把 Run/Trace artifact 投影为 API 生成的受控相对同源 link，区分 allowlist 预览与下载；客户端不得解析 `artifact://` 或拼接宿主路径。
- 在 Run Detail 增加经过统一 Redactor 的 `input_summary` 与 `identity_alias` 安全投影，同时保持 Vault 明文、cookie、token、identity seed 不可见。
- 在 System 响应中冻结 `api_version`、management API readiness 与 `cognition.configured`，复用 daemon/config 真实状态，不从页面连通性推断。
- 让 Registry 在成功发布迁移时原子持久化最小影子回放凭据摘要，并通过既有 Registry 接口和技能 Review DTO 只读暴露；失败凭据不落库，API 不合成 evidence。
- 为技能 API 增加服务端生成的 opaque、URL-safe `skill_id` 与 canonical links；保留 `skill_ref` 作为领域标识，避免收紧既有合法值或依赖浏览器自行编码。
- 把 batch validation report 写入受控、可清理的本地 artifact store，并提供有界、同源、不可枚举的下载契约；不把 report bytes 或内部路径放入错误信封。
- 补齐 Overview/Run list 已由 Console 明确依赖但当前缺失的服务端摘要字段：终态分布、replay/heal token 分账、组件健康摘要，以及 Run 的 heal/审批/异常摘要；所有聚合仍由既有数据面生成。
- 建立后端 contract fixtures 与 Console 消费矩阵的双向 gate；只有本 change 的 Contract/Read/Mutation 验证全部通过，`web-management-console` 才能解除 blocked 状态。
- 不实现任何 Console 页面，不引入第二 HTTP 服务、第二状态机、远程认证、WebSocket、SSR 或新的前端依赖。

## Capabilities

### New Capabilities

（无。）

### Modified Capabilities

- `web-management-api`: 补充 Scheduler 单项并发控制、artifact canonical links、安全 Run 投影、System 版本/Cognition 状态、技能 opaque ID/evidence Review、batch validation report 下载及 Console 所需聚合摘要契约。
- `skill-registry`: 成功的 `trialing -> published` 状态迁移原子持久化最小影子回放凭据摘要，并允许经 Registry 接口只读查询；保持状态机与存储可移植性。

## Architecture Impact

- 继续以 `internal/webapi/` 作为唯一人类管理 HTTP adapter，复用现有 Gin router、统一 envelope、CSRF、ETag、Redactor、artifact resolver 与 daemon `http.Handler` mount；不进入 `internal/mcpserver`，不新增 listener。
- `internal/runmodel`、`internal/observability`、`internal/orchestrator`、`internal/batch` 与 `internal/registry` 继续拥有各自事实；Web API 只通过窄 ports 读取和投影，不直查 SQLite、不复制状态机。
- `skill-registry` 需要向 `skill_version` 增加可移植、版本化的 evidence summary 存储，并同时覆盖 SQLite/Postgres；迁移必须幂等、向后兼容，旧版本默认无 evidence。
- batch validation report 复用统一数据根与受控 artifact/download 边界，增加有界 TTL/容量清理；不建立数据库业务真理源，不让浏览器解析 XLSX。
- opaque `skill_id` 只作为 transport locator，由服务端确定性生成/解析；`skill_ref` 仍是领域主键，现有不含 `/` 的旧路由在迁移期保持兼容。
- 需要更新 `web-management-api` contract tests、Registry 契约套件、SQLite/Postgres 迁移测试、安全否定矩阵、重启恢复集成测试及 `web-management-console/api-contract-matrix.md`。

## Impact

- 主要代码范围：`internal/webapi/**`、`cmd/praxisd/web.go`、`internal/registry/**`，以及 batch validation report 的受控 artifact adapter；不修改 Console UI 源码。
- API：在 `/api/v1/*` 内新增/扩展只读字段、canonical links、Scheduler detail 与 validation report download；现有端点保持向后兼容，不删除字段。
- 数据：Registry 增加最小 evidence summary 迁移；validation report 使用可清理文件 artifact，不新增数据库服务或外部对象存储。
- 安全：所有新增投影继续经 Redactor，URL 仅为相对同源受控路径；无宿主路径、Vault 明文、identity seed、header/body、cookie 或 token 暴露。
- 下游：完成并验证后解除 `web-management-console` 的 Contract/Read/Mutation gates；本 change 本身不实施或归档 Console。
