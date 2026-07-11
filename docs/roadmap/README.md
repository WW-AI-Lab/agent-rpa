# Praxis 开发路线图（SDD 驱动）

本路线图把[蓝图](../blueprint/README.md)拆分为**可独立提案、可独立实现**的 OpenSpec 变更（change），并给出**依赖 DAG** 与**阶段**。每个 change 是一个内聚的功能切片，产出 `proposal → specs → design → tasks` 四件套，位于 `openspec/changes/<change-id>/`。

> **SDD 原则**：变更**增量提案**——先把地基与首个垂直切片提案落地并实现，越靠后的阶段越晚提案（避免远期规格随上下文漂移）。当前进度（2026-07-11）：**M0 四个提案已实现并归档**；**M1 四个提案全部实现并归档，首个"探索→结晶→0 Token 影子回放→published"闭环已由 e2e 验收**；**M2 三个提案已生成并通过 `openspec validate --strict`，其中 `multimodal-sensing` 已实现归档**；M3–M6 已在下方 DAG 中枚举，按到达阶段时再提案。

---

## 拆分原则

1. **契约先行**：`BrowserNode`、Cognition Port、技能包 schema 三份契约是所有实现的地基（守蓝图 I-1/I-6），必须最先冻结。
2. **垂直切片验证蓝图**：M1 用一个真实站点跑通"探索→结晶→0 Token 影子回放（T2 抗检测）"，第一时间证明蓝图成立。
3. **一个 change 一个能力边界**：每个 change 对应 1–N 个 kebab-case capability，边界清晰、可并发实现。
4. **不变量守护贯穿**：每个 change 的 `tasks.md` 必须把相关不变量（I-1..I-6）转为可验证任务。

---

## 变更依赖 DAG

```mermaid
flowchart TB
    subgraph M0["M0 · 骨架与契约（地基）"]
        A1["bootstrap-praxisd-skeleton"]
        A2["browsernode-contract"]
        A3["cognition-port-contract"]
        A4["skill-package-schema"]
    end
    subgraph M1["M1 · 高强度闭环（首个垂直切片）"]
        B1["browser-runtime-lifecycle"]
        B2["transport-driver-cdp-t2"]
        B3["explore-record-crystallize"]
        B4["replay-interpreter-zero-token"]
    end
    subgraph M2["M2 · 自愈与韧性"]
        C1["multimodal-sensing"]
        C2["locator-repository"]
        C3["self-heal-tiered"]
    end
    subgraph M3["M3 · 隐身阶梯完备"]
        D1["behavior-synthesis"]
        D2["fingerprint-coherence"]
        D3["stealth-ladder-tiers"]
    end
    subgraph M4["M4 · 编排治理与批量"]
        E1["orchestration-governance"]
        E2["batch-parameter-template"]
    end
    subgraph M5["M5 · Agent 接口与驱动可插拔"]
        F1["mcp-agent-interface"]
        F2["agent-driver-adapters"]
    end
    subgraph M6["M6 · 服务化（可选）"]
        G1["service-mode-multinode"]
    end

    A2 --> B1
    A2 --> B2
    A1 --> B1
    A4 --> B3
    A3 --> B3
    A2 --> B3
    A4 --> B4
    B1 --> B4

    A2 --> C1
    A4 --> C2
    B4 --> C3
    C1 --> C3
    C2 --> C3
    A3 --> C3

    A2 --> D1
    B1 --> D2
    B2 --> D3
    D1 --> D3
    D2 --> D3

    A1 --> E1
    B4 --> E1
    B4 --> E2
    A4 --> E2
    E1 --> E2

    B3 --> F1
    B4 --> F1
    E2 --> F1
    A3 --> F2
    C3 --> F2

    E1 --> G1
    F1 --> G1
```

---

## 变更清单

| 阶段 | change-id | 主要 capability | 依赖 | 蓝图出处 | 状态 |
|---|---|---|---|---|---|
| M0 | `bootstrap-praxisd-skeleton` | `daemon-runtime`, `config` | — | 01/05 | ✅ 已实现并归档（2026-07-11） |
| M0 | `browsernode-contract` | `browsernode-contract` | — | 04 §4 | ✅ 已实现并归档（2026-07-11） |
| M0 | `cognition-port-contract` | `cognition-port`, `agent-adapter-contract` | — | 10 | ✅ 已实现并归档（2026-07-11） |
| M0 | `skill-package-schema` | `skill-package`, `skill-registry` | — | 07 | ✅ 已实现并归档（2026-07-11） |
| M1 | `browser-runtime-lifecycle` | `browser-lifecycle`, `session-pool`, `profile` | `browsernode-contract`, `bootstrap` | 04 | ✅ 已实现并归档（2026-07-11，27/27 任务） |
| M1 | `transport-driver-cdp-t2` | `driver-cdp`, `stealth-selfcheck` | `browsernode-contract` | 03/04 | ✅ 已实现并归档（2026-07-11，33/33 任务） |
| M1 | `explore-record-crystallize` | `explore`, `recorder`, `crystallizer` | `skill-package-schema`, `cognition-port`, `browsernode-contract` | 02 §2-3 | ✅ 已实现并归档（2026-07-11，34/35 任务） |
| M1 | `replay-interpreter-zero-token` | `replay-interpreter`, `shadow-replay` | `skill-package-schema`, `browser-runtime-lifecycle` | 02 §4 | ✅ 已实现并归档（2026-07-11，26/26 任务；`internal/interpreter/` + `shadow/` 门禁 + SC1/SC2 e2e） |
| M2 | `multimodal-sensing` | `multimodal-sensing`；modified：`browsernode-contract`（SnapshotRequest 通道选择 + NetworkSignal 细化）、`cognition-port`（Candidate.bbox） | `browsernode-contract`, `cognition-port`；驱动侧采集实施 gate：`transport-driver-cdp-t2`（已满足） | 12 | ✅ 已实现并归档（2026-07-11，30/30 任务；`internal/sensing/` + driver-cdp 通道选择/局部 OCR/DOM 展平/网络信号 + SC11 采集侧集成验证） |
| M2 | `locator-repository` | `locator-repository` | `skill-package-schema`, `skill-registry`（复用 SQLite） | 03 §6 | ✅ 已提案（2026-07-11，validate --strict 通过；主体基于 M0 已实现契约，可先行动工） |
| M2 | `self-heal-tiered` | `self-heal` | `replay-interpreter`, `locator-repository`, `cognition-port`, `multimodal-sensing` | 02 §5 | ✅ 已提案（2026-07-11，validate --strict 通过；hook 注入与 e2e gate 在 M1 `replay-interpreter` 实现之后） |
| M3 | `behavior-synthesis` | `behavior-synthesis` | `browsernode-contract` | 03 §5 | 后续 |
| M3 | `fingerprint-coherence` | `fingerprint-coherence` | `browser-runtime-lifecycle` | 03 §4 | 后续 |
| M3 | `stealth-ladder-tiers` | `stealth-ladder`, `tier-selection`, `site-memory` | `transport-driver-cdp-t2`, `behavior-synthesis`, `fingerprint-coherence` | 03 §1-3 | 后续 |
| M4 | `orchestration-governance` | `orchestrator`, `run-model`, `policy`, `vault`, `observability` | `bootstrap`, `replay-interpreter` | 05 | 后续 |
| M4 | `batch-parameter-template` | `parameter-template`, `batch-execution` | `replay-interpreter`, `skill-package-schema`, `orchestration-governance` | 11 | 后续 |
| M5 | `mcp-agent-interface` | `mcp-server`, `agent-tools` | `explore-record-crystallize`, `replay-interpreter`, `batch` | 06 | 后续 |
| M5 | `agent-driver-adapters` | `agent-adapters` | `cognition-port-contract`, `self-heal-tiered` | 10 §5 | 后续 |
| M6 | `service-mode-multinode` | `service-mode` | `orchestration-governance`, `mcp-agent-interface` | 05 §8 | 后续（可选） |

---

## 里程碑验收（对齐蓝图成功标准）

| 里程碑 | 完成即验证 | 蓝图 SC |
|---|---|---|
| M0 | 三份契约冻结 + 骨架可起停；契约测试通过（守 I-1/I-6） | 架构就绪 |
| M1 | 单站点：explore→crystallize→shadow replay（0 Token），T2 不被拦 | SC1/SC2/SC3(初)/SC9(雏形) |
| M2 | 人为改 DOM 触发分级自愈并回写；复杂页（canvas/shadow）可跑 | SC7/SC11 |
| M3 | 多站自动选档 + 硬目标边界与升级；行为/指纹一致性自检 | SC3/SC4 |
| M4 | 生命周期/恢复 + 护栏/审批；参数模板→批量 0 Token | SC5/SC8/SC10 |
| M5 | 本 AI 经 MCP 跑通探索/回放/批量；多 Agent 驱动 outbound 自愈 | SC6/SC9 |
| M6 | 多形状一致执行节点服务化 | 服务化 |

---

## 建议实现顺序

1. **M0 四个契约并行提案与实现** → 冻结契约。✅ 已完成并归档（2026-07-11）。
2. **M1 垂直切片**：四个 change 全部 ✅ 已实现并归档（2026-07-11）；首个 0 Token 闭环（探索→结晶→影子回放门禁 `draft→published`，token_cost=0）已由 `test/e2e/replay_gate_test.go` 验收。
3. **M2 进展**：`multimodal-sensing` ✅ 已实现并归档（2026-07-11）；其余两个提案实施顺序建议：
   - `locator-repository` 主体（映射/重排/索引/计划构造）只依赖 M0 已实现的 `skillpkg`/`registry`，**可与 M1 实现并行动工**；
   - `self-heal-tiered` 的纯逻辑切片（分级状态机、护栏、patch 事务性应用）可用 fake 依赖先行单测（L1 消费 `internal/sensing` 融合原语已就绪）；`SelfHealHook` 挂载点已随 M1 `replay-interpreter` 落地（`internal/interpreter/ports.go`），注入与 SC7 e2e gate 可动工。
4. 之后按 DAG 逐阶段**到达时再提案**（`openspec new change` + `/opsx:propose`），保持规格新鲜。

> 需要为 M3–M6 的某个 change 立即生成提案时，指名该 change-id 即可按同样方式分派 sub-agent 生成。
