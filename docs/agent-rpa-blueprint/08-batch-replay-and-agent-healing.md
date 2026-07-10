# 08. 表格批量重放、执行变化与 Agent 自愈

## 1. 本次补全的执行闭环

成熟 RPA 的重复执行通常不是“再次输入一句自然语言”，而是把同一个流程绑定到一批结构化业务记录。Agent-native RPA 应同时支持：

```text
FlowVersion + InputTemplate
-> 用户/Agent 填写 InputDataset（Excel/CSV/JSONL/API）
-> 校验并拆成 QueueItem
-> 按行调度、延迟、限流和隔离执行
-> 逐行输出 ResultDataset
-> 遇到改版生成 RepairCase
-> 外部 Agent 通过 RepairAgentAdapter 修复
-> 回归/canary 后发布新 FlowVersion
-> 安全重排受影响行
```

这里有三个必须分开的概念：

- **业务确定性**：相同 FlowVersion 和结构化事实产生相同控制决策。
- **执行变化**：等待、鼠标路径、滚动步长等可在安全范围内变化，但不能改变业务语义。
- **浏览器身份一致性**：Profile、浏览器版本、locale、timezone、viewport 和合法出口在一个身份的策略窗口内保持一致，不做 Web API 指纹伪造。

## 2. 参数模板与表格输入

### 2.1 发布时自动生成 InputTemplate

每次发布 Flow，Compiler 根据 `inputSchema` 自动生成版本化 `InputTemplate`。支持输出：

- `.xlsx`：面向传统 RPA 操作人员，包含数据校验和字段说明；
- `.csv`：简单批量导入；
- `.jsonl`：系统集成和大批量流式导入；
- JSON Schema/OpenAPI：API 或 Agent 直接生成数据。

Excel Workbook 建议包含：

| Sheet | 用途 |
| --- | --- |
| `Inputs` | 一行一个业务事务，用户或 Agent 填写 |
| `FieldDictionary` | 字段名、类型、必填、枚举、示例、敏感等级 |
| `Validation` | 下拉值和辅助校验数据，可隐藏 |
| `Metadata` | Flow ID/version、Schema digest、模板版本、生成时间 |

`Inputs` 保留系统列和业务列：

| 列 | 类型 | 说明 |
| --- | --- | --- |
| `_row_id` | string | 模板内唯一；为空时导入器生成 |
| `_enabled` | boolean | 是否执行该行 |
| `_idempotency_key` | string | 可选业务幂等键；未填时按规则生成 |
| `_priority` | integer | 行级优先级，默认继承 Batch |
| `_not_before` | datetime | 最早执行时间 |
| `_browser_asset` | string | 可选身份绑定，只允许引用有权资产 |
| `_tags` | string[] | 追踪和路由标签 |
| `query` | string | Flow 业务输入示例 |
| `limit` | integer | Flow 业务输入示例 |

系统列必须使用保留前缀 `_`。Flow 的业务输入禁止使用该前缀，防止冲突。

### 2.2 示例输入表

```csv
_row_id,_enabled,_idempotency_key,_priority,_not_before,_browser_asset,query,limit
row-001,true,search-keyboard-20260710,50,,browser_store_42,机械键盘,5
row-002,true,search-headset-20260710,40,2026-07-11T01:00:00Z,browser_store_42,无线降噪耳机,10
row-003,false,,,50,,browser_store_42,显示器,5
```

模板不能保存 Secret 明文。需要密码、Cookie、TOTP 或证书的 Flow 只输出 `credentialRef`/`identityRef` 选择列，导入时由权限系统验证引用。

### 2.3 模板版本绑定

```json
{
  "templateId": "tmpl_product-search-compare_1_2_0",
  "flowId": "product-search-compare",
  "flowVersion": "1.2.0",
  "inputSchemaDigest": "sha256:...",
  "formatVersion": "1.0",
  "systemColumns": [
    "_row_id",
    "_enabled",
    "_idempotency_key",
    "_priority",
    "_not_before",
    "_browser_asset",
    "_tags"
  ]
}
```

导入器必须读取 `Metadata`，拒绝把旧模板静默绑定到不兼容 Flow。允许的迁移只有：

- 相同 `inputSchemaDigest`：直接接受；
- 新 Flow 只增加有默认值的可选字段：生成迁移预览，确认后导入；
- 删除/改名/改类型/改必填：要求下载新模板或显式映射；
- Secret 字段永不从旧表迁移为明文。

## 3. Dataset 与 BatchRun

### 3.1 数据模型

```mermaid
erDiagram
    FLOW_VERSION ||--o{ INPUT_TEMPLATE : generates
    INPUT_TEMPLATE ||--o{ INPUT_DATASET : validates
    INPUT_DATASET ||--o{ DATASET_ROW : contains
    INPUT_DATASET ||--|| BATCH_RUN : launches
    BATCH_RUN ||--o{ QUEUE_ITEM : expands
    DATASET_ROW ||--|| QUEUE_ITEM : maps
    QUEUE_ITEM ||--o| FLOW_RUN : executes
    FLOW_RUN ||--o{ RESULT_ROW : produces
    BATCH_RUN ||--|| RESULT_DATASET : aggregates
    RESULT_DATASET ||--o{ RESULT_ROW : contains
```

| 实体 | 责任 |
| --- | --- |
| `InputTemplate` | Flow 输入 Schema 的人类可填版本 |
| `InputDataset` | 一次导入的不可变原始数据及校验报告 |
| `DatasetRow` | 规范化的一行业务输入和系统控制字段 |
| `BatchRun` | 固定 FlowVersion、策略、输入集和汇总状态 |
| `QueueItem` | 一行对应的可租约事务 |
| `ResultRow` | 行级输出、状态、错误、证据和 lineage |
| `ResultDataset` | 可导出的批次结果表 |

### 3.2 导入流水线

```mermaid
flowchart LR
    File["Excel / CSV / JSONL / API"] --> Scan["文件扫描与租户校验"]
    Scan --> Parse["结构化解析"]
    Parse --> Meta["模板/Flow 版本校验"]
    Meta --> Schema["逐行 Schema 与业务校验"]
    Schema --> Preview["规范化预览与错误报告"]
    Preview --> Commit["提交 InputDataset"]
    Commit --> Expand["展开 QueueItem"]
    Expand --> Batch["启动 BatchRun"]
```

要求：

- 原始上传 Artifact 不可变，规范化 Dataset 另存内容哈希；
- 逐行错误包含 sheet、row、column、code、message；
- 默认 `all-or-nothing=false`：合法行可提交，非法行保留 `INVALID`；
- 可选 `all-or-nothing=true` 用于财务等强一致批次；
- 导入预览不得触发浏览器或 Secret 读取；
- 重复导入用 `datasetDigest + batchIdempotencyKey` 去重。

### 3.3 行状态

```text
IMPORTED -> VALIDATED -> QUEUED -> LEASED -> RUNNING -> SUCCEEDED
        |             |                       -> BUSINESS_FAILED
        |             |                       -> TECHNICAL_FAILED
        |             |                       -> REPAIR_REQUIRED
        |             |                       -> SIDE_EFFECT_IN_DOUBT
        |             -> SKIPPED_DISABLED
        -> INVALID
```

`REPAIR_REQUIRED` 不是普通技术重试；它表示原 Flow/ObjectPack 与当前站点不再兼容，需要进入 RepairCase。

### 3.4 批次版本冻结与升级

BatchRun 创建时冻结 `flowVersion/objectPack/policy/runtime/browserRevision`。如果处理中产生新版 Flow，不能让剩余行静默切版。

支持三种显式策略：

| `versionRolloverPolicy` | 行为 |
| --- | --- |
| `pin-until-complete` | 全批继续旧版本；修复行留待新批次，默认 |
| `stop-and-requeue-remaining` | 停止领取新行，把未开始行生成子 Batch 并固定新版本 |
| `manual` | 等 Operator 审批哪些行、用哪个版本重排 |

已 `RUNNING/SUCCEEDED/SIDE_EFFECT_IN_DOUBT` 的行绝不自动迁移。新 Batch 保存 `parentBatchId`、旧/新 FlowVersion 和迁移原因。

## 4. 批量执行与间隔延迟

### 4.1 三层延迟

| 层级 | 配置 | 目的 |
| --- | --- | --- |
| Batch | `startupDelay`, `rowInterval`, `maxConcurrency` | 控制批次启动和行间节奏 |
| Flow | `stepDelayPolicy`, `navigationBudget` | 控制业务步骤之间的稳定等待 |
| Site/Identity | rate limit、cooldown、Circuit Breaker | 保护账号和第三方站点 |

示例：

```yaml
executionVariationProfile:
  id: ecommerce-readonly-default
  version: 1
  batch:
    startupDelayMs: {min: 1000, max: 5000, distribution: uniform}
    rowIntervalMs: {min: 8000, max: 20000, distribution: lognormal}
    maxConcurrencyPerIdentity: 1
  action:
    preActionDelayMs: {min: 120, max: 650, distribution: lognormal}
    postNavigationSettleMs: {min: 500, max: 2500, distribution: bounded}
  retry:
    initialBackoffMs: 2000
    multiplier: 2
    maxBackoffMs: 60000
    jitter: full
```

延迟不是固定 sleep 的堆积。Runner 优先等待可观察条件；变化延迟只用于：

- 行间冷却和站点限流；
- UI 动画、焦点切换和人类可接受交互节奏；
- 重试退避；
- 防止多个 Worker 同时击穿同一服务。

deadline 计算必须包含最大延迟预算。等待到 deadline 后不能继续执行不可逆动作。

### 4.2 Seed 与审计

- 测试环境允许固定 seed，保证失败可复现；
- 生产每个 BrowserSession 生成随机 `behaviorSeed`，只保存 hash/加密值和策略版本；
- 同一步骤重试使用派生 seed，避免重试轨迹完全相同，同时保持边界可审计；
- 变化参数不得由网页内容控制；
- Policy Engine 可以收紧范围，但 Agent/Flow 不能扩大站点上限。

## 5. Browser Identity 与执行变化

### 5.1 BrowserIdentityProfile

所谓“浏览器指纹”在本方案中建模为合法浏览器身份的稳定配置：

```json
{
  "identityProfileId": "bip_store_42",
  "browserAssetRef": "browser_store_42",
  "browserChannel": "chrome",
  "browserRevision": "pinned",
  "profileMode": "storage-state",
  "locale": "zh-CN",
  "timezone": "Asia/Shanghai",
  "viewport": {"width": 1440, "height": 900},
  "colorScheme": "light",
  "egressRef": "egress_cn_east_1",
  "changePolicy": "controlled-upgrade"
}
```

规则：

- 同一 Session 内完全稳定；
- 同一账号在策略窗口内保持浏览器版本、地区、时区和出口一致；
- 浏览器升级走 canary 和 Profile 兼容验证；
- 不随机切换 User-Agent、平台、GPU、字体、语言或出口；
- 不修改 `navigator.webdriver`，不伪造 Canvas/WebGL/Audio/插件等 Web API 指纹；
- 只使用真实浏览器自然产生的协议和系统特征。

### 5.2 InteractionVariationProfile

只在真实业务动作的安全范围内生成变化：

| 动作 | 可变化 | 不允许 |
| --- | --- | --- |
| mouse move/click | 路径曲率、持续时间、少量 overshoot 后回到目标 | 随机点击、移出允许窗口、改变目标 |
| typing | 字符间隔、分段输入、焦点后短暂停顿 | 故意输入敏感错字、剪贴板泄密 |
| scroll | 步长、惯性、停顿、确保目标进入 viewport | 无目的无限滚动、跨越页面边界 |
| wait | 有界分布 + 页面条件 | 用延迟掩盖失败或突破 deadline |
| tab/focus | 必要时有界切换 | 随机开页、触发未声明导航 |

不生成与业务无关的随机点击。可选的 idle pointer movement 只允许在 headed、低风险、无悬停副作用区域，并默认关闭。所有 Target 在动作前后仍需 actionability 和断言。

### 5.3 确定性与变化并存

```text
业务控制轨迹 = deterministic(FlowVersion, structured facts)
执行运动轨迹 = boundedVariation(profileVersion, sessionSeed, actionEnvelope)
```

重放测试比较业务控制轨迹、状态和结果，不要求鼠标坐标/毫秒时序逐字节相同。任何变化不得影响节点选择、Target 选择、输入值、输出和副作用决策。

## 6. 可插拔 Agent 自愈架构

### 6.1 两种接入模式

```mermaid
flowchart TB
    Failure["Run/Node failure"] --> Classify["Drift Classifier"]
    Classify --> Case["RepairCase + EvidenceBundle"]
    Case --> Broker["Repair Broker"]
    Broker --> Push["Push Adapter: HTTP/CLI/Worker"]
    Broker --> Pull["Pull Adapter: MCP Repair Server"]
    Push --> Claude["Claude / other hosted agent"]
    Push --> Codex["Codex worker"]
    Pull --> Cursor["Cursor / IDE Agent"]
    Pull --> Any["Any MCP-capable Agent"]
    Claude --> Proposal["RepairProposal"]
    Codex --> Proposal
    Cursor --> Proposal
    Any --> Proposal
    Proposal --> Validate["Static + Sandbox + Live Validation"]
    Validate --> Publish["New immutable FlowVersion"]
```

- **Push Adapter**：平台调用已部署的 Agent endpoint、CLI 或 Worker，适合无人值守修复。
- **Pull Adapter**：Codex、Claude、Cursor 等 Agent 主动连接 MCP，认领 RepairCase、受限探索并提交 Patch，适合 IDE/人工 Review 场景。

产品名称不是核心契约。平台只依赖 `RepairAgentAdapter`，每个 Agent 通过 Adapter 声明能力。

### 6.2 RepairAgentAdapter SPI

```typescript
interface RepairAgentAdapter {
  describe(): Promise<RepairAgentCapabilities>;
  start(caseRef: string, lease: RepairLease): Promise<RepairSessionRef>;
  getStatus(sessionRef: string): Promise<RepairAgentStatus>;
  cancel(sessionRef: string): Promise<void>;
  fetchProposal(sessionRef: string): Promise<RepairProposal>;
}

interface RepairAgentCapabilities {
  provider: string;
  adapterVersion: string;
  modes: Array<"locator" | "flow-segment" | "business-flow">;
  transports: Array<"mcp-pull" | "http-push" | "cli" | "worker">;
  supportsVision: boolean;
  supportsLiveBrowser: boolean;
}
```

Adapter 不能获得 Vault、raw CDP、Profile 文件或生产发布权限。需要浏览器时，只能使用 Repair Broker 发放的短期 Exploration lease 和类型化工具。

### 6.3 RepairCase

```json
{
  "repairCaseId": "rc_01J...",
  "tenantId": "tenant_a",
  "failedRunId": "run_01J...",
  "flow": {"id": "product-search-compare", "version": "1.2.0"},
  "failedNodeId": "submit-search",
  "error": {"code": "TARGET_NOT_FOUND", "class": "TARGET_DRIFT"},
  "evidenceBundleRef": "artifact://repair-evidence/sha256:...",
  "allowedPatchScopes": ["targets.search-submit"],
  "riskClass": "read-only",
  "repairBudget": {"maxTokens": 30000, "maxMinutes": 20},
  "baseFlowDigest": "sha256:...",
  "status": "OPEN"
}
```

EvidenceBundle 只包含最小必要信息：失败前后事件、相关 AOM/DOM 子树、脱敏截图裁剪、页面/Target fingerprint、候选定位器差异、已尝试恢复和原断言。禁止默认发送完整 Profile、Cookie、全量 HAR 或无关页面。

### 6.4 Agent 修复工具

MCP Pull 模式：

```text
rpa_repair_cases_list
rpa_repair_case_claim
rpa_repair_case_get
rpa_repair_session_acquire
rpa_repair_observe
rpa_repair_resolve_target
rpa_repair_act
rpa_repair_patch_submit
rpa_repair_validate
rpa_repair_publish
rpa_repair_case_release
```

`rpa_repair_act` 仍受 TaskSpec、allowed origins、action class 和 RepairCase scope 限制。默认只能在 sandbox identity 上进行只读观察；写动作需额外策略或人工批准。

### 6.5 RepairProposal

Agent 不提交任意代码，只提交结构化 Patch：

```json
{
  "repairCaseId": "rc_01J...",
  "baseFlowDigest": "sha256:...",
  "provider": "codex",
  "adapterVersion": "1.0.0",
  "proposalType": "locator",
  "patch": [
    {
      "op": "replace",
      "path": "/spec/targets/search-submit/strategies",
      "value": [
        {"type": "role", "role": "button", "accessibleName": "搜索"},
        {"type": "testId", "value": "search-submit"}
      ]
    }
  ],
  "rationale": "搜索按钮改为无 class 的可访问按钮。",
  "expectedAssertions": ["url.matches:/search"],
  "evidenceRefs": ["artifact://..."]
}
```

Patch 必须包含 `baseFlowDigest`，用 optimistic concurrency 防止两个 Agent 基于不同版本同时覆盖。Patch path 受 `allowedPatchScopes` 限制。

## 7. 自愈等级与发布策略

| 等级 | 执行者 | 变化范围 | Token | 发布 |
| --- | --- | --- | --- | --- |
| `L0` | Runner | 已发布备用 Target/Known Rule | 0 | 不产生新版 |
| `L1` | Repair Agent | 单 Target/页面兼容 Patch | 有 | 通过门禁后可自动发布只读 Patch |
| `L2` | Repair Agent | Flow segment 重探索 | 有 | stage/canary，通常需审批 |
| `L3` | Agent + Human | 业务 Flow/风险策略变化 | 有 | 强制人工 Review |
| `L4` | Human | 账号、授权、ToS 或未知提交 | 不定 | 不属于自动自愈 |

自愈流水线：

```mermaid
stateDiagram-v2
    [*] --> OPEN
    OPEN --> CLAIMED
    CLAIMED --> EXPLORING
    EXPLORING --> PROPOSED
    PROPOSED --> STATIC_VALIDATING
    STATIC_VALIDATING --> SANDBOX_VALIDATING
    SANDBOX_VALIDATING --> LIVE_CANARY
    LIVE_CANARY --> APPROVAL_REQUIRED
    LIVE_CANARY --> PUBLISHING: low-risk policy
    APPROVAL_REQUIRED --> PUBLISHING: approved
    PUBLISHING --> PUBLISHED
    PUBLISHED --> REQUEUING
    REQUEUING --> CLOSED
    STATIC_VALIDATING --> REJECTED
    SANDBOX_VALIDATING --> REJECTED
    LIVE_CANARY --> REJECTED
    CLAIMED --> OPEN: lease expired
```

### 7.1 新版 Flow 写入

绝不覆盖原版本。新版本元数据：

```json
{
  "flowId": "product-search-compare",
  "version": "1.2.1",
  "parentVersion": "1.2.0",
  "changeType": "repair",
  "repairCaseId": "rc_01J...",
  "repairProvider": "codex",
  "patchDigest": "sha256:...",
  "validationReportRef": "artifact://validation/sha256:...",
  "canaryReportRef": "artifact://canary/sha256:...",
  "createdBy": "repair-agent-adapter:codex",
  "approvedBy": "policy:auto-readonly-patch",
  "rollbackVersion": "1.2.0"
}
```

ObjectPack-only 改动通常提升 Patch 版本；增加兼容分支可为 Minor；输入输出或业务目标变化必须 Major。

### 7.2 失败 Run 与受影响行的恢复

已失败 Run 不原地热切换 FlowVersion。发布新版本后：

1. 根据 Effect Ledger 判定行是 `safe-to-retry / reconcile-first / manual`；
2. `safe-to-retry` 创建 `childRun`，固定新版本，从已验证 Checkpoint 恢复或重新开始；
3. `reconcile-first` 先查询外部业务结果，再决定是否创建 childRun；
4. `manual` 进入 HumanTask；
5. 未开始行按 Batch 的 `versionRolloverPolicy` 处理；
6. ResultRow 保存 `originalRunId/retryRunId/oldVersion/newVersion/repairCaseId`。

## 8. 自愈发布门禁

- `baseFlowDigest` 等于当前待修版本，Patch scope 合法；
- 无 Secret、任意脚本、新域名、无界循环或风险升级；
- 原输入/输出 Schema 兼容；
- 原成功样本和失败样本回归通过；
- Target 唯一性、actionability、Top-1 margin 和原业务断言通过；
- clean/warm Context、受支持浏览器版本通过；
- read-only canary 通过，且 Challenge/错误率未恶化；
- 新 Flow 正常重放仍满足其 `tokenMode`；
- 非只读、跨域、业务语义或风险策略变化必须人工审批；
- 新版本可回滚，旧版本和全部 provenance 保留。

## 9. 接口建议

### 9.1 模板与批次

```http
POST /v1/flows/{id}/versions/{version}/input-template
GET  /v1/input-templates/{id}/download?format=xlsx
POST /v1/input-datasets
GET  /v1/input-datasets/{id}/validation
POST /v1/batches
GET  /v1/batches/{id}
GET  /v1/batches/{id}/rows
POST /v1/batches/{id}/cancel
POST /v1/batches/{id}/requeue
GET  /v1/batches/{id}/result-dataset?format=xlsx
```

### 9.2 Agent 自愈

```http
GET  /v1/repair-adapters
POST /v1/repair-cases/{id}/claim
POST /v1/repair-cases/{id}/sessions
POST /v1/repair-cases/{id}/proposals
POST /v1/repair-proposals/{id}/validate
POST /v1/repair-proposals/{id}/publish
POST /v1/repair-cases/{id}/release
```

所有 claim 使用 lease + heartbeat；所有 publish 支持 idempotency key 和 optimistic concurrency。

## 10. ResultDataset

批次结束或按需导出结果表：

| 列 | 说明 |
| --- | --- |
| `_row_id` | 对应输入行 |
| `_status` | 行终态 |
| `_run_id` | 实际 Run |
| `_flow_version` | 该行固定版本 |
| `_attempts` | 技术执行次数 |
| `_started_at`, `_finished_at` | 执行窗口 |
| `_error_code`, `_error_message` | 脱敏错误 |
| `_repair_case_id` | 如触发自愈则关联 |
| `_evidence_ref` | 有权访问的证据引用 |
| `products` 或扁平业务列 | Flow Output Schema 生成 |

对于数组/嵌套输出，支持：

- `summary.xlsx`：一行对应一个 DatasetRow；
- `details` sheets：一对多明细表，用 `_row_id` 关联；
- `result.jsonl`：保留完整结构；
- 大数据集只返回 Artifact，不把全部结果放进 MCP/HTTP 响应。

## 11. 验收场景

1. Flow 发布后自动生成带 Schema、下拉校验和版本 digest 的 Excel 模板。
2. 一个含合法、非法、disabled、not-before 行的表格导入后，状态和错误精确到单元格。
3. 100 行 Batch 按并发、行间延迟、站点 rate limit 执行，输出可关联 ResultDataset。
4. 固定测试 seed 可复现动作时序；生产 seed 不改变业务控制轨迹和结果。
5. 同一 BrowserIdentityProfile 在 Session 内稳定；浏览器升级不会静默改变身份配置。
6. Mouse/typing/scroll 变化只发生在目标动作 envelope 内，不产生随机点击和额外导航。
7. 网站把搜索按钮改版后，行转 `REPAIR_REQUIRED` 并生成最小 RepairCase。
8. Codex Adapter 和一个标准 MCP Pull Agent 都能认领同类 Case、提交相同 Schema 的 Proposal。
9. 错误 Patch 在 static/sandbox 阶段被拒；合法 Patch 产生 `1.2.1`，旧 `1.2.0` 保留。
10. 新版发布后受影响只读行创建 childRun；下单后断连的行不自动重排。
11. Batch 中途发布新版时，剩余行严格遵守 `versionRolloverPolicy`，不静默混版。
12. ResultDataset 可追溯 input row、Run、FlowVersion、RepairCase、错误和证据。

## 12. 实施优先级

### P0

- InputTemplate XLSX/CSV 生成；
- Dataset 导入、Schema 校验、QueueItem 展开；
- BatchRun/ResultDataset；
- row interval、rate limit、single identity concurrency；
- BrowserIdentityProfile 和 bounded action variation；
- RepairCase、MCP Pull Adapter、结构化 locator Patch；
- static/sandbox validation 和 immutable Patch version。

### P1

- HTTP/CLI Push Adapter；
- Flow segment 重探索；
- live canary 与自动只读 Patch 发布；
- stop-and-requeue-remaining；
- Excel 一对多明细结果和大数据 Artifact；
- Adapter registry、预算和多 Agent 路由。

### P2

- 复杂 Schema 映射 UI；
- 多 Agent 竞标/交叉 Review；
- business-flow 级自愈；
- 跨站复用 SitePack 和统计学习式 Target 排序；
- 审批策略优化与自动回滚。
