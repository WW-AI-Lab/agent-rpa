# 03. RPA 控制平面

## 1. 为什么不能只做 Browser Harness

Browser Harness 能让一个 Agent 操作一个浏览器，但 RPA 底座还必须回答：谁可以运行什么版本、用哪个身份、在什么机器、什么时候运行、失败后能否重试、是否重复产生业务副作用、证据保存多久、怎样停止和回滚。

这些是成熟 RPA 的核心，不应交给 Prompt 或单个 Agent 临时决定。

## 2. 控制平面模块

```mermaid
flowchart TB
    API["API / MCP Gateway"] --> CAT["Capability Catalog"]
    API --> JOB["Job Service"]
    API --> FLOW["Flow Registry"]
    API --> DATA["Dataset / Batch Service"]
    API --> REPAIR["Repair Broker"]
    FLOW --> REL["Release Manager"]
    DATA --> Q
    REPAIR --> REL
    JOB --> ORCH["Durable Orchestrator"]
    Q["Transaction Queue"] --> ORCH
    TR["Trigger Service"] --> ORCH
    ORCH --> SCH["Worker Scheduler"]
    SCH --> WR["Worker Registry"]
    SCH --> BA["BrowserAsset Registry"]
    ORCH --> SEC["Asset / Secret / Identity Broker"]
    ORCH --> POL["Policy / Approval"]
    ORCH --> HITL["HITL Broker"]
    ORCH --> AUD["Audit / Evidence Index"]
    ORCH --> OBS["Observability"]
```

| 模块 | 责任 |
| --- | --- |
| `Capability Catalog` | 让 Agent 按业务能力发现已发布 Flow 或发起探索 |
| `Flow Registry` | 保存 FlowDefinition、不可变版本、ObjectPack、TestPack 和别名 |
| `Release Manager` | dev/stage/prod、审批、canary、active alias、回滚和撤销 |
| `Job Service` | Run 创建、查询、取消、重试、状态和结果 |
| `Dataset/Batch Service` | 生成 InputTemplate、导入/校验 Dataset、创建 Batch 和导出 ResultDataset |
| `Transaction Queue` | 业务事务、租约、优先级、SLA、重试链和幂等 reference |
| `Trigger Service` | 时间、队列、事件、API 触发 |
| `Durable Orchestrator` | 长运行状态、HITL 等待、恢复、补偿和历史重放 |
| `Worker Scheduler` | 资源、隔离、身份、浏览器版本、出口和亲和性调度 |
| `BrowserAsset Registry` | 可调度的长期浏览器身份和 Profile 策略 |
| `Asset/Secret/Identity Broker` | 配置、凭据、Cookie/Profile、执行身份分离 |
| `Policy/Approval` | 域名、动作、数据、风险和人工批准门禁 |
| `Repair Broker` | RepairCase lease、Agent Adapter、Patch 校验、发布和失败行重排 |
| `Audit/Evidence` | 控制面变更、Secret 访问、Run 事件和浏览器证据 |

## 3. Job 与状态

一次 Job 永远固定以下版本，不允许运行中跟随 `latest`：

```text
flowVersion
objectPackDigest
sitePackDigests
policyVersion
runtimeVersion
browserRevision
inputDigest
```

建议状态：

```mermaid
stateDiagram-v2
    [*] --> CREATED
    CREATED --> QUEUED
    QUEUED --> DISPATCHING
    DISPATCHING --> ACQUIRING_SESSION
    ACQUIRING_SESSION --> STARTING_BROWSER
    STARTING_BROWSER --> PRECHECK
    PRECHECK --> RUNNING
    RUNNING --> WAITING_EXTERNAL
    RUNNING --> WAITING_HUMAN
    RUNNING --> RETRY_BACKOFF
    RUNNING --> RECOVERING
    WAITING_EXTERNAL --> RUNNING
    WAITING_HUMAN --> RUNNING
    RETRY_BACKOFF --> RUNNING
    RECOVERING --> RUNNING
    RUNNING --> SUCCEEDED
    RUNNING --> FAILED
    RUNNING --> SIDE_EFFECT_IN_DOUBT
    CREATED --> POLICY_BLOCKED
    QUEUED --> CANCELLED
    RUNNING --> CANCELLING
    CANCELLING --> CANCELLED
    RUNNING --> TIMED_OUT
```

不要用一个笼统 `running` 覆盖等待人工、退避、恢复和未知提交状态。运营人员必须能直接知道阻塞原因和下一责任人。

Stop 与 Kill 要分开：

- `Stop`：发出协作取消，Runner 在安全边界完成当前原子动作、刷盘、Checkpoint、释放 Session。
- `Kill`：超时或安全事件时立即终止 Worker；有副作用节点可能进入 `SIDE_EFFECT_IN_DOUBT`。

## 4. Transaction Queue

QueueItem 是批量 RPA 的业务事务，不等同于基础设施消息。

### 4.1 数据

```json
{
  "id": "qi_...",
  "queueId": "orders-export",
  "reference": "merchant-42:2026-07-10",
  "idempotencyKey": "...",
  "payloadRef": "blob://...",
  "priority": 50,
  "notBefore": "2026-07-10T01:00:00Z",
  "deadline": "2026-07-10T03:00:00Z",
  "flowVersion": "order-export@2.3.1",
  "identityRef": "identity_store_42",
  "attempt": 0,
  "maxAttempts": 3,
  "leaseOwner": null,
  "leaseUntil": null,
  "fencingToken": 0,
  "checkpointRef": null
}
```

### 4.2 状态

```text
NEW -> LEASED -> IN_PROGRESS -> SUCCESSFUL
                            -> BUSINESS_FAILED
                            -> TECHNICAL_FAILED -> RETRY_SCHEDULED -> LEASED
                            -> ABANDONED
                            -> SIDE_EFFECT_IN_DOUBT
```

成熟 RPA 的可复用规则：

- Queue 级 `reference` 可要求唯一，阻止重复业务事务。
- Queue 输入/输出使用 JSON Schema。
- 使用 lease + heartbeat + fencing token，不依赖永久锁。
- 交付语义是 at-least-once；浏览器外部副作用靠幂等键和核验。
- `BusinessFailed` 默认不重试，例如商品不存在或订单状态不允许。
- `TechnicalFailed` 才按策略退避重试，例如浏览器崩溃或网络瞬断。
- `Abandoned` 由租约失联和超时产生，可按策略重入队。
- 每个事务保存 retry chain，不能把重试伪装成新任务。

UiPath Queues 的唯一 reference、Schema、SLA、重试链和事务异常分类值得沿用，而 UI 和 Studio 形式不需要沿用。

### 4.3 InputDataset、BatchRun 与 ResultDataset

Flow 发布生成 `InputTemplate`。导入 Excel/CSV/JSONL 后形成不可变 `InputDataset`，每个合法且 enabled 的 `DatasetRow` 展开为一个 QueueItem。BatchRun 固定 FlowVersion 和 `versionRolloverPolicy`，ResultDataset 汇总每行输出、错误、Run、FlowVersion、RepairCase 和证据。

- 默认一行一个业务事务和独立幂等键；
- 行级 `_not_before`、priority、BrowserAsset 进入调度元数据；
- 表格公式、宏和任意脚本不执行；
- Secret 只允许引用 Vault/Identity 别名；
- 处理中发布新版时，剩余行不得静默混版；
- 完整模型见 [08 专题规格](./08-batch-replay-and-agent-healing.md#3-dataset-与-batchrun)。

## 5. Trigger 与调度

V1 支持：

| 类型 | 示例 | 关键语义 |
| --- | --- | --- |
| `time` | 每天 09:00 导出报表 | 时区、DST、missed-run、日历 |
| `queue` | 新订单进入后处理 | 聚合窗口、背压、资源复检 |
| `event` | webhook/业务事件 | 去重、签名、顺序和过期 |
| `api` | Agent/系统主动启动 | 幂等请求、调用身份、同步/异步 |

调度约束：

- tenant、Flow、站点、账号、BrowserAsset 多级并发上限；
- priority + aging，防止低优先级饥饿；
- deadline/SLA 感知调度；
- identity/Profile 独占与 node affinity；
- 域名 rate limiter 和 Circuit Breaker；
- Worker draining、维护窗口和版本滚动升级；
- 重复 Trigger 的幂等键和 missed-run 策略；
- backpressure 必须反映为 `QUEUED_RESOURCE`，不能无限启动浏览器。
- Batch 的 startup delay、row interval、identity cooldown 和站点 rate limit 共同决定领取时间；延迟预算计入 deadline。

## 6. 异常分类与恢复阶梯

| 分类 | 示例 | 默认处理 |
| --- | --- | --- |
| `Business` | 无结果、状态不允许、库存不足 | 不重试，输出业务失败 |
| `TransientApplication` | 临时 5xx、页面未稳定 | 有界退避 |
| `EnvironmentSession` | 浏览器崩溃、节点失联 | Context/Browser/Worker 恢复 |
| `Auth` | 登录过期、MFA | 刷新授权或 HITL |
| `TargetDrift` | 元素消失、页面改版 | 备用 Target -> RepairCase |
| `PolicyChallenge` | CAPTCHA、访问拒绝、限流 | 暂停/停止，不绕过 |
| `UnknownCommit` | 写动作后连接中断 | reconcile 或人工 |
| `PolicyBlocked` | 未授权域、敏感数据外发 | fail closed |

恢复阶梯：

```text
动作级安全重试
-> 重新定位/等待/刷新
-> 最近 Checkpoint
-> 重建 Context
-> 重启 Browser
-> 迁移 Worker
-> Known Repair Rule
-> Agent Repair Candidate
-> HITL / 人工处置
```

每一级都有最大次数和总时间预算。升级不能重置总预算，避免无限恢复循环。

## 7. Asset、Secret、Identity 与 BrowserAsset

### 7.1 四类对象

| 类型 | 示例 | 存储与暴露 |
| --- | --- | --- |
| `ConfigAsset` | 区域、店铺 ID、导出格式 | Control Plane，可给 Agent 只读别名/值 |
| `CredentialSecret` | 密码、API key、TOTP seed | Vault，只给 Runner 短期 handle |
| `IdentityState` | Cookie、storage state、证书、Profile | 加密 Profile Store，只给 Runtime ref |
| `ExecutionIdentity` | tenant/user/service account | IAM/RBAC，参与审计和策略 |

Agent/LLM 只能看到别名、用途、授权状态和必要的非敏感元数据。

### 7.2 BrowserAsset

```json
{
  "id": "browser_store_42",
  "displayName": "店铺 42 运营浏览器",
  "description": "已授权用于订单导出，只允许 merchant.example.com",
  "tenantId": "tenant_a",
  "identityRef": "identity_store_42",
  "profileMode": "storage-state",
  "browserEngine": "chromium",
  "egressRef": "egress_cn_east_1",
  "allowedOrigins": ["https://merchant.example.com"],
  "isolation": "process",
  "confirmBeforeUse": false,
  "maxConcurrentLeases": 1,
  "status": "AVAILABLE"
}
```

状态：

```text
PROVISIONING -> AVAILABLE -> LEASED -> AVAILABLE
AVAILABLE -> AUTH_REQUIRED -> AVAILABLE
AVAILABLE -> DRAINING -> DISABLED
LEASED -> QUARANTINED
```

Profile、账号和出口默认保持稳定绑定，不能为绕过风控自动轮换。

## 8. Release 与版本治理

FlowPackage 是不可变、签名的发布物。环境路径：

```text
DRAFT -> VALIDATED -> DEV -> STAGE -> CANARY -> PROD
```

发布规则：

- `active` 是可变 alias，Job 创建时解析为固定版本；
- 生产 Job 永不直接引用 `latest`；
- Patch/Minor/Major 语义由 Flow contract 决定；
- 保留至少一个可立即回滚版本；
- canary 按租户、BrowserAsset 或流量百分比分配；
- 撤销版本后新 Job 拒绝使用，运行中 Job 按风险策略 Stop 或完成；
- runtime/browser 兼容矩阵属于包元数据；
- 发布审批和签名 provenance 写入 Audit。
- 自愈发布必须记录 `parentVersion/repairCase/provider/patchDigest/validation/canary/rollback`，不能覆盖旧 Flow。
- 失败 Run 不热切新版；根据 Effect Ledger 创建 child Run，或按 Batch `versionRolloverPolicy` 重排未开始行。

## 9. RBAC、ABAC 与租户边界

角色建议：

```text
PlatformAdmin
TenantAdmin
FlowAuthorAgent
FlowReviewer
Operator
CredentialManager
Auditor
HITLResponder
ServiceCaller
```

权限不是只看角色，还要结合：tenant、environment、Flow、BrowserAsset、domain、action class、data classification、time window 和 approval state。

典型规则：

- `ServiceCaller` 可运行已发布只读 Flow，不能开启探索。
- `FlowAuthorAgent` 可创建 candidate，不能自批高风险生产发布。
- `CredentialManager` 可配置 Secret，不应能在日志或 UI 读取明文。
- `HITLResponder` 只能接管被分配的 Session，token 到期立即失效。
- 跨租户任何 Flow、Artifact、Profile、Queue 和事件读取均 fail closed。

## 10. HITL 与 Action Center

HITL 不是临时弹窗，而是持久 HumanTask：

```json
{
  "id": "ht_...",
  "runId": "run_...",
  "type": "CAPTCHA|MFA|APPROVAL|AMBIGUITY|UNKNOWN_COMMIT",
  "assigneePolicy": "role:HITLResponder AND tenant:tenant_a",
  "expiresAt": "...",
  "contextRef": "artifact://redacted-context",
  "allowedResponses": ["resume", "reject", "confirm-committed", "confirm-not-committed"]
}
```

所有 HumanTask 都有 SLA、升级、一次性响应、审计、过期动作和 Run 状态映射。人工接管前后必须重新校验页面和业务状态。

## 11. 审计、证据与观测

### 11.1 四类审计

1. 控制面：Flow、Trigger、Queue、Policy、Asset、Role 的增删改发布。
2. Secret：谁、何时、以哪个 Run/Node、向哪个 origin 请求了哪个 Slot。
3. 执行：Job、Node、Action、Target、Assertion、Retry、Checkpoint、Effect。
4. 浏览器证据：截图、AOM/DOM、Trace、HAR 元数据、下载和人工接管。

每条执行事件至少关联：

```text
tenantId / runId / nodeId / attempt / traceId
flowVersion / objectPackDigest / policyVersion / runtimeVersion
browserRevision / identityRefHash / egressRefHash
targetStrategy / precondition / postcondition / errorClass
```

### 11.2 数据保留

- 默认按数据分类和租户策略设置 TTL。
- 截图、DOM、HAR 和 Trace 在落盘前脱敏；密码框和 Secret 永不采集。
- 高基数值如完整 URL、user ID 不直接作为 OTel metric label。
- Artifact 使用内容寻址、加密、不可变元数据和访问审计。
- 删除租户数据时同时处理数据库、对象存储、Profile 快照和备份策略。

### 11.3 运营视图

必须具备：Job 实时状态、Queue/SLA、Worker/Browser 资源、挑战率、错误分类、Flow 版本质量、Target 命中率、Token-free 比例、RepairCase、HITL 待办和 Secret/Policy 告警。

## 12. 技术实现建议

V1 采用 durable workflow engine 管理长等待、重试、HITL 和 History Replay，避免自行实现分布式状态机的全部边界。业务 Queue 仍单独建模，不能把 workflow task queue 当成 RPA 事务队列。

建议边界：

- PostgreSQL：控制面事实、Queue、Flow 元数据、Event 索引。
- Temporal：Run 编排、Activity、Timer、Signal、History Replay。
- S3/MinIO：Artifact、Trace、截图、下载、FlowPackage blob。
- Vault/KMS：Secret、Profile encryption key、短期 handle。
- OpenTelemetry：traces、metrics、logs 和 context propagation。

若 MVP 不采用 Temporal，也必须复制其核心语义：确定性 orchestration、外部副作用 Activity 化、事件历史、版本化和幂等 Activity。
