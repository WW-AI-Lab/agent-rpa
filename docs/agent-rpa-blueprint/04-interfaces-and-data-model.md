# 04. 接口与数据契约

## 1. 接口分层

同一组浏览器原子能力不应直接暴露给所有调用方。

| 层 | 消费者 | 接口粒度 | 默认权限 |
| --- | --- | --- | --- |
| Capability API | 人类、业务系统、普通 Agent | 搜索商品、导出订单等业务能力 | 已发布 Flow |
| Agent MCP | Codex、其他 MCP Host | Flow 探索、运行、状态、工件、修复 | 高层异步工具 |
| Explorer RPC | 受信 Agent Worker | observe/resolve/act/assert | 仅 Exploration lease |
| Runner RPC | Deterministic Worker | 执行 Flow Node | 绑定 Run/Node 的 capability token |
| Driver Adapter | Browser Node 内部 | Playwright/CDP/BiDi | 不出节点 |

生产普通 Agent 只需一次 `rpa_flow_run`，不应逐步调用 click/type。原子动作只在有预算、有策略、有审计的探索或修复 Session 中开放。

## 2. MCP Server

MCP 适合作为跨 Agent 的发现和调用协议。MCP Server 负责适配，不承担 Job 内部状态机。

### 2.1 Tools

| Tool | 作用 | 异步 |
| --- | --- | --- |
| `rpa_capabilities_list` | 查询可用业务能力和输入输出 Schema | 否 |
| `rpa_browser_assets_list` | 查询 Agent 有权使用的 BrowserAsset 摘要 | 否 |
| `rpa_explore_start` | 用自然语言目标启动探索 | 是 |
| `rpa_flow_validate` | 验证 candidate Flow | 是 |
| `rpa_flow_publish` | 按策略发布固定版本 | 是 |
| `rpa_flow_run` | 运行固定或 active Flow | 是 |
| `rpa_run_get` | 查询 Run 当前状态与摘要 | 否 |
| `rpa_run_events` | 分页读取结构化事件 | 否 |
| `rpa_run_cancel` | 协作取消 Run | 否 |
| `rpa_artifact_get` | 获取有权访问的工件描述/内容 | 否 |
| `rpa_human_task_resolve` | 响应分配给当前用户的 HumanTask | 否 |
| `rpa_flow_diff` | 对比 Flow/Object/Policy 版本 | 否 |
| `rpa_repair_start` | 对 RepairCase 生成候选修复 | 是 |
| `rpa_input_template_get` | 生成/下载 Flow 参数模板 | 否 |
| `rpa_batch_start` | 导入 Dataset 并启动批量执行 | 是 |
| `rpa_batch_get` | 查询批次与行级状态 | 否 |
| `rpa_result_dataset_get` | 获取批次结果表 Artifact | 否 |
| `rpa_repair_case_claim` | 外部 Agent 认领 RepairCase | 否 |
| `rpa_repair_patch_submit` | 提交带 base digest 的结构化 Patch | 否 |

长任务优先映射 MCP Task，或返回 `runId` 后通过 `rpa_run_get` 查询。Tool 的 `readOnlyHint/destructiveHint/idempotentHint` 只做提示，服务端策略必须再次强制校验。

### 2.2 Resources

```text
rpa://capabilities/{capabilityId}
rpa://flows/{flowId}/versions/{version}
rpa://runs/{runId}
rpa://runs/{runId}/events
rpa://artifacts/{artifactId}
rpa://human-tasks/{taskId}
rpa://browser-assets/{assetId}
rpa://batches/{batchId}
rpa://batches/{batchId}/rows
rpa://result-datasets/{resultDatasetId}
rpa://repair-cases/{repairCaseId}
rpa://repair-proposals/{proposalId}
```

Resources 只返回调用者有权读取且已脱敏的内容。Secret、Profile、原始控制端点永远不是 MCP Resource。

### 2.3 Prompts

可以提供“探索并发布流程”“诊断失败 Run”等参数化 Prompt，帮助 Agent 正确调用 Tools。但 Prompt 不是策略，不得授予额外权限。

### 2.4 MCP 返回示例

```json
{
  "content": [
    {"type": "text", "text": "Run 已进入队列。"}
  ],
  "structuredContent": {
    "runId": "run_01J...",
    "state": "QUEUED",
    "statusResource": "rpa://runs/run_01J...",
    "tokenMode": "never"
  }
}
```

## 3. HTTP API

```text
/v1/capabilities
/v1/flows
/v1/flows/{id}/versions
/v1/flows/{id}/validate
/v1/flows/{id}/publish
/v1/explorations
/v1/runs
/v1/runs/{id}
/v1/runs/{id}/events
/v1/runs/{id}/cancel
/v1/queues
/v1/queue-items
/v1/triggers
/v1/browser-assets
/v1/human-tasks
/v1/artifacts
/v1/repair-cases
/v1/input-templates
/v1/input-datasets
/v1/batches
/v1/result-datasets
/v1/repair-adapters
/v1/runtime/sessions                 # internal only
```

### 3.1 启动 Run

```http
POST /v1/runs
Idempotency-Key: merchant-42-search-keyboard-20260710
```

```json
{
  "flow": {"id": "product-search-compare", "version": "1.2.0"},
  "inputs": {"query": "机械键盘", "limit": 5},
  "bindings": {"browserAssetRef": "browser_store_42"},
  "execution": {
    "tokenMode": "never",
    "priority": 50,
    "deadline": "2026-07-10T12:00:00Z"
  }
}
```

```json
{
  "runId": "run_01J...",
  "state": "QUEUED",
  "resolvedVersion": "1.2.0",
  "links": {
    "self": "/v1/runs/run_01J...",
    "events": "/v1/runs/run_01J.../events"
  }
}
```

返回 `202 Accepted`。除非常短的只读 Flow，HTTP 请求不等待浏览器任务完成。

### 3.2 幂等请求

- 所有创建/启动/取消/释放操作支持 `Idempotency-Key`。
- Key 作用域包含 tenant + endpoint + caller。
- 同 Key 同 payload 返回原结果；同 Key 不同 payload 返回 `409 IDEMPOTENCY_CONFLICT`。
- `runId` 和业务 Effect 的 idempotency key 分离。

## 4. 内部 Runtime RPC

Runner 与 Runtime 使用版本化语义命令：

```text
Session.Acquire / Heartbeat / Release
Page.Navigate / Observe / Wait
Target.Resolve
Element.Click / SetValue / Press / Select / Upload
Data.Extract
Assertion.Evaluate
Artifact.Capture
Checkpoint.Commit
Handoff.Request / Resume
```

请求公共字段：

```json
{
  "runId": "run_...",
  "nodeId": "fill-query",
  "attempt": 1,
  "sessionId": "bs_...",
  "generation": 4,
  "deadline": "...",
  "idempotencyKey": "...",
  "policyToken": "cap_...",
  "payload": {}
}
```

响应：

```json
{
  "status": "SUCCEEDED",
  "facts": {},
  "artifacts": [],
  "metrics": {"durationMs": 246},
  "error": null
}
```

## 5. Error Contract

错误不能只返回字符串：

```json
{
  "error": {
    "code": "TARGET_AMBIGUOUS",
    "class": "TARGET_DRIFT",
    "message": "搜索按钮匹配到 2 个候选。",
    "retryable": false,
    "safeToRetryEffect": false,
    "detailsRef": "artifact://redacted-diagnostic",
    "correlationId": "trace_..."
  }
}
```

顶层错误类：

```text
VALIDATION
AUTHORIZATION
POLICY
RESOURCE
RUNTIME
NETWORK
TARGET_DRIFT
AUTH_CHALLENGE
BUSINESS
UNKNOWN_COMMIT
INTERNAL
```

## 6. 核心数据模型

```mermaid
erDiagram
    TENANT ||--o{ CAPABILITY : owns
    TENANT ||--o{ FLOW_DEFINITION : owns
    FLOW_DEFINITION ||--o{ FLOW_VERSION : versions
    FLOW_VERSION ||--|| FLOW_PACKAGE : packages
    FLOW_VERSION }o--|| OBJECT_PACK : pins
    FLOW_VERSION ||--o{ TEST_CASE : validates
    FLOW_VERSION ||--o{ FLOW_RUN : executes
    FLOW_RUN ||--o{ RUN_EVENT : emits
    FLOW_RUN ||--o{ NODE_ATTEMPT : contains
    FLOW_RUN ||--o{ EFFECT_LEDGER : records
    FLOW_RUN ||--o{ ARTIFACT : produces
    FLOW_RUN }o--|| BROWSER_ASSET : leases
    BROWSER_ASSET ||--o{ BROWSER_SESSION : creates
    FLOW_RUN ||--o{ HUMAN_TASK : waits
    FLOW_RUN ||--o| REPAIR_CASE : opens
    REPAIR_CASE ||--o{ REPAIR_PROPOSAL : proposes
    FLOW_VERSION ||--o{ INPUT_TEMPLATE : generates
    INPUT_TEMPLATE ||--o{ INPUT_DATASET : validates
    INPUT_DATASET ||--o{ DATASET_ROW : contains
    INPUT_DATASET ||--|| BATCH_RUN : launches
    BATCH_RUN ||--o{ QUEUE_ITEM : expands
    BATCH_RUN ||--|| RESULT_DATASET : aggregates
    QUEUE ||--o{ QUEUE_ITEM : contains
    QUEUE_ITEM ||--o| FLOW_RUN : launches
    TRIGGER }o--|| FLOW_VERSION : invokes
```

### 6.1 核心事实来源

| 表/实体 | 关键不变量 |
| --- | --- |
| `flow_versions` | 不可变；canonical JSON hash 唯一 |
| `flow_aliases` | 可变指针；Job 创建时解析 |
| `flow_runs` | 固定所有依赖版本和 input digest |
| `run_events` | append-only；单 Run 单调 sequence |
| `node_attempts` | 每次动作尝试和断言结果 |
| `effect_ledger` | 外部副作用提交真相 |
| `browser_sessions` | lease/generation/termination reason |
| `artifacts` | 只保存 digest、URI、分类、脱敏和 ACL 元数据 |
| `repair_cases` | 固定失败证据和原版本，不原地编辑 |
| `input_templates` | 固定 Flow/Input Schema digest 和格式版本 |
| `input_datasets/dataset_rows` | 不可变原始导入、规范化行和逐单元格错误 |
| `batch_runs/result_datasets` | 固定批次版本、行级 lineage 和结果 Artifact |
| `repair_adapters/proposals` | Provider capability、lease、base digest、Patch 和验证 provenance |

## 7. Event Contract

事件信封：

```json
{
  "eventId": "evt_...",
  "tenantId": "tenant_a",
  "runId": "run_...",
  "sequence": 42,
  "time": "2026-07-10T03:21:18.123Z",
  "type": "AssertionEvaluated",
  "traceId": "...",
  "flowVersion": "1.2.0",
  "nodeId": "submit",
  "attempt": 1,
  "payload": {},
  "redaction": {"policy": "default-v3"}
}
```

V1 事件：

```text
RunCreated / RunQueued / RunDispatched / RunStateChanged
SessionAcquired / BrowserStarted / BrowserStopped / SessionReleased
ObservationCaptured / TargetResolved
ActionStarted / ActionCompleted / ActionFailed
AssertionEvaluated
EffectPrepared / EffectCommitted / EffectInDoubt
CheckpointCommitted
ArtifactCaptured
ChallengeDetected / HumanTaskCreated / HumanTaskResolved
DriftDetected / RepairCaseCreated
RunSucceeded / RunFailed / RunCancelled
```

事件 payload 只保存结构化摘要和 artifactRef，不嵌入完整截图、DOM、下载或 Secret。

## 8. Capability Contract

```json
{
  "id": "ecommerce.product-search-compare",
  "displayName": "商品搜索与比较",
  "description": "在已授权站点搜索商品并返回结构化比较结果。",
  "inputSchemaRef": "schema://product-search-input/v1",
  "outputSchemaRef": "schema://product-comparison/v1",
  "riskClass": "read-only",
  "supportedSites": ["shop.example.com"],
  "executionModes": ["published-flow", "explore-if-missing"],
  "flowBindings": [
    {"site": "shop.example.com", "flow": "product-search-compare@1.2.0"}
  ],
  "requiredBindings": ["browserAssetRef"],
  "tokenPolicy": {"publishedFlow": "never", "exploration": "budgeted"}
}
```

Capability 允许一个业务意图根据站点、租户、地区或版本路由到不同 Flow，但路由结果在 Job 创建时冻结。

## 9. Skill 集成

Canonical Skill 入口应短且渐进披露：

```text
skills/agent-rpa/
  SKILL.md
  references/
    capabilities.md
    exploration.md
    runs.md
    hitl.md
    safety.md
  scripts/
    inspect_capabilities.*
    wait_run.*
    validate_flow.*
  evals/
    trigger_queries.json
    output_quality_cases.json
  agents/openai.yaml
```

Skill 的默认工作流：

1. `rpa_capabilities_list` 查找已发布能力。
2. 命中时调用 `rpa_flow_run`，异步轮询/订阅状态。
3. 未命中且获准探索时调用 `rpa_explore_start`。
4. 遇到 HumanTask 时明确向用户报告，不自行绕过。
5. 读取 structured result 和 artifact，不把运行日志当业务输出。
6. 多步探索成功后自动进入 Flow candidate 流程，但按发布策略决定是否上线。
7. 批量重复任务先获取 InputTemplate，再调用 `rpa_batch_start`；大结果只读取 ResultDataset Artifact。
8. Agent 自愈通过 Repair MCP 工具认领 Case、受限探索、提交 Patch，不能直接改 Registry 或发布生产。

## 10. 兼容与版本

- 所有 HTTP/RPC/MCP structured schemas 有版本和向后兼容策略。
- Flow IR 的 runtime capability 不绑定 Playwright 特定对象。
- Tool 新增可兼容；删除或修改字段需要新协议版本。
- Runtime 在 Acquire 时返回 capability matrix；缺少必须能力时在 PRECHECK 失败。
- Event consumer 使用未知事件忽略、已知公共信封保留的前向兼容原则。
- FlowPackage 固定运行时范围，而不是无限向后兼容。

## 11. 接口验收

- 任意 MCP Host 能发现 capability、启动异步 Run、查询状态、读取结构化结果。
- `tokenMode=never` 的 Run 如需 Agent 必须失败为 `DRIFT_DETECTED`，不能隐式升级。
- Agent 无法获得 raw CDP/WS、Secret、Profile 路径或跨租户 artifact。
- 重复启动请求不产生重复 Run；重复副作用由独立 Effect Ledger 保护。
- 事件 sequence 单调、可断点续读，状态可从 Event History 重建。
- 所有 destructive Tool 即使 annotation 错误也会被服务端 Policy 拦截。
- Skill 可被机械校验，另一个 Agent 无需读取实现源码即可正确使用。
- Excel/CSV/JSONL 参数模板可映射为相同 QueueItem/ResultRow 语义。
- Codex 与另一个标准 MCP Agent 可通过同一 Repair Adapter Contract 提交可验证 Patch。
