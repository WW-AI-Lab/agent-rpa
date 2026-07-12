## Why

Agent-RPA 的执行面必须支持一条隐身阶梯（T0 TLS-HTTP / T1 Patchright / T2 裸 CDP / T3 极限），但蓝图已证明没有任何单一浏览器传输能通过所有反机器人层（03 §1）。因此传输必须是一个**接口**而非具体库（不变量 I-1），上层回放解释器/Actor 只依赖统一契约、不感知底层驱动。作为 M0 地基之一，`browsernode-contract` 必须**最先冻结**：`browser-runtime-lifecycle`、`transport-driver-cdp-t2`、`explore-record-crystallize`、`multimodal-sensing`、`behavior-synthesis` 等后续 change 都依赖它（roadmap DAG）。契约不定好，后续实现会各自绑定具体传输、架构不变量将被侵蚀。

本 change 只定义**契约与资源模型**，不含任何具体驱动实现——把"做什么"的接口边界钉死，让不同语言/不同隐身强度的驱动子进程可热替换。

## What Changes

- 新增 `api/proto/browsernode.proto`：定义 `BrowserNode` gRPC 服务，方法覆盖 `Capabilities` / `LaunchSession` / `Navigate` / `Snapshot`（多模态）/ `Resolve` / `HumanClick` / `HumanType` / `HumanScroll` / `Extract` / `Fetch` / `Assert` / `SaveState` / `CloseSession` / `SelfCheck`。
- 定义 **Profile → Session → Page** 三层资源模型的消息类型：`IdentitySpec`、`Tier`、`ProxySpec`、`SessionHandle`、`PageRef`、`ElementRef`、`LocatorBundle` 等。
- **只暴露拟人原语**：契约层面**不存在**裸 `Click`/`Type`/`Scroll`，只有 `HumanClick`/`HumanType`/`HumanScroll`，从 API 边界杜绝"机器人式瞬移点击"。行为参数 `BehaviorParams` 仅作为可选的采样约束传入；**契约不携带任何具体轨迹/时序**（守 I-2）。
- **机密以 `secretRef` 传递**：`HumanType` 等携带文本的方法用 `oneof { text | secretRef }`，明文凭据永不过 gRPC 边界（守 I-5）。
- **`Fetch` 走浏览器自身**：契约约定旁路请求经会话所属 Chromium 发出，保持 JA4/H2 一致，而非驱动侧独立 HTTP 栈。
- 新增契约测试骨架（contract test）：以契约为唯一真理源，验证任意实现的 `BrowserNode` 均满足同一行为约束，保证驱动可替换（守 I-1）。
- 提供一个最小 **in-memory fake 驱动**（仅用于契约测试，不属于任何隐身档位），作为契约测试的被测对象与后续真实驱动的对照基线。

## Capabilities

### New Capabilities
- `browsernode-contract`: 可插拔浏览器传输的 gRPC 契约与资源模型——定义 `BrowserNode` 服务、Profile→Session→Page 资源模型、拟人原语集合、`secretRef` 机密传递约定、`Capabilities` 能力协商，以及保证驱动可替换的契约测试。

### Modified Capabilities
<!-- 无：openspec/specs/ 当前为空，本 change 不修改既有 capability 的 requirements。 -->

## Architecture Impact

- **对应蓝图**：04 §4（`BrowserNode` 契约、§1 资源模型）、03 §5（只暴露拟人原语、回放重采样）、12（`Snapshot` 多模态包）。
- **架构不变量**：I-1（传输是接口，语言选择藏在契约之后）、I-2（契约不含时序，时序回放时按身份画像重采样）、I-5（`secretRef`，明文不过边界）。
- **传输契约**：gRPC over UDS，符合 AGENTS.md 技术栈约定；生成的 Go stub 落 `api/proto/`，被控制面（回放解释器/Actor/池调度器）依赖。
- **复用优先**：`openspec/specs/` 当前为空、无既有传输接口可复用，故新增契约属 roadmap 明确规划的地基能力（非投机抽象）；具体理由、替代方案与回滚见 design.md。
- **下游依赖**：`browser-runtime-lifecycle`（消费 `LaunchSession`/`SelfCheck`/`SaveState`）、`transport-driver-cdp-t2`（首个真实实现）、`explore-record-crystallize`（消费 `Snapshot`/拟人原语）、`multimodal-sensing`（消费 `Snapshot`）、`behavior-synthesis`（消费 `BehaviorParams`）。
- **非目标**：不含任何具体驱动（T0–T3）实现、不含会话池/生命周期状态机、不含指纹派生与行为合成算法、不含 Vault 本体（仅约定 `secretRef` 引用形态）。

## Impact

- 新增文件：`api/proto/browsernode.proto` 及其生成的 Go stub；契约测试骨架与 in-memory fake 驱动。
- 依赖：引入 gRPC/protobuf 工具链（`protoc` 或 `buf` + Go 插件）——这是 M0 各契约 change 共享的基础设施。
- 无破坏性变更（首个契约，无既有消费者）。
- 依赖：无（roadmap 中本 change 无前置依赖）。
