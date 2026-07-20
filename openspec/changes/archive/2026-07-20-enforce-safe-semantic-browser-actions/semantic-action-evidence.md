# 安全语义动作验收证据（2026-07-20）

## 声明边界

- 本证据只证明 BrowserNode `cdp_fallback` 路径上的安全语义动作、分阶段 outcome、MCP/REST 等价映射和真实 daemon 装配。
- 当前实现不得声明 native OS input、T3 完整行为层、高隐身或“不可检测”。这些声明必须等待 `deliver-native-input-backend` 的独立真实主机三重证据门禁。
- fake、mock、bufconn 与 test-only 加速结果均未用于真实 Chrome/daemon 通过结论。

## 契约与离线门禁

| 门禁 | 命令/检查 | 结果 |
|---|---|---|
| Driver 全套 | `make driver-cdp-test` | `137 passed, 12 skipped` |
| 语义动作与注入聚焦 | `.venv/bin/python -m pytest -q tests/test_semantic_actions.py tests/test_injection.py` | `41 passed` |
| Go 共享执行链 | `go test ./internal/actionexec ./internal/orchestrator ./internal/agenttools ./internal/mcpserver ./internal/interpreter ./internal/behavior ./internal/recorder ./pkg/skillpkg` | 全部通过 |
| BrowserNode/secretRef 不变量 | `go test ./test/invariants -run 'TestHumanTypeUsesSecretRefOneof|TestI5MCPToolsVaultPlaceholderAccepted|Test.*BrowserNode|Test.*RPC|Test.*Action'` | 通过 |
| RPC 数量 | BrowserNode descriptor/static guard | 仍为 14 RPC，无裸输入 RPC |

离线门禁覆盖旧空 response 只能映射 `unknown/degraded`、session-scoped action_id 去重、select response-lost 的 `side_effect=unknown`、取消/timeout/focus drift、secretRef 与 evidence 脱敏、MCP/REST 共用 mapper。production `_TIME_SCALE=1.0` 由静态测试守护；行为统计测试验证非零键间延迟、分段滚动、阅读停顿与 macro dwell，未使用 test-only 缩放形成声明。

## 受控真实 Chrome

命令：

```bash
PRAXIS_CDP_INTEGRATION=1 drivers/driver-cdp/.venv/bin/python \
  -m pytest -q -s drivers/driver-cdp/tests/test_integration_semantic_actions.py
```

结果：`1 passed`。真实 headful Chrome + 本地 HTTP fixture 验证：

- stale/unknown/occluded/offscreen ref 在拒绝时输入事件为 0，且不存在 viewport center fallback；
- click/type/select 实际改变页面；原生 select 触发一次 `input` 与一次 `change`；
- nested container 的 down/up 距离与方向正确，根页面不动；
- `scroll_into_view` 使用分段 sampler，并在滚动后重新验证目标；
- outcome 到达 `input_completed -> stable -> asserted`，重复 action_id 不再次注入；
- 实际 path 诚实标为 `cdp_fallback`。

## 真实 daemon 的 REST/MCP 全链

命令：

```bash
PRAXIS_DRIVER_E2E=1 GOCACHE=/tmp/agent-rpa-go-cache \
  go test ./test/e2e -run '^TestRealDaemonSemanticActionsRESTAndMCP$' -count=1 -v
```

结果：`PASS`。同一真实 `praxisd -> driver-cdp -> headful Chrome` session 中，REST 与 MCP 分别证明：

- `stable + side_effect=complete` 可继续；
- `ACTION_STALE_REF + side_effect=none + latest PageState` 要求重观察；
- driver 最终焦点门禁返回 `ACTION_FOCUS_LOST + side_effect=none`，当前 attempt 必须停止；
- 外部 Agent 仅消费结构化 ActionOutcome/PageState/semantic code，无需底座内置 Agent、Computer Use 或浏览器 UI 代操作；
- CloseSession 后 driver/Chrome PID 退出，UDS/profile 被清理，MCP client 先关闭，daemon 端口关闭且进程正常退出。

## 待后续 change 完成

`deliver-native-input-backend` 仍需单独证明真实 macOS 权限、目标窗口、坐标校准、host-wide lock、页面事件与动作窗口内 CDP `Input.*=0`；本证据不替代该门禁。
