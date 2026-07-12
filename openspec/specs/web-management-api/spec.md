# web-management-api Specification

## Purpose
TBD - created by archiving change web-management-api. Update Purpose after archive.
## Requirements
### Requirement: 版本化路由与统一响应信封

`web-management-api` SHALL 把本地管理 HTTP 契约统一暴露在 `/api/v1/*` 命名空间，并 MUST 对 JSON 响应使用稳定信封。成功响应 MUST 形如 `{ "data": <payload>, "error": null, "meta": { "request_id": "..." } }`；失败响应 MUST 形如 `{ "data": null, "error": { "code": "...", "message": "...", "details": <optional> }, "meta": { "request_id": "..." } }`。`request_id` MUST 对每个请求非空、在响应头与信封中一致，并进入脱敏后的结构化日志。领域哨兵错误与状态冲突 MUST 映射为稳定、可编程的错误码和适当 HTTP 状态，MUST NOT 折叠为仅供人读的自由文本；未预期错误 MUST 返回通用消息，MUST NOT 泄露堆栈、SQL、磁盘路径或配置内容。

#### Scenario: 成功响应使用统一信封

- **WHEN** 客户端请求一个存在的 Run 详情
- **THEN** 服务返回 `2xx`，响应体含非空 `data`、`error: null` 与非空 `meta.request_id`，响应头中的请求 ID 与信封一致

#### Scenario: 领域错误映射为稳定错误码

- **WHEN** 客户端请求一个不存在的 `run_id`
- **THEN** 服务返回 `404` 与稳定错误码 `RUN_NOT_FOUND`，响应不含 SQL、堆栈、磁盘路径或其它内部实现细节

### Requirement: 筛选、游标分页与条件读取

所有可能增长的集合端点 SHALL 支持服务端筛选与确定性游标分页。集合端点 MUST 接受 `limit`，使用保守默认值并强制最大值；MUST 返回 `meta.next_cursor`（无下一页时为空）；游标 MUST 是不透明值，客户端不得依赖其内部结构。相同筛选条件下的排序 MUST 具有稳定的唯一 tie-breaker，翻页 MUST NOT 因相同时刻记录而重复或遗漏。非法、过期或与当前筛选条件不匹配的游标 MUST 返回结构化 `INVALID_CURSOR`，MUST NOT 静默从第一页重放。

确定性 GET 端点 SHALL 基于已脱敏的响应表示生成 `ETag`，并 MUST 在 `If-None-Match` 命中时返回 `304` 且不发送响应体。`ETag` MUST NOT 编码机密、数据库主键之外的内部路径或进程内地址。集合筛选、游标和 `ETag` 计算 MUST 是本地确定性计算，不得发起任何 Cognition 调用。

#### Scenario: Run 列表稳定翻页

- **WHEN** 客户端以相同 Run 筛选条件连续请求第一页和 `next_cursor` 指向的第二页，且多条 Run 的创建时刻相同
- **THEN** 两页以稳定唯一 tie-breaker 排序，不重复、不遗漏，第二页响应继续给出下一游标或明确为空

#### Scenario: ETag 命中返回 304

- **WHEN** 客户端以先前响应的 `ETag` 作为 `If-None-Match` 再次读取未变化的 Overview
- **THEN** 服务返回 `304`、不发送 JSON body，且没有重新执行任何领域写操作

### Requirement: Overview 与 System 管理视图

`web-management-api` SHALL 提供 Overview 与 System 查询。Overview MUST 至少呈现给定时间窗口内的 Run 总数、按终态聚合的数量、成功率、自愈率、回放 Token 异常数量、待处理 ESCALATION 数量以及近期 Run 摘要；这些指标 MUST 消费 `observability` / `run-model` 的真实数据面，MUST NOT 在 HTTP 层建立第二套指标真理源。System 视图 MUST 呈现 daemon 版本、启动时刻、运行时长、组件状态、管理 API 就绪状态和数据面可用性，并 MUST 复用既有 daemon 状态语义而不是伪造组件健康。

Overview 与 System 响应 MUST 只包含运维所需的非机密信息。配置原文、环境变量、Vault 内容、数据库 DSN、宿主绝对路径、代理凭据和 Agent 密钥 MUST NOT 被返回。某个可选数据源未装配时，API MUST 在响应中标出该 section 为 `unavailable` 并附稳定原因码，MUST NOT 用零值伪装成真实的“没有数据”。

#### Scenario: Overview 返回真实聚合指标

- **WHEN** 时间窗口内有 8 个成功 Run、2 个失败 Run，其中 2 个发生自愈且 1 个存在待处理 ESCALATION
- **THEN** Overview 返回与 Run/observability 数据面一致的总数、成功率、自愈率和待处理数量，不另写任何汇总记录

#### Scenario: 未装配指标源显式降级

- **WHEN** daemon 已启动但 observability 指标存储未装配
- **THEN** System 仍可读取，Overview 的相应 section 标记 `unavailable` 并返回稳定原因码，而不是返回一组看似有效的零指标

### Requirement: Run 创建、列表、详情与状态时间线

`web-management-api` SHALL 提供面向人类手动触发与 Review 的 Run API。创建 Run MUST 把经过严格校验的请求映射为 `orchestrator.RunManager.Submit` 输入，并 MUST 由 Run Manager 完成准入、会话申请、执行和状态迁移；HTTP adapter MUST NOT 直接调用解释器、驱动、session-pool 或修改 RUN 表。创建响应 MUST 返回领域生成的 `run_id`、当前状态和结构化结果/升级信息。请求被 Policy 拒绝时 MUST 呈现 `Rejected` 及结构化原因，MUST NOT 绕过准入重试。

Run 列表 MUST 至少支持按 `status`、`mode`、`skill_ref` 与创建时间范围筛选；Run 详情 MUST 返回 `run-model` 已定义的字段、迁移时间线、检查点摘要以及 HEAL_EVENT / ESCALATION 引用。输入与身份字段 MUST 保持占位或别名形态，MUST NOT 解引用 Vault。不存在的 Run MUST 返回 `RUN_NOT_FOUND`；状态值或筛选值非法 MUST 在访问存储前返回结构化校验错误。

#### Scenario: 手动创建 Run 经 Run Manager 准入

- **WHEN** 人通过管理 API 提交一个 replay Run，目标域的 Site Policy 禁止该请求
- **THEN** API 只调用 Run Manager，Run 终态为 `Rejected` 且响应包含结构化拒绝原因，HTTP 层不申请会话、不直连解释器也不自行重试

#### Scenario: Run 详情呈现完整时间线

- **WHEN** 某 Run 经 `Queued → Admitted → Running → Healing → Running → Succeeded`
- **THEN** Run 详情按发生顺序返回全部合法迁移及原因，并关联其 HEAL_EVENT，不从 HTTP 层合成不存在的迁移

### Requirement: Trace、网络摘要与受控 artifact 读取

`web-management-api` SHALL 通过 `observability.RunStore` 的读接口提供指定 Run 的动作级 Trace 与网络摘要。Trace MUST 保持步骤顺序，并呈现节点、定位尝试、断言、耗时、状态及受控 artifact 引用；网络摘要 MUST 只呈现既有数据面允许的域、方法、状态码、耗时和时刻，MUST NOT 返回 request/response header、body、完整含查询参数 URL 或 cookies。

Artifact 读取 MUST 只接受由数据面返回且符合冻结 `artifact://run_<id>/...` 契约的引用，并 MUST 经受控 `ArtifactReader` 解析到配置的数据根。实现 MUST 规范化并校验引用归属，拒绝 `..`、绝对路径、符号链接逃逸、非该 Run 引用和未知 MIME；MUST 设置 `X-Content-Type-Options: nosniff` 与安全的 `Content-Type` / `Content-Disposition`。错误响应 MUST 只返回 artifact 引用和稳定错误码，MUST NOT 返回解析后的宿主绝对路径。

#### Scenario: Trace 与网络摘要脱敏回看

- **WHEN** 一个 Run 的页面交互包含凭据回显，网络请求包含 Authorization header 与带 token 的查询参数
- **THEN** Trace 自由文本经脱敏后返回，网络摘要只含域/方法/状态码等允许字段，响应中不存在 header、body、token 查询参数或机密明文

#### Scenario: 路径逃逸被拒绝

- **WHEN** 客户端提交 `artifact://run_r1/../../vault.db` 或引用另一个 Run 的 artifact
- **THEN** API 返回结构化 `INVALID_ARTIFACT_REF` 或 `ARTIFACT_FORBIDDEN`，不读取文件且错误中不出现宿主绝对路径

### Requirement: 待审批可见性与 approve/reject 回环

`web-management-api` SHALL 提供待处理 ESCALATION 列表和决策端点。待处理列表 MUST 消费 `run-model` / `observability` 的 ESCALATION 真理源，并至少返回 `escalation_id`、`run_id`、类型、脱敏原因、产生时刻及当前处置状态。`NeedsHuman` 与 `NeedsApproval` MUST 作为 ESCALATION 类型呈现，MUST NOT 通过新增 HTTP 私有状态模拟。

Approve / reject 决策 MUST 分别委托 `RunManager.Approve` / `RunManager.Reject`，并 MUST 由既有 Run 状态机和 ESCALATION 审计决定恢复或终止结果。HTTP 层 MUST NOT 直接更新 Run 或 ESCALATION 表。对不存在、已处置或不处于待批状态的 Run，API MUST 返回当前状态与稳定冲突错误；重复提交相同决定 MUST NOT 再次执行副作用。所有决策请求 MUST 经过管理面写请求安全检查并记录脱敏审计字段。

#### Scenario: 审批通过恢复 Run

- **WHEN** 人对处于 `NeedsHuman` 且有待处理 ESCALATION 的 Run 提交 approve
- **THEN** API 委托 Run Manager 恢复执行，响应反映实际的新状态，ESCALATION 处置结果由既有数据面落审计，HTTP 层不直接改表

#### Scenario: 已处置审批不会重复执行

- **WHEN** 同一 approve 决定因浏览器重试被重复提交
- **THEN** 第二次请求返回已处置/当前状态的结构化结果或冲突，不再次恢复 Run、不重复执行已完成副作用

### Requirement: 技能清单、版本 Review、diff 与受门禁状态迁移

`web-management-api` SHALL 提供技能清单、技能详情、版本列表、单版本文档的安全 Review 视图、相邻版本结构化 diff、IO schema 与 `trust_score` 查询。技能清单 MUST 复用 `skill-registry` 的正式枚举读接口（由 `mcp-agent-interface` 增量落地），MUST NOT 绕过 Registry 直查 SQLite；版本与 diff MUST 复用 `GetVersion` / `ListVersions` / `GetDiff` 等既有接口。清单筛选与排序 MUST 是确定性的，并 SHALL 支持按 site、版本状态和 trust score 范围筛选。

版本状态迁移端点 MUST 只调用 Registry 的 `TransitionStatus` 门禁，MUST NOT 直接写状态字段。`trialing → published` 请求 MUST 携带真实影子回放通过凭据，API MUST 原样交给 Registry 验证，MUST NOT 合成、默认或伪造凭据；非法跳级、失败凭据和 deprecated 复活 MUST 返回 Registry 对应的结构化错误。Review API MUST 是技能包读/状态管理面，MUST NOT 提供动作图拖拽、节点改写或可视化流程设计器。

#### Scenario: 技能清单经 Registry 枚举

- **WHEN** 客户端请求某 site 的技能清单
- **THEN** API 经 Registry 枚举接口返回技能及其当前版本/信任信息，不执行 SQLite 查询，也不从文件系统扫描技能包

#### Scenario: 无影子回放凭据不能发布

- **WHEN** 人请求把 `trialing` 版本迁移为 `published` 但未提供通过的影子回放凭据
- **THEN** API 委托 Registry 后返回 `EVIDENCE_REQUIRED` 或等价稳定错误，版本状态保持不变，HTTP 层不合成凭据

### Requirement: 参数模板与批量执行 facade

`web-management-api` SHALL 提供参数模板生成、受限文件上传/导入、批次启动、批次与行进度查询、结果导出及失败行重试模板下载的 HTTP facade。所有模板列派生、CSV/XLSX 解析、逐行校验、业务键去重、dry-run、BATCH/BATCH_ROW 簿记、队列调度、断点续跑、结果汇聚和重试语义 MUST 委托 `parameter-template` / `batch-execution` 的正式 Go 接口；HTTP adapter MUST NOT 重复实现或建立第二套批次状态。

上传 MUST 流式处理并施加明确的单文件大小、文件数、允许格式和处理超时上限；临时文件 MUST 位于受控数据根、使用随机服务端文件名并在成功移交或失败后清理，MUST NOT 信任客户端文件名形成路径。导入校验失败 MUST 以结构化逐行明细和受控错误报告引用返回，MUST NOT 折叠为自由文本。结果与重试模板下载 MUST 由 batch 能力提供的受控引用解析，MUST 保持 I-5 脱敏与 I-4 分账语义。

#### Scenario: 上传批次严格委托 batch 能力

- **WHEN** 人上传一个含类型错误、缺必填和重复业务键的 XLSX 并请求启动批次
- **THEN** API 把受控文件引用交给 batch 接口，响应透传逐行校验与 skipped 结果，HTTP 层不自行解析 XLSX、不自建 BATCH_ROW、也不直接向 Work Queue 写入

#### Scenario: 超限上传被拒绝并清理

- **WHEN** 上传内容超过端点配置的大小上限或扩展名/实际格式不在允许集合
- **THEN** API 在进入 batch 领域接口前返回 `413` 或结构化 `UNSUPPORTED_BATCH_FILE`，并清理已写临时内容且不暴露客户端文件名对应的宿主路径

### Requirement: Site Policy 与 Scheduler 治理 facade

`web-management-api` SHALL 提供显式 Site Policy 的列表、按域读取与更新端点。更新 MUST 把 DTO 映射为 `policy.SitePolicy`，调用既有校验与 `policy.Store.Upsert`，MUST NOT 在 HTTP 层放宽负值、未知字段、高风险默认禁止或保守默认策略。未显式配置的域 SHALL 返回标明 `source: default` 的内置保守策略视图；读取默认视图 MUST NOT 隐式持久化该策略。

`web-management-api` SHALL 提供 Scheduler 触发定义列表、启用/停用和手动触发端点。启停 MUST 委托 `Scheduler.SetEnabled`；手动触发 MUST 委托 `Scheduler.Fire`，从而继续经过 Run Manager 与 Policy 准入。v1 MUST NOT 提供 trigger 创建、删除、cron 表达式编辑、事件 Build 函数编辑或 Webhook 密钥管理接口；HTTP 层 MUST NOT 建立平行的 scheduler 存储。

#### Scenario: 非法 Site Policy 更新被领域校验拒绝

- **WHEN** 人提交负速率、负预算或空 domain 的 Site Policy
- **THEN** API 在写入前经既有 policy 校验返回结构化字段错误，原策略不变，HTTP 层不修改默认值以使请求“通过”

#### Scenario: 手动触发仍经过准入

- **WHEN** 人通过管理 API 手动触发一个已启用 Scheduler 定义，但其目标域当前被 Policy 禁止
- **THEN** API 委托 `Scheduler.Fire`，生成的 Run 经 Run Manager 准入并成为 `Rejected`，管理 API 不绕过 Policy 直接执行

### Requirement: 真实持久化数据面与 observability 生产接线

`web-management-api` SHALL 在生产装配中消费 `run-model`、Registry、Policy、Batch 与 `observability.RunStore` 的真实持久化实现和统一数据根，MUST NOT 以测试 fake、进程内临时映射或空实现作为成功启动后的管理数据源。API 自身 MUST NOT 拥有 RUN、HEAL_EVENT、ESCALATION、SKILL、BATCH、SITE_POLICY、Trace 或指标的第二套持久化表；全部读写 MUST 经对应能力的 Go 接口。进程重启后，管理 API MUST 能查询重启前已持久化的 Run、审批、技能、批次和治理数据。

Run 终态指标、动作 Trace、网络摘要以及其 artifact 引用的生产接线 MUST 复用 observability 的记录接口和脱敏闸。接线缺失或数据源打开失败时，daemon MUST 按既有组件启动失败语义快速失败，或把明确可选的 section 标记为 unavailable；MUST NOT 启动一个返回永久空成功结果的“假看板”。本 change MUST 复用既有版本化迁移与数据库引擎，MUST NOT 引入 ORM、新数据库或不可移植的旁路查询。

#### Scenario: 重启后仍可查询历史数据

- **WHEN** 一个 Run、其 HEAL_EVENT、Trace 和 ESCALATION 已持久化，随后 `praxisd` 正常重启
- **THEN** 管理 API 通过正式 Store 接口返回重启前的数据及关联关系，不依赖旧进程内存

#### Scenario: 必需数据源装配失败不返回假空数据

- **WHEN** 配置的数据存储无法打开或迁移失败
- **THEN** daemon 按既有启动失败语义退出，或对明确可选 section 返回 unavailable；管理 API 不以空内存 store 启动并声称“0 条数据”

### Requirement: loopback、same-origin 与写请求防护

`web-management-api` v1 SHALL 是本地单用户管理面。每个请求 MUST 校验连接来源为 loopback，并校验 `Host` 属当前 daemon 的 loopback authority；非 loopback 来源 MUST 被拒绝，即使 daemon 的其它端点被显式配置为远程监听。API MUST NOT 启用 CORS，也 MUST NOT 回显任意 `Origin`。浏览器写请求 MUST 携带与当前 same-origin 管理会话绑定的 `Origin` 和 CSRF 凭据；缺失、跨源或不匹配 MUST 在领域调用前以 `403` 拒绝。

管理会话/CSRF 凭据 MUST 是高熵、短生命周期、进程内的传输安全状态，MUST NOT 成为领域身份或持久化实体。Cookie 若被使用 MUST 至少设置 `HttpOnly`（不需要脚本读取者）、`SameSite=Strict` 与适用时的 `Secure`；CSRF token 响应 MUST 受 same-origin 读取约束。所有响应 SHALL 设置适当的安全头，包括 `X-Content-Type-Options: nosniff`、限制性的 frame policy / CSP 和 `Referrer-Policy`。本地安全门禁 MUST 位于 `/api/v1` Gin route group 的领域 handler 之前。

#### Scenario: 跨源写请求在领域调用前被拒绝

- **WHEN** 非同源网页向 Site Policy 更新端点发起请求，或请求缺少有效 CSRF 凭据
- **THEN** API 返回 `403`，不调用 `policy.Store.Upsert`，不产生任何治理状态变化

#### Scenario: 远程来源不能访问管理 API

- **WHEN** daemon 的监听地址因其它用途允许非 loopback，但远程主机请求 `/api/v1/runs`
- **THEN** 管理 API 按请求来源拒绝访问，不因共享 listener 而自动扩大管理面边界

### Requirement: 严格输入边界、上传限制与统一脱敏输出

`web-management-api` MUST 对 JSON 使用严格解码：未知字段、重复语义字段、类型不匹配和尾随非空内容 MUST 返回结构化 `INVALID_REQUEST`；各端点 MUST 在读取 body 前施加大小上限。查询参数、枚举、时间范围、分页 limit 与标识符 MUST 在调用领域接口前校验。Gin 默认 binding 行为 MUST NOT 成为安全契约的唯一实现；实现 SHALL 使用可拒绝未知字段的解码与显式 DTO 校验。

所有 JSON、文件、header、结构化日志和错误详情出口 MUST 经过统一 Redactor，并 MUST 保证 Vault 明文、cookies、Authorization、API token、代理凭据、数据库 DSN、宿主路径和页面回显机密不出现。API MUST NOT 提供 Vault 明文读取、Secret Broker 解引用、环境变量转储、daemon 原始日志或任意文件读取端点。机密引用只允许以 `%vault:...%` 占位或身份别名出现。

#### Scenario: 未知 JSON 字段被拒绝

- **WHEN** Site Policy 更新 body 含 spec 未定义字段 `allow_all: true`
- **THEN** API 返回 `INVALID_REQUEST` 并指明字段路径，不忽略该字段、不调用领域写接口

#### Scenario: 任意出口不泄露机密

- **WHEN** 底层错误、Run 输入或页面 Trace 中包含密码、Bearer token、DSN 与宿主路径
- **THEN** JSON、下载文件和日志出口均只见占位/遮罩与稳定错误码，不出现任何原始明文

### Requirement: I-4 Token 边界与零认知 HTTP adapter

`web-management-api` 的 HTTP adapter、查询聚合、DTO 映射、分页、ETag、安全中间件和文件传输路径 MUST 零 LLM 调用、零 Cognition Port 调用。`internal/webapi` MUST NOT import `internal/cognition`、任何 Agent adapter 或 LLM SDK。Run / batch 执行若由既有 self-heal 能力产生 heal token，API MUST 只读取和呈现既有计量，并 MUST 把确定性 replay token 与 heal token 分账；HTTP 层不得发起、隐藏、重分类或归零认知用量。未触发自愈的 replay / batch 正常路径 MUST 呈现 replay token 为 0。

#### Scenario: 纯查询和治理操作零认知调用

- **WHEN** 人依次读取 Overview、Run Trace、技能 diff，并更新一条 Site Policy
- **THEN** `internal/webapi` 全路径没有 Cognition/LLM 调用，底座侧 Token 增量为 0

#### Scenario: 自愈费用只做既有分账呈现

- **WHEN** 由管理 API 触发的 replay Run 经既有 self-heal 产生 heal token
- **THEN** Run 结果继续显示 replay token 为 0、heal token 按 HEAL_EVENT 计量展示，HTTP adapter 不自行调用 Agent也不改写账目

### Requirement: I-5 机密隔离与 I-6 无 Agent 可用性

`web-management-api` MUST 遵守 I-5：管理请求中的身份与机密仅以 Vault 引用或别名传递，API 不持有 Secret Broker 解引用调用边；所有领域请求、持久化引用、响应与日志只见 `%vault:...%` 或脱敏形态。涉及疑似明文凭据的业务输入 MUST 在进入 Run / batch 领域接口前被拒绝，且拒绝日志不得复述明文。

`web-management-api` MUST 遵守 I-6：在 `cognition` 配置为空、无 LLM 密钥、无 Agent adapter 且 MCP 被禁用的环境中，Overview/System、Run/Trace 查询、审批、技能 Review/状态门禁、模板与正常批量、Policy 和 Scheduler 管理 MUST 可用。需要认知级自愈而无驱动时，API MUST 呈现既有 human fallback / ESCALATION 结果，MUST NOT 阻塞、崩溃或偷偷引入内置 Agent。

#### Scenario: MCP 与 Agent 全部禁用仍可管理

- **WHEN** `adapters.mcp.enabled=false`、未配置 Cognition adapter 且不存在任何 LLM 密钥
- **THEN** 人仍可经 `/api/v1` 查询历史 Run、审批待处理项、查看技能、更新 Policy 并执行不需认知的 0 Token replay/batch

#### Scenario: 明文凭据在入口被拒绝且不落日志

- **WHEN** Run 或 batch 请求携带疑似明文 password/token 而不是 Vault 引用或身份别名
- **THEN** API 在领域调用前拒绝请求，响应只指明字段路径，结构化日志不包含被拒绝的明文

### Requirement: daemon 同源 mount 与 MCP/Agent tools 边界

`web-management-api` SHALL 使用 Gin 构建 `internal/webapi` 路由，但 Gin Engine MUST 仅作为 `http.Handler` 挂载到现有 `internal/daemon.Server` 拥有的唯一 listener。实现 MUST 使用 `gin.New()` 或等价的无默认中间件构造，并接入项目的 `slog` / Recovery；MUST NOT 调用 `Engine.Run`、另起 goroutine listener、另占端口或替换 daemon 的启动/停止机制。现有 `/healthz`、`/statusz` 的路径、语义、默认 loopback 和生命周期 MUST 保持不变；管理 API 的 namespace MUST 限于 `/api/v1/*`，为后续 Console 保留 `/console/*`。

`web-management-api` MUST 与 `mcp-server` / `agent-tools` 保持所有权边界：管理 API 面向人类治理与 Review，MCP REST 面只承载 Agent 工具语义。`internal/webapi` MUST NOT import `internal/mcpserver`、复用 MCP 会话在场性、注册 MCP tools 或把管理端点伪装成 Agent tool；`internal/mcpserver` 也不得承载 Run 看板查询。两者 MAY 消费相同领域 ports，但 MUST 各自拥有 transport DTO 和错误映射。禁用 MCP MUST NOT 禁用管理 API。

#### Scenario: 单 listener 同源提供管理 API

- **WHEN** `praxisd` 正常启动并启用管理 API
- **THEN** `/healthz`、`/statusz` 与 `/api/v1/system` 由同一 daemon listener 提供，进程中没有 Gin 自有 listener 或第二管理端口

#### Scenario: MCP 禁用不影响管理 API

- **WHEN** `mcp-server` 被显式禁用后启动 daemon
- **THEN** `/api/v1` 仍正常工作，`internal/webapi` 不查询 MCP 会话表、不注册 tools，现有 MCP 禁用语义保持不变
