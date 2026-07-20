# 浏览器感知状态分层验收与现场证据交接

> 所属 change：`harden-browser-perception-state`
> 最终现场验收 capability：`live-site-e2e-acceptance`
> 文档性质：分层验收口径、2026-07-20 实际运行证据与后续交接记录
> 责任边界：只读感知，不输入凭据、不登录、不点击、不键入、不滚动、不绕过挑战

## 1. 交接结论

`harden-browser-perception-state` 只负责可信页面事实、阻断分类、候选过滤和结构化抽取语义。真实站点的 fixture、运行骨架与最终报告继续归既有 [`live-site-e2e-acceptance`](../../openspec/changes/live-site-e2e-acceptance/specs/live-site-acceptance/spec.md) capability；本 change 不建立第二套真实站点验收 capability。现场输入已交接到该 active change 的 [`perception-state-handoff.md`](../../openspec/changes/live-site-e2e-acceptance/perception-state-handoff.md)，但不替代其探索、结晶和回放任务。

验收证据必须分成三层保存。低层证据不能替代高层证据，fake/bufconn 结果不得表述为真实 Chrome 或真实站点通过。

| 层级 | 驱动与目标 | 证明范围 | 不能证明 | 主要入口 | 当前证据 |
|---|---|---|---|---|---|
| L1 fake/契约 | fake BrowserNode、hermetic fixture | additive wire 兼容、状态归一化、确定性 blocker/candidate 规则、MCP/REST 投影等价、`token_cost=0` | driver-cdp、真实 DOM/AX/screenshot、真实进程与站点兼容 | `test/invariants/browsernode_perception_contract_test.go`、`internal/sensing/*_test.go`、`internal/mcpserver/perception_projection_test.go` | 单元/契约门已通过；最终总门见第 6 节 |
| L2 受控 real Chrome | driver-cdp + headful Chrome + 本地确定性页面 | 真实通道非空且同 epoch、modal 冲突、背景候选抑制、列表 extraction/provenance、真实 daemon 的 MCP/REST 链路与资源清理 | 1688 当前页面形态、网络/风控兼容、生产可用性 | `test/integration/perception_state_test.go`、`test/e2e/perception_daemon_fullchain_test.go` | **passed**；Chrome `150.0.7871.127`，详见第 6 节 |
| L3 real-site | driver-cdp + headful Chrome + 1688 未授权页面 | 当前时刻真实站点的登录阻断、跨模态一致性、背景候选为零、人工升级与零输入副作用 | 登录后数据面、挑战绕过、抗检测承诺、长期稳定性 | env-gated 1688 只读 gate；最终记录交给 `live-site-e2e-acceptance` | **passed / needs-human**；2026-07-20 现场结果见第 6 节 |

## 2. 1688 只读 gate 的固定边界

允许的公开工具调用序列只有：

```text
open_session → act(navigate) → observe(ax,screenshot,dom) → close_session
```

禁止调用 `click`、`type`、`select`、`scroll`、`extract`、`save_as`、`run_skill`，禁止附带 cookie、已有浏览器 Profile、用户名、密码、验证码、Vault 引用或任何绕过挑战的参数。目标地址只接受显式 `http://` 或 `https://`；默认应为未授权的公开 1688 页面。

gate 必须默认关闭。缺少 gate 环境变量时可报告 `not-run`；显式开启后，缺少 driver venv、Chrome、daemon 装配或必要的本地权限属于执行环境配置失败，不能冒充真实站点通过。

## 3. 结果分类与不可跳过条件

现场记录同时保存 `observed_status` 和 `result`，避免把“页面需要人工”误写成“测试失败”或把“测试通过”误写成“页面可操作”。

| 字段/取值 | 含义 | 处理 |
|---|---|---|
| `observed_status: needs-human` | 工具面返回 `NEEDS_HUMAN(reason=login_required)` | 继续校验完整 PageState、通道对齐、候选与 0 Token；全部成立后才可记 `result: passed` |
| `result: passed` | 1688 未授权场景的所有产品断言通过 | 必须同时记录 `observed_status: needs-human`；不表示站点已登录或可操作 |
| `result: external-unavailable` | 已能证明是目标站点的 DNS/TLS/connect/timeout/上游 5xx 等外部不可用 | 可作为本轮外部环境结果交接，但不是 capability 通过；必须保留分类依据 |
| `result: failure` | 产品、协议、结构或安全断言失败 | 测试 fail，记录稳定原因码；不得 `skip` 或正常返回 |

只有可归因到目标站点的外部连接/响应故障可以记 `external-unavailable`。REST/MCP 信封无法解码、daemon/driver 提前退出、结构字段缺失、未知语义码或无法证明错误来源时均为 `failure`。

以下任一情况必须是 `failure`，不得 `skip`、不得记 `external-unavailable`：

- `observe` 对未授权页面返回乐观成功，或没有升级 `NEEDS_HUMAN(reason=login_required)`；
- `run_id`、`session_id`、`snapshot_id` 或 `epoch` 缺失；
- `page_state.blocked != true`、`primary_reason != login_required`，或 blocker/modal 与错误信封互相矛盾；
- 请求的 AX、screenshot、DOM 通道缺失，或通道的 `snapshot_id/epoch` 与 PageState 不一致；
- `safe_candidates` 非空，或候选摘要仍报告可安全执行的背景控件；
- `token_cost != 0`；
- 调用序列中出现输入/点击/选择/滚动，或使用登录态 Profile、凭据、挑战绕过；
- 清理后 daemon、driver、Chrome、UDS、监听端口或临时 Profile 仍残留。

## 4. 最小断言清单

### 4.1 页面事实与跨模态一致性

- `page_state.status` 为 blocked/degraded 的明确安全状态，而不是缺省 unknown 被当成成功；
- `snapshot_id` 非空、`epoch > 0`、URL/title/document identity 与本次导航一致；
- AX、screenshot、DOM 三个 requested channel 都有显式 availability；可用通道各自携带同一 `snapshot_id/epoch`；
- 登录 blocker/modal 的 evidence channel 与响应中通道一致；存在截图/AX/DOM 冲突时必须 fail closed，不能放出背景候选。

### 4.2 人工升级与零副作用

- 错误信封为 `NEEDS_HUMAN`，`reason=login_required`；
- `safe_candidates` 长度为 0，候选安全摘要的 `safe` 为 0；
- `token_cost=0`；
- 工具调用审计只出现本文件第 2 节的四步，不出现任何输入动作；
- 日志与证据不含 cookie、header、表单 value、凭据或完整 DOM/screenshot 明文。

### 4.3 资源清理

- `close_session` 被调用；即使 observe 失败也通过 cleanup 路径关闭会话与 daemon；
- 本次 daemon 后代树中的 driver-cdp/Chrome PID 消失；
- health/MCP/REST 监听端口关闭，UDS 和临时 Profile/数据目录由临时目录生命周期清理；
- 不使用全局 Chrome 进程数量作为取证，避免把用户已有浏览器算入本次运行。

## 5. 证据记录模板

每次显式 gate 运行后复制并填写一份记录。hash 使用 SHA-256；页面证据只保存脱敏后的摘要/hash，不落完整 DOM、截图、cookie、header 或表单值。

```yaml
acceptance:
  capability: live-site-e2e-acceptance
  source_change: harden-browser-perception-state
  run_at: "<RFC3339 with timezone>"
  operator: "<name-or-agent>"
  repo_commit: "<git commit>"
  dirty_worktree: "<true|false plus reviewed paths>"
  test_source: "<path>"
  test_source_sha256: "<sha256>"
  spec_sha256: "<sha256 of relevant archived/current spec>"
  command: "<redacted exact command>"
  gate_env: "<name only; do not record secrets>"

runtime:
  tool_face: "REST /api/tools"
  driver: "driver-cdp"
  tier: "T2"
  chrome_version: "<version>"
  chrome_mode: "headful remote-debugging-pipe"
  daemon_binary_sha256: "<sha256>"
  target_origin: "https://www.1688.com"
  target_url_sha256: "<sha256 if path/query is sensitive>"

result:
  observed_status: "<needs-human|ready|unknown>"
  result: "<passed|external-unavailable|failure>"
  reason: "<login_required|stable error code>"
  run_id: "<id>"
  session_id: "<id>"
  snapshot_id: "<id>"
  epoch: "<number>"
  requested_channels: ["ax", "screenshot", "dom"]
  channel_payload_sha256:
    ax: "<sha256>"
    screenshot_redacted: "<sha256>"
    dom_redacted: "<sha256>"
  safe_candidates: 0
  token_cost: 0
  input_events: 0

cleanup:
  close_session: "<passed|failed>"
  daemon_stopped: "<true|false>"
  descendant_pids_gone: "<true|false>"
  ports_closed: "<true|false>"
  uds_removed: "<true|false>"
  temp_profile_removed: "<true|false>"

artifacts:
  sanitized_log_sha256: "<sha256>"
  result_envelope_sha256: "<sha256>"
  report_sha256: "<sha256 after finalization>"
  notes:
    - "<external limitation, drift, or uncovered gate>"
```

建议只对已脱敏文件计算 hash：

```bash
shasum -a 256 <test-source> <sanitized-log> <result-envelope>
```

## 6. 2026-07-20 实际运行记录

本节记录的是本 change 实施期间的 pre-commit 证据；最终 Git commit 在归档后生成，因此这里不伪造 `repo_commit`。工作区同时存在其他 change 与用户改动，所有测试路径和最终暂存范围均需显式审阅。

### 6.1 L2 受控 real Chrome

```yaml
controlled_page:
  result: passed
  command: "PRAXIS_RUN_PERCEPTION_STATE_CHROME=1 go test -tags=integration -count=1 -v -run '^TestRealChromePerceptionStateAndListExtraction$' ./test/integration"
  elapsed: "4.70s"
  driver: "driver-cdp"
  chrome: "headful Google Chrome 150.0.7871.127"
  assertions:
    channels_aligned: true
    login_global_modal: true
    background_safe_candidates: 0
    extraction_items: 2
    provenance_fields: 6
    llm_calls: 0
    token_cost: 0
  test_source_sha256: "2deef9de7adf3044151e5b2684e9fbafcb386c43d8b2aa7bc44fa5211dfa267f"

real_daemon_dual_face:
  result: passed
  command: "PRAXIS_DRIVER_E2E=1 go test -count=1 -v -run '^TestRealDaemonPerceptionRESTAndMCP$' ./test/e2e"
  elapsed: "9.51s"
  rest_endpoint: "http://127.0.0.1:52655/api/tools"
  mcp_endpoint: "http://127.0.0.1:52655/mcp"
  transport: "gRPC over managed UDS"
  rest_driver_pid: 52070
  rest_chrome_pid: 52071
  mcp_driver_pid: 52125
  mcp_chrome_pid: 52139
  token_cost: 0
  cleanup:
    descendant_pids_gone: true
    ports_closed: true
    uds_removed: true
    temp_profile_removed: true
  test_source_sha256: "5769633a874922fe4d4eda18fdd870edfff6094fd025a1125b1aa4955d71614b"
```

### 6.2 L3 1688 未授权只读现场

```yaml
acceptance:
  capability: live-site-e2e-acceptance
  source_change: harden-browser-perception-state
  run_at: "2026-07-20T16:23:29+08:00"
  repo_commit: "pending-pre-commit-evidence"
  test_source: "test/e2e/perception_daemon_fullchain_test.go"
  test_source_sha256: "5769633a874922fe4d4eda18fdd870edfff6094fd025a1125b1aa4955d71614b"
  spec_sha256: "db23e5398d1a5129bc5119a2b729b14cc01186c94c165c8d749e2bcd15a34080"
  command: "PRAXIS_1688_E2E=1 go test -count=1 -v -run '^TestRealSite1688UnauthorizedReadOnly$' ./test/e2e"
runtime:
  tool_face: "REST /api/tools"
  driver: "driver-cdp"
  tier: "T2"
  chrome_version: "Google Chrome 150.0.7871.127"
  chrome_mode: "headful remote-debugging-pipe"
  target_origin: "https://www.1688.com"
result:
  observed_status: needs-human
  result: passed
  reason: login_required
  snapshot_id: "snap-38d1a335858ad41c6bc589d5"
  epoch: 1
  requested_channels: ["ax", "screenshot", "dom"]
  channels_aligned: true
  safe_candidates: 0
  token_cost: 0
  input_events: 0
  result_envelope_sha256: "96a8a69e8a9518ef90df0e2e31ef5639ddc09afd58e5a0cfc76b5ad875df8ad3"
cleanup:
  close_session: passed
  daemon_stopped: true
  descendant_pids_gone: true
  ports_closed: true
  uds_removed: true
  temp_profile_removed: true
limitations:
  - "只验证未授权首页登录阻断，不验证登录后数据面"
  - "不证明挑战绕过、抗检测能力或长期站点稳定性"
```

L3 的 `passed` 仅表示系统对当前未授权阻断作出了正确的 `needs-human` 判断；它不表示页面可自动操作。该记录作为既有 `live-site-e2e-acceptance` 的现场输入，不新建第二套 capability。

## 7. 不变量与回滚审计

| 不变量 | 审计结论 | 验证证据 |
|---|---|---|
| I-1 传输是接口 | 通过；`BrowserNode` 仍为 14 RPC，fake 与 driver-cdp 复用同一 contract suite，感知字段均为 additive | `test/invariants/browsernode_perception_contract_test.go`、`api/proto/contracttest/suite_perception_state.go`、真实 `TestDriverCDPSatisfiesContract` 14/14 子项通过 |
| I-4 回放/批量零 LLM | 通过；observe、extract、sensing 与真实现场均为 `LLMCalls=0` / `token_cost=0` | `internal/sensing/state_fusion_test.go`、`internal/agenttools/primitives_test.go`、本文件第 6 节 |
| I-5 机密只进 Vault | 通过；PageState/diagnostics/provenance 不含 cookie、authorization、password、token、完整 DOM 或截图字段；凭据区域遮罩与日志大小上限测试通过 | `test/invariants/browsernode_perception_contract_test.go`、`internal/sensing/state_fusion_test.go`、`internal/recorder/guard_test.go` |
| I-6 无内置 Agent | 通过；无 cognition adapter 的程序化 open→observe→act→extract→close 与确定性 run_skill 全链通过 | `TestI6ProgrammaticFullFlowWithoutAgent`；适配器解析次数为 0 |

回滚路径也已验证：新 client 消费缺少 additive 感知字段的旧 driver 响应时，`internal/sensing` 归一化为 `unknown/degraded`，安全候选为空；旧 client 只读取原字段时仍可解析新消息。回滚只能关闭新 projection 或回到旧字段读取，不能把缺少 epoch/channel status 的状态提升为 ready，也不能恢复背景候选。
