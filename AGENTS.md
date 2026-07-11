# AGENTS.md · Praxis 开发指南

面向在本仓库工作的 Agent 与开发者。**先读蓝图，再按 SDD 提案实现。** 蓝图是真理之源：[`docs/blueprint/`](docs/blueprint/README.md)。

## 这是什么

面向 Agent 的浏览器 RPA 底座：Agent 探索一次 → 结晶为参数化技能 → **0 Token 确定性回放/批量**，全程抗检测、拟人、自动管浏览器。**底座本身不含 Agent**，认知经 Cognition Port 外接。

## 不可违背的架构不变量

- **I-1** 传输是接口（`BrowserNode`），上层不依赖具体驱动库。
- **I-2** 技能包只存"做什么"；"怎么做"（轨迹/时序）回放时按身份画像重新采样。
- **I-3** 指纹从单一 `(profile, seed)` 派生、跨面自洽，不逐面随机。
- **I-4** 回放/批量期底座零 LLM 调用；Token 只发生在外部 Agent 侧且被计量。
- **I-5** 机密只进 Vault；技能包/日志只见 `%vault:...%` 占位。
- **I-6** 底座不内置 Agent；认知经 Cognition Port 委托，且无 Agent 时仍能 0 Token 回放/批量。

违反不变量的改动必须在对应 change 的 `design.md` 里显式论证。

## 技术栈

- **控制面**：Go 1.26+（单二进制 `praxisd`）。
- **接口**：MCP Server（inbound）+ gRPC/REST；Cognition Port（outbound）。
- **传输契约**：gRPC over UDS，`api/proto/browsernode.proto`。
- **隐身阶梯**：T0 TLS-HTTP / T1 Patchright / T2 裸 CDP(nodriver 系, Python) / T3 极限。
- **SDD 工具**：OpenSpec 1.4.3（`spec-driven` schema）。
- **外部 Agent 默认子 Agent 模型**：Fable 5。

## 核心目录

```
cmd/praxisd/        守护进程入口
internal/           控制面+执行面：orchestrator registry recorder crystallizer
                    interpreter selfheal batch locator sensing cognition transport policy vault observability
api/proto/          gRPC 契约（browsernode.proto / cognition.proto）
drivers/            传输驱动子进程：driver-cdp(T2) driver-pw(T1) driver-http(T0)
pkg/                可复用公共库（技能包 schema、多模态类型）
docs/blueprint/     设计蓝图（真理之源，改动前必读）
docs/roadmap/       开发路线图（变更 DAG 与阶段）
openspec/           SDD：specs/（现状规格）+ changes/（提案）
test/               integration / e2e
```

组件↔蓝图对照见 [`docs/blueprint/01-architecture.md`](docs/blueprint/01-architecture.md) 组件目录。

## SDD 工作流（提案先行）

1. `openspec new change <name>`（kebab-case）→ 生成 change 骨架。
2. 按依赖顺序产出 artifacts：`proposal → specs → design → tasks`；用 `openspec instructions <artifact> --change <name> --json` 取指令。Cursor 内可用 `/opsx:propose` skill。
3. `openspec validate <name>` 必须通过再实现。
4. 实现严格按 `tasks.md`；完成后 `openspec archive <name>`。
5. 变更拆分/依赖以 [`docs/roadmap/`](docs/roadmap/README.md) 为准；每个提案在 `design.md` 做架构评估、在 `tasks.md` 规划 sub-agent 并发。

产出物语言：简体中文；命令/路径/代码标识符/API 名/JSON-YAML key 保持英文。

## 测试策略

- **单元**：`go test ./...`；纯逻辑（结晶去噪、参数化、定位器排序、变量绑定、模板生成/校验）必须有单测。
- **契约**：`api/proto` 的 `BrowserNode` / Cognition Port 用契约测试，保证驱动可替换（守 I-1/I-6）。
- **集成**：`go test -tags=integration ./test/...`，需本地真实 Chrome；覆盖会话生命周期、崩溃恢复、隐身自检。
- **e2e**：探索→结晶→影子回放（0 Token）→批量，作为里程碑验收（对应蓝图 SC1/SC2/SC10）。
- **抗检测基准**：把"过哪一层检测"做成可复跑基准纳入 CI（对应蓝图 SC3/SC4）。
- **不变量守护**：回放/批量的 `token_cost` 断言为 0（守 I-4）；机密不出现在技能包/日志（守 I-5）。

## 提交约定

- 未经用户明确要求不擅自 `git commit`。
- 提交信息聚焦"为什么"；关联 change 名。
- 不提交机密（`.env`、凭据）；Vault 内容不入库。

## 惯例

- 不引入蓝图未涵盖的抽象/依赖；如需，先在 change 的 `design.md` 论证（理由/替代/风险/回滚）。
- 优先复用既有能力与接口（见各 skill 的 `references/architecture-guidance.md`）。
- 代码注释只解释"为什么/权衡/约束"，不复述"做了什么"。
