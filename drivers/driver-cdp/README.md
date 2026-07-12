# driver-cdp（T2 传输驱动）

Agent-RPA 隐身阶梯**高强度档 T2** 的传输驱动：以 `--remote-debugging-pipe` **裸 CDP over pipe** 直驱 headful 真实 Chrome（`channel=chrome`），无 TCP 调试端口、无 `Runtime.enable`，经 gRPC over UDS 实现 [`BrowserNode`](../../api/proto/browsernode.proto) 契约（架构不变量 I-1）。

> 蓝图依据：[`03-anti-detection.md`](../../docs/blueprint/03-anti-detection.md)（第③层自动化协议层）、[`04-browser-runtime.md`](../../docs/blueprint/04-browser-runtime.md) §4/§5。设计与取舍见 change [`transport-driver-cdp-t2`](../../openspec/changes/archive)。

## 为什么是裸 CDP over pipe

2026 一手基准证明：以 Playwright 为控制面的方案（含 patchright/rebrowser）过不了反机器人检测的第③层；唯一 0 拦截的是裸 CDP 直连系统 Chrome。因此 T2 放弃 Playwright 控制面：

- **pipe 而非 TCP**：CDP 帧走 fd 3/4，运行期不开放任何调试端口；
- **不调用 `Runtime.enable`**：脚本执行走 `Target.attachToTarget(flatten)` 的默认上下文 `Runtime.evaluate` 与 `Page.addScriptToEvaluateOnNewDocument`；`cdp.py` 在传输层硬拦截 `Runtime.enable`（`CDPProtocolViolation`），把不变量前移；
- **headful 真实 Chrome**：`channel=chrome`，不使用 `--headless`。

## 目录结构

```
driver_cdp/
  __main__.py     进程入口：python -m driver_cdp --uds <path>
  server.py       BrowserNode gRPC server + Warming→SelfCheck→Ready 收口
  browser.py      pipe 模式启动 Chrome + 受控生命周期（连带清理，无孤儿）
  cdp.py          CDP-over-pipe 客户端（禁 Runtime.enable，记录方法日志）
  chrome.py       channel=chrome 探测 + 启动参数（含传输形状自校验）
  session.py      会话状态 seam（页面/元素/无 Runtime.enable 求值）
  perception.py   Navigate/Snapshot/Resolve/Assert/Extract/SaveState/Fetch
  humanize.py     HumanClick/HumanType/HumanScroll 执行
  behavior.py     可注入行为合成接口 + 保底采样（非瞬移/非零时延/每次重采样，I-2）
  fingerprint.py  一致性指纹注入接口 + 占位画像（top-of-frame）
  selfcheck.py    stealth-selfcheck 探针集 + CoherenceReport
  escalation.py   onEscalation 升级人工 + 反调试陷阱已知限制（SC4）
  vault.py        secretRef 解引用（明文仅驻内存，I-5）
  proto/          从 api/proto/browsernode.proto 生成的 Python stub
```

## 前置条件

- Python 3.11+（本机验证于 3.14）。
- 系统安装 `channel=chrome` 的真实 Google Chrome（非 Chromium）。非标准位置可用 `PRAXIS_CHROME_PATH` 指定。
- gRPC/protobuf Python 运行时（见 `requirements.txt`）。**主干为自研 pipe 传输，未内联 nodriver（AGPL-3.0）**（见 change design D3）。

## 构建与测试（经仓库根 Makefile）

```bash
make driver-cdp-venv               # 建 .venv 并装依赖（含 pytest）
make driver-cdp-gen-proto          # 复跑 Python stub 生成
make driver-cdp-test               # 离线单元测试（不启动 Chrome）
make driver-cdp-test-integration   # 端到端 + Go 契约测试（需真实 Chrome）
make driver-cdp-benchmark          # 抗检测基准（过第③层，SC3）
make driver-cdp-license-check      # 静态断言未内联 nodriver（AGPL）
```

契约一致性（I-1）：Go 侧 harness `drivers/cdp/` 拉起本驱动子进程，对其运行与 in-memory fake 相同的契约套件（`go test -tags=integration ./drivers/cdp/`）。

## 机密（I-5）

`HumanType`/`Fetch` 的机密以 `%vault:...%` 占位经契约传递；驱动在本地经 `vault.py` 解引用为明文、仅驻内存注入。明文绝不出现在 gRPC 报文、日志或落盘状态。本地后端把 `%vault:a/b%` 映射到环境变量 `PRAXIS_VAULT_a_b`（生产由 orchestration 的 Vault 组件提供同一接口）。

## 非目标（留给后续 change）

- `(profile, seed)` 指纹派生算法 → M3 `fingerprint-coherence`（此处仅占位画像）。
- 生物力学行为合成算法 → M3 `behavior-synthesis`（此处仅接口 + 保底采样）。
- 会话池/生命周期状态机 → M1 `browser-runtime-lifecycle`（此处保证单会话干净启停）。
- OS 级/CDP-Patches 输入注入 → M3（此处以 CDP Input 为保底路径）。
