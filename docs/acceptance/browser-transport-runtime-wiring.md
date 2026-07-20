# 浏览器传输运行时接线验收记录

> **所属 change**：`browser-transport-runtime-wiring`
> **验收日期**：2026-07-20
> **结论**：通过 process-level 本地真实 Chrome gate；未覆盖真实站点抗检测。

## 验收边界

本验收把新构建的 `praxisd` 当作黑盒，仅经 loopback `http://` REST 工具面执行：

```text
open_session → act(navigate) → close_session(save_as) → run_skill(ref@version)
```

测试没有直接构造 `ExploreService`、`ReplayRunner`、`SessionLease` 或 driver client。目标页面是进程内 `httptest` 的确定性 HTML，只证明 daemon 装配、真实传输、结晶与确定性回放闭环，不证明真实站点反爬或抗检测能力。

## 真实 Chrome gate

复跑命令：

```bash
PRAXIS_DRIVER_E2E=1 \
PRAXIS_DRIVER_E2E_VENV="$PWD/drivers/driver-cdp/.venv/bin/python" \
PRAXIS_DRIVER_E2E_CHROME="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
go test -v ./test/e2e -run '^TestRealChromeFullChain$' -count=1
```

2026-07-20 主流程复跑证据：

| 项目 | 结果 |
|---|---|
| daemon 组件 | 15/15 `running` |
| driver | `driver-cdp`，本次 PID `64681` |
| 浏览器 | Google Chrome `150.0.7871.127`，本次主 PID `64683` |
| CDP 形态 | `--remote-debugging-pipe`、headful、无 `--remote-debugging-port` |
| 目标页面 | 本地 `httptest`：`http://127.0.0.1:52840` |
| 结晶产物 | `skill@127.0.0.1@0.1.0` |
| 回放 Run | `run_31ee911bc2542677`，返回与 SQLite 持久记录均为 `token_cost=0` |
| 资源释放 | 探索关闭后首组 driver/Chrome PID 消失；daemon shutdown 的 pool drain 后回放组 PID 消失；health/MCP 两端口释放 |
| 测试结果 | `PASS`，约 14 秒 |

进程证据只从本次 `praxisd` 的后代树采集，不以全局 Chrome 数量判断，避免用户已有浏览器造成假阳性。

## 无驱动回滚 gate（I-6）

复跑命令：

```bash
PRAXIS_DAEMON_E2E=1 \
go test -v ./test/e2e -run '^TestNoDriverDaemonFallback$' -count=1
```

结果：删除 `runtime.driver` 后 daemon 仍为 15/15 组件 `running`；`open_session` 返回结构化 `no browser transport driver configured`，`run_skill` 返回结构化“未装配”错误；两次失败后组件仍全部运行，daemon 子树没有 `driver_cdp` 或 praxis Chrome。任务文本中的“14 组件”是 M6 前计数，自动化断言为“至少 14 且全部 running”，当前实测是 15。

## 默认 CI 行为与未覆盖项

- 两个 process-level gate 都受环境变量控制；缺省 `go test ./...` 会跳过，不会拉起 daemon 或 Chrome。
- 显式开启真实 Chrome gate 后，缺 venv/Chrome 或文件不可执行会直接失败，不再以 skip 伪装通过；PID 取证遇到 `ps` 权限/命令错误也直接失败。
- 未覆盖登录站点、验证码、反爬对抗、长时间暖复用压力与 T0/T1/T3 真实驱动。
- 未覆盖 driver-side Secret Broker provisioning：监督器不会把 daemon 的 `PRAXIS_VAULT_*`、Vault master key、云凭据、DSN/token/key/secret 或代理变量传给外部 driver；因此未配置独立 driver Vault 时，真实 `secret_ref` 动作结构化失败，不降级传明文。
- 未覆盖完整 checkpoint resume adapter：runner 在动作前落 `replayrun:non-resumable:v1`，任何 `Resume` 在借浏览器前安全拒绝，避免从头重放副作用。
- 真实站点与抗检测验收归 `live-site-e2e-acceptance`，不得用本记录替代。

## 完整门槛

以下命令在归档前全部通过：

- `go build ./...`
- `go test ./...`
- `go test -tags=integration ./test/...`
- `make driver-cdp-test`：79 passed，11 skipped
- `make driver-cdp-license-check`
- `openspec validate --all --strict`：45 passed，0 failed
- `git diff --check`
