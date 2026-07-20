# harden-browser-perception-state 上游证据交接

> 来源：`harden-browser-perception-state`
> 交接时间：2026-07-20T16:23:29+08:00
> 边界：1688 未授权页面只读 `navigate + observe`，不是探索、结晶或回放验收

## 可复用证据

- 真实 daemon + T2 `driver-cdp` + headful Chrome `150.0.7871.127` 已经能经 REST/MCP 获取同 snapshot/epoch 的 PageState，并在受控页面完成确定性列表 extraction/provenance。
- 1688 未授权页面返回 `NEEDS_HUMAN(reason=login_required)`，`safe_candidates=0`、`token_cost=0`、`input_events=0`。
- 1688 结果信封 SHA-256：`96a8a69e8a9518ef90df0e2e31ef5639ddc09afd58e5a0cfc76b5ad875df8ad3`。
- test source SHA-256：`5769633a874922fe4d4eda18fdd870edfff6094fd025a1125b1aa4955d71614b`。
- `close_session`、daemon、driver、Chrome、UDS、loopback ports 与临时 Profile 清理均通过；页面 payload、cookie、header、表单值和截图未落盘。

详细三层证据见 [`docs/acceptance/browser-perception-state-handoff.md`](../../../docs/acceptance/browser-perception-state-handoff.md)。

## 后续 fixture 应复用的规则

- 使用 `observed_status/result` 双字段；只对可证明的 DNS/TLS/connect/timeout 故障使用 `external-unavailable`。
- 校验 requested channels 的 availability 与 snapshot/epoch 对齐，不能只校验顶层状态。
- 失败路径先关闭 browser session，再停止 daemon，并核对后代 PID、UDS、端口和临时 Profile。
- `login_required` 是安全终态，不能自动输入凭据、绕过挑战或暴露背景候选。

## 不计为已完成的任务

本证据没有调用 `type/click/extract/save_as/run_skill`，因此不完成也不部分勾选本 change 的 1688 参数化 fixture、探索结晶、换参回放、Web API 取证或 I-5 机密路径任务。它只证明可信感知层已具备承接后续 fixture 的运行前提。
