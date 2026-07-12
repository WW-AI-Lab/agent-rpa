## 1. 共享契约与窄 Ports（主 agent 顺序 gate）

- [x] 1.1 主 agent 建立 `internal/webapi/` 包骨架与统一响应契约：定义 `{data,error,meta}`、稳定错误码、`request_id`、capability availability、时间/标识符序列化规则；上下文输入：proposal、design D2/D10、spec「版本化路由与统一响应信封」；完成标准：纯 Go 类型可编译，未知错误不会暴露 SQL/堆栈/路径。
- [x] 1.2 主 agent 冻结消费方定义的窄 ports：RunReader/RunCommander、TraceReader/MetricsReader、ApprovalReader、SkillReader/SkillCommander、BatchFacade、PolicyReaderWriter、SchedulerFacade、SystemReader、Redactor、ArtifactReader；禁止暴露 `*sql.DB`、Gin 类型、驱动/Cognition 类型；完成标准：现有真实能力或小 adapter 可满足各接口，fake 可独立构造。
- [x] 1.3 主 agent 冻结 endpoint/DTO 矩阵：为 `/overview`、`/system`、runs、approvals、skills、batches、policies、schedules 定义 request/response DTO、字段校验、领域映射、HTTP 状态与稳定错误码；写请求不得直接承载 Vault 明文；完成标准：与 spec 每个 requirement/scenario 一一对应，无未归属写操作。
- [x] 1.4 主 agent 实现并冻结 cursor/ETag 公共契约：cursor 含稳定排序键与筛选指纹、默认 `limit=50`/最大 `200`、非法/筛选不匹配返回 `INVALID_CURSOR`；ETag 基于脱敏规范化表示，支持 `If-None-Match`，覆盖型写操作支持 `If-Match`/`412`；完成标准：相同时刻记录以唯一 ID tie-break，无 SQL offset/路径/机密进入公开值。
- [x] 1.5 主 agent 定义严格 JSON、查询参数和标识符验证 helper：拒绝未知字段、类型不匹配、重复敏感字段、尾随内容、非法枚举/时间范围/limit；完成标准：验证发生在任何 port 调用前，错误包含安全字段路径但不复述明文值。

## 2. Gin Router、响应层与安全中间件（依赖第 1 节）

- [x] 2.1 引入并锁定兼容安全版本的 `github.com/gin-gonic/gin`，记录 license；用 `gin.New()` 构建仅含 `/api/v1` 的 router/group，禁止 `gin.Default()`、`Engine.Run` 与任何 listener；完成标准：router 作为 `http.Handler` 可由 `httptest` 调用，除 `internal/webapi/**` 外无 Gin import。
- [x] 2.2 实现 request-id、统一信封、领域错误映射、自定义 recovery 与 `slog` access log middleware；日志只含 method、route template、status、duration、request_id，不含 body、完整 query/header；完成标准：panic/未知错误返回通用信封且无内部细节。
- [x] 2.3 实现 loopback/Host/Origin 安全门：每个 `/api/v1` 请求校验 RemoteAddr 为 loopback、Host 属当前 daemon authority；禁 CORS、不回显任意 Origin；完成标准：远程来源或 Host/Origin 不匹配在 handler/port 前返回 `403`。
- [x] 2.4 实现 CSRF 管理会话：高熵短生命周期进程内 token，same-origin bootstrap/凭据交付，写请求校验 Origin + CSRF；cookie 使用时设置 `HttpOnly`、`SameSite=Strict` 与适用的 `Secure`；完成标准：缺失、过期、跨源 token 不触发任何领域写调用。
- [x] 2.5 实现 body/content-type/上传限制与安全响应头：JSON 使用 `http.MaxBytesReader` 与 strict decoder；multipart 限单文件大小、文件数、格式、处理超时并清理临时文件；统一 CSP、frame 限制、`Referrer-Policy`、`X-Content-Type-Options: nosniff`；完成标准：超限返回 `413`/稳定错误且零临时文件泄漏。
- [x] 2.6 实现全出口脱敏 middleware/helper：JSON、错误 details、下载元数据、日志均经注入的 `Redactor`；完成标准：handler 不直接调用 Secret Broker/Vault 解引用，已登记机密只以 `%vault:...%`/遮罩出现。

## 3. 查询 Handlers（依赖第 1–2 节，可按 family 并发）

- [x] 3.1 实现 `GET /api/v1/overview` 与 `GET /api/v1/system`：读取真实 metrics/run/escalation/daemon 状态，返回数据源与 batch/ListSkills availability；可选源缺失标记 `unavailable` 而非假零值；完成标准：支持时间窗、ETag/304，响应不含配置原文、DSN、环境变量、绝对路径。
- [x] 3.2 实现 Run 列表/详情：`GET /runs` 支持 status/mode/skill_ref/time 筛选与 cursor；`GET /runs/{run_id}` 聚合 Run、迁移、检查点摘要、HEAL_EVENT/ESCALATION；完成标准：只经 RunReader，有界查询，不解引用 identity/inputs。
- [x] 3.3 实现 `GET /runs/{run_id}/trace` 与 `/network`：保持步骤/事件顺序，只返回既有安全字段；完成标准：Authorization/header/body/完整 token URL 不进入响应，空数据与未装配数据语义可区分。
- [x] 3.4 实现审批与技能只读端点：`GET /approvals` 稳定分页待处理 ESCALATION；skills 清单/详情/版本/diff/IO/trust 查询只经 SkillReader；完成标准：skills gate 未满足时返回 `CAPABILITY_UNAVAILABLE`，不得 SQL/文件扫描兜底。
- [x] 3.5 实现 batch、policy、scheduler 查询端点：batch 列表/详情只经 BatchFacade；policy 返回显式策略或带 `source: default` 的保守默认视图且读取不隐式持久化；scheduler 只列出现有 trigger；完成标准：无平行状态存储，batch gate 未满足时诚实降级。

## 4. 命令 Handlers（依赖第 1–2 节及对应领域 gate）

- [x] 4.1 实现 `POST /api/v1/runs`：严格 DTO 映射到 `RunManager.Submit` port，呈现实际 run_id/status/Rejected/升级结果；完成标准：不 import/call interpreter、driver、session-pool，不在 HTTP 层重试或改 RUN 表。
- [x] 4.2 实现 `POST /runs/{run_id}/decision`：approve/reject 分别委托 RunManager，重复/已处置/非待批返回稳定 `409` 与当前状态；完成标准：不直接更新 ESCALATION，CSRF/Origin 门禁在调用前生效。
- [x] 4.3 实现技能版本迁移命令：只调用 `Registry.TransitionStatus`，`trialing -> published` 必须透传真实 `ShadowReplayEvidence`，支持 `If-Match`；完成标准：无证据、失败证据、跳级、deprecated 复活均被门禁拒绝，HTTP 层不合成凭据。
- [x] 4.4 实现 batch template/upload/start/export/retry facade：流式受限上传到受控随机临时名，只把受控引用交 BatchFacade，透传逐行校验/账目/导出引用并确保清理；完成标准：HTTP 层不解析 XLSX、不写 BATCH_ROW、不直接 Enqueue，gate 未满足不伪成功。
- [x] 4.5 实现 `PUT /policies/{domain}`、`PATCH /schedules/{id}` 与 `POST /schedules/{id}/fire`：Policy DTO 经领域校验与 Upsert，Scheduler 仅 SetEnabled/Fire 且继续经 RunManager/Policy；完成标准：不开放 trigger CRUD/cron 编辑，非法 policy 原值不变。

## 5. Artifact Resolver 与下载边界（依赖第 1–3 节）

- [x] 5.1 实现 `ArtifactReader` 文件系统 adapter：仅解析数据面返回且归属于请求 Run 的 `artifact://run_<id>/...`；规范化路径并拒绝 `..`、绝对路径、未知扩展、跨 Run、symlink 逃逸；完成标准：错误只含引用与稳定码，不含宿主路径。
- [x] 5.2 实现 artifact/batch 下载 handler：流式响应、allowlist MIME、安全 `Content-Disposition`、`nosniff`、私有缓存与内容 ETag；下载前后二次校验受控引用；完成标准：不提供目录枚举、通用文件服务器或客户端文件名到路径映射。

## 6. 持久化与 Observability 生产接线（共享装配，主 agent 顺序）

- [x] 6.1 主 agent 把生产治理 DSN 从 `:memory:` 切换为统一数据根下 `praxis.db`：默认 `~/.praxis`、支持 `PRAXIS_DATA_DIR` 覆盖，测试显式保留 `:memory:`；复用 registry/runmodel/vault/policy/observability 现有迁移与连接所有权；完成标准：目录权限保守、迁移失败快速失败、不新增 ORM/数据库。
- [x] 6.2 主 agent 接 Run 终态 observability listener：写 `MetricFromRun`、执行 `GateCheck`、更新 trust score；写失败按既有告警降级、不改变 Run 终态；完成标准：真实 Run 完成后 Overview 指标可查且计量不重复。
- [x] 6.3 主 agent 在 replay/执行 adapter 接 Trace 与网络摘要 sink：解释器 journal 转 `StepTrace` 后 `SaveTrace`，网络只以裁剪后的 `NetworkEvent` 调 `RecordNetwork`；完成标准：真实查询不再永久空，任何自由文本先过 Redactor，header/body 不落库。
- [x] 6.4 主 agent 增加数据源 readiness/capability 状态：必需 store 打开/迁移失败中止 daemon，可选 batch/ListSkills 未装配则 system 标 unavailable；完成标准：不存在“空 fake 启动成功并报告 0 数据”的路径。

## 7. 依赖 Gates 与真实 Adapters（依赖上游 change）

- [x] 7.1 （gate: `mcp-agent-interface` 的 skill-registry ListSkills 增量）实现 SkillReader 枚举 adapter 与稳定 site/status/trust 筛选；完成标准：不修改/复制 registry 枚举语义，不直查 SQLite；gate 前保持 unavailable adapter。
- [x] 7.2 （gate: `batch-parameter-template`）实现 BatchFacade 真实 adapter，覆盖模板、导入、启动、行进度、导出、失败重试引用；完成标准：HTTP schema 在 gate 前后不变，批量 replay/heal token 分账原样呈现。
- [x] 7.3 主 agent 复核两个 gate 的接口形状与错误映射；若上游接口偏差，回对应 change 协调而不在 webapi 内自建兼容业务逻辑；完成标准：依赖清单和 capability discovery 与真实装配一致。

## 8. Daemon Mount 与 Composition Root（最终装配，主 agent 顺序）

- [x] 8.1 主 agent 为 `internal/daemon.Server` 增加可选 `http.Handler` mount option，在既有 `ServeMux` 挂 `/api/v1/`；保持 `/healthz`、`/statusz`、单 listener、启动/优雅关闭语义不变；完成标准：daemon 不 import Gin/webapi/domain，旧构造调用仍兼容。
- [x] 8.2 主 agent 新建 `cmd/praxisd/web.go` composition root：注入全部真实 ports、Redactor、ArtifactReader、authority/dataRoot 与 capability gate；禁止 `Engine.Run`/第二 listener/无主 goroutine；完成标准：MCP 禁用时 API 照常，Web adapter 禁用时 replay/batch 照常。
- [x] 8.3 主 agent 完成生产 router mount 与启动顺序：数据源/迁移/组件 ready 后才暴露管理 API；停止时由 daemon 唯一 `http.Server.Shutdown` 等待在途请求；完成标准：进程仅一个管理 listener，`/api/v1/system` 与 `/statusz` 组件状态一致。

## 9. Parallelization Plan

- [x] 9.1 主 agent 必须顺序完成并冻结 1.1–1.5（ports/DTO/cursor/ETag）、2.1 的 router 接缝、6.1 的数据根决策与第 8 节 composition root；这些是共享接口/同文件装配，禁止 sub-agent 并发修改。
- [x] 9.2 gate 冻结后派发 **sub-agent A：Gin transport/security**，上下文：proposal、design D1/D7/D10、spec「loopback…」「严格输入…」「daemon 同源 mount」及 `internal/daemon/server.go`；允许编辑：`internal/webapi/router*`、`middleware/**`、`encoding*` 及对应测试，禁止改 ports/DTO/daemon/main/go.mod；输出：2.2–2.6 实现与 httptest 安全矩阵。
- [x] 9.3 并发派发 **sub-agent B：Run/observability query slice**，上下文：spec Overview/System、Run、Trace requirements，`internal/runmodel/**`、`internal/observability/**`；允许编辑：`internal/webapi/handler/overview*`、`system*`、`runs_read*`、`trace*` 及 fake-port 测试；输出：3.1–3.3，禁止改真实 stores/共享 DTO。
- [x] 9.4 并发派发 **sub-agent C：governance command slice**，上下文：spec Run 创建/审批/技能迁移/Policy/Scheduler，`internal/orchestrator/**`、`internal/registry/**`、`internal/policy/**`；允许编辑：`internal/webapi/handler/runs_write*`、`approvals*`、`skill_transition*`、`policy*`、`scheduler*` 及测试；输出：4.1–4.3、4.5，禁止改领域状态机/ports/router。
- [x] 9.5 并发派发 **sub-agent D：artifact/download slice**，上下文：design D8、spec Trace/artifact 与 batch 上传限制、`internal/observability/artifactgc.go`；允许编辑：`internal/webapi/artifact/**`、`handler/download*` 及测试；输出：第 5 节与路径逃逸否定矩阵，禁止改数据根/daemon/observability 生产器。
- [x] 9.6 gate 满足后派发 **sub-agent E：optional capability adapters**，上下文：spec skills/batch，`mcp-agent-interface` 的 skill-registry delta、`batch-parameter-template` proposal/design/spec 与其真实 Go 接口；允许编辑：`internal/webapi/adapters/registry*`、`batch*`、对应 handlers/tests；输出：3.4–3.5 中 skills/batch 部分、4.4、7.1–7.2，gate 未满足只提交 capability-unavailable adapter，不复制业务逻辑。
- [x] 9.7 主 agent merge 职责：逐批审核 ports/DTO 不漂移、解决 router 注册与错误码冲突、独占修改 `go.mod`、`internal/daemon/server.go`、`cmd/praxisd/**` 和 observability 生产接线；合并顺序 A→B/C/D→E→第 6/8 节，统一运行 build/test/static checks，任何共享契约变更先回主 agent 决策再继续。

## 10. Architecture Verification

- [x] 10.1 Contract/httptest：对全部 endpoint family 跑统一信封、request-id、稳定错误码、筛选/cursor/limit、ETag/304、If-Match/412 与 capability-unavailable 契约；可由 sub-agent A/B/C 并发起草，主 agent统一用例表。
- [x] 10.2 安全否定矩阵：远程 RemoteAddr、恶意 Host、跨 Origin、缺失/错误/过期 CSRF、CORS preflight、未知/重复/尾随 JSON、超大 body/multipart、恶意文件名、panic/底层敏感错误均在领域调用前拒绝且不泄漏；断言临时文件清零与安全头齐全。
- [x] 10.3 I-4：静态检查 `internal/webapi/**` 零 `internal/cognition`/Agent adapter/LLM SDK import；Overview/Trace/diff/Policy 操作运行后 LLM/Cognition 调用计数为 0；replay/heal token 只读取既有分账且正常 replay 为 0。
- [x] 10.4 I-5：静态检查 webapi 零 Secret Broker/Vault resolve 调用；用 password/Bearer/DSN/绝对路径/cookie/页面回显注入 Run、错误、Trace、日志和下载，扫描所有出口仅见占位/遮罩；明文入口拒绝且日志不复述值。
- [x] 10.5 I-6：在 MCP disabled、无 cognition adapter、无 LLM key 环境完成 system/overview、历史 Run/Trace、审批、技能 Review、Policy/Scheduler 与不需认知的 replay/batch；需认知自愈时呈现既有 ESCALATION，不阻塞/崩溃。
- [x] 10.6 Gin/import boundary：静态检查仅 `internal/webapi/**` 可 import Gin，domain/store/orchestrator/daemon 不得 import Gin/webapi；扫描禁止 `Engine.Run`/`ListenAndServe`/第二 listener，`internal/webapi` 禁 SQL 与驱动库。
- [x] 10.7 持久化重启集成：写 Run、HEAL_EVENT、ESCALATION、技能、Policy、Trace/网络摘要与可用批次数据，正常重启后经正式 Store/API 关联查回；迁移幂等，数据源打开/迁移失败不得返回假空看板。
- [x] 10.8 Artifact traversal：覆盖 `..`、绝对路径、URL 编码双重逃逸、symlink、跨 Run、未知扩展/MIME、被清理引用；断言零越界读取、错误无宿主路径、合法 artifact 流式返回与 ETag 正确。
- [x] 10.9 Gate 契约：ListSkills gate 前后 endpoint schema 不变且无 SQL fallback；batch gate 前为稳定 unavailable、后严格委托模板/导入/队列/导出，HTTP 层无 XLSX/BATCH_ROW/Enqueue 实现；可由 sub-agent E 执行。
- [x] 10.10 e2e：同一 daemon listener 完成 system→创建 Run→列表/详情/trace→触发 pending escalation→approve/reject→技能 Review/合法迁移→Policy 更新→Scheduler fire→可用时 batch 上传/执行/导出；复核 `/healthz`/`/statusz` 不回归、MCP 禁用不影响 API。
- [x] 10.11 回滚验证：设置 `adapters.web.enabled=false` 或移除 mount 后 daemon build/test 全绿、现有 replay/batch/MCP 与 `/healthz`/`/statusz` 不变；保留 SQLite 文件和新迁移表可被旧路径安全忽略；应急显式内存 DSN 仅告警使用且不删除持久数据。
