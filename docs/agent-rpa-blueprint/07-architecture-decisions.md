# 07. 架构决策记录

> 本文是蓝图阶段 ADR 汇总。`Proposed` 项需在 Phase 0 结束前改为 `Accepted`、`Rejected` 或被新 ADR 取代。

## ADR-001：0 Tokens 是执行模式，不是宣传口号

- **状态**：Proposed
- **决定**：已发布 Flow 可声明 `tokenMode=never|allowed|required`。`never` 由 Runner 强制，任何模型调用企图都使 Run 失败或转 RepairCase。
- **理由**：把“尽量不用模型”变成可观测、可测试的系统不变量。
- **后果**：页面漂移时不能偷偷修复；必须显示失败/降级。正常 Run 记录 `llm_invocations_total` 和 `llm_tokens_total`。

## ADR-002：Agent 生成 Flow IR，不直接生成并运行脚本

- **状态**：Proposed
- **决定**：canonical JSON Flow IR 是唯一执行事实来源；YAML 仅用于评审。V1 无任意 script 节点。
- **理由**：需要静态检查、权限、版本、断言、恢复、语言中立和审计。
- **后果**：要实现 Flow VM 和编译器；少数复杂站点能力通过经审核的 Runtime Primitive/Connector 扩展。

## ADR-003：Playwright 原生协议为默认 Driver

- **状态**：Proposed
- **决定**：V1 使用 Playwright Protocol；CDP 仅 Browser Node 内部白名单后备；BiDi 预留适配。
- **理由**：Playwright 提供 Locator、actionability、Context、Trace 和跨浏览器能力，`connectOverCDP` 保真度较低，BiDi 尚在演进。
- **后果**：Client/Server major/minor 固定；Flow 不含 Playwright/CDP 特定字段。

## ADR-004：普通 Agent 只使用高层 RPA Tools

- **状态**：Proposed
- **决定**：MCP 默认暴露 capability、explore、flow、run、artifact、human-task；click/type 等原子动作只给受信 Explorer lease。
- **理由**：减少 Token、提高稳定性，防止绕过 Policy 和生产 Flow。
- **后果**：需要 Capability Catalog；调试工具作为受控运维面，而非公共 Agent API。

## ADR-005：保留成熟 RPA 控制平面

- **状态**：Proposed
- **决定**：完整建模 Job、Transaction Queue、Trigger、Asset、Secret、Identity、BrowserAsset、Release、RBAC、Audit、HITL。
- **理由**：Agent 只替代人工流程创作，不能替代一致性、治理和运营。
- **后果**：MVP 工作量高于 Browser Harness，但避免后期重做生产基础。

## ADR-006：durable orchestration 与业务 Queue 分离

- **状态**：Proposed
- **决定**：Temporal 管 Run 状态、Timer、Signal、Activity 和 History Replay；RPA Queue 独立保存业务事务、SLA、reference 和重试链。
- **理由**：workflow task queue 不是业务 Queue，二者语义不同。
- **后果**：多一个基础设施依赖；若不采用 Temporal，必须实现同等确定性和事件历史语义。

## ADR-007：身份级 Profile + Job 隔离 + 独占写租约

- **状态**：Proposed
- **决定**：BrowserAsset 绑定身份。默认 storage state 或 Job 克隆；persistent Profile 只允许单活动写租约和 fencing token。
- **理由**：兼顾登录连续性、并发隔离和崩溃恢复，避免直接共用人类默认 Profile。
- **后果**：需要 Profile Store、clean snapshot、quarantine 和密钥管理。

## ADR-008：外部副作用按 at-least-once + Effect Ledger 处理

- **状态**：Proposed
- **决定**：不承诺网页副作用 exactly-once。采用业务幂等键、pre/post assertion、Effect Ledger、verify-before-retry 和 UNKNOWN_COMMIT。
- **理由**：浏览器在响应丢失时无法证明服务器是否提交。
- **后果**：每个高风险 Flow 要实现 reconcile 或人工处理路径。

## ADR-009：自愈只发布候选版本

- **状态**：Proposed
- **决定**：运行时只可使用已发布备用 Target/Known Rule。新的 Agent 修复生成 immutable candidate，经回归、canary、审批后切 active alias。
- **理由**：防止生产 Flow 在无人知情时改变动作目标。
- **后果**：修复速度略慢，但可回滚、可解释、可审计。

## ADR-010：合规韧性替代“隐身反检测”

- **状态**：Proposed
- **决定**：使用真实浏览器、稳定身份/出口、合理节流、正常 UI 路径、challenge detection 和 HITL；禁止指纹伪造、验证码破解、代理/账号轮换绕封禁。
- **理由**：不可检测无法保证，绕过安全控制会带来合规、账号和平台风险。
- **后果**：某些站点无法无人值守完成，应明确失败或请求授权/人工介入。

## ADR-011：三个初始部署单元

- **状态**：Proposed
- **决定**：`control-plane`、`browser-worker`、`agent-worker` 三个部署单元；PostgreSQL、Temporal、Object Store、Vault、OTel 为基础服务。
- **理由**：让不同负载独立扩展，同时避免首期微服务爆炸。
- **后果**：内部模块保持清晰边界，达到规模或团队边界后再拆分。

## ADR-012：V1 以 TypeScript 收敛

- **状态**：Proposed
- **决定**：Control/MCP、Agent、Browser Worker 和共享 contracts 首期以 TypeScript 为主。
- **理由**：Playwright、MCP 和 JSON Schema 类型可直接共享，减少跨语言序列化与调试成本。
- **后果**：控制面后续可按团队能力迁移 Go；对外契约必须语言无关。

## ADR-013：证据分级，不默认全量录制

- **状态**：Proposed
- **决定**：成功低风险 Run 保存结构化 Event 和关键截图；失败/高风险按策略提升 Trace/DOM/网络元数据；Secret 区域采集前脱敏。
- **理由**：平衡诊断、存储成本、隐私和合规。
- **后果**：需要 Evidence Policy、redaction pipeline 和按事件动态升级采集。

## ADR-014：BrowserAsset 与 BrowserSession 分离

- **状态**：Proposed
- **决定**：BrowserAsset 是长期逻辑身份和策略；BrowserSession 是某次 Worker 进程/Context 租约。
- **理由**：账号/Profile 比进程更长寿，调度和审计需要稳定对象。
- **后果**：API 和数据库不能用一个模糊 `session` 实体承载全部状态。

## ADR-015：发布固定 digest，运行中不读 latest

- **状态**：Proposed
- **决定**：Job 创建时固定 Flow、ObjectPack、SitePack、Policy、Runtime 和浏览器版本；`active/latest` 只在创建时解析。
- **理由**：确保可重放、可审计和故障定位。
- **后果**：紧急撤销需要显式 Stop/Kill 策略，不能靠修改 latest 影响运行中 Job。

## ADR-016：Flow 发布生成参数模板，表格行映射事务队列

- **状态**：Proposed
- **决定**：由 Input Schema 生成版本化 Excel/CSV/JSONL InputTemplate；导入后形成不可变 Dataset，每个合法 enabled 行展开为 QueueItem，并汇总 ResultDataset。
- **理由**：保留传统 RPA 熟悉的表格批处理体验，同时让 Schema、幂等、Queue、审计和结果 lineage 成为平台能力。
- **后果**：需要模板生成、版本迁移、逐单元格错误和一对多结果导出；禁止执行宏、公式脚本和 Secret 明文。

## ADR-017：业务控制确定，动作与间隔只做有界变化

- **状态**：Proposed
- **决定**：FlowVersion 决定节点、Target、输入、分支和副作用；ExecutionVariationProfile 只在动作 envelope 内改变行间延迟、鼠标路径、输入节奏和滚动。
- **理由**：兼顾 0 Tokens 可验证重放、站点节流和自然可见交互，不把毫秒/坐标完全相同当作确定性。
- **后果**：测试固定 seed，生产 Session seed 可审计；禁止随机点击、额外导航、随机指纹/出口和伪造 Web API 指纹。

## ADR-018：Agent 自愈采用 Provider-neutral Adapter 和不可变新版本

- **状态**：Proposed
- **决定**：Repair Broker 同时支持 MCP Pull 与 HTTP/CLI/Worker Push；Claude、Codex、Cursor 等 Agent 提交带 base digest 的结构化 Patch，经 static/sandbox/canary 后生成新 FlowVersion。
- **理由**：避免绑定单一 Agent 产品，并确保修复可测试、可审计、可回滚。
- **后果**：外部 Agent 只能取得受限探索 lease，不能访问 Vault/raw CDP/生产发布；失败 Run 不热切版本，而以 child Run 恢复。

## 评审记录模板

每个 ADR 评审时补充：

```text
Decision: Accepted | Rejected | Superseded
Date:
Owners:
Constraints learned:
Alternatives evaluated:
Follow-up tasks:
```

## 第一轮评审问题

1. 是否接受“0 Tokens 只承诺已发布、未漂移正常路径”？
2. 是否接受禁止指纹伪造、CAPTCHA 破解和代理轮换绕封禁？
3. 是否接受 Agent 只产 Candidate，不能直接静默改生产 Flow？
4. 是否接受 Transaction Queue 与 Temporal task queue 分离？
5. 是否接受 TypeScript V1，还是控制面必须从第一天使用 Go？
6. 是否接受 BrowserAsset/Profile 的独占租约和身份绑定？
7. 首个真实站点是否只做只读搜索/导出？
8. 现有 Browser Harness 哪些模块可以迁移，哪些只作参考？
9. 首版 InputTemplate 是否必须支持 `.xlsx`，以及 ResultDataset 的一对多明细格式？
10. Batch 中途产生修复版本时，默认是否坚持 `pin-until-complete`？
11. 首批 Repair Adapter 选择 Codex + MCP 通用 Adapter，还是再增加 Claude/CLI Push？
