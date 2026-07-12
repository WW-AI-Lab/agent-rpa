## Context

Agent-RPA 执行面需要一条隐身阶梯（T0–T3），但蓝图基准（03 §1）已证明没有单一浏览器传输能过所有反机器人层：最强隐身实现分散在 Python（nodriver）、未来 Bun（mochi）或自研 Go 中。若上层直接绑定某个传输库，架构将被单一实现锁死。蓝图因此把传输定为**接口**（不变量 I-1），语言选择藏在契约之后——这是低后悔决策。

本 change 是 M0 地基之一，roadmap 明确要求**最先冻结**契约：`browser-runtime-lifecycle`、`transport-driver-cdp-t2`、`explore-record-crystallize`、`multimodal-sensing`、`behavior-synthesis` 均依赖它。当前 `openspec/specs/` 为空，无既有传输接口可复用。约束来自 AGENTS.md：传输契约为 gRPC over UDS，`api/proto/browsernode.proto`；控制面 Go 单二进制；驱动为受控子进程；机密只进 Vault（I-5）。Stakeholders：控制面（回放解释器/Actor/池调度器）为消费者，各档驱动为实现者，契约测试为守门人。

## Goals / Non-Goals

**Goals:**
- 定义 `BrowserNode` gRPC 服务与 Profile→Session→Page 资源模型，冻结上层与传输之间的唯一接口边界（I-1）。
- 在 API 层面只暴露拟人原语（无裸 `Click`/`Type`/`Scroll`），且契约不携带任何轨迹/时序（I-2）。
- 用 `oneof { text | secretRef }` 确保明文凭据不过 gRPC 边界（I-5）。
- 提供契约测试骨架 + in-memory fake 驱动，证明"驱动可替换"是可验证的，而非口号。
- 约定 `Fetch` 走浏览器自身、`Snapshot` 产出对齐多模态包、`Capabilities` 支持能力协商与降档。

**Non-Goals:**
- 不实现任何真实驱动（T0–T3）——首个真实实现在 `transport-driver-cdp-t2`。
- 不实现会话池 / 生命周期状态机 / 崩溃恢复——属 `browser-runtime-lifecycle`。
- 不实现指纹派生、行为合成算法、多模态采集算法——分别属 M3、M2 的 change。
- 不实现 Vault 本体——本 change 仅约定 `secretRef` 引用形态。

## Architecture Assessment

### Existing Design Reuse

- `openspec/specs/` 当前为空，无既有 capability 或传输接口可复用；`bootstrap-praxisd-skeleton` 尚未定义传输契约。因此新增契约不是投机抽象，而是 roadmap DAG 中被多个下游显式依赖的地基。
- 复用既有约定而非新造：gRPC over UDS、`api/proto/` 目录、Go stub 生成，均已在 AGENTS.md/蓝图 04 §4 固化，本 change 严格遵循，不引入蓝图未涵盖的新协议。
- 契约方法集直接采用蓝图 04 §4 `classDiagram` 中列出的方法，不增不减，保证蓝图=契约一致。

### Boundaries and Ownership

- **capability 归属**：`browsernode-contract`，产物落 `api/proto/browsernode.proto` 及生成 stub、契约测试骨架、in-memory fake 驱动。
- **接口边界**：控制面 ↔ 驱动子进程之间唯一契约；上层只见 `BrowserNode` stub，不见任何驱动库。
- **数据/状态所有权**：`SessionHandle`/`PageRef`/`ElementRef` 由驱动侧分配并拥有，上层只持有不透明句柄；机密明文只驻驱动进程内存（解引用后）。
- **失败/超时/取消/资源释放**：本 change 只在契约层定义错误语义占位（gRPC status + `waitPolicy` 字段），具体重试/池化/回收职责下放给 `browser-runtime-lifecycle`；`CloseSession` 为资源释放入口。
- **并发**：契约不假设单会话串行；并发护栏由池层负责，契约仅要求 `SessionHandle` 可跨调用复用。

### Options and Rationale

- **传输协议：gRPC over UDS vs REST/JSON vs 直接进程内调用**。选 gRPC over UDS：强 schema（proto 即契约、天然生成多语言 stub，支撑 I-1 的异种语言驱动）、本地低开销、未来服务化可无痛换 mTLS+TCP。REST/JSON 弱 schema、需手写序列化、难以跨语言强约束。进程内调用则违背"驱动=隔离子进程"（崩溃/语言隔离）与 I-1。
- **拟人原语 vs 裸原语 + 服务端包装**。选择在契约层就删除裸 `Click`/`Type`/`Scroll`（借鉴 mochi 无 `page.click`）：把"防瞬移点击"变成**编译期不可绕过**的约束，而非运行期约定。若保留裸原语再靠文档约束，调用方随时可绕过，I-2 无法从边界强制。
- **机密：`oneof { text | secretRef }` vs 始终 secretRef vs 始终明文**。选 `oneof`：既支持探索期非敏感文本直传，又让凭据以引用传递；始终明文违背 I-5，始终 secretRef 会给非敏感场景带来无谓的 Vault 往返。
- **行为参数：可选 `BehaviorParams` vs 必填 vs 内联轨迹**。选可选采样约束、且禁止内联轨迹：默认由驱动按身份画像采样（I-2 的核心"记录做什么、重合成怎么做"）；内联轨迹会把固定时序带进契约，正是机器人签名。

### Quality Attributes

- **安全**：`secretRef` 保证明文不过边界，契约测试断言序列化捕获无明文（I-5 可验证）。
- **可测试性**：契约测试 + in-memory fake 驱动使"可替换性"成为 CI 可复跑断言（守 I-1）。
- **可维护性/可演进**：proto 版本化；新增能力经 `Capabilities` 协商而非破坏方法签名。
- **可部署性**：UDS 本地零配置；服务化时切 TCP/mTLS 不改上层。
- **性能**：契约层不引入额外拷贝；多模态包 `Snapshot` 按 `Capabilities` 裁剪，避免无谓采集。

### Complexity and Exceptions

- 新增依赖：gRPC/protobuf 工具链（`protoc`/`buf` + Go 插件）。必要性：I-1 要求跨语言强 schema 契约，这是 M0 各契约 change 共享基础设施，非本 change 独有。控制方式：仅生成 stub、不引入运行时重依赖。验证方式：契约测试在 CI 编译并运行。回滚方式：删除 proto 与生成物即可，无既有消费者（首个契约）。
- in-memory fake 驱动是新增测试构件而非生产抽象，仅编译进测试目标，不进入任何隐身档位。

## Decisions

- **D1 契约方法集与蓝图 04 §4 严格一致**（14 方法）。理由：蓝图为真理之源，避免契约与设计漂移。替代：按实现便利增删方法——被否，会破坏蓝图=契约不变式。
- **D2 只在契约暴露拟人原语**。理由：从 API 边界强制 I-2 的"无瞬移"。替代：裸原语+服务端拟人包装——被否，可绕过。
- **D3 `secretRef` 用 `oneof` 与 `text` 并存**。理由：兼顾非敏感直传与凭据引用，满足 I-5。替代：全明文/全引用——分别违背 I-5 与增无谓开销。
- **D4 契约不含轨迹/时序，`BehaviorParams` 仅为采样约束**。理由：守 I-2，回放期重采样。替代：内联轨迹——被否，等于把机器人签名写进契约。
- **D5 契约测试以 fake 驱动为基线、套件对实现无关**。理由：把 I-1 可替换性转成可复跑测试。替代：仅对真实驱动测试——被否，M0 阶段尚无真实驱动，且无法证明"可替换"。

## Risks / Trade-offs

- [proto 契约过早冻结，后续驱动发现字段不足] -> 用 `Capabilities` 协商 + proto 向后兼容（预留字段号、optional），能力扩展不破坏既有方法；重大变更走新 change 修订本 spec。
- [`oneof { text | secretRef }` 仍可能被误用为明文传凭据] -> 契约测试强制断言"含凭据的会话序列化无明文"；在 spec 中把它写成可测 scenario。
- [in-memory fake 与真实驱动行为偏差，导致契约测试"假绿"] -> 契约测试只断言契约层可观察行为（方法可调用、边界不含明文、能力协商、多模态对齐），不断言隐身/渲染语义；真实语义在 `transport-driver-cdp-t2` 的集成测试覆盖。
- [gRPC/protobuf 工具链引入构建复杂度] -> 作为 M0 共享基础设施一次性引入，锁定版本，仅用于代码生成。

## Migration Plan

- 首个契约，无既有消费者，无数据迁移。
- 部署步骤：落 `browsernode.proto` → 生成 Go stub → 契约测试骨架 + fake 驱动 → CI 跑通契约测试。
- 回滚：删除 `api/proto/browsernode.proto` 及生成物与契约测试即可完全回滚，不影响其它模块（下游 change 尚未实现）。

## Open Questions

- `LocatorBundle` 与 `Snapshot` 多模态包的**精确字段结构**由本 change 定义骨架，细化可能与 `multimodal-sensing`（M2）、`skill-package-schema`（M0）协同微调——本 change 只冻结必需的接口形态，字段细节留可扩展空间。
- `CoherenceReport` 的字段清单最小化定义（是否自洽/webdriver 痕迹/geo 校验），完整探针清单由 `transport-driver-cdp-t2` 的 `SelfCheck` 实现补齐。
