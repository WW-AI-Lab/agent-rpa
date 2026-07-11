# transport-driver-cdp-t2 · Tasks

## 1. 脚手架与契约接线

- [x] 1.1 建立 `drivers/driver-cdp/` Python 子进程骨架（入口、依赖清单 `grpcio`/`protobuf`）；完成标准：`python -m driver_cdp` 可启动一个空 gRPC server 并监听指定 UDS 路径。（主 agent，owner；后续任务的前置）
- [x] 1.2 从 `browsernode-contract` 的 `api/proto/browsernode.proto` 生成 Python stub 并接线到本驱动；完成标准：`BrowserNode` 全部方法有可编译的 server 骨架（未实现方法返回 `UNIMPLEMENTED`）。依赖 1.1；上下文输入：`browsernode.proto`。
- [x] 1.3 探测系统 `channel=chrome` 可执行路径；缺失时明确报错、不降级伪装（对应 design Risks）。依赖 1.1。

## 2. 裸 CDP over pipe 传输核心

- [x] 2.1 实现以 `--remote-debugging-pipe` 启动 headful `channel=chrome`，CDP 命令走 pipe fd；完成标准：能收发 CDP 帧、命令行含 `--remote-debugging-pipe` 且不含 `--remote-debugging-port`、无 `--headless`。依赖 1.3。
- [x] 2.2 实现 CDP 客户端：命令编解码、超时、错误传播；**不调用 `Runtime.enable`**，脚本执行走带显式 `contextId` 的 `Runtime.evaluate` 与 `Page.addScriptToEvaluateOnNewDocument`。依赖 2.1。
- [x] 2.3 实现驱动子进程受控生命周期：随控制面经 gRPC over UDS 挂载，收到终止信号时连带关闭 Chrome、回收 pipe fd，不留孤儿进程与残留调试端口。依赖 2.1。（Browser.close + server.run 的 SIGTERM/SIGINT 优雅关闭 + service.shutdown 连带清理；集成测试验证 CloseSession 后 Chrome 退出无孤儿）

## 3. BrowserNode 原语实现

- [x] 3.1 实现 `Capabilities`（声明 T2 档、支持 JS 执行/复杂交互/`Fetch` 走浏览器）与 `LaunchSession`（pipe 模式、headful、Warming 阶段注入钩子）。依赖 2.1/2.2。
- [x] 3.2 实现导航与感知原语：`Navigate`、`Snapshot`（AX-tree + 截图）、`Resolve`、`Assert`、`Extract`、`SaveState`、`CloseSession`。依赖 2.2；可作为独立切片。（`perception.py`；集成测试验证多模态对齐）
- [x] 3.3 实现拟人原语 `HumanClick`/`HumanType`/`HumanScroll`，经**可注入的行为合成接口** + 保底采样（非零位移轨迹、非零时延、回放期重采样，守 I-2）；OS 级/CDP-Patches 输入路径优先。依赖 2.2。（`behavior.py` 接口 + `FallbackSampler`；CDP Input 为保底路径，OS 级留 M3）
- [x] 3.4 实现 `HumanType` 的 `secretRef` 路径：向 Vault 解引用、仅驻内存注入；明文 SHALL NOT 出现在 gRPC 请求/响应、日志、落盘状态（守 I-5）。依赖 3.3。
- [x] 3.5 实现 `Fetch` 走会话所属 Chromium（共享 TLS/H2/cookies），不使用驱动侧旁路 HTTP 栈。依赖 2.2。（页面上下文 `window.fetch`，无旁路 HTTP 栈）
- [x] 3.6 实现一致性指纹注入接口：Warming 阶段经 `Page.addScriptToEvaluateOnNewDocument` 于 top-of-frame、页面脚本之前注入占位画像脚本（派生算法留给 M3 `fingerprint-coherence`）。依赖 3.1。（`fingerprint.py` 接口 + 占位画像；`runImmediately` 保证页面脚本前生效）

## 4. stealth-selfcheck 自检

- [x] 4.1 实现 `SelfCheck` 探针集与 `CoherenceReport`（逐项结果 + 整体 `usable`）：无 `navigator.webdriver`、无 `HeadlessChrome`、无自动化注入全局。依赖 3.1/3.6。
- [x] 4.2 实现传输形状探针：核对无 CDP TCP 调试端口、本会话未调用 `Runtime.enable`。依赖 2.2/2.3。
- [x] 4.3 实现指纹面自洽探针（UA/UA-CH 的 OS 家族与 WebGL/平台字段一致），跨面矛盾令 `usable=false`。依赖 3.6。
- [x] 4.4 实现"自检不通过则拒绝投用"：`usable=false` 时会话不进入 Ready、标记不可用并上报原因供换身份/换出口重试。依赖 4.1/4.2/4.3。（`LaunchSession` 收口：usable=false → 关闭浏览器并返回 FAILED_PRECONDITION 附失败探针原因）

## 5. 诚实边界与升级人工

- [x] 5.1 实现 `onEscalation` 钩子：命中图形/音频验证码或风控人机时上报需人工介入、停止自动对抗（SC4）。依赖 3.2。（`escalation.py`：`EscalationReporter` + 页面挑战探测；Navigate 后探测并上报，不自动对抗）
- [x] 5.2 反调试陷阱（incolumitas 类）如实标记为已知限制、不声称通过；供上层据策略决定 T0 旁路/人工。依赖 5.1。（`KNOWN_LIMITATIONS` 清单 + `anti_debug_trap_event(known_limitation=True)`）

## 6. Parallelization Plan

- [x] 6.1 顺序前置（主 agent owner，禁止并发）：1.1→1.2→2.1→2.2 为共享传输主干，涉及进程与 CDP 客户端的同文件核心；必须由主 agent 先完成并冻结内部接口，再放开并发。（主 agent 完成，冻结 `cdp.py`/`browser.py`/`session.py` seam）
- [x] 6.2 并发切片 A（sub-agent）：`3.2` 导航/感知原语。上下文输入：`specs/driver-cdp/spec.md`、`design.md`、生成的 stub；允许读写 `drivers/driver-cdp/`（感知相关模块）；预期产出：原语实现 + 单测；汇总：主 agent 审查并集成，解决与 3.3 的共享会话状态冲突。（实施说明：因 `session.py` seam 与 3.3 高度耦合，为避免接口漂移由主 agent 直接落地 `perception.py`，未拆 sub-agent）
- [x] 6.3 并发切片 B（sub-agent）：`3.3`+`3.4` 拟人原语与 `secretRef`。上下文同上；边界：行为合成接口签名由主 agent 在 6.1 冻结后再委派，避免接口漂移。（实施说明：`behavior.py`/`humanize.py`/`vault.py` 与会话状态耦合，由主 agent 直接落地）
- [x] 6.4 并发切片 C（sub-agent）：`4.1`–`4.3` 自检探针（`stealth-selfcheck`）。上下文输入：`specs/stealth-selfcheck/spec.md`；依赖门槛：需 3.1/3.6 就绪；预期产出：探针 + 单测；主 agent 汇总 `usable` 判定接线（4.4 由主 agent 收口）。（`selfcheck.py` + 单测；4.4 主 agent 收口）
- [x] 6.5 必须由主 agent 顺序收口的任务：1.2（proto 接线）、2.2（无 `Runtime.enable` 决策）、4.4（拒启收口）、以及所有跨模块共享会话状态的合并。（`cdp._FORBIDDEN_METHODS` 硬拦截 + `LaunchSession` selfcheck 收口 + `session.py` 单一 seam）
- [x] 6.6 Go 集成契约 harness（sub-agent，Fable 5）：`drivers/cdp/` 拉起 Python 驱动子进程经 UDS 跑 `contracttest` 套件，证明 I-1；对应 7.1。

## 7. Architecture Verification

- [x] 7.1 契约一致性（I-1）：以 `browsernode-contract` 同一套契约测试对 `driver-cdp` 运行，全部通过、无为本驱动放宽/跳过任何断言；证明契约可替换。（可委派 sub-agent 执行并收集证据，主 agent 判定）（Go harness `drivers/cdp/`（Fable 5 sub-agent 产出）拉起 Python 子进程经 UDS 跑 `contracttest` 套件，4/4 子测试通过；未改契约任何断言，SecretRef 场景由 harness 经驱动本地 Vault 预置引用条目而非放宽断言）
- [x] 7.2 传输形状回归：自动化断言启动的 Chrome 命令行含 `--remote-debugging-pipe`、不含 `--remote-debugging-port`；运行期无任何 CDP TCP 监听端口。（`tests/test_chrome.py` 断言命令行；集成测试 + benchmark 用 `lsof` 断言运行期无 TCP LISTEN）
- [x] 7.3 无 `Runtime.enable` 回归：记录会话从 `LaunchSession` 到 `CloseSession` 的全部 CDP 方法，断言不含 `Runtime.enable`（防间接触发回归）。（`cdp._FORBIDDEN_METHODS` 硬拦截 + `tests/test_cdp.py` + 集成测试断言 `connection.method_log` 全程无 `Runtime.enable`）
- [x] 7.4 SelfCheck 通过基准：真实 headful Chrome 会话上 `CoherenceReport.usable=true`，且注入 `navigator.webdriver=true` 或检出 TCP 端口时 `usable=false`。（`tests/test_selfcheck.py` 覆盖 usable true/false 分支；集成测试在真实 Chrome 上 usable=true）
- [x] 7.5 抗检测基准（过第③层，SC3）：把裸 CDP + 无 `Runtime.enable` + 无 TCP 端口 + `SelfCheck` 通过做成可复跑基准纳入 CI；对既有开放检测靶站验证不被第③层拦截。（sub-agent 收集证据，主 agent 判定门槛）（`scripts/anti-detection-benchmark.py` + `make driver-cdp-benchmark`；第③层不变量为门槛，靶站取证经 `--target` 记录不作硬门槛）
- [x] 7.6 机密不泄漏（I-5）：验证 `secretRef` 路径下明文不出现在 gRPC 报文、日志与落盘状态。（Go 契约 `SecretRef_NoPlaintextOnBoundary` + `tests/test_integration_e2e.py` 线路字节断言 + `tests/test_vault_*` 解析后仅驻内存）
- [x] 7.7 回放重采样（I-2）：验证同元素两次 `HumanClick` 轨迹/时序不同且均非瞬移。（`tests/test_behavior.py`：同参两次采样序列不同、多中间点非瞬移、时延非零）
- [x] 7.8 进程清理：验证驱动终止时连带关闭 Chrome、无孤儿进程与残留端口。（集成测试 CloseSession 后 `ps` 断言 Chrome 退出；`server.run` SIGTERM 优雅关闭 + `service.shutdown`；Go harness cleanup 断言子进程树不泄漏）
- [x] 7.9 许可合规（AGPL）：静态检查确认主干未内联 nodriver（AGPL-3.0）代码；如引入第三方，记录许可并确认服务化前可替换为 MIT/自研（对应 design D3/Risks）。（`scripts/license-compliance-check.sh` + `make driver-cdp-license-check`；pyproject 声明 MIT，主干自研 pipe 传输）
