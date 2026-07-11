# driver-cdp Specification

## Purpose
TBD - created by archiving change transport-driver-cdp-t2. Update Purpose after archive.
## Requirements
### Requirement: 裸 CDP over pipe 传输，无 TCP 调试端口
`driver-cdp` SHALL 以 `--remote-debugging-pipe` 启动系统 Chrome，并**只**通过 pipe 文件描述符收发 CDP 命令。驱动 SHALL NOT 传入 `--remote-debugging-port` 或以任何方式开放 TCP/WebSocket 调试端点。所有 CDP 帧 SHALL 经该 pipe 传输。

#### Scenario: 以 pipe 模式启动且不开放 TCP 端口
- **WHEN** 控制面调用 `LaunchSession` 创建一个 T2 会话
- **THEN** 被启动的 Chrome 进程命令行包含 `--remote-debugging-pipe`、不包含 `--remote-debugging-port`，且驱动与 Chrome 的 CDP 通信经 pipe 完成

#### Scenario: 未监听任何调试 TCP 端口
- **WHEN** 会话进入 `Ready` 后检查该 Chrome 进程的监听套接字
- **THEN** 不存在任何 CDP/DevTools 相关的 TCP 监听端口

### Requirement: headful 真实 Chrome（channel=chrome）
`driver-cdp` SHALL 以 headful 模式启动 `channel=chrome` 的真实 Chrome（非 Chromium、非 `--headless`），以保证真实的 Chrome 版本、TLS 与渲染栈形状。

#### Scenario: 启动的是 headful 真实 Chrome
- **WHEN** `LaunchSession` 成功
- **THEN** 启动的可执行文件为系统安装的 Chrome（`channel=chrome`），进程未使用 `--headless`/`--headless=new` 标志，且页面 `navigator.userAgent` 不含 `HeadlessChrome`

### Requirement: 不调用 Runtime.enable
`driver-cdp` SHALL NOT 在任何会话生命周期阶段调用 CDP `Runtime.enable`。需要执行页面脚本时，SHALL 使用不触发该握手形状的替代路径（如 `Runtime.evaluate` 携带显式 `contextId`、或经 `Page.addScriptToEvaluateOnNewDocument` 注入），以避免第③层自动化协议握手泄漏。

#### Scenario: 会话全程无 Runtime.enable
- **WHEN** 记录一个会话从 `LaunchSession` 到 `CloseSession` 期间发出的全部 CDP 方法
- **THEN** 该记录中不存在 `Runtime.enable` 调用

### Requirement: 实现 BrowserNode 全部原语（契约一致性）
`driver-cdp` SHALL 实现 `browsernode-contract` 定义的 `BrowserNode` gRPC 服务的全部方法：`Capabilities`、`LaunchSession`、`Navigate`、`Snapshot`、`Resolve`、`HumanClick`、`HumanType`、`HumanScroll`、`Extract`、`Fetch`、`Assert`、`SaveState`、`CloseSession`、`SelfCheck`。其行为 SHALL 满足该契约的契约测试（contract test）——即与 in-memory fake 驱动同套契约测试对本驱动同样通过（守 I-1，驱动可替换）。

#### Scenario: 契约测试对本驱动通过
- **WHEN** 以 `browsernode-contract` 的契约测试套件针对 `driver-cdp` 运行
- **THEN** 全部契约测试通过，无需为本驱动放宽或跳过任何契约断言

#### Scenario: Capabilities 声明 T2 能力
- **WHEN** 控制面调用 `Capabilities`
- **THEN** 返回声明本驱动为 T2 档、支持 JS 执行与复杂交互、支持 `Fetch` 走浏览器自身，供上层据此判定选档与降级

### Requirement: 拟人执行经行为合成接口
`driver-cdp` 的 `HumanClick`/`HumanType`/`HumanScroll` SHALL 通过一个可注入的**行为合成接口**产生输入，而非直接发出瞬移式 CDP 输入；输入 SHALL 优先经 OS 级/CDP-Patches 路径注入以避免可检测的 CDP 输入痕迹。具体生物力学算法由后续 `behavior-synthesis` 提供，本 change SHALL 提供该接口与一个保底的采样实现（含非零位移轨迹与非零时延），并在**回放期重新采样**、不复刻固定时序（守 I-2）。

#### Scenario: 拟人点击非瞬移
- **WHEN** 对同一元素连续两次调用 `HumanClick`（相同 `BehaviorParams`）
- **THEN** 两次注入的指针轨迹与时序不完全相同（每次重新采样），且均包含非零位移路径与人类量级的时延

#### Scenario: 机密经 secretRef 注入不入明文
- **WHEN** `HumanType` 以 `secretRef` 而非明文文本调用
- **THEN** 驱动向 Vault 解引用后注入，明文 SHALL NOT 出现在 gRPC 请求/响应、日志或落盘状态中（守 I-5）

### Requirement: 一致性指纹注入 top-of-frame（接口）
`driver-cdp` SHALL 在会话 Warming 阶段、任何目标页面脚本执行之前，通过 `Page.addScriptToEvaluateOnNewDocument` 于 top-of-frame 注入一致性指纹脚本，以避免源属性泄漏。本 change SHALL 落地**注入时机与脚本注入接口**；具体 `(profile, seed)` 指纹派生由后续 `fingerprint-coherence` 提供，本 change 接受一个占位画像并原样注入。

#### Scenario: 指纹脚本在页面脚本前注入
- **WHEN** 会话启动并导航到首个页面
- **THEN** 指纹注入脚本经 `addScriptToEvaluateOnNewDocument` 在 top-of-frame 于目标页面脚本之前生效（可由后续注入探针观察到其副作用先于页面脚本）

### Requirement: Fetch 走浏览器自身
`driver-cdp` 的 `Fetch` SHALL 经会话所属 Chromium 发出请求，使 JA4/JA3/HTTP2 指纹天然为真实 Chrome，SHALL NOT 使用驱动侧独立的旁路 HTTP 栈。

#### Scenario: 旁路请求经浏览器发出
- **WHEN** 调用 `Fetch` 请求一个已知 XHR 端点
- **THEN** 该请求由会话的 Chrome 进程发出（共享其 TLS/H2 指纹与 cookies），而非由驱动进程独立发起

### Requirement: 作为受控子进程经 gRPC over UDS 挂载
`driver-cdp` SHALL 作为受控子进程运行，经 gRPC over Unix Domain Socket 向控制面暴露 `BrowserNode` 服务；控制面 SHALL 能启动、健康探测与优雅终止该子进程。驱动 SHALL 在收到终止信号时关闭其所辖 Chrome 进程，不留孤儿进程。

#### Scenario: 控制面启停驱动子进程
- **WHEN** 控制面启动 `driver-cdp` 子进程并经 UDS 建立 gRPC 连接，随后请求终止
- **THEN** 驱动响应 gRPC 调用；终止时驱动优雅关闭并连带结束其启动的 Chrome 进程，无残留调试端口与孤儿进程

### Requirement: 诚实的已知边界与升级人工
`driver-cdp` SHALL 对已知无法可靠绕过的检测诚实标注并采取安全策略：反调试陷阱（incolumitas / are_you_a_bot 类，需 C++ 级修改）SHALL 标记为已知限制（可选 T0 旁路或人工），不谎称已绕过；命中图形/音频验证码或风控人机等硬挑战时 SHALL 经 `onEscalation` 钩子升级人工，SHALL NOT 盲目自动对抗（对应 SC4，责任使用）。

#### Scenario: 硬挑战触发升级人工
- **WHEN** 会话执行中检测到图形/音频验证码或风控人机挑战
- **THEN** 驱动经 `onEscalation` 上报该会话需人工介入，并停止对该挑战的自动对抗尝试

#### Scenario: 反调试陷阱标记为已知限制
- **WHEN** 运行反调试陷阱类检测（如 incolumitas 系）
- **THEN** 驱动如实记录该项为已知限制而非声称通过，供上层据策略决定旁路或人工
