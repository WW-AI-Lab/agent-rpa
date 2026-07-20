## Why

`praxisd` 的产品主链 **MCP/REST 工具面 → orchestrator → session-pool → transport → BrowserNode 驱动子进程** 在 `cmd/praxisd` 装配缝上是断开的：探索链路注入 `orchestrator.NoTransportDialer`（`main.go` 装配点）、回放链路注入 `noDriverReplay`（`governance.go` 装配点）、`transport.New(...)` 未注入 `WithBrowser` 而永远是空池。实测证据：

- daemon 正常启动、全部组件 running（归档验收时为 15/15）、13 个工具经 `/api/tools` 可枚举；但 `POST /api/tools/open_session {domain}` 与 `explore_task` 均返回 `orchestrator: no browser transport driver configured`，`run_skill` 回放器为占位。
- 反面对照：直接驱动 `drivers/driver-cdp`（T2 裸 CDP + headful 真实 Chrome）抓取 `movie.douban.com/top250` 可跑通 `LaunchSession→Navigate→Snapshot→Extract→CloseSession`（抽到 25 条标题、截图 517KB、自检 usable、无 `Runtime.enable`、无 TCP 调试端口、无孤儿进程）。

即"零件"齐备（driver-cdp、interpreter、recorder、crystallizer、profile、lifecycle、pool、`NewUDSDialer` 均已实现且各有测试），唯独缺"把浏览器传输这一层接进 daemon"的生产装配代码。这是路线图长期挂着的 M1 发布 gate（`transport-driver-cdp-t2` 真实驱动装配 + `replay-interpreter` 真实 ReplayRunner）。不补齐，任何"真实站点/真实 Chrome/整体产品能力"的验证都无法进行。

## What Changes

- 新增**生产版驱动进程监督器**：按配置定位驱动子进程（driver-cdp 的 venv python / 二进制）、分配 UDS 路径、`exec` 拉起、健康探活、以 POSIX 进程组优雅 SIGTERM/超时强杀并连带清理 Chrome（无孤儿）；子进程环境使用显式最小 allowlist，不继承控制面机密。参考 `drivers/cdp/harness.go` 现有逻辑提炼到生产包。
- 新增 **`browsernode.BrowserNodeClient → core.BrowserNode` 适配器**：把 proto 生成的 14 方法契约客户端适配为 `session-pool`/`browser-lifecycle` 消费的 5 方法 `core.BrowserNode` 子集（承载可替换、契约不变，守 I-1）。
- 新增 **`runtime.driver` 配置子段**：驱动启用开关、驱动种类与二进制/venv 路径、`PRAXIS_CHROME_PATH` 透传、tier→driver 映射；**默认空 = 无驱动空池**（守 I-6，回滚即置空）。
- **接线探索链路**：装配点把 `NoTransportDialer` 换为经进程监督器 + `transport.NewUDSDialer` 的真实拨号器。
- **接线回放链路**：以真实 `ReplayRunner` 替换 `noDriverReplay`——从 `registry` 按 `SkillRef@Version` 载入技能包，经会话池护栏内取得会话，交 `interpreter.Interpreter.Run` 执行 0 Token 确定性回放（守 I-4），并注入 vault 解引用与自愈挂载点；完整状态快照恢复入口就绪前，动作前落 `non-resumable` checkpoint、恢复请求安全拒绝，避免从头重放副作用。
- **扩展会话租约契约**：让 `session-pool` 的会话租约向回放消费方暴露底层 `BrowserNode` 会话句柄，使回放在**不旁路护栏**的前提下取得可用客户端（唯一需要架构决策的接缝，详见 design.md）。
- 新增**真实 Chrome 全链自检 gate**：一个受 env 门控（默认跳过）的最小 e2e，验证 daemon 经真实驱动跑通 探索→结晶→回放 且 `token_cost==0`。

破坏性：无。默认配置行为不变（无驱动空池、失败诚实，I-6）；仅当显式启用 `runtime.driver` 才拉起真实驱动。

## Capabilities

### New Capabilities
- `driver-runtime-assembly`: daemon 装配层如何把真实 `BrowserNode` 驱动（首档 T2 driver-cdp）接入控制面——进程监督器、client→core 适配、`runtime.driver` 配置、探索/回放两条链路的真实接线、真实 Chrome 全链自检 gate；默认无驱动是合法空池形态（I-6）。

### Modified Capabilities
- `session-pool`: 会话租约 SHALL 向护栏内的回放消费方暴露其底层 `BrowserNode` 会话句柄（客户端 + `SessionHandle` + 当前 `PageRef`），使 0 Token 回放取用会话时不旁路并发/速率护栏与暖复用计数（守 I-4/I-3）。

## Architecture Impact

- 复用而非重写：`drivers/driver-cdp`（已归档 T2 驱动）、`internal/transport/dial_uds.go`（`NewUDSDialer`，service-mode 在途产物）、`internal/transport/lifecycle` + `pool` + `profile`（生命周期/池/身份库已实现）、`internal/interpreter`（完整回放引擎）、`internal/registry`（技能包载入）、`internal/selfheal`（自愈挂载）、`internal/vault`（Secret Broker）。
- 影响的现有 specs：`driver-cdp`（其"控制面 SHALL 能启停/探活驱动子进程"要求由本装配落地）、`session-pool`（租约暴露会话句柄）、`replay-interpreter`（其引擎被真实 runner 消费）、`daemon-runtime`（组件装配点占位替换语义）、`config`（`runtime.driver` 子段由本 capability 拥有 schema，config 已把 `runtime` 注册为合法顶层 key）。
- 关键接缝与决策：`orchestrator.SessionLease`/`SessionBroker` 与 `core.Session` 如何把浏览器客户端交给解释器——扩展租约携带句柄，而非让 runner 另开连接绕过池（避免破坏护栏与 I-1）。
- 不变量守护：I-1（承载/驱动经契约替换，adapter 不外泄具体库）、I-3（暖复用/护栏计数经会话池单点）、I-4（回放 `token_cost==0`）、I-5（机密只走 `%vault:%` 占位，不落线格式/日志）、I-6（无驱动配置仍启动、失败诚实）。

## Impact

- 代码：新增 `internal/transport/driverproc`（进程监督器）、`internal/transport/nodeadapter`（client→core 适配）、`internal/replayrun`（真实 ReplayRunner）；修改 `cmd/praxisd/main.go`、`cmd/praxisd/governance.go` 装配；扩展 `internal/orchestrator/ports.go` 的 `SessionLease`、`internal/transport/core` 的 `Session`。
- 配置：`praxis.config.example` 增补 `runtime.driver` 段与说明；`internal/transport/core` 的 `ParseRuntimeConfig` 增补解析。
- 依赖：不新增第三方 Go 依赖；运行期新增对本机 driver-cdp `.venv` + 真实 Chrome 的可选依赖（仅启用驱动时）。
- 测试：新增 adapter/进程监督器单测、真实 runner 契约测试、真实 Chrome 全链 e2e（env 门控）；不变量守护测试（I-1/I-4/I-5/I-6）。
