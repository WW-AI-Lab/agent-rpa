# Praxis · 面向 Agent 的 RPA 底座

> **一句话**：让任何 Agent（Cursor / Claude / Codex / openclaw / 自研，也包括驱动本项目的 AI 自己）把**一句自然语言意图**变成**稳定、可复用、抗封锁**的浏览器自动化能力——探索一次（花 Token），结晶成技能，之后 **0 Token 确定性回放**并可**批量执行**。

传统 RPA 是"人类录制脚本 → 机器人回放"。Praxis 做**范式对调**：**Agent 探索一次 → 底座结晶成参数化技能 → 0 Token 回放/批量**，且探索与回放都**模拟真人、规避自动化识别**，并自动管理浏览器启停与身份。

- **底座无内置 Agent**：底座只做确定性的"手脚 + 记忆 + 治理"；"思考"由外部 Agent 经 **Cognition Port** 可插拔接入。无任何 Agent/密钥时，底座仍能 0 Token 回放与批量。
- **不是又一个 Playwright 封装**：抗检测采用**可插拔隐身阶梯**，高强度档用裸 CDP 直驱真实 Chrome（Playwright 控制面过不了自动化协议指纹层）。

---

## 当前状态

**设计蓝图完成，进入 SDD（Spec-Driven Development）驱动开发阶段。** M0 地基开始落地：`bootstrap-praxisd-skeleton` 已实现并归档——`praxisd` 守护进程骨架可启动/优雅停止，含配置加载（`praxis.config`）、结构化日志、`/healthz`·`/statusz` 端点与 13 个控制面组件装配点（全部为占位实现）。

- 完整蓝图：[`docs/blueprint/`](docs/blueprint/README.md)（13 篇 + mermaid 图）
- 开发路线图：[`docs/roadmap/`](docs/roadmap/README.md)（变更 DAG、阶段、依赖）
- 变更提案（SDD）：[`openspec/changes/`](openspec/)（每个功能一个 change：proposal→design→specs→tasks）
- 面向开发者/Agent 的贡献指南：[`AGENTS.md`](AGENTS.md)

---

## 架构速览

```mermaid
flowchart TB
    AGENT["外部 Agent 驱动（可插拔，不属于底座）<br/>Cursor / Claude / Codex / openclaw / 自研"]
    subgraph BASE["praxisd（Go 单二进制守护进程）"]
        IF["适配面：MCP(inbound) + Cognition Port(outbound)"]
        CTRL["控制面：Orchestrator / Registry / Recorder / Crystallizer /<br/>Interpreter / Self-Heal / Batch / Vault / Locator / Observability"]
        EXEC["执行面：Browser Pool + 传输驱动(T0–T3) + 多模态感知 + 行为合成 + 指纹一致性"]
    end
    CHROME["系统 Chrome（真实二进制，headful）"]
    AGENT -->|inbound 驱动| IF
    IF -.outbound 回调.-> AGENT
    IF --> CTRL --> EXEC --> CHROME
```

四条主线：**探索（花 Token 产技能）** / **0 Token 回放** / **批量执行** / **分级自愈**。详见 [`docs/blueprint/01-architecture.md`](docs/blueprint/01-architecture.md)。

---

## 技术栈

| 层 | 选择 | 说明 |
|---|---|---|
| 控制面 `praxisd` | **Go 1.26+** | 单二进制守护、并发/池管理；贴合 `go/src` |
| 对外接口 | **MCP Server + gRPC/REST** | inbound：Agent 驱动底座 |
| 认知接入 | **Cognition Port**（gRPC）+ 适配器 | outbound：底座回调外部 Agent（Cursor/Codex/Claude/openclaw/通用） |
| 传输契约 | **gRPC over UDS**（`BrowserNode`） | 语言藏在接口后；未来服务化换 mTLS/TCP |
| 隐身阶梯 | T0 TLS-HTTP / T1 Patchright / **T2 裸 CDP(nodriver 系)** / T3 极限 | 按站点自动选最小够用档 |
| 传输驱动 | 受控子进程（Go / Python / Node） | T2 参考实现 Python nodriver；T1 Patchright |
| SDD 工具 | **OpenSpec 1.4.3**（`spec-driven` schema） | proposal→specs→design→tasks |

---

## 仓库结构（规划）

```
Agent-RPA/
├── cmd/praxisd/            # 守护进程入口
├── internal/               # 控制面与执行面（不对外导出）
│   ├── orchestrator/       #   编排、Run、护栏
│   ├── registry/           #   技能注册表（版本/检索/diff）
│   ├── recorder/           #   探索录制
│   ├── crystallizer/       #   确定性结晶
│   ├── interpreter/        #   0 Token 回放解释器
│   ├── selfheal/           #   L1/L2/L3 分级自愈
│   ├── batch/              #   参数模板 + 批量执行
│   ├── locator/            #   多模态定位器仓库
│   ├── cognition/          #   Cognition Port + Agent 适配器
│   ├── transport/          #   BrowserNode 客户端 + 会话/Profile 池
│   ├── policy/             #   站点策略/护栏
│   ├── vault/              #   凭据/身份/代理机密库
│   └── observability/      #   留痕/指标/审计
├── api/proto/              # gRPC 契约：browsernode.proto / cognition.proto
├── drivers/                # 传输驱动子进程
│   ├── driver-cdp/         #   T2 裸 CDP（Python, nodriver 系）
│   ├── driver-pw/          #   T1 Patchright
│   └── driver-http/        #   T0 TLS-HTTP
├── pkg/                    # 可复用公共库（schema、多模态类型等）
├── docs/blueprint/         # 设计蓝图（真理之源）
├── docs/roadmap/           # 开发路线图（变更 DAG）
├── openspec/               # SDD：specs/（现状）+ changes/（提案）
└── test/                   # integration / e2e
```

> 目录随首批 change 落地逐步创建；以 `openspec/changes/` 提案为准。

---

## 开发工作流（SDD）

本项目用 **OpenSpec** 做规格驱动开发：**先写提案与规格，再实现**。

```bash
# 1. 提出一个变更（生成 proposal/design/specs/tasks）
openspec new change <change-name>
openspec instructions proposal --change <change-name> --json   # 逐 artifact 获取指令
# 或在 Cursor 中使用 /opsx:propose skill

# 2. 校验提案
openspec validate <change-name>

# 3. 查看/仪表盘
openspec list
openspec show <change-name>

# 4. 实现（按 tasks.md）后归档
openspec archive <change-name>
```

- 变更拆分与依赖顺序见 [`docs/roadmap/`](docs/roadmap/README.md)。
- 每个变更的产出物落在 `openspec/changes/<change-name>/`。

---

## 构建与测试（规划）

```bash
go build ./cmd/praxisd        # 构建守护进程
go test ./...                 # 单元测试
go test -tags=integration ./test/...   # 集成测试（需本地 Chrome）
```

测试策略详见 [`AGENTS.md`](AGENTS.md#测试策略)。

---

## 责任使用

抗检测的定位是**让代表用户行事的合法 Agent 不被反自动化系统误判封锁**，而非对抗性入侵或滥用：一致性优先于欺骗；硬挑战（图形/音频验证码、风控人机）**升级人工**；机密只存 Vault；所有运行留痕可审计。部署前应结合目标站点 ToS 与所在司法辖区法律评估。详见 [`docs/blueprint/00-vision-and-scope.md`](docs/blueprint/00-vision-and-scope.md)。
