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

### Requirement: driver-cdp 产出真实 DOM 与对齐页面事实
`driver-cdp` MUST 执行 Snapshot 请求的 channels，并从同一 document state 产出 URL/title、document identity、AX、DOM、screenshot/OCR 及通道状态；请求通道不可用时 MUST 返回稳定原因，禁止无诊断空 payload。

#### Scenario: 受控真实 Chrome 返回 DOM
- **WHEN** 对包含可见表单、列表和 modal 的受控真实 Chrome 页面请求 AX、DOM 与 screenshot
- **THEN** driver 返回可解析非空 AX/DOM、有效 screenshot 和相同 snapshot/epoch，内容对应同一 document

#### Scenario: 导航期间无法对齐时不拼接快照
- **WHEN** 采集过程中 document identity 发生变化
- **THEN** driver 重试受限次数或返回 `snapshot_unstable`，不把不同文档的通道拼为成功响应

### Requirement: driver-cdp 执行受限 schema extraction
`driver-cdp` 的 `Extract` MUST 真正执行 object/list/scope/text/attribute/regex/basic-type/required schema，返回值、字段 provenance 与结构化 diagnostics；MUST NOT 返回输入 schema 作为占位结果，MUST NOT 执行任意 JavaScript。

#### Scenario: 商品列表抽取返回真实值
- **WHEN** 受控页面包含多个商品卡片且调用方提交列表字段 schema
- **THEN** `Extract` 返回页面中的真实 title/price/href 值、正确类型和逐字段 provenance，而不是 schema 字符串

#### Scenario: 不支持 schema 无副作用拒绝
- **WHEN** schema 含任意脚本或未知 operator
- **THEN** driver 返回 `EXTRACTION_SCHEMA_UNSUPPORTED`，不执行脚本、不导航、不产生输入事件

### Requirement: driver-cdp 提供通用 blocker 原始信号
`driver-cdp` MUST 提供 modal 层级、可见性、遮挡几何、document/网络异常和 challenge/login 通用信号供确定性感知层分类；driver MAY 识别通用模式，但 MUST NOT 内置站点业务决策或自动绕过挑战。

#### Scenario: 登录 modal 信号覆盖背景控件
- **WHEN** 真实 Chrome 页面出现覆盖主要 viewport 的登录 modal
- **THEN** driver 标记 modal/occlusion 原始信号，使背景控件可被上层判为 blocked，且不尝试关闭或绕过该 modal

### Requirement: driver-cdp 对 ref 和焦点做输入前最终校验
`driver-cdp` MUST 在首个输入事件前验证 expected epoch、ref、bbox、visibility、occlusion、enabled 与目标焦点条件；校验失败 MUST 返回结构化 rejection 和零事件，MUST NOT 回落 viewport center、历史坐标或任意猜测位置。

#### Scenario: 未解析 ref 不点击中心
- **WHEN** HumanClick 的 ref 无法在 expected epoch 解析
- **THEN** driver 返回 `ACTION_STALE_REF` 或 `ACTION_TARGET_NOT_FOUND`，输入 probe 中鼠标事件为 0

#### Scenario: 静态守卫禁止中心 fallback
- **WHEN** 运行 driver action safety 静态检查
- **THEN** 生产代码不存在 unresolved target → viewport center input 的路径

### Requirement: driver-cdp 实现真实 Select 与 Scroll intent
`driver-cdp` MUST 按 value/label/index 执行原生 select 并验证最终 selected option 与 input/change 事件；MUST 按 direction/distance/unit/container/scroll_into_view 执行分段拟人滚动并返回实际 delta/position。未知或歧义参数 MUST 在输入前拒绝。

#### Scenario: 原生 select 真实改变值
- **WHEN** 对 `<select>` 指定唯一 option value
- **THEN** 控件值变为该 value、应有 input/change 事件触发，outcome 报告实际值和 asserted 状态

#### Scenario: 容器滚动不误滚页面
- **WHEN** scroll intent 指定嵌套容器 ref 与向下距离
- **THEN** 实际滚动发生在该容器，页面根 scroll position 不发生超出容差的变化

### Requirement: driver-cdp 返回分阶段 outcome 并停止剩余输入
driver MUST 报告 input、navigation、stability、postcondition 与 side-effect 状态；取消、deadline、focus loss 或 epoch 变化后 MUST 停止尚未注入的轨迹、按键和滚轮事件。相同 action_id MUST 不重复注入。

#### Scenario: 键入中取消停止后续按键
- **WHEN** HumanType 在注入部分字符后收到取消
- **THEN** driver 停止剩余按键并返回 partial side effect、已输入数量和 cancelled，不声称回滚

#### Scenario: 重复 action_id 只注入一次
- **WHEN** 同一 action_id 的 HumanClick 到达两次
- **THEN** 页面只收到一个点击事件，第二个响应复用首个 outcome
