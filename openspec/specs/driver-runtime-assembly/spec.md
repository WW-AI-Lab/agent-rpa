# driver-runtime-assembly Specification

## Purpose
TBD - created by archiving change browser-transport-runtime-wiring. Update Purpose after archive.
## Requirements
### Requirement: 生产版驱动进程监督器
控制面 SHALL 提供生产版驱动进程监督器，按 `runtime.driver` 配置定位并以受控子进程方式拉起 `BrowserNode` 驱动（首档 `kind: cdp` 即 driver-cdp），为其分配一个 Unix Domain Socket 路径、经 gRPC over UDS 建立契约连接、在就绪前做健康探活，并在会话关闭或 daemon 停止时以 SIGTERM 优雅终止、超时强杀兜底。监督器 SHALL 保证被终止的驱动连带关闭其所辖 Chrome，不留孤儿进程与调试端口。驱动子进程环境 SHALL 由显式最小 allowlist 构造，MUST NOT 隐式继承 daemon 的 `PRAXIS_VAULT_*`、Vault master key、云凭据、DSN/token/key/secret 或代理变量。监督器 SHALL NOT 在 Go 侧 import 任何具体驱动实现库（仅 `exec` 外部进程 + `BrowserNode` 契约），守 I-1/I-5。

#### Scenario: 拉起驱动子进程并探活就绪
- **WHEN** `runtime.driver.enabled: true` 且配置指向可运行的 driver-cdp
- **THEN** 监督器 `exec` 驱动子进程、经 UDS 连上其 `BrowserNode` 服务、探活成功后返回可用客户端

#### Scenario: 探活超时结构化失败
- **WHEN** 驱动子进程启动后在预算内未在 UDS 上就绪（缺 venv / 缺 Chrome / 崩溃）
- **THEN** 监督器判定启动失败并返回携子进程输出的结构化错误，SHALL NOT 无限等待或 panic

#### Scenario: 终止连带清理无孤儿
- **WHEN** 会话关闭或 daemon 停止触发监督器终止某驱动子进程
- **THEN** 驱动收到 SIGTERM 优雅关闭并连带结束其 Chrome；超时未退出则强杀兜底，无孤儿进程与残留调试端口

#### Scenario: 外部驱动不继承控制面机密
- **WHEN** daemon 环境含 Vault master key、`PRAXIS_VAULT_*`、云凭据、DSN/token/key/secret 或代理变量并拉起驱动
- **THEN** 驱动环境只含 allowlist 系统变量与显式 `chrome_path`/Python 启动变量，上述控制面机密均不可见

### Requirement: BrowserNodeClient 到 core.BrowserNode 适配
控制面 SHALL 提供把 proto 生成的 `browsernode.BrowserNodeClient`（14 方法契约客户端）适配为运行时消费的 `core.BrowserNode`（生命周期/会话池所需方法子集）的适配器，并完成 proto 与领域类型的双向转换。适配器 SHALL 是 I-1 的落点：具体驱动库只经 `BrowserNode` 契约进入，运行时其余部分只依赖 `core.BrowserNode` 抽象，替换驱动 SHALL NOT 要求改动生命周期/会话池代码。

#### Scenario: 适配后走通生命周期核心方法
- **WHEN** 监督器拿到真实驱动的 `BrowserNodeClient` 并经适配器包装为 `core.BrowserNode`
- **THEN** 生命周期状态机经该 `core.BrowserNode` 完成 `Capabilities/LaunchSession/SelfCheck/SaveState/CloseSession`，行为与 in-memory fake 一致

#### Scenario: 承载/驱动替换契约不变
- **WHEN** 未来接入另一档真实驱动（同实现 `BrowserNode` 契约）
- **THEN** 仅监督器定位的子进程不同，`core.BrowserNode` 抽象与生命周期/会话池代码零改动（守 I-1）

### Requirement: runtime.driver 配置子段与默认无驱动
config 的 `runtime.driver` 子段 SHALL 承载驱动装配配置：`enabled`（默认 `false`）、`kind`（默认 `cdp`）、定位驱动子进程的字段（如 `venv_python`/`command`/`args`）、可选 `chrome_path`（透传给驱动作为 `PRAXIS_CHROME_PATH`）、可选 tier→driver 映射。`runtime.driver` 缺省或 `enabled: false` SHALL 等价于**无驱动空池**：daemon 照常启动，探索/回放以结构化错误诚实失败（守 I-6），与未接入驱动前行为逐字一致。非法值 SHALL 在启动期报错，不留到运行期。

#### Scenario: 默认无驱动空池启动
- **WHEN** 配置缺失 `runtime.driver` 或设 `enabled: false`
- **THEN** daemon 正常启动、会话池为空池、探索/回放返回结构化"未装配驱动"错误，MUST NOT 报启动失败（守 I-6）

#### Scenario: 启用驱动装配
- **WHEN** `runtime.driver.enabled: true` 且字段合法
- **THEN** daemon 装配进程监督器为会话池 launcher，探索/回放链路取得真实会话

#### Scenario: 非法驱动配置启动期失败
- **WHEN** `runtime.driver` 含非法字段（如 `enabled: true` 但定位字段缺失、同时给出 `venv_python` 与 `command`，或 `tier_map` 声明尚未装配的档位/驱动）
- **THEN** 进程以非零退出码退出并输出指明出错字段的错误，SHALL NOT 以部分装配继续运行

### Requirement: 探索链路真实传输接线
启用驱动时，探索链路（低层原语 `open_session/observe/act/extract/close_session` 与 `explore_task` 的传输侧）SHALL 经由"监督器拉起驱动子进程 + `NewUDSDialer` 取得契约客户端"的真实 `NodeDialer`（替换 `NoTransportDialer` 占位）建立会话；`NodeDialer` 签名 SHALL 保持不变。会话建立失败 SHALL 以结构化错误返回给调用方（Run 安全失败），SHALL NOT panic 或泄漏机密。

#### Scenario: open_session 取得真实会话
- **WHEN** 启用驱动后调用 `open_session {domain}`
- **THEN** 底座经真实 dialer 拉起驱动、`LaunchSession` 绑定会话并激活录制上下文，返回可用会话句柄

#### Scenario: 会话建立失败安全返回
- **WHEN** 启用驱动但底层驱动启动/自检失败
- **THEN** 调用方收到结构化错误、已获资源回滚，daemon 不崩溃、无机密泄漏

### Requirement: 回放链路真实接线且零 Token
启用驱动时，回放链路（`run_skill` / 批量）SHALL 以真实 `ReplayRunner`（替换 `noDriverReplay` 占位）执行：按 `SkillRef@Version` 从 registry 载入技能包 `Doc`、经会话池护栏取得会话、把会话的浏览器客户端与句柄交给回放解释器执行确定性回放，并注入 vault 解引用与自愈挂载点。回放路径 SHALL 零 LLM 调用、`token_cost==0`（守 I-4）；机密 SHALL 只以 `%vault:%` 占位经契约传递，明文 SHALL NOT 出现在线格式/环境/日志/留痕（守 I-5）。在 interpreter 尚无完整状态快照恢复入口时，runner SHALL 在首个浏览器动作前落 `non-resumable` checkpoint，任何 `Resume` SHALL 在借用浏览器前安全拒绝，MUST NOT 从技能起点重放已完成或结果未知的副作用。

#### Scenario: run_skill 0 Token 回放
- **WHEN** 启用驱动后对一个已结晶技能调用 `run_skill`（含显式 `@version` 或已发布版本）
- **THEN** 回放经真实 Chrome 完成，`cost.tokens==0`、Run 记录 `token_cost==0`（守 I-4）

#### Scenario: 回放经会话池护栏不旁路
- **WHEN** 回放取得会话
- **THEN** 会话经会话池 `Acquire` 取得、回放后 `Release` 归还，按域并发/速率护栏计数准确，SHALL NOT 另开连接绕过池（守 I-3）

#### Scenario: 机密回放不泄漏明文
- **WHEN** 回放的技能包引用 `%vault:%` 机密
- **THEN** gRPC 线格式/环境/日志/留痕只见占位符且无明文；若独立 driver-side Secret Broker 尚未配置，该动作结构化失败而非降级传明文（守 I-5）

#### Scenario: 不完整检查点拒绝从头重放
- **WHEN** Run Manager 向真实 runner 传入任意恢复检查点，而 interpreter 尚未提供完整状态快照恢复入口
- **THEN** runner 在借用浏览器与执行任何动作前结构化拒绝，Run 由编排层按不可安全续跑收尾，MUST NOT 重复副作用

### Requirement: 真实 Chrome 全链自检 gate
本 capability SHALL 提供一个受环境变量门控（默认跳过，`go test ./...` 不拉起浏览器）的端到端自检，验证 daemon 经真实驱动 + 真实 Chrome 跑通"探索→结晶→回放"结构闭环：探索建立真实会话并采集、结晶产出经校验的技能包并入库、回放以 `token_cost==0` 完成。gate SHALL 断言传输/结晶/回放三段闭环与 I-4 计量，SHALL NOT 把 fake/bufconn 结果表述为真实 Chrome 验收。

#### Scenario: 门控关闭时默认跳过
- **WHEN** 未设置真实 Chrome 集成环境变量运行常规 `go test ./...`
- **THEN** 该 e2e 被跳过，不拉起任何浏览器进程

#### Scenario: 门控开启时全链闭环
- **WHEN** 设置集成环境变量且本机具备 driver-cdp `.venv` 与真实 Chrome
- **THEN** e2e 经 daemon 真实驱动跑通探索→结晶→回放，断言技能入库、回放 `token_cost==0`、无孤儿进程
