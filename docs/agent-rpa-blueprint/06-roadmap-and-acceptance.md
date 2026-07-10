# 06. 实施路线与验收

## 1. 实施策略

建议先做一个垂直闭环，而不是先堆积“反检测 helper”或通用原子工具：

```text
自然语言目标
-> 自动启动浏览器
-> Agent 探索完成只读商品搜索
-> 编译 Flow/ObjectPack
-> 验证并发布
-> 新输入 0 Tokens 重放
-> 页面漂移进入 RepairCase
-> CAPTCHA 模拟进入 HITL
-> 全链路 Job/证据/审计可查
```

这条路径能最早验证真正差异化能力：Agent 自主创作流程和确定性重放，而不仅是浏览器可被控制。

## 2. 技术选型建议

### 2.1 V1 推荐栈

| 层 | 建议 | 原因 |
| --- | --- | --- |
| Browser Worker | TypeScript + Node.js LTS + Playwright | Locator、Context、Trace、跨浏览器和 MCP 生态成熟 |
| Agent Worker | TypeScript 为主，模型 Provider Adapter | 与 contracts/Playwright 共用类型，减少跨语言边界 |
| Control API/MCP | TypeScript + Fastify/MCP SDK | 首期团队效率和 Schema 共用 |
| Durable Orchestration | Temporal | 长等待、重试、HITL、History Replay、版本化 |
| Database | PostgreSQL | 事务、JSONB、Queue/Registry/Audit 元数据 |
| Artifact | S3/MinIO | 大工件、内容寻址、TTL 与不可变策略 |
| Secret | Vault 或云 KMS/Secret Manager | 短期凭据和审计 |
| Observability | OpenTelemetry + Collector | trace/metric/log 关联和后端中立 |
| Schema | JSON Schema + canonical JSON | MCP/HTTP/Flow/Artifact 统一契约 |
| Expression | CEL 子集 | 可验证、无副作用、跨实现 |

选择 TypeScript 是 V1 收敛建议，不是永久限制。若团队现有 Go 控制面能力强，可后续把 API/Scheduler 迁移为 Go；Flow IR、Event 和 Runtime RPC 必须保持语言无关。

### 2.2 不建议首期引入

- 自研浏览器协议或直接以 raw CDP 为主；
- Kubernetes 作为本地开发必需依赖；
- Kafka，仅为了事件名字好看；
- 向量数据库作为 Target/Flow 的事实来源；
- 任意代码生成后直接执行；
- 视觉模型作为所有定位的默认路径；
- 桌面/移动/Citrix 与浏览器同时开工；
- 自动 CAPTCHA 求解、指纹伪造和代理池。

### 2.3 建议仓库结构

```text
Agent-RPA/
  apps/
    control-plane/
    browser-worker/
    agent-worker/
  packages/
    contracts/
    flow-ir/
    flow-vm/
    policy-engine/
    object-model/
    observability/
  skills/
    agent-rpa/
  flows/
    examples/
  tests/
    fixtures/
    conformance/
    e2e/
    security/
    chaos/
  deploy/
    compose/
    kubernetes/
  docs/
    agent-rpa-blueprint/
```

## 3. 既有 Browser Harness 复用建议

参考实现：`/Users/liuxingwang/go/src/Company-Brain/browserHarness`。

| 能力 | 处理建议 | 原因 |
| --- | --- | --- |
| Launcher/Profile/Provider session | 提炼接口和测试后复用思想 | 已覆盖自动启停、TTL、Profile 隔离 |
| HITL 检测和事件模型 | 复用并升级为持久 HumanTask | 方向正确，缺正式控制面和接管产品 |
| 表单语义发现 | 作为 AOM/Target 原型输入 | 需要改为 Snapshot/Target Contract |
| 人类化 click/type/scroll | 只保留合理可见交互与节流 | 不应成为隐身承诺 |
| 系统知识/selector cache | 迁移为 SitePack/ObjectPack 候选 | 需版本、digest、测试和发布治理 |
| HTTP Provider | 参考语义接口，不直接作为生产合同 | 需 mTLS、租户、租约、Event、OTel 等 |
| Canvas/WebGL/Audio/JS 指纹伪造 | 不迁移 | 与本蓝图的安全合规边界冲突 |
| TLS/代理轮换“反检测” | 改为稳定 Egress 与合规策略 | 禁止用轮换规避封禁或限流 |
| 短生命周期 TS->Python subprocess | 不作为生产主路径 | 状态所有权、性能和恢复边界较弱 |

在复用前应通过端到端测试验证实际能力，不能仅依据 README 把原型视作完成品。

## 4. 阶段计划

时间为 6 人左右团队的规划级估算，需在 Phase 0 后根据 Spike 校准。

### Phase 0：契约与风险 Spike，2 周

交付：

- `IntentContract`、Flow IR v1alpha1、Target Contract、Event、Error Schema；
- 只读商品搜索 fixture 站和挑战/HITL fixture；
- Playwright BrowserServer/Profile/Context 生命周期 Spike；
- Temporal Run/Activity/HITL Signal Spike；
- Secret handle、Egress SSRF 和 Artifact staging 威胁验证；
- ADR 评审定稿和性能基线。

退出门槛：核心 Schema 可生成 SDK；一个固定手写 Flow 能自动启停浏览器、完成 fixture 并产生 Event/Trace。

### Phase 1：确定性 Browser Runtime，4 周

交付：

- Node Supervisor、Session Orchestrator、Profile lease/fencing；
- AOM v1、Target Resolve、10-15 个语义 Primitive；
- BrowserIdentityProfile、ExecutionVariationProfile、测试/生产 seed；
- Flow VM 线性流程、if、foreach、bounded while；
- Assertion、Checkpoint、Effect Ledger；
- 上传/下载 Artifact Broker；
- Runtime OTel 和生命周期/隔离/恢复测试。

退出门槛：手写 Flow 在 fixture 上连续 100 次成功率 >= 98%，浏览器崩溃可安全恢复，跨租户隔离测试 100% 通过。

### Phase 2：Agent 探索与 Flow Factory，5-6 周

交付：

- Goal Compiler 和 Exploration Planner；
- Raw/Semantic Trace、Trace Compiler、变量泛化；
- ObjectPack/SitePack、TestPack 生成；
- Static/Sandbox/Live Validator；
- Flow Registry、candidate/validate/publish 生命周期；
- `llm_mode=never` 强约束和 Token 计量。
- InputTemplate 生成、Dataset 导入、BatchRun/ResultDataset。

退出门槛：Agent 在未提供脚本/录制的情况下完成样板任务，生成 Flow；在 20 组新输入上重放，`llm_invocations_total=0` 且成功率 >= 95%。

### Phase 3：传统 RPA 控制平面，4-5 周

交付：

- Job、Transaction Queue、四类 Trigger、Worker Scheduler；
- BrowserAsset、Asset/Secret/Identity Broker；
- RBAC/ABAC、Policy、Approval、HITL Action Center；
- Release、canary、rollback、revoke；
- MCP 高阶工具和 canonical Skill；
- RepairCase MCP Pull Adapter 和结构化 locator Patch；
- 运营视图和审计查询。

退出门槛：定时和 Queue 批处理可运行；租约失联/Worker 滚动升级无重复副作用；另一种 MCP Agent 可独立发现并运行 Flow。

### Phase 4：漂移修复与生产硬化，4-6 周

交付：

- Drift Classifier、Known Issue Rule、本地候选重定位；
- RepairCase、Agent JSON Patch、回归/canary/发布；
- HTTP/CLI/Worker Push Adapter、多 Agent capability registry 和批次版本 rollover；
- 多浏览器版本矩阵、容量/混沌/安全测试；
- Site Policy、Circuit Breaker、kill switch；
- SLO、告警、Runbook、备份恢复和合规材料。

退出门槛：受控页面漂移可生成候选版本并经验证发布；生产演练覆盖挑战、断连、Unknown Commit、Secret 轮换、节点故障和回滚。

## 5. 团队建议

最小 6 人核心团队：

| 角色 | 人数 | 重点 |
| --- | --- | --- |
| 架构/Control Plane | 1 | Durable workflow、Queue、版本和一致性 |
| Browser Runtime | 2 | Playwright、Profile、隔离、Artifact、HITL |
| Agent/Compiler | 2 | Intent、AOM、Trace Compiler、Flow VM/Validator |
| Security/SRE/QA | 1 | 威胁、隔离、OTel、混沌、发布和 SLO |

产品/UX、法务/合规和目标业务站点 owner 以兼职但固定责任人参与。若只有 3-4 人，应把 Phase 3 的多租户/复杂 Trigger 和 Phase 4 自动修复继续后移。

## 6. 测试体系

### 6.1 测试金字塔

| 层 | 内容 |
| --- | --- |
| Schema/Unit | IR、表达式、策略、错误分类、状态机、Target scoring |
| Property/Fuzz | 图、循环边界、canonical hash、事件顺序、URL/重定向 |
| Contract | MCP/HTTP/Runtime RPC、SDK、向后兼容 |
| Browser Fixture | SPA、iframe、shadow DOM、弹窗、上传下载、登录、分页 |
| Replay Conformance | 同 Flow/事实产生相同控制轨迹、0 Tokens |
| Failure Injection | 网络抖动、页面重载、Browser crash、Worker kill、磁盘满 |
| Isolation/Security | 跨租户、SSRF、Prompt Injection、Secret、恶意文件 |
| Live Canary | 获授权站点的小流量只读流程 |
| Load/Soak | Session 配额、Profile lease、Queue 背压、24h 内存泄漏 |

### 6.2 必备 fixture 场景

- 基础搜索和分页；
- React/Vue 动态重渲染；
- iframe 与 nested iframe；
- shadow DOM；
- label/role 稳定但 CSS 改变；
- 两个同名按钮造成 ambiguous；
- Cookie consent、modal、new tab；
- 文件上传、下载、重名和恶意样本；
- 登录过期、MFA、模拟 CAPTCHA/429/403；
- 点击提交后立即断连；
- Excel 模板版本不匹配、非法单元格、disabled/not-before 行；
- 固定 seed 重放、生产变化不改变业务控制轨迹；
- 两个不同 Agent Adapter 对同一 RepairCase 提交并发 Patch；
- Profile crash 和旧 fencing token；
- 网页 Prompt Injection 和跨域诱导。

## 7. 质量门禁

### 7.1 Pull Request

- Schema 兼容检查和生成代码无漂移；
- Unit/contract/fixture 测试；
- Flow 静态安全和无界循环检查；
- Secret scan、SAST、依赖和容器扫描；
- 新 Runtime capability 有 Adapter conformance；
- 新错误码、Event 和 metric 有文档。

### 7.2 Flow 发布

执行 [01 文档的发布门禁](./01-agent-exploration-and-flow-compiler.md#11-发布门禁)，并额外要求 Site Policy 和 BrowserAsset 可用、Artifact/Secret retention 合法。

### 7.3 Runtime 发布

- 浏览器版本矩阵、100 次生命周期 soak、crash/reaper 测试；
- Profile 向前/向后兼容或迁移策略；
- canary Worker 无 SLO 回退；
- 旧 FlowPackage capability 兼容检查；
- 一键 drain/rollback 和 kill switch 演练。

## 8. SLI/SLO

### 8.1 平台

| SLI | V1 SLO |
| --- | --- |
| Control API 可用性 | 99.9% / 月 |
| Run 状态更新延迟 | p95 <= 2 秒 |
| Queue lease 正确性 | 重复有效 lease = 0 |
| Event/Trace 关联 | 100% 有效节点 |
| 跨租户泄漏 | 0 |
| Secret 暴露 | 0 |

### 8.2 Runtime

| SLI | V1 SLO |
| --- | --- |
| warm/cold Acquire p95 | <= 2 秒 / <= 15 秒 |
| 断连检测 p99 | <= 5 秒 |
| orphan 回收 | <= 60 秒 |
| 安全 Checkpoint 恢复 p95 | <= 30 秒 |
| Artifact 发布成功率 | >= 99.99% |

### 8.3 Flow 产品质量

| SLI | V1 目标 |
| --- | --- |
| fixture 未漂移重放成功率 | >= 95%，核心样板 >= 98% |
| 发布 Run token-free 比例 | >= 90%，标记 `never` 的 Flow = 100% |
| 成功 Run 业务断言覆盖 | 100% |
| 非幂等盲重试 | 0 |
| 错误 Repair 自动发布 | 0 |
| Challenge 后自动继续动作 | 0 |

站点端到端成功率按 Site/Flow/版本分解，不与 Runtime SLO 混为一个数字。

## 9. 验收场景

### A. 首次自然语言探索

用户只提供“在授权商城搜索机械键盘，比较前 5 个结果的价格、评分和配送”，系统不要求录制或脚本，能完成任务并生成 Flow candidate、证据和输出 Schema。

### B. 0 Tokens 重放

发布后用 20 个新关键词运行；每个 Run 固定 FlowVersion，`llm_invocations_total=0`，结果通过 Schema 和业务断言。

### C. 浏览器自动启停

无浏览器时自动冷启动；warm pool 正确分配；任务结束 Artifact 刷盘、Context/Browser/Profile lease 正确释放；kill 后 Reaper 无残留。

### D. 页面漂移

改变 CSS 但保留 role/label 时 0 Tokens 继续成功；造成 Target ambiguous 时停止并生成 RepairCase，不误点。

### E. Challenge/HITL

fixture 触发 CAPTCHA；自动动作停止，同 Session/Context/egress 生成 handoff，人工完成后通过断言恢复。

### F. 非幂等未知提交

点击“提交订单”后模拟断连；Run 转 `SIDE_EFFECT_IN_DOUBT`，系统先查询订单，不重复点击。

### G. 多租户隔离

并发运行两个租户；Cookie、storage、Profile、下载、Artifact、Secret、Event 和 handoff 全部不可互访。

### H. Agent 可移植性

除当前 Agent 外，另一个标准 MCP Host 只读 Skill/MCP Schema 即可发现 capability、启动 Run、读取结果和处理允许的 HumanTask。

### I. 表格参数批量执行

发布 Flow 自动生成 Excel/CSV 模板；导入合法、非法、disabled 和 not-before 行后精确校验，合法行映射 QueueItem，批次按行间延迟执行并输出可追溯 ResultDataset。

### J. 执行变化与身份一致性

固定测试 seed 能复现动作 envelope；生产 Session 的鼠标、输入、滚动和等待有界变化，但 Target、分支、输入、副作用和结果不变。BrowserIdentityProfile 在会话内稳定且不伪造 Web API 指纹。

### K. 可插拔 Agent 自愈与新版 Flow

页面改版触发 RepairCase；Codex Adapter 和另一个 MCP Agent 均可认领并提交结构化 Patch。合法 Patch 经回归/canary 生成新 FlowVersion，旧版保留；失败行按 Effect Ledger 安全创建 child Run。

## 10. 风险登记

| 风险 | 影响 | 缓解 |
| --- | --- | --- |
| 误把浏览器 helper 当成完整 RPA | 缺队列、版本、治理 | 按垂直闭环验收 |
| 0 Tokens 宣传过度 | 页面变化时不可兑现 | 明确定义、强 `llm_mode` 和指标 |
| Agent 生成错误 Flow | 业务副作用 | Candidate、静态/回归/canary/审批 |
| Profile 串号/损坏 | 严重安全事故 | 独占租约、加密、clean snapshot、隔离 |
| 状态机自研过度 | 重复执行、难恢复 | 使用 Temporal 或复制其确定性语义 |
| Site 风控升级 | 成功率下降/账号受损 | 授权、限流、Circuit Breaker、HITL |
| Artifact/Trace 成本高 | 存储和隐私 | 分级证据、采样、TTL、局部截图 |
| Playwright/浏览器版本漂移 | Flow 回归 | pin、矩阵、canary、roll back |
| 自动修复误发布 | 错误动作 | 只产 candidate，禁止静默自改 |
| 跨 Agent Tool 滥用 | 逃逸策略 | MCP 高层接口、server-side policy |

## 11. MVP 完成定义

只有同时满足以下条件，才可称为 Agent-native RPA MVP：

- 人类没有录制、拖拽或写脚本，Agent 完成首次样板探索；
- 成功轨迹编译为声明式 Flow IR/ObjectPack/TestPack；
- 发布 Flow 正常重放 0 Tokens，且有机器可验证结果；
- 浏览器自动启动、隔离、探活、Checkpoint、停止和 Reaper 完整；
- Job/Queue/Version/Asset/Secret/Policy/Audit 至少有可用 V1；
- CAPTCHA/HITL、Prompt Injection、SSRF、跨租户和 Unknown Commit 验收通过；
- MCP Agent 能以高层接口使用，不需要知道 Playwright/CDP；
- Flow 能生成参数模板并完成 Dataset -> Batch -> QueueItem -> ResultDataset 闭环；
- 执行变化有版本、seed、动作 envelope 和站点/身份上限；
- 至少两个不同 Agent Host 能通过同一 Repair Contract 生成候选新版 Flow；
- SLO、告警、Runbook、回滚和 kill switch 可演练。

## 12. 开工前待确认

1. 首个被授权的真实站点和账号是什么，是否有明确自动化政策或合作授权？
2. V1 只做只读搜索/导出，还是包含登录和低风险提交？
3. 部署目标是单机 Docker、内网集群还是公有云多租户？
4. 团队是否接受 Temporal，还是必须使用现有工作流基础设施？
5. Secret/Vault、对象存储、IAM 和 OTel 是否已有公司级服务？
6. 是否以本机 Browser Harness 为 Spike 输入，哪些模块允许重构迁移？
7. V1 支持 Chromium 即可，还是必须同时支持 Firefox/WebKit？
8. HITL 首版采用现有远程桌面/浏览器流，还是新建接管 UI？
