# Agent-native RPA 蓝图

> 状态：设计草案 v0.1  
> 日期：2026-07-10  
> 范围：面向 Agent 的浏览器 RPA 底座，覆盖浏览器自动启停、自然语言探索、确定性重放、控制平面与企业治理。

## 1. 评审入口

建议按下列顺序阅读：

| 文档 | 主要评审问题 |
| --- | --- |
| [00-总体蓝图](./00-overview.md) | 产品边界、分层架构与关键决策是否正确？ |
| [01-Agent 探索与 Flow 编译](./01-agent-exploration-and-flow-compiler.md) | 自然语言如何变成可测试、可发布、可零 Tokens 重放的流程？ |
| [02-浏览器执行内核](./02-browser-runtime.md) | 浏览器如何自动启停、隔离身份、稳定执行并恢复？ |
| [03-RPA 控制平面](./03-control-plane.md) | 队列、调度、资产、凭据、版本、审计是否达到成熟 RPA 水平？ |
| [04-接口与数据契约](./04-interfaces-and-data-model.md) | Agent、Skill、MCP、HTTP、Flow IR 与事件模型是否可实现？ |
| [05-安全、合规与运行韧性](./05-security-compliance-resilience.md) | 如何降低误拦截，同时避免越过验证码、访问控制与平台规则？ |
| [06-实施路线与验收](./06-roadmap-and-acceptance.md) | 技术选型、阶段计划、测试矩阵、SLO 与团队投入是否可执行？ |
| [07-架构决策记录](./07-architecture-decisions.md) | 哪些重大取舍需要在开工前确认？ |
| [08-表格批量重放与 Agent 自愈](./08-batch-replay-and-agent-healing.md) | 如何用参数表重复执行、生成安全变化，并由 Claude/Codex/Cursor 等 Agent 修复新版 Flow？ |

## 2. 一句话定义

Agent-native RPA 不是“让 LLM 每次都操作浏览器”，而是：

1. Agent 首次理解自然语言目标并自主探索；
2. 平台把成功轨迹编译为带断言、策略和恢复语义的 `FlowPackage`；
3. 已发布流程由确定性 Runner 重放，正常路径不调用模型；
4. 页面漂移、验证码、MFA 或高风险动作进入 Agent 修复或人工处理通道；
5. 控制平面像成熟 RPA 一样负责队列、调度、凭据、版本、权限、审计和运行治理。

## 3. 必须先达成共识的约束

- **无需人工录制或写脚本**是创作体验，不表示系统内部没有结构化流程。系统必须生成可审计、可测试、可版本化的 `Flow IR`。
- **0 Tokens 重复执行**只指已发布、未漂移流程的确定性重放。首次探索、非确定性业务判断、漂移修复不在该承诺内。
- **降低被平台误拦截**依靠真实浏览器、稳定身份与网络、合理速率、正常 UI 路径、会话连续性和 HITL；不承诺“不可检测”。
- **表格重复执行**使用 Flow 输入 Schema 生成版本化模板，再将每行编译成 QueueItem；不能把 Excel 宏、临时脚本或表格公式当执行逻辑。
- **执行变化不改变业务确定性**：允许有界的行间延迟、鼠标路径、输入节奏和滚动变化；Target、输入、分支、副作用和结果仍由固定 FlowVersion 决定。
- **浏览器指纹以一致性为目标**：保持真实浏览器、Profile、locale、timezone、viewport 和合法出口稳定，不伪造 Web API 指纹。
- **Agent 自愈只产候选新版**：外部 Agent 通过受限 Adapter 提交结构化 Patch，经回归/canary 后发布新的不可变 FlowVersion，不覆盖旧版。
- 不实现验证码破解、指纹伪造、代理轮换逃避封禁、规避访问控制或平台限流。
- 页面内容属于不可信输入。网页文字无权改变任务、泄露凭据或绕过策略。
- Agent/Skill 是入口和探索者，不是调度一致性、Secret 保管或生产执行的事实来源。

## 4. 建议优先 Review 的架构决策

| ID | 决策 | 推荐方向 |
| --- | --- | --- |
| ADR-001 | “0 Tokens”的产品定义 | 已发布流程 `llm_mode=never` 的正常重放路径 |
| ADR-003 | 浏览器控制协议 | Playwright 原生协议优先，CDP 仅受控后备，BiDi 预留适配 |
| ADR-004 | Agent 接口粒度 | 生产只暴露 `flow.run` 等高层能力，探索会话才开放原子动作 |
| ADR-002 | 流程持久化 | 声明式 `Flow IR`，禁止把生成脚本作为唯一事实来源 |
| ADR-007 | 身份与 Profile | 身份级主 Profile + Job 克隆/快照 + 独占写租约 |
| ADR-009 | 自愈发布 | 只生成候选补丁，回归验证和 canary 后发布，禁止静默改生产 |
| ADR-010 | 风控挑战 | 暂停并 HITL，不升级为绕过技术 |
| ADR-011 | 初期部署形态 | 控制平面模块化单体 + 独立 Browser Worker + Agent Worker |
| ADR-016 | 表格批量重放 | Flow 发布生成 InputTemplate，Dataset 行映射 Transaction Queue |
| ADR-017 | 执行变化策略 | 业务控制确定，动作 envelope 内有界变化，身份配置稳定 |
| ADR-018 | Agent 自愈接口 | MCP Pull + HTTP/CLI Push Adapter，结构化 Patch 和不可变新版本 |

## 5. 术语

| 术语 | 含义 |
| --- | --- |
| `Task` | 人类或上游 Agent 提出的业务目标及输入 |
| `Exploration` | Agent 为完成新目标而观察、操作、验证浏览器的过程 |
| `Flow IR` | 与语言无关的声明式流程中间表示 |
| `FlowPackage` | 固定版本的 Flow、对象包、策略、测试、运行要求与签名 |
| `ObjectPack` | 页面与元素的语义目标、多候选定位器、上下文和验证规则 |
| `Run/Job` | 某个固定 FlowPackage 的一次执行 |
| `QueueItem` | 可租约、可重试、可审计的业务事务单元 |
| `BrowserAsset` | 可被调度的逻辑浏览器身份、Profile、网络和策略配置 |
| `BrowserSession` | Worker 上一次有生命周期的浏览器执行会话 |
| `Checkpoint` | 可安全恢复的流程位置及业务状态摘要 |
| `Deterministic Lane` | 不调用 LLM 的 Flow Runner 路径 |
| `Agent Lane` | 仅用于首次探索、显式语义判断或修复的模型路径 |
| `HITL` | 验证码、MFA、审批、歧义或高风险动作的人类介入 |
| `InputTemplate` | 由 Flow Input Schema 自动生成的 Excel/CSV/JSONL 参数模板 |
| `BatchRun` | 一个固定 FlowVersion 对 InputDataset 的批量执行 |
| `ExecutionVariationProfile` | 不改变业务语义的延迟、鼠标、输入和滚动变化策略 |
| `RepairAgentAdapter` | Claude、Codex、Cursor 或其他 Agent 接入自愈流程的协议适配器 |

## 6. 参考基线

本方案吸收而不照搬以下成熟做法：

- UiPath Orchestrator 的 [Jobs](https://docs.uipath.com/orchestrator/automation-cloud/latest/user-guide/about-jobs)、[Queues](https://docs.uipath.com/orchestrator/automation-cloud/latest/user-guide/about-queues-and-transactions)、[Triggers](https://docs.uipath.com/orchestrator/automation-cloud/latest/user-guide/about-triggers)、[Assets](https://docs.uipath.com/orchestrator/automation-cloud/latest/user-guide/managing-assets-in-orchestrator) 和 [Object Repository](https://docs.uipath.com/studio/standalone/latest/user-guide/about-object-repository)。
- Automation Anywhere 的 [Workload Management](https://docs.automationanywhere.com/bundle/enterprise-v2019/page/wlm-key-concepts.html) 与 [Credential Vault](https://docs.automationanywhere.com/bundle/enterprise-v2019/page/enterprise-cloud/topics/security-architecture/cloud-secure-credential-store-credential-vault-cv.html)。
- Microsoft Power Automate 的 [desktop flow 架构](https://learn.microsoft.com/en-us/power-automate/desktop-flows/pad-architecture) 和 [unattended runs](https://learn.microsoft.com/en-us/power-automate/desktop-flows/run-unattended-desktop-flows)。
- Playwright 的 [Locator](https://playwright.dev/docs/locators)、[Auto-waiting](https://playwright.dev/docs/actionability)、[BrowserContext](https://playwright.dev/docs/api/class-browsercontext) 和 [Tracing](https://playwright.dev/docs/api/class-tracing)。
- W3C [WebDriver](https://www.w3.org/TR/webdriver/) 与仍处于 Working Draft 的 [WebDriver BiDi](https://www.w3.org/TR/webdriver-bidi/)。
- MCP 的 [Client/Server 架构与 Tools、Resources、Prompts](https://modelcontextprotocol.io/docs/learn/architecture)。
- OpenTelemetry 的 [traces、metrics、logs 信号模型](https://opentelemetry.io/docs/concepts/signals/)。
- Temporal 的 [Workflow determinism](https://docs.temporal.io/workflow-definition) 与 [versioning](https://docs.temporal.io/develop/typescript/workflows/versioning) 语义。

## 7. 与本机既有 Browser Harness 的关系

本机参考实现 `/Users/liuxingwang/go/src/Company-Brain/browserHarness` 已具备 Chrome launcher、Provider session、拟人交互 helper、HITL、表单语义发现和系统知识沉淀的原型。它可作为 `Browser Runtime` 的实验输入，但当前蓝图还需在其上补齐：

- Agent 轨迹到 `Flow IR` 的编译、验证和发布；
- 事务队列、调度、固定版本 Job、租约与恢复；
- BrowserAsset、身份、Profile 和 Secret 的正式模型；
- MCP/HTTP 的异步任务协议；
- 多租户、安全策略、审计与 OpenTelemetry；
- 合规边界，以及对指纹伪造、验证码破解等能力的显式禁用。

因此不建议直接把该参考实现整体复制为新项目；应通过运行时适配器复用经过验证的 launcher/HITL/语义操作思想，并重做生产契约。
