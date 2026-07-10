# transport-driver-cdp-t2 · Proposal

## Why

蓝图（[`docs/blueprint/03-anti-detection.md`](../../../docs/blueprint/03-anti-detection.md) §1）用 2026 一手基准（31 目标 × 7 工具 × 3 轮）证明：反机器人检测分三层且各自独立，其中第③层"自动化协议层"是悬崖——Playwright/Puppeteer 及其补丁（patchright/rebrowser）仍在此层泄漏，被 Cloudflare/DataDome/Akamai 最硬目标拦截；唯一 **0 拦截** 的是裸 CDP 直驱系统 Chrome（控制面无 Playwright）。因此隐身阶梯的高强度档 **T2 必须放弃 Playwright 控制面**，改用 `--remote-debugging-pipe` 裸 CDP over pipe 直驱 headful 真实 Chrome（`channel=chrome`），无 TCP 端口、无 `Runtime.enable` 握手泄漏。

路线图（[`docs/roadmap/README.md`](../../../docs/roadmap/README.md)）把 `transport-driver-cdp-t2` 列为 M1 首个垂直切片的执行面基石：它与 `browser-runtime-lifecycle` 一起为 `explore-record-crystallize`、`replay-interpreter-zero-token` 提供"过第③层"的真实浏览器手脚，从而在单站点上第一时间证明"探索→结晶→0 Token 影子回放（T2 抗检测）"闭环成立（里程碑 M1，对应蓝图 SC3）。它依赖已冻结的 `browsernode-contract` 契约，是该契约的**首个真实实现**，据此校验契约确实可被异种语言驱动替换（守 I-1）。本 change 只交付 T2 驱动与其一致性自检，不含指纹派生算法、行为合成算法、会话池与选档记忆（分属 M3/M1 其它 change）。

## What Changes

- 新增 `drivers/driver-cdp/`：以 Python 子进程实现 `BrowserNode` gRPC 契约的 **T2 驱动**（参考 nodriver 一系），经 gRPC over UDS 作为**受控子进程**挂到 Go 控制面（守 I-1：语言选择藏在契约之后）。
- **裸 CDP over pipe 传输**：以 `--remote-debugging-pipe` 启动 headful 系统 Chrome（`channel=chrome`），CDP 命令走 pipe 文件描述符而非 TCP；**SHALL NOT** 开放任何 `--remote-debugging-port` TCP 端口，**SHALL NOT** 调用 `Runtime.enable`（避免第③层握手形状泄漏）。
- **实现 `BrowserNode` 全部原语**：`Capabilities` / `LaunchSession` / `Navigate` / `Snapshot`（AX-tree + 截图）/ `Resolve` / `HumanClick` / `HumanType` / `HumanScroll` / `Extract` / `Fetch`（走浏览器自身）/ `Assert` / `SaveState` / `CloseSession` / `SelfCheck`；拟人执行经**行为合成占位/接口**接入（具体生物力学算法属 M3 `behavior-synthesis`，此处留可注入接口 + 保底采样）。
- **一致性指纹注入接口**：会话 Warming 期通过 `Page.addScriptToEvaluateOnNewDocument` 在 top-of-frame 注入脚本（**接口 + 注入时机**由本 change 落地；具体 `(profile, seed)` 派生属 M3 `fingerprint-coherence`，此处留脚本注入接口与占位画像）。
- **`SelfCheck` 一致性报告（`stealth-selfcheck`）**：启动后跑内部探针，核对无 `navigator.webdriver`、无 `HeadlessChrome` 痕迹、指纹面自洽、未开放 TCP 调试端口、未调用 `Runtime.enable`，返回 `CoherenceReport` 供池在 Warming 阶段判定是否投用；不通过则拒绝投用。
- **诚实标注已知边界**：反调试陷阱（incolumitas / are_you_a_bot 类，需 C++ 级修改）所有 CDP 驱动同样触发，标记为已知限制；图形/音频验证码与风控人机等硬挑战经 `onEscalation` 升级人工，不盲目对抗（对应蓝图 SC4）。
- 新增抗检测基准验证：把"过第③层"（裸 CDP、无 `Runtime.enable`、无 TCP 端口、`SelfCheck` 通过）做成可复跑基准，纳入 T2 驱动的验收（对应蓝图 SC3）。

## Capabilities

### New Capabilities

- `driver-cdp`: T2 高强度传输驱动——`--remote-debugging-pipe` 裸 CDP over pipe 直驱 headful 系统 Chrome（`channel=chrome`），无 TCP 端口、无 `Runtime.enable`；以 Python 子进程实现 `BrowserNode` 全部原语，经 gRPC over UDS 受控挂载；含拟人执行接口、一致性指纹注入接口、`Fetch` 走浏览器自身、`secretRef` 机密传递、诚实的已知边界与升级人工钩子。
- `stealth-selfcheck`: 传输驱动启动后的一致性自检与报告——核对无 `navigator.webdriver`/无 `HeadlessChrome`、未开放 TCP 调试端口、未调用 `Runtime.enable`、指纹面自洽，产出 `CoherenceReport`（含逐项探针结果与整体是否可投用），供会话生命周期在 Warming→Ready 阶段判定与拒启。

### Modified Capabilities

（无。`openspec/specs/` 当前为空；本 change 不修改既有 capability 的 requirements，仅**消费**已提案的 `browsernode-contract` 契约。）

## Architecture Impact

- **对应蓝图**：03 §1（三层检测、第③层悬崖与基准）、§2（隐身阶梯 T2 行）、§4（指纹一致性注入 top-of-frame）、§5（行为合成 OS 级输入）、§8（已知边界诚实清单）、§9（AGPL 许可提示）；04 §4（`BrowserNode` 契约）、§4.1（`driver-cdp` 实现要点）、§5（会话创建时序含 `SelfCheck` 与地理校验）。
- **依赖 capability**：`browsernode-contract`（按 capability 名引用）——本 change 是该 gRPC 契约的首个真实实现，据此验证 I-1（契约可被异种语言驱动替换）。
- **架构不变量**：I-1（实现契约、可被替换，语言藏在契约之后）为核心；I-2（契约不含时序，拟人执行回放时重采样）、I-5（`secretRef`，明文不过 gRPC 边界）在原语实现中守护；I-4 不受影响（驱动侧回放 0 LLM 调用）。
- **进程与传输**：Python 驱动子进程 ↔ Go 控制面经 gRPC over UDS 隔离（AGENTS.md 技术栈约定）；Chrome ↔ 驱动经 CDP over pipe。
- **复用优先**：复用 `browsernode-contract` 的 proto 与契约测试骨架（同一契约测试须对本驱动通过）；不新增契约、不新增跨模块基础设施。新增的是 roadmap 明确规划的一个具体驱动实现。
- **非目标**：不含 `(profile, seed)` 指纹派生算法（M3 `fingerprint-coherence`）、不含生物力学行为合成算法（M3 `behavior-synthesis`）、不含会话池/生命周期状态机（M1 `browser-runtime-lifecycle`）、不含自动选档与升级记忆（M3 `stealth-ladder-tiers`）、不含 T0/T1/T3 驱动。

## Impact

- 新增代码：`drivers/driver-cdp/`（Python 子进程：CDP-over-pipe 传输、`BrowserNode` gRPC server、`SelfCheck` 探针、行为合成与指纹注入接口占位）。
- 依赖：引入 Python 运行时与 gRPC/protobuf Python 依赖（`grpcio` 等）；系统需安装 `channel=chrome` 的真实 Chrome。**参考 nodriver 为 AGPL-3.0**——本地个人使用无碍，若未来做联网服务分发需评估开源义务；替代（mochi MIT / 自研 Go 驱动）与风险在 design.md 论证。
- 契约：不改动 `api/proto/browsernode.proto`；若实现中发现契约缺口，须回到 `browsernode-contract` 修订而非在本 change 私自扩展（守 I-1）。
- 无破坏性变更（新增驱动，无既有 T2 实现）。
- 依赖：`browsernode-contract`（roadmap DAG：`A2 --> B2`）。
