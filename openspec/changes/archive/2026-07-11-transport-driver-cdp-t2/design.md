# transport-driver-cdp-t2 · Design

## Context

Agent-RPA 隐身阶梯的高强度档 T2 面对的是反机器人检测的第③层"自动化协议层"（[`03-anti-detection.md`](../../../docs/blueprint/03-anti-detection.md) §1）。该层与 JS 指纹层（①）、TLS/网络层（②）相互独立，检测的是"浏览器如何被驱动"：`Runtime.enable`/`Target.setAutoAttach` 的握手形状、CDP 连接方式（TCP 端口 vs pipe）、WebDriver/ChromeDriver 标记。

2026 一手基准（Ian Paterson，31 目标 × 7 工具 × 3 轮 = 651 判定）给出硬约束：以 Playwright 为控制面的方案存在天花板——vanilla Playwright 与 rebrowser 的拦截集完全相同，CDP-leak 补丁在最硬目标上"等于没打"；patchright 仅多过 1 个，靠的是 `channel=chrome` 而非补丁本身；唯一 **0 拦截** 的是 nodriver（裸 CDP 直连系统 Chrome，控制面无 Playwright）。结论：T2 必须放弃 Playwright 控制面，改用裸 CDP over pipe 直驱 headful 真实 Chrome。

本 change 是 `browsernode-contract`（M0 已冻结契约）的**首个真实驱动实现**，位于 M1 首个垂直切片。控制面为 Go 单二进制 `praxisd`（[`bootstrap-praxisd-skeleton`](../bootstrap-praxisd-skeleton/proposal.md)），而"过第③层"的最强现成实现当前在 Python（nodriver 系）。约束：守 I-1（传输是接口、可替换）、I-2（契约不含时序）、I-5（机密不过边界）；诚实标注已知边界（[`03`](../../../docs/blueprint/03-anti-detection.md) §8）。

## Goals / Non-Goals

**Goals:**

- 交付 T2 驱动 `driver-cdp`：`--remote-debugging-pipe` 裸 CDP over pipe、无 TCP 端口、无 `Runtime.enable`、headful `channel=chrome`。
- 完整实现 `BrowserNode` 全部原语，并通过 `browsernode-contract` 同一套契约测试（证明 I-1 可替换）。
- 交付 `stealth-selfcheck`：`SelfCheck` 产出 `CoherenceReport`，核对无自动化痕迹、传输形状合规、指纹面自洽，不通过则拒启。
- 落地一致性指纹注入的**时机与接口**（top-of-frame）、拟人执行的**行为合成接口**（含保底采样），把具体算法留给 M3。
- Python 驱动子进程经 gRPC over UDS 受控挂到 Go 控制面，进程隔离、无孤儿。
- 把"契约一致性 / SelfCheck 通过 / 无 Runtime.enable / 无 TCP 端口 / 过第③层基准"转成可验证任务。

**Non-Goals:**

- 不实现 `(profile, seed)` 指纹派生算法（M3 `fingerprint-coherence`，本 change 仅注入占位画像）。
- 不实现生物力学行为合成算法（M3 `behavior-synthesis`，本 change 仅留接口 + 保底采样）。
- 不实现会话池/生命周期状态机/暖启动复用（M1 `browser-runtime-lifecycle`）。
- 不实现自动选档与升级记忆（M3 `stealth-ladder-tiers`）。
- 不实现 T0/T1/T3 驱动，不修改 `browsernode.proto` 契约本身。
- 不承诺绕过反调试陷阱与硬验证码（诚实边界，升级人工）。

## Architecture Assessment

### Existing Design Reuse

- **复用 `browsernode-contract`**：直接消费其 `api/proto/browsernode.proto` 生成的 Python stub，实现 server 侧；复用其**契约测试骨架**与 in-memory fake 驱动作为对照基线——同一套契约测试必须对 `driver-cdp` 通过，这是 I-1 的可执行证据。不新增契约、不扩展 proto。
- **复用 `bootstrap-praxisd-skeleton` 的 `internal/transport` 装配点与 `drivers/` 目录占位**：本 change 在 `drivers/driver-cdp/` 落地驱动子进程，由控制面 transport 组件按受控子进程启停，无需改动生命周期机制。
- **无既有 T2 实现可复用**：`openspec/specs/` 当前为空；这是路线图明确规划的首个真实驱动，非投机抽象。

### Boundaries and Ownership

- **capability 归属**：`driver-cdp`（传输实现）与 `stealth-selfcheck`（自检报告）；均属执行面，落 `drivers/driver-cdp/`。
- **进程边界**：Go 控制面 ↔ Python 驱动子进程经 gRPC over UDS；驱动子进程 ↔ 系统 Chrome 经 CDP over pipe（fd）。两段边界都由驱动进程拥有并负责清理。
- **状态所有权**：Chrome 进程句柄、pipe fd、CDP 会话状态、注入脚本 handle 由驱动进程拥有；会话身份画像（占位）由控制面下发、驱动只读注入。
- **失败/取消/超时/资源释放**：驱动负责——CDP 命令超时与重试、会话崩溃上报、`CloseSession`/进程终止信号下连带杀掉 Chrome、pipe fd 回收，不留孤儿进程与残留调试端口。机密解引用仅驻驱动内存（I-5）。
- **并发**：一身份一进程（[`04`](../../../docs/blueprint/04-browser-runtime.md) §1）；本 change 单会话即可验证，多会话池化不在范围内。

### Options and Rationale

- **传输实现语言**：选 Python（参考 nodriver 系）。理由：过第③层的最强现成实现在 Python，最快在 M1 证明蓝图。替代：Bun/TS(mochi) 或自研 Go 驱动（见 Decisions D2/D3）。语言藏在 `BrowserNode` 契约之后，属低后悔决策。
- **CDP 连接方式**：选 pipe（`--remote-debugging-pipe`），排除 TCP 端口。理由：第③层检测 CDP 连接方式；pipe 无监听端口、更难被探测。
- **脚本执行路径**：避免 `Runtime.enable`，改用带显式 `contextId` 的 `Runtime.evaluate` 与 `Page.addScriptToEvaluateOnNewDocument`。理由：`Runtime.enable` 握手形状是第③层强信号。

### Quality Attributes

- **安全/合规**：机密 `secretRef` 只在驱动内存解引用；硬挑战升级人工；日志/落盘状态脱敏（I-5、SC4）。
- **可靠性**：会话崩溃上报、进程连带清理、`SelfCheck` 拒启不合规会话。
- **可测试性**：契约测试（契约一致性）+ 传输形状断言（无端口/无 `Runtime.enable`）+ 抗检测基准（过第③层）+ `SelfCheck` 单测；关键约束均可自动化。
- **可观测性**：CDP 方法调用可被记录以断言"全程无 `Runtime.enable`"。
- **可维护性/可替换**：契约在前、驱动可替换（I-1），未来可平移到 mochi/自研 Go。

### Complexity and Exceptions

- **新增外部依赖**：Python 运行时 + `grpcio`/`protobuf`；系统需 `channel=chrome`。必要性：过第③层的现成能力在 Python 生态。控制方式：以 gRPC over UDS 子进程隔离，语言不侵入 Go 核心。验证：契约测试 + 基准。回滚：见 Migration Plan。
- **AGPL 风险**（nodriver=AGPL-3.0）：见 Decisions D3 与 Risks，本地个人使用无碍，服务化分发需评估——不直接内联其代码为宜，优先自研 pipe 传输或采用 MIT 参考实现。

## Decisions

- **D1：裸 CDP over pipe，放弃 Playwright 控制面。** 理由：基准证明 Playwright 系（含 patchright/rebrowser）过不了第③层，唯一 0 拦截是裸 CDP 直连。替代：继续用 patchright（T1 已覆盖，够不到 T2 目标）→ 拒。映射 I-1：仅是 `BrowserNode` 的一个实现，上层无感。
- **D2：驱动用 Python 子进程，经 gRPC over UDS 隔离于 Go 核心。** 理由：Go 做控制面（守护、并发、单二进制）最省心，而最强隐身实现在 Python；子进程 + 契约隔离两全。替代：全 Go 自研裸 CDP（生态未成熟、拖慢 M1）→ 暂缓为 D3 的未来项。映射 I-1：语言选择完全藏在契约之后，可随生态替换。
- **D3：许可与实现来源——优先自研 pipe 传输 / MIT 参考（mochi），审慎对待 AGPL（nodriver）。** 理由：nodriver 为 AGPL-3.0，本地个人使用无碍，但若未来做联网服务分发（M6 `service-mode-multinode`）会触发开源义务。策略：把 nodriver 作为**行为参考**而非直接内联依赖；实现以自研的 `--remote-debugging-pipe` + CDP 客户端为主干；如需第三方，优先 MIT 的 mochi 思路。替代：直接依赖 nodriver（分发风险）→ 仅本地场景可接受，服务化前须替换。此风险写入 Risks。
- **D4：指纹派生与行为合成留接口、本 change 不实现算法。** 理由：分属 M3，且蓝图要求 `(profile, seed)` 关系型派生自洽；本 change 只钉注入时机（top-of-frame，页面脚本前）与可注入接口 + 保底采样，避免与 M3 抢边界。替代：本 change 顺手实现简版派生 → 会与 M3 冲突、破坏边界 → 拒。

## Risks / Trade-offs

- [nodriver AGPL-3.0 分发义务] -> 作为参考而非内联依赖；主干自研 pipe 传输；服务化前（M6）评估并替换为 MIT/自研，风险显式记录于本节与 proposal。
- [反调试陷阱（incolumitas 类）所有 CDP 驱动同样触发，需 C++ 级修改] -> 标记为已知限制，不谎称绕过；必要时 T0 旁路或人工（SC4）。
- [图形/音频验证码、风控人机硬挑战] -> `onEscalation` 升级人工，不盲目对抗（责任使用底线）。
- [Python 子进程 + headful Chrome 资源开销高（T2 较重）] -> 仅高强度档启用；池化/回收由 `browser-runtime-lifecycle` 负责，本 change 保证单会话干净启停。
- [依赖系统安装的 `channel=chrome`，环境差异] -> 启动前探测 Chrome 可执行；缺失时明确报错而非降级伪装。
- [`Runtime.enable` 被间接触发（某些 CDP 域隐式依赖）] -> 以"全程 CDP 方法记录 + 断言无 `Runtime.enable`"的测试固化，防回归。

## Migration Plan

- **部署**：`driver-cdp` 作为受控子进程随控制面按需启动；系统预装 `channel=chrome`；Python 依赖随驱动打包。首个垂直切片仅需单会话可用。
- **回滚**：本 change 纯新增、无破坏性。回滚 = 移除/停用 `drivers/driver-cdp/` 并在控制面 transport 装配点取消注册该驱动；`browsernode-contract`、其它 driver 与控制面不受影响（I-1 保证上层无感）。若因 AGPL/资源问题需替换实现，按 D3 平移到 MIT/自研 Go，契约与契约测试不变。

## Open Questions

- 自研 pipe 传输 vs 采用 mochi(MIT) 参考的具体取舍，可在实现期依工作量再定；不影响契约与本 change 的验收口径。
- OS 级输入注入（CDP-Patches 路径）在 macOS 上的具体落地细节留待 `behavior-synthesis`（M3）细化；本 change 仅保证接口与保底采样非瞬移。
