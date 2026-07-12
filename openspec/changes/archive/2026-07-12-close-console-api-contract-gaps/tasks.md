## 1. Baseline、依赖 Gate 与共享契约冻结

- [x] 1.1 主 agent 顺序确认归档 `web-management-api` 的代码/spec 已形成可测试基线，读取 `web-management-console/api-contract-matrix.md` 并逐项复核七类 blocker；完成标准：记录当前 endpoint/DTO/error/gate 快照，不把 proposal 能力当成已实现能力。
- [x] 1.2 主 agent 检查活动 `service-mode-multinode` 的 `internal/registry/registry.go`、`migrate.go`、`pg.go` 与对应 tasks 所有权；在其 Registry/PG slice 未合并、未冻结或未明确释放文件前，将本 change 的 Registry 实现标为 blocked，禁止并发覆盖。
- [x] 1.3 主 agent 顺序冻结 additive v1 endpoint/DTO 矩阵：Schedule detail、Run/Overview 摘要、artifact descriptor、System self-description、skill `skill_id`/links/evidence、validation report details/download；完成标准：路径、method、query/body、success/error shape、ETag/CSRF/capability 语义写入后端 contract manifest，现有字段/路由不删除。
- [x] 1.4 主 agent 顺序冻结消费方窄 ports 与公共类型：management Run summary、`ShadowReplayEvidenceSummary`、report artifact store、System 安全标量、canonical link builder；禁止暴露 `*sql.DB`、Gin、Vault resolver、Config map 或宿主路径。
- [x] 1.5 主 agent 顺序冻结错误码与 unavailable 语义：至少覆盖 invalid `skill_id`、report not found/expired、artifact not previewable、Schedule precondition；完成标准：未知错误只返回通用消息和 `request_id`，不泄露 ref 解码、SQL、路径或 report 内容。
- [x] 1.6 主 agent 顺序冻结 Registry portable migration：SQLite/Postgres 等价 nullable evidence columns、旧行 null 语义、RFC3339 时间投影和原子 transition；完成标准：若与 service-mode 已冻结 schema 冲突，先更新 design/spec 而不是写兼容旁路。
- [x] 1.7 主 agent 顺序冻结 validation-report store 的 data root、ID grammar、TTL、单文件/总容量、原子写与 cleanup 上限；配置只允许扩展既有扁平 `adapters.web.*`，不得新增 `params` 子层、顶层配置或后台常驻 goroutine。

## 2. Contract fixtures、codec 与公共投影原语

- [x] 2.1 实现版本化 `skill_id` codec：`sid1` 前缀、bounded base64url、checksum、完整 `skill_ref` 语法校验与稳定错误；完成标准：含 `/`、Unicode、最大长度合法 ref 往返一致，损坏/超长/双编码输入在 Registry 调用前拒绝。
- [x] 2.2 实现单一 canonical relative link builder，覆盖 artifact preview/download、skill by-id family 与 validation report download；完成标准：只生成 `/api/v1/*`，使用安全 path/query 编码，不接受 caller 提供 base URL/origin/file/data URL。
- [x] 2.3 扩展 transport DTO 与运行时 projection：新增字段全部 additive/可选，旧 JSON shape 保持兼容；完成标准：所有响应继续经统一 envelope、Redactor 与 request ID，零 handler 自定义第二 envelope。
- [x] 2.4 在 `test/contracts/webapi/v1/` 建立 manifest 与 success/unavailable/error fixtures，fixtures 由真实 DTO projection 生成或比较；完成标准：不含 token/cookie/宿主路径，运行时二进制与 Console dist 不 embed testdata。
- [x] 2.5 为 codec、link builder、DTO projection 与 fixture manifest 添加纯单元/契约测试；完成标准：deterministic、零网络、零 Cognition、并发安全且 fuzz/恶意输入不 panic。

## 3. Skill Registry evidence 原子读模型

- [x] 3.1 在 Gate 1.2 满足后由主 agent 独占修改 `internal/registry/registry.go`：新增 `ShadowReplayEvidenceSummary`、版本只读字段/方法，保持现有 `TransitionStatus` 领域语义和调用兼容；完成标准：SQLite/Postgres/fake 均可实现，调用方不感知数据库。
- [x] 3.2 实现 SQLite 版本化 migration 与 scan/write：旧 `skill_version` 行 evidence 为 null，新列只用 portable 类型；完成标准：空库、旧 v1 库、重复 migrate 均通过且不改写旧状态。
- [x] 3.3 实现 Postgres 等价 migration 与 scan/write，严格对齐 SQLite schema/NULL/时间语义；完成标准：不使用只在单一后端可表达的 evidence 结构，PG contract test 通过。
- [x] 3.4 修改两个 backend 的 `TransitionStatus`：仅成功 `trialing -> published` 时在同一事务写 status 与 evidence，持久 summary 为稳定安全码；完成标准：evidence 写失败整体回滚，失败/缺失 evidence 不落“通过”记录。
- [x] 3.5 扩展 Registry GetVersion/ListVersions 的 evidence 读取与 adapter projection；完成标准：published old row 返回 absent，不按 status 合成，deprecated 保留原 evidence。
- [x] 3.6 增加 Registry 双后端契约：合法发布、无/失败 evidence、非法跳级、事务注入失败、旧行 null、deprecated 保留、I-5 扫描；完成标准：SQLite 与 Postgres 使用同一行为向量。

## 4. Scheduler 与 System 契约闭环

- [x] 4.1 实现 `GET /api/v1/schedules/{id}`，复用 `scheduleView` 与 SchedulerFacade，返回单资源 ETag；完成标准：不存在/非法 ID 在 port 写调用前返回稳定错误，集合 ETag 语义不变。
- [x] 4.2 把 Schedule GET/PATCH 的 canonical projection/ETag 收敛为单一 helper；完成标准：detail ETag 可直接用于未变化 PATCH，集合 ETag或 stale ETag 返回 `412` 且 `SetEnabled` 调用数为 0。
- [x] 4.3 扩展 `SystemSnapshot` 与 composition root 输入：`api_version=v1`、management API readiness、`cognition.configured`；完成标准：只注入安全标量，不把 `config.Config`/Cognition settings/LLM key 交给 webapi。
- [x] 4.4 增加 System contract/security tests：API major、readiness、Cognition configured/unconfigured、MCP disabled、partial capability unavailable；完成标准：不从页面连通推断健康，响应无配置原文、endpoint、模型或密钥。

## 5. Run/Overview 管理摘要与安全投影

- [x] 5.1 主 agent 冻结并实现 bounded Run management summary port/store adapter：沿用现有 filter/cursor/limit，返回 heal token、pending approval 与 exception 摘要；完成标准：禁止 handler per-row N+1、无 SQL offset、排序/游标不漂移。
- [x] 5.2 扩展 Run list DTO 投影并保持旧字段：`run_token_cost`、`heal_token_cost`、pending approval、exception indicators；完成标准：标志只来自 Run/HEAL_EVENT/ESCALATION 真理源，不复制状态。
- [x] 5.3 扩展 Run Detail `input_summary`/`identity_alias`，统一递归 Redactor 后再序列化；完成标准：保留普通参数和 Vault placeholder/遮罩，拒绝 identity seed、cookie、Authorization、代理凭据与明文 token。
- [x] 5.4 扩展 Overview section：终态分布、replay/heal token 分账、待审批、近期 Run、组件健康；完成标准：服务端聚合且 I-4 分账不混淆，缺真实 trend query 时 `trend` 明确 unavailable。
- [x] 5.5 增加 Run/Overview handler、SQLite adapter、pagination/performance 与安全否定 tests；完成标准：page size 上限内有界，后台数据变化不导致 cursor 重复/遗漏，嵌套明文注入全部被遮罩。

## 6. Artifact descriptor、inline preview 与 canonical links

- [x] 6.1 实现 artifact descriptor projection，把已批准 Run/Trace ref 转为 `name/content_type/previewable/preview_url/download_url`；完成标准：客户端无需解析 ref，descriptor 不含数据根、绝对路径或任意 origin。
- [x] 6.2 扩展现有 artifact handler 的 `disposition=inline|attachment`：默认 attachment 保持兼容，inline 只允许实际验证为 PNG；完成标准：SVG/HTML/JSON/CSV/XLSX/未知或 MIME mismatch 永不 inline。
- [x] 6.3 复用 `ArtifactReader` 与 `ServeDownload` 的 ownership、path containment、symlink/TOCTOU、size/hash/ETag 二次验证；完成标准：不新增通用 file server，不接受客户端 artifact ref 或 host path。
- [x] 6.4 增加 descriptor、preview/download、304、private cache、nosniff、CSP、HEAD/GET、cleanup race 与 traversal/double-encoding 测试；完成标准：合法 PNG 可安全预览，其它类型安全下载或结构化拒绝。

## 7. Skill canonical by-id routes 与 evidence Review

- [x] 7.1 在主 agent 冻结 route/DTO 后实现 `/skills/by-id/{skill_id}` detail/versions/version/diff/transition family；完成标准：全部 decode 后只调用既有 SkillReader/Commander，旧单-segment routes 保持兼容。
- [x] 7.2 在 skills list/detail/version DTO 增加 `skill_id`、canonical links 与 evidence summary；完成标准：`skill_ref` 仍原样显示为领域主键，links 由 server builder 生成，evidence 只读 Registry persisted summary。
- [x] 7.3 确保 transition by-id route 继续执行 same-origin/CSRF/If-Match/Registry gate；完成标准：客户端不提供/提供失败 evidence、stale ETag、非法 ID 均不改变版本状态，不允许 HTTP 层合成凭据。
- [x] 7.4 增加包含 `/`、空格拒绝边界、Unicode、长 ref、非法 checksum、route ambiguity、evidence absent/present/deprecated 的 handler/adapter contract tests。

## 8. Batch validation-report artifact 生命周期

- [x] 8.1 实现 validation-report store 接口和 data-root filesystem adapter：随机 ID、0600 temp、hash/size 验证、fsync + atomic rename、context cancel cleanup；完成标准：无 listing、无客户端文件名路径、无任意 ref open。
- [x] 8.2 实现 TTL、单文件/总容量与每次 cleanup 数量上限；启动/Put/Get 触发有界清理，无后台 goroutine；完成标准：超限/磁盘失败不残留 temp、不覆盖现有 report、不影响其它 API family。
- [x] 8.3 修改 batch adapter/handler：校验失败报告成功持久化后返回 `report_id/download_url`，逐行 errors 保持现有 shape；完成标准：JSON 不含 report bytes、上传路径或原始文件名，store unavailable 时结构化标记 report unavailable。
- [x] 8.4 实现 `GET /api/v1/batch-validation-reports/{report_id}` attachment 下载，复用 MIME/ETag/nosniff/private cache/loopback security；完成标准：刷新与进程重启后 TTL 内可读，过期/篡改/traversal 返回专用稳定错误。
- [x] 8.5 增加 CSV/XLSX report roundtrip、Redactor、restart、TTL/capacity/atomicity、concurrency、malicious ID 与 no-host-path tests；完成标准：下载内容与结构化逐行错误一致且无明文。

## 9. Composition、Gate 交付与文档

- [x] 9.1 主 agent 顺序更新 `cmd/praxisd/web.go` composition：注入 management summary、System 安全标量、Registry evidence reader、artifact/report root；完成标准：不改 daemon mount/MCP listener、不注入完整 Config/Vault resolver、不新建 goroutine。
- [x] 9.2 更新 `web-management-api` 文档与 endpoint/DTO/error/capability 矩阵，说明 old routes、canonical by-id routes、report TTL、preview allowlist 与 ETag scopes；完成标准：示例无机密/宿主路径且与 fixtures 一致。
- [x] 9.3 更新 `web-management-console/api-contract-matrix.md`：逐 blocker 附测试证据从 BLOCKED 改 PASS 或保持 unavailable；完成标准：未验证项不得解锁，Embed gate 不受本 change 影响。
- [x] 9.4 在本 change 全部门禁通过后，记录 Console handoff：Contract gate PASS，Read/Mutation 按 endpoint PASS；只更新依赖状态说明，不实现前端、不勾选 Console 页面任务。
- [x] 9.5 更新必要 blueprint/roadmap 交叉引用，明确 Human Console→Web Management API 与 Agent→MCP 边界不变；完成标准：不把 Console、MCP 与 service-mode listener 混为一体。

## 10. Parallelization Plan

- [x] 10.1 Wave 1 由主 agent 顺序完成 1.1–1.7、2.1–2.4 的共享契约、Registry interface/migration 决策、route/DTO/error/fixture 冻结；这些文件和架构决策禁止 sub-agent 并发修改。
- [x] 10.2 Wave 2 在 Gate 1.2 满足后并发 **sub-agent A（Registry SQLite）**：上下文为 proposal/design/skill-registry delta、主 agent 冻结的 `registry.go`；只允许编辑 `internal/registry/migrate.go`、`store.go` 与 SQLite tests，输出 3.2/3.4 SQLite 半边；禁止改 interface、PG、webapi、tasks checkbox。
- [x] 10.3 Wave 2 并发 **sub-agent B（Registry Postgres）**：上下文同 A 加 service-mode PG baseline；只允许编辑 `internal/registry/pg.go` 与 PG tests，输出 3.3/3.4 PG 半边；禁止改 interface、SQLite migration、webapi、tasks checkbox。
- [x] 10.4 Wave 2 并发 **sub-agent C（HTTP read contracts）**：只允许编辑 `internal/webapi/handler/scheduler*`、`system*`、`runs_read*`、`overview*` 及同目录 tests，输出第 4、5 节 handler 半边；禁止改 shared DTO/ports/store/composition。
- [x] 10.5 Wave 3 按可用 slot 并发 **sub-agent D（artifact）** 与 **E（batch report）**：D 仅编辑 `internal/webapi/artifact/**`、`handler/download*`/tests；E 仅编辑新 report-store 目录、`adapters/batch*`、对应 report handler/tests；共享 download helper 变更先提建议，由主 agent 顺序合并。
- [x] 10.6 Wave 3 并发 **sub-agent F（skill by-id）**：只编辑 skills handler/adapter 与对应 tests，消费主 agent 已冻结 codec/links/DTO/Registry interface；禁止修改 Registry、router shared registration、CSRF/ETag helper。
- [x] 10.7 验证 sub-agent 可只读并发运行 Registry 双后端、webapi contract/security、artifact/report 与 performance evidence；不得修改源码、fixtures、checkbox 或生成未审阅 golden。
- [x] 10.8 主 agent 负责每波 merge：审查文件边界、DTO/ports/links/ETag/error 不漂移，统一 router registration、composition、fixtures、docs 与 checkbox；任何共享文件冲突立即停止并顺序解决，sub-agent 不相互覆盖。

## 11. Architecture Verification

- [x] 11.1 运行 webapi contract suite：全部新增 endpoint/fields/links、统一 envelope/request ID、ETag/304/If-Match/412、CSRF、unavailable、malformed DTO 与 fixture 零漂移。
- [x] 11.2 运行 Registry SQLite/Postgres 同一 contract vectors、migration smoke 与 transaction fault injection；确认旧库升级/重复 migrate/旧 published null evidence/新发布原子 evidence/rollback 全通过。
- [x] 11.3 运行安全否定矩阵：嵌套 secrets、identity seed、恶意 skill_id/report_id/ref、双编码 traversal、symlink/TOCTOU、MIME mismatch、HTML/SVG inline、Host/Origin/CSRF、底层敏感错误全部在越界前拒绝且零泄漏。
- [x] 11.4 运行 I-4/I-5/I-6 invariants：新增包零 Cognition/Agent/LLM import/call；查询/codec/report/ETag token 增量为 0；无 Agent/MCP/LLM 时全部确定性管理端点可用；所有出口扫描无明文。
- [x] 11.5 运行 bounded/performance 验证：Run list 无 handler N+1，cursor 稳定；report Put/Get/cleanup 在 size/count 上限内；artifact descriptor 不预读文件；并发请求无 race/无无界内存。
- [x] 11.6 运行 persistence/restart integration：Run inputs/summary、Registry evidence、validation report、Schedule/System/skill by-id 在适用范围重启后可读；过期 report 正确清理，旧数据保持兼容。
- [x] 11.7 运行 route/mux boundary：新增 `/api/v1` routes 不吞 `/healthz`、`/statusz`、未来 `/console/*`；MCP 独立 loopback/UDS listener与禁用语义不变；没有 `Engine.Run`/新 listener。
- [x] 11.8 运行回滚演练：注销新增 routes/fields、禁用 report store、旧代码忽略 nullable evidence columns 后既有 API/replay/batch/MCP/health/status 全绿，零破坏性数据迁移。
- [x] 11.9 运行常规门禁：`go test ./...`、`go build ./...`、相关 integration tags、`openspec validate --all --strict`、`git diff --check`；若活动 `service-mode-multinode` 仍有独立失败，必须分离归因且不得把本 change 标记完成。
