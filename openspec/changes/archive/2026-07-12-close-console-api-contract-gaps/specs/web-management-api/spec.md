## ADDED Requirements

### Requirement: 浏览器可消费的 Overview 与 Run 摘要

`web-management-api` SHALL 在 Overview 中返回服务端计算的终态分布、成功率、自愈率、replay token 与 heal token 分账、待审批数、近期 Run 和组件健康摘要；Run 列表摘要 SHALL 返回该 Run 的 `run_token_cost`、`heal_token_cost`、待处理审批标志和异常标志。所有值 MUST 来自 `run-model`、`observability`、ESCALATION 与 daemon 状态的正式读接口，MUST NOT 由 HTTP handler 对当前分页记录推导全局事实。

时间序列未由真实数据面提供时，Overview MUST 将趋势 section 标记为 `unavailable`，MUST NOT 合成采样点。replay token 与 heal token MUST 保持 I-4 分账；正常 replay 的 `run_token_cost` 为 0 时不得因 heal token 存在而改写。

#### Scenario: Overview 返回 token 分账与终态分布

- **WHEN** 时间窗口内存在成功、失败与自愈 Run，且 replay token 为 0、heal token 大于 0
- **THEN** Overview 返回真实终态分布，分别返回 replay token 0 与 heal token 实际值，不从近期 Run 页重算全局指标

#### Scenario: 不存在趋势数据时显式 unavailable

- **WHEN** 聚合 store 可返回窗口总计但不能返回时间序列
- **THEN** 总计 section 正常 available，趋势 section 返回 `unavailable` 与稳定原因码，不返回伪造的零值序列

### Requirement: Run 安全 Review 投影

Run Detail SHALL 返回 `input_summary` 与 `identity_alias`，其中 `input_summary` MUST 经过统一 Redactor 且只保留 Review 所需的字段结构，`identity_alias` MUST 只使用 profile alias，MUST NOT 返回 identity seed、cookie、Authorization、代理凭据、Vault 明文或其它身份画像内容。Run 列表和详情的审批/异常摘要 MUST 由既有 HEAL_EVENT / ESCALATION / Run 状态投影，不得新增浏览器私有状态。

任何疑似机密字段即使以嵌套 map/list 形式出现也 MUST 在写入响应前统一脱敏。无法证明安全的值 MUST 以 `%vault:...%`、遮罩或 unavailable 表示，而不得原样返回。

#### Scenario: Run Detail 只返回脱敏 inputs 与身份别名

- **WHEN** Run inputs 含 Vault ref、普通参数和嵌套疑似 token，Identity 同时含 profile 与 seed
- **THEN** 响应保留普通参数与 Vault 占位/遮罩，只返回 profile alias，不返回明文 token、identity seed 或身份画像内容

#### Scenario: 列表审批标志来自正式数据面

- **WHEN** 一个 Run 存在 pending ESCALATION，另一个 Run 仅存在已处置 ESCALATION
- **THEN** Run 列表只把前者标记为待审批，标志由 ESCALATION 读接口得出而非 HTTP 层缓存

### Requirement: Artifact canonical links 与安全预览

Run Detail 与 Trace SHALL 将内部 artifact ref 投影为服务端生成的 artifact descriptor，至少包含不泄密的 `name`、`content_type`、`previewable`、相对同源 `preview_url` 或 `download_url`。客户端 MUST 能直接消费这些 URL，MUST NOT 解析 `artifact://`、拼接 `{run_id}/{name}` 或接触宿主路径。内部 artifact ref MAY 仅作为不可操作的审计标识返回，但不得成为浏览器定位资源的必需输入。

预览 MUST 只允许显式 allowlist MIME；当前截图仅允许实际内容验证为 `image/png` 的对象 inline 返回，并设置 `Content-Disposition: inline`、`nosniff`、私有缓存与内容 `ETag`。CSV/XLSX/JSON、未知 MIME 或无法验证的对象 MUST 只提供 attachment 下载或返回结构化错误。预览与下载 MUST 复用现有 `ArtifactReader` 的归属、路径包含性、symlink、TOCTOU 与二次验证边界。

#### Scenario: Trace 返回可直接消费的截图 URL

- **WHEN** Trace step 引用属于该 Run 且通过验证的 PNG artifact
- **THEN** API 返回相对同源 `preview_url` 与 `download_url`，浏览器无需解析 ref，预览响应为 `image/png`、inline、nosniff 且不含宿主路径

#### Scenario: 非 allowlist MIME 不可 inline

- **WHEN** artifact 是 JSON/CSV/XLSX 或 MIME 与扩展名不匹配
- **THEN** descriptor 不提供可执行 inline 预览，响应只允许安全下载或拒绝，且不通过 `text/html` 执行内容

### Requirement: System 自描述版本与 Cognition 状态

System 响应 SHALL 返回稳定 `api_version`、management API readiness、daemon 版本/组件/data source/capability 状态以及 `cognition.configured`。`api_version` MUST 与路由 major 一致，客户端可据此在 major 不兼容时停止高影响操作；readiness 与 Cognition 状态 MUST 复用 composition root/daemon 的真实装配事实，MUST NOT 从页面可访问、环境变量原文或 LLM key 内容推断。

响应 MUST 只暴露布尔/枚举状态，不得返回 Cognition adapter 配置、API key、endpoint、模型、命令参数或环境变量。MCP 禁用与 Cognition 未配置 MUST 不影响确定性管理 API 可用性。

#### Scenario: System 返回可验证 API major

- **WHEN** `/api/v1/system` 正常读取
- **THEN** data 中 `api_version` 明确为 `v1` 且 management API readiness 与真实 router/data source 状态一致

#### Scenario: Cognition 未配置不泄密且不禁用 API

- **WHEN** daemon 未配置任何 Cognition adapter 或 LLM key
- **THEN** System 返回 `cognition.configured: false`，其它确定性 section 仍可 available，响应不含配置原文或密钥

### Requirement: Scheduler 单项 ETag 读取闭环

`web-management-api` SHALL 提供 `GET /api/v1/schedules/{id}`，返回单个 Schedule 的 canonical DTO 与基于该 DTO 生成的单资源 `ETag`。`PATCH /api/v1/schedules/{id}` MUST 使用同一 canonical 表示校验 `If-Match`；集合端点的 `ETag` 只代表整个集合，MUST NOT 代替单资源前置条件。

Schedule 不存在时 detail 与 patch MUST 返回相同稳定 not-found 语义。并发变化导致 `If-Match` 不匹配时 MUST 返回 `412 PRECONDITION_FAILED` 和可复制 `request_id`，不得执行 `SetEnabled`；客户端重新读取 detail 后可取得新 `ETag`。

#### Scenario: detail ETag 可直接用于 Schedule PATCH

- **WHEN** 客户端先 GET 某 Schedule，再以响应 `ETag` PATCH enabled 状态且资源未变化
- **THEN** PATCH 通过同一 canonical ETag 校验、仅调用一次 `SetEnabled`，并返回更新后的单资源 `ETag`

#### Scenario: 集合 ETag 不能冒充单项 ETag

- **WHEN** 客户端把 `GET /schedules` 的集合 ETag 用于 PATCH 某个 Schedule
- **THEN** 服务返回 `412 PRECONDITION_FAILED` 且不修改 Schedule，除非该值恰好是该单资源 canonical ETag

### Requirement: URL-safe Skill locator 与 evidence Review

技能清单、详情和版本 DTO SHALL 同时返回领域 `skill_ref` 与服务端生成的 opaque、URL-safe `skill_id`，并为 detail、versions、diff、transition 返回相对同源 canonical links。`skill_id` MUST 可逆映射到完整 `skill_ref`、具备版本化前缀并通过完整性校验，客户端 MUST 把它视为 opaque；编码不得包含原始 `/` path segment 语义，也不得成为新的领域主键。

API SHALL 提供基于 `skill_id` 的 canonical 路由，使合法含 `/` 的 `skill_ref` 可完成详情、版本、diff 与 transition。现有基于单-segment `skill_ref` 的路由 MAY 在迁移期保留，但 MUST NOT 被声明为任意合法 `skill_ref` 的通用路由。

技能版本 Review SHALL 返回 Registry 持久化的最小影子回放 evidence summary 或明确 `evidence: null`。summary 至少包含 Run 引用、全部断言是否通过、脱敏摘要和记录时刻；API MUST 只读 Registry 正式接口，MUST NOT 从请求、日志或文档合成 evidence。无通过 evidence 时，发布 action MUST 保持不可用或由 Registry 门禁拒绝。

#### Scenario: 含斜杠 skill_ref 经 opaque ID 读取

- **WHEN** `skill_ref` 为 `folder/search@ecom-x` 且客户端使用清单返回的 `skill_id`/canonical link 请求详情和版本
- **THEN** API 精确读取原领域技能，路由不因 `/` 截断，客户端无需自行 base64 或 URL 编码

#### Scenario: 无持久 evidence 时 Review 明确为空

- **WHEN** trialing 版本尚无成功发布 evidence
- **THEN** Review 返回 `evidence: null`，不构造 run_ref 或“全部断言通过”状态，发布门禁保持生效

### Requirement: Batch validation report 受控恢复与下载

批量导入校验失败时，API SHALL 把脱敏后的 CSV/XLSX 错误报告写入受控 validation-report artifact store，并在错误 details 中返回 opaque `report_id` 与相对同源 `download_url`。报告 MUST 可在进程重启后于配置 TTL 内下载，MUST NOT 依赖仅存在于 handler 内存或已删除的上传临时文件。

validation report store MUST 位于统一数据根，使用服务端生成的不可枚举 ID、文件大小/数量/TTL 上限和原子写入；下载 MUST 经过 loopback/same-origin、安全 MIME、attachment、ETag、nosniff 与 Redactor 边界。客户端文件名、原始上传、宿主路径和 report bytes MUST NOT 进入 JSON envelope 或日志。过期/被清理报告 MUST 返回稳定 `REPORT_NOT_FOUND` 或等价专用错误，不得回退到任意文件读取。

#### Scenario: 校验失败报告可在刷新后下载

- **WHEN** 批量导入返回逐行错误，客户端刷新页面后在 TTL 内访问返回的 `download_url`
- **THEN** 服务以 attachment 返回同一脱敏错误报告，内容与逐行错误一致且响应不含原始上传路径

#### Scenario: 过期 report 不可越界读取

- **WHEN** report 已过 TTL、ID 被篡改或路径含 traversal 编码
- **THEN** API 返回稳定 not-found/invalid 错误，不读取其它 report、上传文件、Vault 或宿主路径

### Requirement: Console API Contract gate fixtures

`web-management-api` SHALL 为上述 Console 依赖提供后端拥有的 contract fixtures 与契约测试，覆盖每个 endpoint 的 success/unavailable/error/ETag/CSRF/invalid-shape 语义。fixture MUST 来自真实 DTO projection 或同一构造函数，MUST NOT 由前端单独维护第二份猜测 schema。

Contract gate 只有在 Scheduler detail ETag、artifact links、Run 安全投影、System 自描述、skill locator/evidence、batch report download 与 Overview/Run 摘要全部通过 handler contract、真实 adapter 和安全否定测试后才可标记 PASS。Read/Mutation gate MAY 分 endpoint 报告，但未完成项必须保持 unavailable。

#### Scenario: fixture 与真实 handler 双向对齐

- **WHEN** DTO 字段、错误 details 或 canonical link 发生变化
- **THEN** 后端 contract suite 与 Console fixture consumer 至少一方失败，阻止两边在 shape 漂移时同时宣称 gate PASS
