# 安全语义浏览器动作验收记录

> 验收日期：2026-07-20
> 所属 change：`enforce-safe-semantic-browser-actions`
> 结论：受控本地页面上的 driver 与真实 daemon 双协议 gate 通过；能力边界仅为 `cdp_fallback` 基础拟人动作。

## 验收边界

本次验收覆盖带 `snapshot_id/epoch/ref/action_id` 的 click、type、原生 select、nested/viewport scroll 和 `scroll_into_view`，以及分阶段 `ActionOutcome`、重复动作去重、错误语义、MCP/REST 等价和资源清理。

真实浏览器 gate 使用本机 headful Google Chrome 150.0.7871.127 与受控 loopback HTTP fixture。它证明真实 Chrome、driver-cdp、praxisd、UDS、REST 与 MCP 的执行接线和安全语义，不代表真实电商站点、风控绕过或生产抗检测验收。

## 已验证事实

- 输入前门禁会校验页面 lease、候选安全事实、deadline、policy 和必要的 focus；stale、unknown、遮挡、offscreen ref 均为零输入事件拒绝。
- 未解析目标不再回落 viewport center 或历史坐标。viewport scroll 使用 page-level lease，不伪造元素 ref。
- 原生 `<select>` 的 `value/label/index` 互斥，实际变更选项并验证一次 `input`、一次 `change`。
- scroll 保留 direction、distance、unit、container 与 `scroll_into_view` 语义；nested container 与页面根滚动分开计量。
- input complete、navigation、stable 与 asserted 分离。cancel、timeout、focus drift、epoch drift、response lost 与 duplicate 均保留明确 side-effect 状态。
- `action_id` 在控制面和 driver session 内双层有界去重；响应丢失后不生成新 ID 自动重复非幂等输入。
- MCP 与 REST 复用同一工具 handler 和 outcome/error mapper；外部 Agent 可按 completion、semantic code、epoch 与 side-effect 决定继续、重新 observe 或停止。
- outcome、录制和工具信封不包含输入明文、`secretRef` 内容、逐帧轨迹、按键间隔或原始 evidence。

## 运行证据

```text
make proto-check
PASS

make driver-cdp-test
137 passed, 12 skipped

make driver-cdp-license-check
license-compliance-check: OK

PRAXIS_CDP_INTEGRATION=1 .venv/bin/python -m pytest -q tests/test_integration_semantic_actions.py
1 passed

PRAXIS_DRIVER_E2E=1 go test -count=1 ./test/e2e -run '^TestRealDaemonPerceptionRESTAndMCP$' -v
PASS
REST: click → type → select → viewport scroll → re-observe → extract
MCP:  click → type → select → viewport scroll → re-observe → extract
driver=cdp, transport=UDS, token_cost=0, cleanup=passed

PRAXIS_DRIVER_E2E=1 go test -count=1 ./test/e2e -run '^TestRealDaemonSemanticActionsRESTAndMCP$' -v
PASS
REST+MCP=same-session, continue=stable, reobserve=ACTION_STALE_REF,
stop=ACTION_FOCUS_LOST, cleanup=passed
```

离线行为统计另行验证 pointer 非瞬移、键间延迟非零、分段滚动、长内容阅读停顿和重要性 dwell；生产 `_TIME_SCALE` 固定为 `1.0`。pytest 的显式 sleep monkeypatch 仅用于离线单测加速，不作为人类节奏证据。

## 能力声明

当前 T2 driver 的动作注入路径必须标记为 `cdp_fallback`。本 change 只完成安全语义、基础拟人采样和可编程 outcome，不得宣称已具备 T2 第③层输入真实性或 OS/native input。

T2 第③层或 native input 的实现与验收必须等待 `deliver-native-input-backend`；在该 change 完成前，不得把本记录解释为 native input、真实站点抗检测或生产可用性证明。
