# 02. 浏览器执行内核

## 1. 边界与原则

Browser Runtime 是独立基础设施，不嵌入每个 Agent 进程。Agent 只能获得受限 `sessionId` 和语义命令结果，不能获得 Playwright WebSocket、CDP 端点、Profile 路径、代理密码或宿主机任意文件访问。

本层提供无模型依赖的：

- 浏览器自动启动、探活、租约、回收、优雅关闭和强制清理；
- Browser/Context/Page/Profile 生命周期；
- 语义定位、可见动作、观察、提取、上传下载和证据；
- Checkpoint、故障分类、安全恢复和 HITL 原会话接管；
- 隔离、配额、网络出口、安全策略与观测。

“模拟真人”的技术定义是使用真实受支持浏览器、真实 UI 交互语义、合理节流、稳定会话和人工接管。它不意味着隐藏自动化身份、伪造设备指纹或绕过平台安全机制。

## 2. 架构

```mermaid
flowchart LR
    A["Flow Runner / Explorer"] --> G["Runtime Gateway"]
    G --> P["Policy & Risk Engine"]
    G --> O["Session Orchestrator"]
    O --> L["Lease & Profile Service"]
    O --> S["Scheduler"]
    S --> N["Browser Node Supervisor"]
    N --> B["BrowserServer / Browser Process"]
    B --> C["BrowserContext"]
    C --> W["Page / Worker / Download"]
    C --> E["Egress Gateway"]
    C --> F["Artifact Broker"]
    N --> T["Telemetry & Recovery"]
    P --> H["HITL Service"]
    H --> C
```

| 组件 | 职责 |
| --- | --- |
| `Runtime Gateway` | 身份认证、租户边界、限流、语义命令和 capability token |
| `Session Orchestrator` | 生命周期状态机、租约、Checkpoint、取消、恢复、回收 |
| `Scheduler` | 按引擎、隔离、Profile、出口、资源和亲和性选择节点 |
| `Node Supervisor` | 启动、探活、关闭、kill、Reaper、资源监控 |
| `Driver Adapter` | Playwright 默认，CDP/BiDi 受控适配 |
| `Lease & Profile Service` | Profile 独占租约、fencing token、快照和加密 |
| `Artifact Broker` | 上传暂存、下载扫描、校验、隔离和发布 |
| `Egress Gateway` | 代理 Secret、域策略、SSRF 防护和稳定出口 |
| `HITL Service` | 挑战检测、暂停、可视接管、超时和恢复确认 |
| `Telemetry & Recovery` | Trace、截图、语义快照、指标、分类与恢复 |

## 3. 运行时层级

```text
BrowserNode
  BrowserInstance
    BrowserContext / UserContext
      Page
      Worker
      Download
```

`BrowserAsset` 是控制平面的逻辑身份；`BrowserInstance` 是 Worker 上的进程；`BrowserContext` 是一次 Run 的默认会话隔离；`Page` 是流程使用的窗口。四者不可混用一个 `session` 概念。

### 3.1 隔离等级

| 等级 | 场景 | 边界 |
| --- | --- | --- |
| `context` | 同租户、低敏只读任务 | 共用进程，每 Run 独立 Context |
| `process` | 跨租户、登录态或写操作 | 每租户/身份独立进程或容器 |
| `dedicated-node` | 高敏、受监管、插件/证书依赖 | 独立 VM/节点 |

MVP 中跨租户必须至少进程隔离；不能仅依赖 Context 作为所有场景的安全边界。

### 3.2 身份模式

| 模式 | 用途 | 规则 |
| --- | --- | --- |
| `ephemeral` | 匿名或临时任务 | Run 结束即销毁 |
| `storage-state` | Cookie/LocalStorage/IndexedDB 登录态 | 加密、TTL、租户/域绑定 |
| `persistent-profile` | 复杂 SSO、扩展、Service Worker | 独占写租约、clean snapshot |
| `live-handoff` | 登录、CAPTCHA、MFA 人工接管 | 保持同一进程、Context、出口 |

禁止使用人类日常 Chrome 默认 Profile。建议“身份级主 Profile -> Job 级只写克隆/快照 -> 成功后按策略合并或丢弃”。同一 Profile 同时只能有一个活动写租约。

浏览器身份另用版本化 `BrowserIdentityProfile` 固定真实浏览器 channel/revision、Profile mode、locale、timezone、viewport 和合法 egress。它追求配置一致性，不修改 `navigator.webdriver`，也不伪造 Canvas/WebGL/Audio/字体/插件等指纹。

## 4. 协议选择

| 协议 | 定位 | V1 决策 |
| --- | --- | --- |
| Playwright Protocol | 跨浏览器、Locator、Context、Trace 完整 | 默认 |
| CDP | Chromium 特有低层能力 | Node 内部白名单后备 |
| WebDriver BiDi | 标准化双向协议 | 预留 Adapter，按 capability 启用 |
| Classic WebDriver | 遗留兼容 | 非首选 |

Playwright 官方说明 `connectOverCDP` 仅支持 Chromium，且保真度低于原生 `connect`。W3C WebDriver BiDi 仍是 Working Draft，不能把其不稳定细节写进 Flow IR。Flow 只引用平台语义能力，由 Adapter 做 capability negotiation。

远程 Playwright Client/Server 固定相同 major/minor 版本。浏览器控制端点只监听 loopback 或受 mTLS 保护的内部网络，绝不暴露给 Agent 网络。

## 5. 生命周期状态机

```mermaid
stateDiagram-v2
    [*] --> ALLOCATING
    ALLOCATING --> STARTING
    STARTING --> READY
    READY --> LEASED
    LEASED --> RUNNING
    RUNNING --> CHECKPOINTING
    CHECKPOINTING --> RUNNING
    RUNNING --> PAUSED_HITL
    PAUSED_HITL --> RUNNING
    RUNNING --> RECOVERING: disconnected
    RECOVERING --> RUNNING: safe checkpoint
    RECOVERING --> UNKNOWN_COMMIT: unsafe write
    RUNNING --> DRAINING
    DRAINING --> STOPPING
    STOPPING --> TERMINATED
    STARTING --> DEGRADED
    RUNNING --> QUARANTINED
    UNKNOWN_COMMIT --> PAUSED_HITL
```

### 5.1 启动

`AcquireSession` 可以冷启动，也可从相同租户和信任域的 warm pool 分配。进入 `READY` 必须满足：

- 进程存活且协议握手成功；
- 浏览器 revision 和 Driver capability 符合 Flow 要求；
- 可以创建、操作和关闭一个空白 Context；
- 出口探活、DNS 和时间同步正常；
- CPU、内存、磁盘和文件描述符在水位内；
- Profile 租约和 fencing token 有效；
- 安全策略和配置 digest 与 Job 固定版本一致。

### 5.2 关闭

严格顺序：

1. 停止接收新命令和租约；
2. 等待活动命令结束或到达 deadline；
3. 完成下载、Trace、HAR 和事件刷盘；
4. 保存允许的 storage state/Profile clean snapshot；
5. 关闭 Page 和 Context；
6. 优雅关闭 BrowserServer；
7. 超时后 kill 进程组；
8. 清理临时目录、锁、端口和租约；
9. 上报 termination reason。

浏览器按 `idleTTL`、`maxAge`、资源水位、版本升级和安全撤销进入 `DRAINING`。节点重启后 Reaper 扫描无有效租约的进程、Profile lock 和 staging 目录。

所有内部命令携带 `generation`/fencing token，旧 Worker 在租约转移后必须拒绝执行。

## 6. 观察与动作

### 6.1 Agent Observation Model

Explorer 不应持续读取完整 DOM。Runtime 生成紧凑 `AOM`：

```json
{
  "page": {"url": "...", "title": "...", "fingerprint": "..."},
  "regions": [{"role": "main", "name": "搜索结果"}],
  "interactive": [
    {
      "ref": "e17",
      "role": "textbox",
      "name": "搜索商品",
      "visible": true,
      "enabled": true,
      "valueType": "text"
    }
  ],
  "facts": {"resultCount": 48, "hasNextPage": true},
  "alerts": []
}
```

AOM snapshot 有版本号；原子动作必须引用 snapshot 和 Target，页面变化导致版本过期时重新观察。

### 6.2 动作原语

V1：`navigate`、`observe`、`resolve`、`click`、`setValue`、`press`、`select`、`scroll`、`upload`、`download`、`extract`、`assert`、`screenshot`。

- 可见交互走 Playwright Locator/actionability，不用 JS 直接点击或填表。
- `evaluate` 只允许受限、只读的观察与提取模板。
- 等待基于可观察状态、事件和断言，不用固定 sleep 作为主同步手段。
- 必要的节流和操作间隔由站点策略决定，随机抖动有边界且可复现配置。

### 6.3 ExecutionVariationProfile

确定性 Runner 可以绑定版本化变化策略：

```text
业务控制轨迹 = deterministic(FlowVersion, structured facts)
运动与等待轨迹 = boundedVariation(profileVersion, sessionSeed, actionEnvelope)
```

- Batch/行级：startup delay、row interval、per-identity concurrency；
- 动作级：pre-action delay、鼠标路径曲率/持续时间、typing cadence、scroll step；
- 重试级：指数 backoff 和 jitter；
- 测试使用固定 seed，生产每 Session 生成并审计 seed；
- 禁止随机点击、额外导航、随机切换指纹/出口或用延迟掩盖失败；
- Site/Identity rate limit 始终高于 Flow/Agent 自定义范围。

详细字段与验收见 [08 专题规格](./08-batch-replay-and-agent-healing.md#4-批量执行与间隔延迟)。

## 7. Checkpoint 与恢复

Checkpoint 保存：

- `flowVersion`、已确认节点、任务变量和 Effect Ledger 摘要；
- 当前 URL、页面角色、业务实体 ID、语义页面 fingerprint；
- `storageStateRef` 或 `profileSnapshotRef`；
- 已发布 artifact、未完成下载和写操作状态；
- `egressRef`、浏览器版本、Context 配置和 policy digest。

不保存 DOM Handle、CDP Target Handle、JS Heap、未完成 Promise 或鼠标位置。

恢复规则：

| 情况 | 行为 |
| --- | --- |
| 观察、GET、可验证导航失败 | 最多 2 次分类退避重试 |
| 有幂等键且可查询结果的写操作 | 先 reconcile，确认未发生后重试 |
| 下单/支付/删除/发送后断连 | `UNKNOWN_COMMIT`，禁止盲重试 |
| CAPTCHA/登录超时 | 保持同一 live Context，进入 HITL |
| 浏览器崩溃 | 从最近安全 Checkpoint 新建进程/Context |
| Profile 异常退出 | 回退最近 clean snapshot，原目录隔离检查 |

## 8. 上传、下载与工件

### 8.1 下载

- 触发前注册 Download waiter。
- 下载进入 Run 私有 staging，以服务生成 UUID 保存，不信任站点文件名。
- 校验大小、MIME、扩展名、SHA-256 并做恶意文件扫描。
- 扫描通过后发布为不可变 `artifactRef`，再关闭 Context。
- 禁止自动执行下载文件或写入 Agent 指定的任意绝对路径。

### 8.2 上传

- Agent/Flow 只能传同租户 `artifactRef`。
- Broker 校验 MIME、大小、扫描状态、TTL、用途和租户归属。
- 文件以只读方式映射到本 Run staging。
- 拒绝宿主绝对路径、符号链接、设备文件、跨 Run/跨租户引用。

## 9. 网络与出口

- Flow 使用 `egressRef`，代理 Secret 只由 Egress Gateway 注入。
- 同一登录会话保持稳定出口；出口故障的策略切换必须审计。
- 禁止通过代理池或账号轮换规避限流、封禁或地域限制。
- 阻断 loopback、RFC1918、link-local、云元数据和危险 scheme；每次重定向后重新校验。
- `ignoreHTTPSErrors` 默认关闭，只能对开发环境显式 allowlist。
- locale、timezone、viewport 与合法业务地区保持稳定，用于正确呈现而非伪造身份。
- 域名级 rate limiter、并发上限、退避和 Circuit Breaker 由 Control Plane 下发。

## 10. CAPTCHA、风控与 HITL

统一错误：

```text
CAPTCHA
RISK_CHALLENGE
AUTH_EXPIRED
CONSENT_REQUIRED
ACCESS_DENIED
RATE_LIMITED
SITE_CHANGED
NETWORK_TRANSIENT
BROWSER_CRASH
UNKNOWN_COMMIT
POLICY_BLOCKED
```

流程：

1. 发现挑战后立即停止自动点击和输入。
2. 保存截图、URL、AOM/DOM 摘要、响应状态和最后动作。
3. 转 `PAUSED_HITL`，冻结同一租约、Profile 和出口。
4. 生成一次性、短 TTL、最小权限的 handoff token。
5. 人类在隔离流式窗口中处理，不获得底层控制端点。
6. 完成后运行恢复断言，再交回 Runner。
7. TTL 到期则安全关闭，不自动换环境继续尝试。
8. 明确 `ACCESS_DENIED` 或反复 `RATE_LIMITED` 时打开域名/账号 Circuit Breaker。

## 11. Runtime API

```http
POST /v1/runtime/sessions
POST /v1/runtime/sessions/{id}/heartbeat
POST /v1/runtime/sessions/{id}/commands
POST /v1/runtime/sessions/{id}/checkpoints
POST /v1/runtime/sessions/{id}/handoffs
POST /v1/runtime/sessions/{id}/resume
POST /v1/runtime/sessions/{id}/release
GET  /v1/runtime/sessions/{id}
GET  /v1/runtime/sessions/{id}/events
```

命令信封：

```json
{
  "commandId": "cmd_...",
  "runId": "run_...",
  "nodeId": "submit",
  "attempt": 1,
  "generation": 7,
  "kind": "click",
  "idempotency": "conditioned",
  "deadlineMs": 30000,
  "policyToken": "cap_...",
  "variationProfileRef": "ecommerce-readonly-default@1",
  "behaviorSeedRef": "seed_...",
  "precondition": {},
  "postcondition": {},
  "payload": {"targetRef": "search-submit"}
}
```

响应统一为 `status/facts/artifacts/metrics/error`。所有 Acquire、Release、Checkpoint 和 Close API 必须幂等。

## 12. Runtime SLO

| 指标 | V1 目标 |
| --- | --- |
| Control API 可用性 | 99.9% / 月 |
| warm Acquire | p95 <= 2 秒 |
| cold Acquire | p95 <= 15 秒 |
| 浏览器断连检测 | p99 <= 5 秒 |
| 孤儿进程回收 | <= 60 秒 |
| 优雅 Release | p95 <= 10 秒 |
| 强制终止上限 | <= 30 秒 |
| 可恢复幂等任务恢复成功率 | >= 95% |
| 恢复至最近 Checkpoint | p95 <= 30 秒 |
| HITL 通知 | p95 <= 5 秒 |
| 已完成下载发布成功率 | >= 99.99% |
| 跨租户状态泄漏 | 0 |
| 有效步骤 Trace 关联率 | 100% |

站点任务成功率不作为 Runtime 单独 SLO；它同时受 Flow、外部站点、账号、网络和风控影响，应由端到端产品 SLI 统计。
