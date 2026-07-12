## MODIFIED Requirements

### Requirement: BrowserNode gRPC 服务契约

系统 SHALL 在 `api/proto/browsernode.proto` 定义单一 `BrowserNode` gRPC 服务，作为上层与浏览器传输之间唯一的接口边界。上层（回放解释器 / Actor / 池调度器）MUST 只依赖该契约，不得依赖任何具体驱动（patchright、裸 CDP、TLS-HTTP 等）的私有能力（守 I-1）。该服务 MUST 通过 gRPC 暴露；本地默认经 **gRPC over UDS** 暴露，服务化模式下 MAY 经 **gRPC over mTLS+TCP** 暴露给远程控制面。承载与鉴权的这一演进 MUST NOT 改变本服务的方法集与领域类型——14 方法与全部 request/response 消息类型逐字不变，上层对承载形态无感知（守 I-1，服务化只换承载、契约不变，蓝图 05 §8 / 01 §6）。

服务 MUST 包含且仅包含以下方法：`Capabilities`、`LaunchSession`、`Navigate`、`Snapshot`、`Resolve`、`HumanClick`、`HumanType`、`HumanScroll`、`Extract`、`Fetch`、`Assert`、`SaveState`、`CloseSession`、`SelfCheck`。

#### Scenario: 契约文件定义完整方法集

- **WHEN** 编译 `api/proto/browsernode.proto`
- **THEN** 生成的 `BrowserNode` 服务恰好暴露上述 14 个方法，且每个方法都有明确的 request/response 消息类型

#### Scenario: 上层不依赖具体驱动

- **WHEN** 检视控制面对传输的调用点
- **THEN** 所有调用只经由 `BrowserNode` 生成的 stub 完成，代码中不出现任何具体驱动库的直接引用

#### Scenario: 承载从 UDS 演进为 mTLS+TCP 不改契约

- **WHEN** 控制面在服务化模式下经 gRPC over mTLS+TCP 连接远程执行节点的 `BrowserNode`（替代本地 UDS 承载）
- **THEN** 暴露的方法集仍恰好为上述 14 个方法、领域 message 类型逐字不变，`browsernode-contract` 的契约测试无需修改即通过（守 I-1 承载可替换）
