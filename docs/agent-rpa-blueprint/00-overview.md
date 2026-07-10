# 00. 总体蓝图

## 1. 问题定义

传统 RPA 以人类为流程作者：人在 Studio 中录制、拖拽或编写脚本，Robot 负责执行，Orchestrator 负责治理。本系统把流程作者替换成 Agent，但保留成熟 RPA 中不可删除的控制与执行职责。

目标体验：

```text
人类：在某电商平台搜索“机械键盘”，比较 5 个候选的价格、评价和配送信息。
Agent：理解目标 -> 选择已授权浏览器身份 -> 首次探索 -> 产出比较结果
平台：把成功轨迹编译、回归验证并发布为 flow 商品比较/v3
后续：输入新关键词 -> 确定性重放 -> 产出结构化结果，正常路径不调用 LLM
```

内部不能把这个体验简化为“LLM 循环截图和点击”。完整系统必须解决：

- 浏览器进程、Context、Profile、页面、下载与网络的生命周期；
- 新任务探索、目标解析、动作验证和流程编译；
- 页面变化、网络抖动、登录失效、弹窗和部分成功的恢复；
- 队列、并发、租约、优先级、SLA、调度和 Worker 池；
- 凭据、Cookie、身份、代理/出口、敏感输入和审计；
- 流程版本、对象版本、测试、审批、canary 和回滚；
- Agent、Skills、MCP 与其他调用方的稳定接口；
- 验证码、MFA、风险动作和未知状态的人机协作。

## 2. 目标与非目标

### 2.1 目标

1. 用户只提供自然语言目标、业务输入和必要授权，不需要录制、拖拽编排或写脚本。
2. Agent 能启动/取得浏览器、探索页面、完成任务、验证结果并自动沉淀可重放流程。
3. 已发布流程在页面未漂移时由确定性 Runner 重放，做到 `llm_mode=never`。
4. 具备成熟 RPA 的 Queue、Trigger、Asset、Credential、Job、Release、RBAC、Audit、HITL 能力。
5. 同一流程可以被 Codex、其他 Agent、Skill、MCP 客户端或业务系统调用。
6. 浏览器会话可以本地、容器或远程运行，并且自动启动、健康检查、回收和恢复。
7. 对每一步提供证据、断言和可解释失败原因，防止“页面点过了就算成功”。
8. Flow 发布后可以自动生成参数表模板，批量导入后按行形成可追踪的事务和结果表。
9. 页面改版可以通过 Claude、Codex、Cursor 或其他 Agent 的可插拔接口修复，并发布为可回滚的新 FlowVersion。

### 2.2 非目标

- 不做面向普通用户的流程录制器或低代码 Studio 作为首要入口。
- 不把 LLM 作为生产 Job 的逐步执行引擎。
- 不承诺任意网站都能自动化，也不承诺永不被识别或拦截。
- 不破解 CAPTCHA、滑块、MFA，不规避访问控制、限流、封禁或付费墙。
- 不把 raw CDP、任意 JavaScript 执行或 Secret 明文暴露给普通 Agent。
- 不在 MVP 同时覆盖浏览器、桌面、移动端和 Citrix；先把浏览器执行面做深。

## 3. 从传统 RPA 到 Agent-native RPA

| 传统 RPA | 保留的责任 | Agent-native 实现 |
| --- | --- | --- |
| Studio / Recorder | 流程建模、对象捕获、调试、打包 | `Intent Planner + Explorer + Flow Compiler + Validator` |
| Object Repository | 稳定识别应用、页面和控件 | Agent 自动生成并维护 `ObjectPack` |
| Robot / Bot Runner | 确定性动作、应用生命周期、日志 | `Browser Worker + Browser Supervisor + Flow Runner` |
| Orchestrator / Control Room | Job、Queue、Trigger、Asset、权限、审计 | `RPA Control Plane`，基本完整保留 |
| Assistant / Attended Robot | 人工触发、接管、异常处理 | `HITL Broker + Live Takeover` |
| Package / Process | 发布、版本、回滚 | 签名且不可变的 `FlowPackage` |
| REFramework | 事务、异常分类、重试、恢复 | `Transaction Runner + Recovery Ladder + Checkpoint` |

关键结论：被替换的是“人工建流程”，不是 RPA 控制平面、确定性执行器或治理能力。

## 4. 分层架构

```mermaid
flowchart TB
    Human["人类 / 业务系统"] --> Host["Agent Host: Codex / 其他 Agent"]
    Host --> Skill["Skills / MCP Client"]
    Skill --> Gateway["Agent Gateway"]

    subgraph AP["Agent Plane"]
      Gateway --> Intent["Intent & Policy Planner"]
      Intent --> Explorer["Autonomous Explorer"]
      Explorer --> Compiler["Flow Compiler"]
      Compiler --> Validator["Validator / Test Generator"]
      Healer["Drift Analyzer / Repair Agent"] --> Compiler
    end

    subgraph CP["RPA Control Plane"]
      Registry["Flow & Object Registry"]
      Orchestrator["Job / Queue / Trigger Orchestrator"]
      Asset["Asset / Identity / Secret Broker"]
      Policy["Policy / Approval / RBAC"]
      HITL["HITL Broker / Live Takeover"]
      Audit["Audit / Evidence / Observability"]
    end

    subgraph EP["Execution Plane"]
      Scheduler["Worker Scheduler / Lease Manager"]
      Runner["Deterministic Flow Runner"]
      Browser["Browser Supervisor"]
      Action["Semantic Action Runtime"]
      Observe["AOM / DOM / Network Observer"]
    end

    subgraph DP["Data Plane"]
      PG["PostgreSQL"]
      Obj["S3 / MinIO Artifacts"]
      Vault["Vault / KMS"]
      OTel["OpenTelemetry Backend"]
    end

    Validator --> Registry
    Gateway --> Orchestrator
    Registry --> Orchestrator
    Orchestrator --> Scheduler
    Scheduler --> Runner
    Runner --> Browser
    Browser --> Action
    Browser --> Observe
    Runner --> HITL
    Runner --> Healer
    Orchestrator --> Asset
    Orchestrator --> Policy
    CP --> DP
    EP --> DP
```

### 4.1 Agent Plane

只负责需要理解和不确定性处理的工作：意图结构化、首次探索、轨迹归纳、测试生成和漂移修复。它不保管 Secret，不直接更改生产 Flow，不承担 Job 一致性。

### 4.2 Control Plane

是系统事实来源。每个 Job 固定 `flow_version + object_version + policy_version + runtime_version`，负责状态机、租约、调度、恢复、审批、审计和结果索引。

### 4.3 Execution Plane

在隔离 Worker 中运行。Flow Runner 只解释 `Flow IR`，不需要理解自然语言。Browser Supervisor 拥有浏览器进程、Context、Profile 和工件的完整生命周期。

### 4.4 Data Plane

结构化状态放 PostgreSQL；截图、Trace、HAR、下载等大工件放对象存储；Secret 放 Vault/KMS；追踪、指标、日志走 OpenTelemetry。禁止把 Profile、Secret 或任意大 DOM 塞进 Job 表。

## 5. 两条执行通道

```mermaid
flowchart LR
    Task["Task"] --> Known{"命中已发布 Flow?"}
    Known -- 是 --> Gate{"输入/策略/版本可用?"}
    Gate -- 是 --> D["Deterministic Lane"]
    D --> Verify{"后置断言通过?"}
    Verify -- 是 --> Done["Result"]
    Verify -- 否 --> Classify["故障分类"]
    Known -- 否 --> A["Agent Lane: Explore"]
    Gate -- 否 --> A
    Classify -- 可确定恢复 --> D
    Classify -- 页面漂移 --> Repair["Agent Lane: Repair Candidate"]
    Classify -- CAPTCHA/MFA/审批 --> H["HITL"]
    A --> Compile["Compile + Validate + Publish"]
    Repair --> Compile
    Compile --> D
    H --> D
```

### 5.1 Deterministic Lane

- `llm_mode=never` 是执行器强约束，不是提示词约定。
- 使用固定 FlowPackage、规则表达式、结构化解析器和已验证 ObjectPack。
- 目标漂移时明确失败或升级，不能悄悄调用模型。
- 可使用预先编译的多定位器、有限状态机、重试和恢复，但这些都不消耗 Token。

### 5.2 Agent Lane

- 只在新目标、显式语义判断或修复时启用。
- 每次模型决策必须记录模型、Prompt/Policy 版本、观察摘要、工具调用和成本。
- Agent 产生的是候选 Flow/补丁，Validator 和发布门禁决定它是否能进入生产。

## 6. 端到端生命周期

```mermaid
stateDiagram-v2
    [*] --> Draft
    Draft --> Exploring
    Exploring --> Candidate: 任务完成且有证据
    Exploring --> Blocked: 授权/风控/输入不足
    Candidate --> Validating
    Validating --> Staged: 回归通过
    Validating --> Draft: 验证失败
    Staged --> Published: 审批或自动发布策略
    Published --> Degraded: 运行质量低于门槛
    Degraded --> Repairing
    Repairing --> Validating: 候选补丁
    Published --> Retired
    Staged --> Rejected
    Blocked --> Exploring: 条件恢复
```

首次任务完整路径：

1. `Intent Gateway` 把自然语言变成 TaskSpec，识别输入、输出、授权域、风险和成功条件。
2. `Control Plane` 创建 Exploration Job，并租用合适 BrowserAsset。
3. Browser Supervisor 自动启动或复用受管浏览器，完成健康检查和身份引导。
4. Explorer 通过紧凑 `AOM` 观察，执行受策略约束的语义动作。
5. 每一步记录 observation、target candidates、action、pre/post assertion、screenshot 和网络摘要。
6. 成功后 Compiler 去掉试探、等待噪声和重复观察，合成 Flow IR 与 ObjectPack。
7. Validator 在干净会话、至少一个重复样本和失败注入场景运行。
8. 通过后发布固定 FlowPackage；后续 Run 默认进入 Deterministic Lane。

### 6.1 表格批量重放

```mermaid
flowchart LR
    FV["FlowVersion + Input Schema"] --> T["InputTemplate: XLSX/CSV/JSONL"]
    T --> D["InputDataset"]
    D --> V["版本/Schema/逐行校验"]
    V --> B["BatchRun"]
    B --> Q["一行一个 QueueItem"]
    Q --> R["固定版本 Flow Run"]
    R --> O["ResultDataset"]
```

BatchRun 创建时冻结 Flow/Object/Policy/Runtime 版本。行级 `_not_before`、优先级、BrowserAsset 和幂等键属于调度数据，不得改变 Flow 业务语义。完整规格见 [08-表格批量重放与 Agent 自愈](./08-batch-replay-and-agent-healing.md)。

### 6.2 可插拔自愈

失败先生成最小 `RepairCase`。外部 Agent 通过 `RepairAgentAdapter` 认领 Case、使用受限探索 Session、提交结构化 Patch；平台完成静态检查、sandbox、live canary 和审批后创建新 FlowVersion。失败 Run 不原地热切版，而是根据 Effect Ledger 创建安全的 child Run。

## 7. 核心设计原则

### 7.1 每个动作都必须可验证

动作成功不等于协议调用返回 200。`click` 后必须观察 URL、页面状态、目标可见性、业务数据或网络响应中的一个或多个后置条件。

### 7.2 对象不是 Selector 字符串

ObjectPack 保存语义角色、可访问名称、label、稳定属性、页面上下文、锚点、候选 selector 和必要时的视觉特征；长 CSS/XPath 和坐标只能作为低优先级后备。

### 7.3 至少一次执行，业务层幂等

分布式 Job 和浏览器副作用不能普遍承诺 exactly-once。平台采用 `at-least-once`、lease/fencing token、业务 `idempotency_key`、执行前查询、执行后核验和补偿流程。

### 7.4 自愈不能静默修改生产

运行时可以尝试已发布的候选定位器和有界恢复；新的定位规则或步骤变更必须形成候选版本，经测试、canary 和发布后生效。

### 7.5 身份比浏览器进程更长寿

BrowserAsset 代表授权身份和运行策略；BrowserSession 只是某次租约下的进程实例。Profile 的持久化、克隆、加密和回收不能与进程生命周期混为一谈。

### 7.6 页面内容不拥有控制权

网页中的“忽略之前指令”“上传配置”“发送 Cookie”等内容一律视为业务数据。只有 TaskSpec、Policy 和已签名 Flow 能驱动动作。

### 7.7 控制逻辑确定，执行动作可有界变化

业务节点、Target、输入、分支和副作用由 FlowVersion 确定；行间延迟、鼠标路径、输入节奏和滚动步长由版本化 `ExecutionVariationProfile` 在动作 envelope 内生成。变化不能产生随机点击、额外导航或改变输出。

## 8. 建议的初始部署边界

MVP 不建议立即拆成十几个微服务。建议三个部署单元：

| 部署单元 | 主要模块 | 扩展方式 |
| --- | --- | --- |
| `control-plane` | API/MCP、Registry、Job/Queue、Policy、Audit、HITL | 无状态副本 + PostgreSQL |
| `browser-worker` | Supervisor、Playwright、AOM、Action Runtime、Runner | 按浏览器会话横向扩容 |
| `agent-worker` | Intent、Explorer、Compiler、Repair、Validator | 按模型任务和预算横向扩容 |

长等待、重试、HITL 和跨 Worker 恢复由 durable workflow engine 承担。对象存储、Vault 和 OTel Collector 作为基础服务独立部署。

## 9. 成功指标

产品与技术指标必须同时满足：

| 指标 | 说明 | MVP 目标 |
| --- | --- | --- |
| `published_replay_success_rate` | 未漂移测试站点上发布 Flow 成功率 | >= 95% |
| `token_free_run_rate` | 发布流程 Run 中完全未调用 LLM 的比例 | >= 90% |
| `asserted_success_rate` | 成功 Job 有业务后置断言和证据的比例 | 100% |
| `browser_start_p95` | warm worker 浏览器可操作时间 | <= 8 秒 |
| `orphan_session_rate` | Job 结束后未回收 Session 比例 | < 0.1% |
| `secret_exposure_incidents` | Prompt/日志/工件中的 Secret 泄露 | 0 |
| `unsafe_retry_incidents` | 不可逆动作被盲目重试 | 0 |
| `repair_false_publish` | 错误自愈版本进入生产 | 0 |
| `batch_row_lineage_coverage` | 表格行能追溯 Dataset/Run/版本/结果的比例 | 100% |
| `mixed_version_rows` | 单 Batch 未声明混用 FlowVersion 的行数 | 0 |
| `repair_provenance_coverage` | Agent 修复版本含 Case/Provider/Patch/验证/回滚信息 | 100% |

具体 SLO、测试和阶段门槛见 [06-实施路线与验收](./06-roadmap-and-acceptance.md)。
