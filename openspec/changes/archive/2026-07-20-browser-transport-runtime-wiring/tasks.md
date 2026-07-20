## 1. 冻结共享契约（主 agent 顺序，先行 gate）

- [x] 1.1 定义 `runtime.driver` 配置子段的 Go 强类型结构与解析入口：扩展 `internal/transport/core` 的 `ParseRuntimeConfig`，新增 `DriverConfig{Enabled, Kind, VenvPython/Command/Args, ChromePath, TierMap}`，默认 `Enabled=false`；非法值启动期报错。完成标准：单测覆盖"缺省=禁用""启用但定位字段缺失=报错""合法字段=解析成功"。这是配置契约，下游任务依赖，必须先定。
- [x] 1.2 扩展会话句柄暴露契约：在 `internal/transport/core` 的 `Session` 接口新增只读访问器暴露底层 `BrowserNode`/`SessionHandle`/`PageRef`；在 `internal/orchestrator/ports.go` 的 `SessionLease` 新增对应访问器。仅增只读方法，不改既有方法签名。完成标准：`core.FakeNode`/既有测试实现补齐访问器且 `go build ./...` 通过。这是 D1 接缝，回放任务依赖，必须先定。
- [x] 1.3 冻结进程监督器对外接口：`internal/transport/driverproc` 暴露实现 `core.Launcher` 的构造函数签名（吃 `DriverConfig` + logger，产出 `core.Launcher`）。完成标准：接口签名评审通过、占位实现可编译。后续 2.1 填充实现。

## 2. 核心实现（契约冻结后可并发）

- [x] 2.1 实现生产版驱动进程监督器 `internal/transport/driverproc`：从 `drivers/cdp/harness.go` 提炼非测试逻辑（定位 venv python / 分配短 UDS 路径 / `exec.CommandContext` 拉起 `python -m driver_cdp --uds <path>` / 探活循环 / POSIX 进程组 SIGTERM + 超时强杀 / 无孤儿守卫 / 仅以安全环境 allowlist 透传系统变量与显式 `PRAXIS_CHROME_PATH`）；实现 `core.Launcher.Launch`（拉子进程→`NewUDSDialer` 取客户端→经 2.2 适配器包装为 `core.BrowserNode`→交 `lifecycle.Manager` 完成 Warming 自检门）。上下文输入：`drivers/cdp/harness.go`、`internal/transport/dial_uds.go`、`internal/transport/lifecycle`。
- [x] 2.2 实现 `internal/transport/nodeadapter`：`browsernode.BrowserNodeClient`(14 方法) → `core.BrowserNode`(5 方法子集) 适配 + proto↔`core` 领域类型互转（`Caps/IdentitySpec/Tier/ProxySpec/SessionHandle/CoherenceReport/StateRef`）。上下文输入：`internal/transport/fingerprint_adapter.go`（转换先例）、`internal/transport/core/port.go`、`api/proto/browsernode.pb.go`。可与 2.1 并发（2.1 依赖其类型，先约定 struct 再并行）。
- [x] 2.3 实现真实 `ReplayRunner`（`internal/replayrun`）：按 `SkillRef@Version` 从 `registry` 载入 `Doc`→经 `SessionLease` 取客户端+句柄→`interpreter.NewInterpreter(...).Run(RunRequest{Doc, Inputs, Client, Session, Page})`→组装 `ReplayResult`；注入 `WithVaultResolver`(vault Broker) + `WithSelfHealHook`(selfheal)；实现消费式 `ReplayTelemetry(runID)` 以自动接上 `observedReplayRunner` 留痕。解释器尚无完整状态快照恢复入口时，动作前落 `non-resumable` checkpoint，任何 `Resume` 在借浏览器前安全拒绝，绝不从头重放副作用。组合模式照 `internal/interpreter/shadow/gate.go`。依赖 1.2。
- [x] 2.4 装配接线（主 agent 顺序，改共享文件 `cmd/praxisd/main.go` + `governance.go`）：启用驱动时 `transport.New(cfg, logger, transport.WithBrowser(launcher, profile.New(cfg, logger)))`；探索链路 `NoTransportDialer` → 经监督器的真实 `NodeDialer`；回放 `noDriverReplay` → 2.3 的真实 runner；`transportLease` 透传句柄。选档器需要 probe/site-memory 等独立依赖，本 change 不注入 `WithSelector`，调用方显式 tier 语义保持不变。禁用驱动时保持今天的空池/占位路径。依赖 2.1/2.2/2.3。
- [x] 2.5 更新 `praxis.config.example`：新增 `runtime.driver` 段（`enabled`/`kind`/`venv_python`/`chrome_path`/说明），标注默认禁用与启用前置（`make driver-cdp-venv` + 真实 Chrome）。

## 3. Parallelization Plan

- [x] 3.1 契约冻结阶段（任务组 1）必须由**主 agent 顺序**完成：`DriverConfig`、`Session`/`SessionLease` 访问器、监督器接口是跨任务共享契约，冻结前不分派。
- [x] 3.2 实现阶段可并发：派 sub-agent（模型 Fable5）分别做 2.1（监督器，上下文 `drivers/cdp/harness.go` + `dial_uds.go` + `lifecycle`）与 2.2（适配器，上下文 `fingerprint_adapter.go` + `core/port.go` + `browsernode.pb.go`）；两者仅经 1.3 约定的 struct 交界，读写范围互不重叠（各自新建包）。2.3（真实 runner，上下文 `shadow/gate.go` + `interpreter/engine.go` + `registry`）可与 2.1/2.2 并发。
- [x] 3.3 装配接线 2.4 改动 `cmd/praxisd/main.go` 与 `governance.go` 共享文件，必须由**主 agent 顺序**在 2.1/2.2/2.3 合并后完成，并负责汇总冲突。
- [x] 3.4 验证任务（4.x）中的单测/静态检查可由 sub-agent 并发编写；真实 Chrome e2e（4.4）因需独占本机 Chrome，由主 agent 串行运行取证。

## 4. Architecture Verification

- [x] 4.1 单元测试（可 sub-agent 并发）：`driverproc` 探活成功/超时/SIGTERM 无孤儿（对 fake 二进制与缺失 venv 分支）；`nodeadapter` 5 方法互转正确性；`DriverConfig` 解析三分支（缺省/启用/非法）。对应 spec「生产版驱动进程监督器」「BrowserNodeClient 到 core.BrowserNode 适配」「runtime.driver 配置子段」。
- [x] 4.2 契约测试（I-1，可 sub-agent）：`nodeadapter` 包装的 `core.BrowserNode` 与 `core.FakeNode` 过同一生命周期用例；静态断言 `driverproc`/`nodeadapter`/装配层 Go 侧零具体驱动库 import（仅 `exec` + `BrowserNode` 契约），加入 `test/invariants` 依赖边界守护。
- [x] 4.3 回放不变量测试（I-4/I-3/I-5，可 sub-agent）：真实 runner 在 fake BrowserNode + bufconn 上回放断言 `token_cost==0`；回放取会话必经 `Acquire`/`Release`（运行时断言未旁路护栏）；fake 驱动的 `%vault:%` 线格式/日志无明文否定用例；`Resume` 在借浏览器前安全拒绝且动作前已落 `non-resumable` checkpoint。对应 spec「回放链路真实接线且零 Token」「会话租约向回放暴露底层浏览器句柄」。
- [x] 4.4 真实 Chrome 全链 e2e（主 agent 串行取证，env 门控默认跳过）：启用 `runtime.driver` 后经 daemon 真实驱动跑通探索→结晶→回放，断言技能入库、回放 `token_cost==0`、CloseSession 后无孤儿 Chrome。对应 spec「真实 Chrome 全链自检 gate」。记录所用 driver、是否真实 Chrome、目标页面与未覆盖 gate。
- [x] 4.5 I-6 回滚验证（可 sub-agent）：置空/删除 `runtime.driver`（或 `enabled: false`）后 daemon 正常启动、全部组件 running（当前实测 15/15）、`open_session`/`run_skill` 返回结构化"未装配驱动"错误而非崩溃；`go test ./...`（不含 integration tag）不拉起任何浏览器。对应 spec「runtime.driver 配置子段与默认无驱动」。
- [x] 4.6 门槛套件（主 agent 汇总）：`go build ./...`、`go test ./...`、`openspec validate --all --strict`、`git diff --check` 全绿；真实 Chrome 声明附本地 Chrome 运行证据（截图/日志），不得把 fake/bufconn 结果表述为真实站点验收。
