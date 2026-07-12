# Web Console → Management API 契约与 Gate 盘点

> 盘点日期：2026-07-12
> 真理源：`internal/webapi/**`、`cmd/praxisd/web.go`、`internal/daemon/server.go` 及对应测试。
> 原则：本表只记录已实现字段；标为 `BLOCKED` 的 UI 不得自行拼接 URL、复制服务端哈希、推导缺失事实或以生产 mock 兜底。

## Gate 结论

| Gate | 状态 | 已冻结证据 | 阻塞结论 |
| --- | --- | --- | --- |
| Contract | **PASS** | `test/contracts/webapi/v1/manifest.json` 与真实 DTO/envelope 比较；Scheduler item ETag、artifact links、Run 安全投影、System v1/Cognition、skill locator/evidence、validation report 与 Overview/Run 摘要均有 handler/adapter/security tests | 后端契约缺口已关闭；Console 仍须消费同一 fixtures，不得维护第二 schema |
| Read | **PASS（按 endpoint）** | Overview/System/Runs/Trace/Approvals/Skills/Batches/Policy/Schedules 与 report download 的真实 handler/adapter 测试通过 | `trend` 和未装配 capability 仍按 response 的 `unavailable` 展示，不得伪造数据 |
| Mutation | **PASS（按 endpoint）** | Run decision、skill by-id transition、batch import/start、Policy PUT、Schedule PATCH/fire 均复用 CSRF/If-Match/领域门禁；Schedule detail ETag 可直接用于 PATCH | PASS 只解除 API 依赖；Console 自身 mutation wiring/e2e 尚未实施 |
| Embed | **PASS（API/daemon 侧）** | `daemon.WithHandler(pattern, http.Handler)`、单 daemon `ServeMux`/`http.Server` 与精确 health/status 路由已有测试 | Console 可在同一 Web mux 挂 `/console/`；仍需补 Console handler、fallback 与 MCP 独立 listener 无回归测试 |

## 统一传输契约

- API base 固定为相对同源 `/api/v1`，不得由 URL、storage 或环境输入覆盖。
- 成功 envelope：`{data, error: null, meta: {request_id, next_cursor?}}`。
- 失败 envelope：`{data: null, error: {code, message, details?}, meta: {request_id}}`。
- 服务端生成 `X-Request-ID`，并与 `meta.request_id` 对齐；客户端提供的 request id 不作为权威值。
- cursor 默认 `limit=50`、最大 `200`，绑定筛选条件和 limit；不得解析、修改或换 page size 后复用。
- JSON 条件读取使用脱敏后 `data` 的 ETag；`If-None-Match` 精确命中返回 `304` 且无 body。
- `GET /api/v1/csrf` 返回 `data.csrf_token` 并设置 `praxis_csrf_session`。所有非 GET/HEAD 请求必须携带 exact same-origin `Origin`、内存中的 `X-CSRF-Token` 和 cookie，fetch 使用 `credentials: same-origin`。
- capability 未装配返回 `503 CAPABILITY_UNAVAILABLE`，前端必须显示 unavailable，不得显示 0、空列表或 mock success。

稳定错误码：

```text
INVALID_REQUEST
INVALID_CURSOR
FORBIDDEN
CSRF_INVALID
NOT_FOUND
RUN_NOT_FOUND
SKILL_NOT_FOUND
BATCH_NOT_FOUND
ARTIFACT_NOT_FOUND
INVALID_ARTIFACT_REF
ARTIFACT_FORBIDDEN
ARTIFACT_NOT_PREVIEWABLE
INVALID_SKILL_ID
REPORT_NOT_FOUND
REPORT_UNAVAILABLE
CAPABILITY_UNAVAILABLE
CONFLICT
PRECONDITION_FAILED
PAYLOAD_TOO_LARGE
UNSUPPORTED_BATCH_FILE
INTERNAL_ERROR
```

已冻结的 `error.details` 变体：`reason` 可为 `EVIDENCE_REQUIRED`、`EVIDENCE_FAILED`、`ILLEGAL_TRANSITION`、`TRIGGER_DISABLED`；审批冲突可带 `current_status`；Policy 校验可带 `field`。其它自由结构不得进入高影响表单。

## 页面与 endpoint/DTO 对照

### AppShell / CSRF

| UI | Endpoint | 已冻结 shape | Gate |
| --- | --- | --- | --- |
| CSRF bootstrap | `GET /csrf` | `{csrf_token}` | PASS；token 仅存内存 |
| daemon health 提示 | `GET /system` | `api_version, management_api_ready, cognition.configured, version, started_at, uptime_seconds, ready, components, data_sources, capabilities` | PASS |

### Overview

| Endpoint | Query | 已冻结 data | Gate |
| --- | --- | --- | --- |
| `GET /overview` | `since`, `until` RFC3339 | `metrics, terminal_distribution, token_accounting, pending_escalations, recent_runs, trend, component_health`；每段显式 available/unavailable | PASS |

`metrics` 已冻结：`runs`、`succeeded`、`failed`、`success_rate`、`runs_with_heal`、`heal_rate`、`replay_token_anomalies`、`total_tokens`、`total_duration_ms`、`average_duration_ms`。`recent_runs.items` 使用 Run summary。

没有真实时间序列数据源时 `trend.status=unavailable`、`reason=NO_TIME_SERIES_SOURCE`；这是已冻结语义，不是零值序列。`token_accounting.replay/heal` 来自服务端正式数据面，前端不得从当前页重算。

### Runs / Run Detail / Trace

| Endpoint | Query/body | 已冻结 data | Gate |
| --- | --- | --- | --- |
| `GET /runs` | `status, mode, skill_ref, since, until, limit, cursor` | `{items: RunSummary[]}`，cursor 在 `meta.next_cursor` | PASS |
| `GET /runs/{run_id}` | 无 | `{run,input_summary?,identity_alias?,artifact_refs,artifacts,transitions,checkpoint?,heal_events,escalations,total_heal_token_cost}` | PASS |
| `GET /runs/{run_id}/trace` | 无 | `{status, items: TraceStep[]}` | PASS |
| `GET /runs/{run_id}/network` | 无 | `{status, items: NetworkSummary[]}` | PASS |
| `GET/HEAD /runs/{run_id}/artifacts/{name}` | `disposition=inline|attachment`，默认 attachment | 验证通过的 PNG 可 inline；其它类型拒绝或安全 attachment；内容 ETag/304 | PASS |

`RunSummary`：`run_id, mode, skill_ref, tier?, status, run_token_cost, heal_token_cost?, pending_approval?, has_exception?, created_at, updated_at`。

Run Detail 其余 shape：

- transition：`from, to, reason, at`；checkpoint：`node_id, budget_used, at`。
- heal event：`heal_event_id, step, level, outcome, heal_token_cost, at, skill_change_ref?`。
- escalation：`escalation_id, kind, reason, at, disposition, disposed_at?`。
- Trace step：`node_id, type, intent, status, duration_ms, locator_attempts, assertions, artifact_ref?`。
- Network summary：`domain, method, status_code, duration_ms, at`。

`input_summary` 经过专用敏感字段裁剪和统一 Redactor，只保留普通参数、Vault placeholder/遮罩；`identity_alias` 仅为 profile alias。Run/Trace 的 `artifact` descriptor 提供相对同源 `preview_url/download_url`；`artifact_ref` 仅为兼容审计字段，前端不得解析。

### Approvals

| Endpoint | Query/body | 已冻结 data | Gate |
| --- | --- | --- | --- |
| `GET /approvals` | `disposition?, limit, cursor` | 直接数组 `Approval[]`，不是 `{items}` | PASS |
| `POST /runs/{run_id}/decision` | `{decision: "approve"|"reject"}` | `run_id, status, mode, skill_ref, rejection_reason?, escalations?` | PASS |

Approval：`escalation_id, run_id, kind, reason, created_at, disposition`。Decision 不要求 ETag，以领域状态机返回 `409 CONFLICT`；不得自动 retry 或 optimistic success。

### Skills / Skill Detail

| Endpoint | Query/body | 已冻结 data | Gate |
| --- | --- | --- | --- |
| `GET /skills` | `site, status, trust_min, trust_max, limit, cursor` | `{items: SkillSummary[]}` | PASS |
| `GET /skills/{skill_ref}` | `version?` | Skill detail | PASS legacy（仅单 segment） |
| `GET /skills/{skill_ref}/versions` | 无 | `{items: [{version,status}]}` | PASS legacy（仅单 segment） |
| `GET /skills/{skill_ref}/versions/{version}` | 无 | version review | PASS legacy（仅单 segment） |
| `GET /skills/{skill_ref}/diff` | `from, to` | `{skill_ref, from, to, diff}` | PASS legacy（仅单 segment） |
| `POST /skills/{skill_ref}/versions/{version}/transition` | `{to,evidence?}` + `If-Match` | `{skill_ref,version,status}` | PASS legacy（仅单 segment） |

Canonical routes（PASS）：`GET /skills/by-id/{skill_id}`、`GET /skills/by-id/{skill_id}/versions`、`GET /skills/by-id/{skill_id}/versions/{version}`、`GET /skills/by-id/{skill_id}/diff`、`POST /skills/by-id/{skill_id}/versions/{version}/transition`。旧单 segment routes 仅兼容原可路由 ref。

Skill summary：`skill_ref, site, trust_score, published_version?`。Detail 增加 `versions` 与可选 `review`；review 为 `skill_ref, version, status, manifest?, io_schema?, document`。

Skill DTO additive 返回 `skill_id` 与 canonical links；version Review 的 `evidence` 为 Registry 持久摘要或显式 `null`，包含 `run_ref,all_assertions,summary,recorded_at`。前端把 `skill_id` 当 opaque，不自行编码；无 evidence 时不得合成。

### Batches

| Endpoint | Query/body | 已冻结 data | Gate |
| --- | --- | --- | --- |
| `POST /batch/templates` | JSON `{skill_ref,format}` | attachment | PASS |
| `POST /batches` | multipart `file` + query；不是 JSON `BatchCreateRequest` | Batch detail 或 `422` validation error | PASS for import |
| `GET /batches` | `status, skill_ref, limit, cursor` | `{items: BatchSummary[]}` | PASS |
| `GET /batches/{batch_id}` | 无 | `{summary, rows}` | PASS |
| `POST /batches/{batch_id}/start` | 无 | Batch detail | PASS |
| `GET /batches/{batch_id}/export` | `format=csv|xlsx|json` | attachment | PASS |
| `GET /batches/{batch_id}/retry` | 无 | attachment | PASS |

Batch summary：`batch_id, skill_ref, status, created_at, total_rows?, succeeded?, failed?, skipped?, running?, pending?, replay_tokens, heal_tokens`。Row：`row_id, status, run_id?, version?, reason?, duration_ms`。

422 保留 `rows[{line,row_id,column,reason}]`，并返回 `report:{status,reason?,report_id?,download_url?}`；可用时 `GET/HEAD /batch-validation-reports/{report_id}` 返回 attachment。报告为 node-local、TTL/容量受限的短期 artifact；不可用时仍展示逐行错误。

### Governance · Site Policy

| Endpoint | Query/body | 已冻结 data | Gate |
| --- | --- | --- | --- |
| `GET /policies` | 无 | 直接数组 `Policy[]` | PASS |
| `GET /policies/{domain}` | 无 | Policy + 单项 ETag | PASS |
| `PUT /policies/{domain}` | Policy fields + `If-Match` | Policy | PASS |

Policy：`domain, rate_per_sec, max_concurrency, forbidden_zones, allow_high_risk, budget_tokens, source=explicit|default`。默认视图只读不写；保存必须使用 detail GET 的 ETag，失败保留输入并映射 `details.field`。

### Governance · Schedules

| Endpoint | Query/body | 已冻结 data | Gate |
| --- | --- | --- | --- |
| `GET /schedules` | 无 | 直接数组 `Schedule[]` + 集合 ETag | PASS read |
| `GET /schedules/{id}` | 无 | 单项 Schedule + 单资源 ETag | PASS |
| `PATCH /schedules/{id}` | `{enabled}` + 单项 `If-Match` | Schedule + 更新后单资源 ETag | PASS |
| `POST /schedules/{id}/fire` | 无 | Run command view | PASS |

Schedule：`id, kind=manual|cron|event|webhook, enabled, next_fire?`。

集合 ETag 只代表集合；PATCH 必须使用 detail GET 的单项 ETag。stale/集合 ETag 返回 `412 PRECONDITION_FAILED` 且不调用 `SetEnabled`。

### System

| Endpoint | 已冻结 data | Gate |
| --- | --- | --- |
| `GET /system` | `api_version=v1, management_api_ready, cognition.configured, version, started_at, uptime_seconds, ready, components, data_sources, capabilities` | PASS |

capability 至少包含 `skills`、`batch`、`mcp`、`validation_reports`；data source 包含 `governance`、`observability`、`replay_telemetry`。`cognition.configured` 只表示已配置，不表示 healthy；响应不含 endpoint、模型或密钥。

## 测试证据

当前定向通过：

```text
go test ./internal/webapi/... ./internal/runmodel ./internal/registry ./cmd/praxisd
PRAXIS_TEST_POSTGRES_DSN=... go test -count=1 ./internal/registry
```

结果：Web API、report store、Run management、Registry SQLite 与临时 Docker Postgres 双后端、composition 定向套件通过；完整全仓/integration/invariant 结果以 `close-console-api-contract-gaps` 最终归档记录为准。

## 解锁顺序

1. Contract/Read/Mutation 后端依赖 gate 已 PASS；Console 下一步读取 `test/contracts/webapi/v1/` 冻结 TypeScript mirrors/validators。
2. 接入真实 query/mutation 时继续以 per-endpoint test 为准；`unavailable` 不得改写为零值或 mock success。
3. Embed gate 保持 PASS；Console mount、fallback、前端页面与浏览器 e2e 仍属于 `web-management-console`，本 change 不勾选其页面任务。
