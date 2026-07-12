# SC9 驱动侧测试矩阵与手动验收清单（初稿）

> **所属 change**：`agent-driver-adapters`（本文档由 tasks 7.4 起草，是 tasks 6.3（SC9 验收资产·手动侧）与 8.8（SC9 驱动侧验收汇总）的验收资产）。
> **SC9 原文**（蓝图 `docs/blueprint/00-vision-and-scope.md` §5）：*底座无内置 Agent，认知可插拔且自愈可换驱动——不配任何 Agent 时 0 Token 回放/批量仍成功；分别用 Cursor/Codex/Claude/openclaw 完成一次 outbound 自愈。*
> **CI 边界**：自动化验收只用「真实适配器 + 本地 fake Agent 后端」，零真实网络、零 LLM；对接真实外部 Agent 的验证以本清单第 4 节手动复跑覆盖，**外部真实 Agent 不纳入 CI 依赖**。
> **状态**：初稿，待主 agent 审核后纳入 6.3 与第 8 节；「已验证模型组合」等留白表在真实复跑后回填。

---

## 1. 六 `request_type` × 四适配器闭环矩阵

自动化覆盖分两层：

- **适配器单测层**：每个适配器以本地 fake 后端跑通六种 `request_type` 的「渲染 → 传输 → 严格解码 → usage 归一化 → `Result`」闭环（tasks 2.3 / 3.1–3.3 / 4.2 / 5.1），并经 contracttest 套件（1.5 注入）过同一准入断言。
- **集成层**：`Relocate` 信封经 `Router.Dispatch` 的 SC9 参数化闭环（tasks 6.3 自动化侧），detached 换驱动只改配置断言；attached 经 fake 会话回调闭环。

fake 后端与测试文件预期命名（单测均在 `internal/cognition/adapters/`，集成均在 `test/integration/`）：

| 列（适配器 × dialect） | fake 后端类型 | 单测文件（预期命名） |
|---|---|---|
| mcp-client（Codex） | 进程内 MCP server（stdio，零网络） | `internal/cognition/adapters/mcpclient_test.go` |
| openai-compatible（chat-completions） | `httptest.Server`（Chat Completions 形状） | `internal/cognition/adapters/openaicompat_test.go` |
| openai-compatible（anthropic-messages） | `httptest.Server`（Messages API 形状） | `internal/cognition/adapters/openaicompat_test.go` |
| cli（openclaw） | fake 本地 gateway（loopback `httptest` / UDS） | `internal/cognition/adapters/openclaw_test.go` |
| mcp-server-inbound（Cursor 回调） | fake 会话（实现 `CallbackSessionSource`/`CallbackSession`） | `internal/cognition/adapters/cursor_test.go` |

集成测试落点（实施后定稿：四个场景收敛在同一文件 `test/integration/sc9_driver_swap_test.go`，`go test -tags=integration -run SC9 ./test/integration/`）：

- `TestSC9DriverSwapOnlyConfigChanges`——detached 换驱动参数化闭环（mcp-client 经真实 stdio 子进程 / openai-compatible 两 dialect / cli 逐一任 `default_healer`，每个 case 只是一份 cognition 段原始配置，装配与断言代码完全共用，对应 spec scenario「换驱动只改配置」）。
- `TestSC9AttachedCursorCallbackLoop`——attached 路径经 fake 在场会话回调闭环（对应 scenario「attached 路径经 Cursor 回调闭环」；真实 Cursor 会话 gate 在 `mcp-agent-interface`，见 tasks 6.2）。
- `TestSC9NoDriverBaseline`——无驱动底线（对应 scenario「不配任何 Agent 时底线成立」，与 tasks 8.1 共用）。
- `TestSC9BadDriverProbeDoesNotBlockStartup`——坏驱动 Probe 失败降级结构化告警、启动不受阻、运行期请求经 Router 降级人工（对应 spec「装配注册与零配置降级（I-6）」Probe scenario）。

矩阵本体（行 = `request_type`，附唯一合法 `return_schema` 与 detached 归属；格内 = fake 后端 + 测试文件）：

| `request_type`（`return_schema`；detached 归属） | mcp-client（Codex） | openai-compatible（chat-completions） | openai-compatible（anthropic-messages） | cli（openclaw） | mcp-server-inbound（Cursor 回调） |
|---|---|---|---|---|---|
| `plan`（`SubTasks`；default_explorer） | 进程内 MCP server：`mcpclient_test.go` | httptest：`openaicompat_test.go` | httptest：`openaicompat_test.go` | fake gateway：`openclaw_test.go` | fake 会话：`cursor_test.go` |
| `decide_step`（`ActionDecision`；default_explorer） | 进程内 MCP server：`mcpclient_test.go` | httptest：`openaicompat_test.go` | httptest：`openaicompat_test.go` | fake gateway：`openclaw_test.go` | fake 会话：`cursor_test.go` |
| `relocate`（`LocatorBundle`；default_healer，**SC9 闭环主路径**） | 进程内 MCP server：`mcpclient_test.go` + `sc9_driver_swap_test.go` | httptest：`openaicompat_test.go` + `sc9_driver_swap_test.go` | httptest：`openaicompat_test.go` + `sc9_driver_swap_test.go` | fake gateway：`openclaw_test.go` + `sc9_driver_swap_test.go` | fake 会话：`cursor_test.go` + `sc9_attached_cursor_test.go` |
| `repair_subflow`（`ActionGraphPatch`；default_healer） | 进程内 MCP server：`mcpclient_test.go` | httptest：`openaicompat_test.go` | httptest：`openaicompat_test.go` | fake gateway：`openclaw_test.go` | fake 会话：`cursor_test.go` |
| `validate`（`VerdictWithReason`；default_healer） | 进程内 MCP server：`mcpclient_test.go` | httptest：`openaicompat_test.go` | httptest：`openaicompat_test.go` | fake gateway：`openclaw_test.go` | fake 会话：`cursor_test.go` |
| `assist_crystallize`（`NamingAndAssertions`；default_explorer） | 进程内 MCP server：`mcpclient_test.go` | httptest：`openaicompat_test.go` | httptest：`openaicompat_test.go` | fake gateway：`openclaw_test.go` | fake 会话：`cursor_test.go` |

补充约定：

- 每格断言最小集：信封字段无丢失（对照 contracttest `CheckEnvelopePreserved`）、返回经共享解码器（`adapters.DecodeReturn`）产出 `return_schema` 声明类型并过 `cognition.NewReturnValidator`、`Result.Usage` 归一化非负、`Result.Model` 上报。
- codec 层的六 schema 渲染/解码矩阵已由 `internal/cognition/adapters/codec_render_test.go` 与 `codec_decode_test.go` 覆盖（单源，各适配器不重复实现翻译）。
- Cursor 列为 attached 专属：不参与 `sc9_driver_swap_test.go` 的 detached 参数化（启动校验拒绝其任 `default_healer`/`default_explorer`，见第 3 节与 tasks 5.2/8.4）。

---

## 2. 解码非法样本集（严格解码必须拒绝）

契约（spec「共享信封翻译与返回归一化单源」/ design D6）：非 JSON、未知形状、字段缺失一律返回**包装 `adapters.ErrDecode` 的结构化错误**（`errors.Is(err, adapters.ErrDecode)` 为真），失败路径不产出任何修补值，适配器不重试（降级归 Router）。以下类别与 `internal/cognition/adapters/codec_decode_test.go` 的 `TestDecodeReturn_InvalidMatrix` 对齐，四个适配器的 fake 后端各自回放同类样本时必须得到同一判定（解码器单源）。

| 类别 | 样本 `return_schema` | 非法样本（单行 JSON/文本） | 拒绝机制与预期错误 |
|---|---|---|---|
| 自由文本 | `LocatorBundle` | `I think the button moved to #new-submit` | 非 JSON，`strictUnmarshal` 失败 → 包装 `adapters.ErrDecode` |
| markdown 围栏 | `LocatorBundle` | ```` ```json {"locators":[{"strategy":"css","value":"#x","confidence":0.5}]} ``` ````（围栏包裹的合法 JSON） | 围栏前后缀即尾随/前置内容，不做剥围栏修补 → `ErrDecode` |
| 字段缺失 | `LocatorBundle` | `{"locators":[{"value":"#x","confidence":0.5}]}`（缺 `strategy`） | JSON 可解但过不了 `NewReturnValidator` → 包装 `ErrDecode` |
| 未知字段 | `LocatorBundle` | `{"locators":[{"strategy":"css","value":"#x","confidence":0.5}],"extra":"?"}` | `DisallowUnknownFields` 拒绝（防 schema 漂移被静默吞掉）→ `ErrDecode` |
| 尾随内容 | `LocatorBundle` | `{"locators":[{"strategy":"css","value":"#x","confidence":0.5}]} trailing` | 对象后 `dec.More()` 检出尾随 → `ErrDecode`（错误信息含「尾随内容」） |
| 类型错位 | `VerdictWithReason` | `{"pass":"yes","reason":"?"}`（`pass` 应为 bool） | JSON 类型不匹配 → `ErrDecode` |
| 空集合 | `LocatorBundle` / `SubTasks` / `ActionGraphPatch` | `{"locators":[]}`、`{"items":[]}`、`{"ops":[]}` | 空集合语义无效，`NewReturnValidator` 拒绝 → 包装 `ErrDecode` |
| 非法枚举值 | `ActionGraphPatch` | `{"ops":[{"op":"swap","step_idx":1,"action":{"kind":"click","target_ref":"#x","value":"","is_write_action":false}}]}`（`op` 合法取值仅 `replace\|insert\|delete`） | 枚举值校验失败（`NewReturnValidator`）→ 包装 `ErrDecode` |
| 未知 `return_schema`（守护） | `UnknownSchema` | `{}` | `decodeWire` 无匹配分支 → `ErrDecode`（防新枚举静默兜底） |

每类断言三件事：`err != nil` 且 `errors.Is(err, adapters.ErrDecode)`；返回值为 `nil`（无修补产物）；对同一样本无第二次出站调用（无隐性重试/辅助 LLM 调用，I-4，对应 tasks 8.5）。

---

## 3. I-5 否定用例清单

I-5：机密只进 Vault；配置、日志、审计、升级事件与错误串只见 `%vault:...%` 占位符（形态与 `internal/cognition/config.go` 的 `vaultRefPattern`：`^%vault:[^%]+%$` 一致，混嵌占位的明文仍按明文拒载）。对应 tasks 8.2。

| # | 否定用例 | 验证层 | 断言要点 |
|---|---|---|---|
| 1 | 明文 `api_key` 拒载：`cognition.adapters.*.api_key`（及命中 `api_key`/`token`/`secret`/`password` 标记的任何 params key）取值非完整 `%vault:...%` 占位时启动校验失败 | 启动校验（`CognitionSettings.Validate`，复验既有规则在新装配链下生效；`internal/cognition/config_test.go` + tasks 8.2(a) 集成） | 校验错误只报字段路径、**值已隐去不回显**；`praxisd` 拒绝以该配置装配 |
| 2 | `%vault:...%` 适配器完成一次 `Invoke` 后，全量抓取其日志、`AuditEntry`、`EscalationEvent`、错误串与 `/statusz` 输出 | 适配器单测（各适配器逐一）+ 集成测试（tasks 8.2(b)，装配链全链路） | 只见 `%vault:...%` 占位符，无解析明文片段；明文只出现在发往 fake 后端的出站请求鉴权位置（header/参数），且 `Configure` 后适配器状态中无缓存明文（design D7） |
| 3 | 凭据解析失败（占位未映射 / resolver 不可用）路径的错误串 | 适配器单测（`SecretResolver` 失败注入；tasks 3.1 / 8.2(c)） | `Invoke` 返回包装 `adapters.ErrSecretResolve` 的结构化错误，错误串只含占位符名（如 `%vault:llm.claude%`）与映射说明，无任何已解析片段；Router 按既有路径降级 human 并留审计 |
| 4 | 信封上下文经 Router `Sanitizer` 脱敏后适配器不解除脱敏：构造含密码输入框 value 的 `MultimodalContext` 经 `Router.Dispatch` 下发 | 集成测试（tasks 8.2(d)，Router → 适配器 → fake 后端抓包断言） | fake 后端收到的渲染提问中该 value 已遮罩、`%vault:...%` 占位未解析；适配器包内不存在第二套脱敏/还原逻辑（裁剪与脱敏单点在 Router，对应 spec「裁剪由 Router 单点执行」） |

---

## 4. SC9 手动验收清单（可复跑）

> 本清单是 **tasks 6.3（手动侧）/ 8.8（验收汇总）的验收资产**；对接真实外部 Agent，**不纳入 CI**。每次复跑须记录：日期、`praxisd` 版本/commit、后端名称与版本、模型标识、结果（通过/失败/降级）与 `AuditEntry` 摘要。
>
> **通用前置**：`go build ./...` 通过并以待验收 commit 构建 `praxisd`；装配链（tasks 6.1）已落地。触发回放/批量与注入定位失败的具体命令面（CLI/REST/批量导入）以 daemon 接线的当时实现为准，首次复跑时把精确命令回填到本节——当前 daemon 中真实 transport/replay 装配尚有占位，本清单不预写未实现的命令。
>
> **通用触发步骤（各后端小节引用为「标准自愈触发」）**：取一个已结晶技能 → 人为改坏目标页选择器/DOM（沿用 SC7 验收的注入方式）→ 以 detached 方式（批量/定时/CLI，非 Agent 会话发起）执行回放 → L1 本地重定位失败升级 L2 → `Router.Dispatch` 发 `Relocate` 信封至 `default_healer`。
>
> **通用预期失败形态（各后端小节均适用）**：后端不在线/不可达时——启动期 `Probe` 失败只产生结构化告警，`praxisd` 照常完成启动且适配器保留注册（I-6，design D9）；运行期 `Invoke` 失败（后端宕机、解码失败、凭据解析失败）经 Router 单次降级 `human`，产生 needs-human 结果与含失败原因的 `AuditEntry`，进程不崩溃、不静默重试。

### 4.a Codex CLI（`type: mcp-client`）

**安装/版本要求**：本机安装 Codex CLI 且 `codex --version` 可用；所装版本支持 `codex mcp-server` 子命令（stdio）并暴露 `codex`/`codex-reply` 工具。注意：工具名与会话参数（`threadId` 字段名等）以实测版本为准，如有漂移经 adapter params 覆写，不改代码（design Open Questions / Risks 首条）；复跑记录中写明 Codex 版本号。

**praxis.config `cognition` 段配置示例**（`args` 为标量字符串——`AdapterConfig.Params` 是 `map[string]string`，列表值会被解析拒绝）：

```yaml
cognition:
  default_healer:
    adapter: codex-mcp
    model: fable-5
    budget_tokens_per_step: 4000
  adapters:
    codex-mcp:
      type: mcp-client
      command: codex
      args: "mcp-server"
  fallback: human
```

**验证步骤**：

1. 启动 `praxisd`，确认启动日志中 `codex-mcp` 装配成功（或仅 `Probe` 告警——见通用预期失败形态）。
2. 执行「标准自愈触发」。
3. （可选加深）对同一 Run 触发第二次 `Relocate`，验证续写同一 Codex 会话（`threadId` 保持，spec scenario「同一 Run 的多次请求续写同一会话」）。

**预期产物**：

- 适配器返回严格解码的 `LocatorBundle`，回放用新定位器重试成功并回写技能。
- `AuditEntry` 含适配器名 `codex-mcp`、模型标识、非负 `TokenUsage`（Codex 侧实报）与耗时。
- 发往 `codex mcp-server` 的会话参数中 `approval-policy`/`sandbox` 为保守受控值（不授权本地执行/文件写入）。

### 4.b Claude API（`type: openai-compatible` + `dialect: anthropic-messages`）

**配置示例**（`model` 填账号实际可用的 Claude 模型标识；`api_key` 必须是完整 `%vault:...%` 占位，明文直接被启动校验拒载）：

```yaml
cognition:
  default_healer:
    adapter: claude-api
    model: fable-5
    budget_tokens_per_step: 4000
  adapters:
    claude-api:
      type: openai-compatible
      dialect: anthropic-messages
      base_url: "https://api.anthropic.com"
      api_key: "%vault:llm.claude%"
      model: claude-sonnet-4-5
  fallback: human
```

**环境变量（dev resolver）**：vault 生产实现属 M4，当前用 DEV-ONLY 的 `EnvSecretResolver`——映射规则：`%vault:llm.claude%` → 环境变量 `PRAXIS_VAULT_LLM_CLAUDE`（key 内 `.`/`-`/`/` 折叠为 `_`、全大写、前缀 `PRAXIS_VAULT_`）。启动前：

```bash
export PRAXIS_VAULT_LLM_CLAUDE="<真实 API key>"
```

**验证步骤**：

1. 设置环境变量后启动 `praxisd`，执行「标准自愈触发」。
2. 复跑一次 I-5 抽查：`grep` 全部日志与审计输出，断言无 API key 明文、只见 `%vault:llm.claude%`。
3. （否定分支）unset 环境变量后再触发一次，断言 `Invoke` 失败错误串只含占位符名并降级 human。

**预期产物**：适配器以 Messages API 形状（`x-api-key` 鉴权、`max_tokens` 必填）调用端点；`usage.input_tokens`/`output_tokens` 归一化为 `TokenUsage`；`LocatorBundle` 闭环 + `AuditEntry` 含 `claude-api`/模型/`TokenUsage`；信封与返回值中无任何 dialect 痕迹。

### 4.c 本地模型 Ollama/vLLM（`type: openai-compatible`，缺省 dialect）

**配置示例**（缺省 dialect 即 chat-completions；本地端点通常无鉴权故无 `api_key`——若端点要求鉴权，仍必须走 `%vault:...%` 占位）：

```yaml
cognition:
  default_healer:
    adapter: local-llm
    model: fable-5
    budget_tokens_per_step: 4000
  adapters:
    local-llm:
      type: openai-compatible
      base_url: "http://127.0.0.1:11434/v1"
      model: "qwen3:32b"
  fallback: human
```

vLLM 时 `base_url` 改为 `http://127.0.0.1:8000/v1`，`model` 填服务加载的模型名。

**验证步骤**：启动本地推理服务并预拉模型 → 启动 `praxisd` → 执行「标准自愈触发」→ 核对 `AuditEntry`（usage 缺失时应为零值且无本地估算，I-4）。弱模型 JSON 输出不达标属**预期内失败形态**：严格解码失败 → 包装 `ErrDecode` → 单次降级 human 留审计，不静默重试烧 token（design D6/Risks）。

**已验证模型组合表**（复跑后回填；JSON 输出达标性均**待实测**，以下仅为推荐候选）：

| 模型 | 推理后端 | 六 schema 严格解码通过率 | usage 上报 | 验收日期/复跑人 | 备注 |
|---|---|---|---|---|---|
| qwen3（8b/32b，候选） | Ollama | 待实测 | 待实测 | — | JSON 输出达标性待实测 |
| llama3.3:70b（候选） | Ollama / vLLM | 待实测 | 待实测 | — | JSON 输出达标性待实测 |
| （待补） | | | | | |

### 4.d openclaw（`type: cli` + `sandbox: isolated`）

**配置示例**（`endpoint` 必须是 loopback 或 UDS 路径，端口以本地 gateway 实际监听为准）：

```yaml
cognition:
  default_healer:
    adapter: openclaw
    model: fable-5
    budget_tokens_per_step: 4000
  adapters:
    openclaw:
      type: cli
      endpoint: "http://127.0.0.1:18789"
      sandbox: isolated
  fallback: human
```

**隔离环境要求（R11，先于验证步骤强制）**：openclaw gateway 必须运行在容器或非特权专用用户下，网络面只绑 loopback/UDS——其历史存在 WebSocket 劫持/沙箱逃逸类 CVE（蓝图 10 §5/§8），不得以特权账户或对外网络面运行。`praxisd` 侧机器强制为双层防线：缺 `sandbox: isolated` 时适配器 `Configure` 拒绝装配 + 未隔离 CLI 不得任 detached 默认驱动（启动校验）；`endpoint` 非 loopback/UDS 时 `Configure` 拒绝。

**验证步骤**：

1. 在隔离环境内起 openclaw gateway（记录容器镜像/用户与版本）。
2. 启动 `praxisd`，执行「标准自愈触发」。
3. （否定分支各一次）去掉 `sandbox: isolated` → 断言 `Configure` 拒载不进注册表；`endpoint` 改为非本机地址（如 `http://10.0.0.5:8080`）→ 断言拒绝并输出隔离约束说明。

**预期产物**：`LocatorBundle` 闭环 + `AuditEntry` 含 `openclaw`/模型/`TokenUsage`；即使返回中含命令式建议，本机零执行（建议只归一化为结构化返回，写动作照常被 Router 护栏拦截）。

### 4.e 无驱动底线验收（I-6）

**复跑步骤**：

1. 备份 praxis.config，删除（或整段注释）`cognition` 段；确保环境无任何 `PRAXIS_VAULT_*` 与 LLM 密钥变量。
2. 启动 `praxisd`：断言装配成功、注册表仅含 `human`、进程无崩溃（`/statusz` 报 cognition 未配置）。
3. 执行一次确定性技能回放 + 一次批量运行：断言全部成功且 `token_cost == 0`、全程零 LLM 调用。
4. 人为注入定位失败触发一次 L2 认知需求：断言经 `human` fallback 返回 needs-human 结果、留 `AuditEntry`、无 LLM 调用、回放引擎其余部分照常。
5. 恢复配置并重启，确认恢复后行为正常（回滚路径验证，design Migration Plan）。

**预期失败形态**：本节不存在「后端不在线」——没有后端就是被验收的状态本身；任何一步出现 LLM 调用、进程崩溃或启动失败即验收不通过。

---

## 5. 自动化验收结果汇总（tasks 8.8，2026-07-12）

SC9 驱动侧自动化验收（"真实适配器 + 本地 fake Agent 后端"，零真实网络零 LLM）全部通过：

| 验收项 | 证据 | 结果 |
|---|---|---|
| 可替换性：换驱动只改配置 | `TestSC9DriverSwapOnlyConfigChanges`（mcp-client 真实 stdio 子进程 / chat-completions / anthropic-messages / cli 四 case 共用同一装配与断言代码，只有配置 map 不同；审计条目逐一断言适配器标识/模型/TokenUsage 与后端实报一致） | 通过 |
| attached 经 Cursor 回调闭环 | `TestSC9AttachedCursorCallbackLoop`（fake 会话同时实现 `CallerSessionSource` + `CallbackSessionSource` 双接口——即 `mcp-agent-interface` 会话表须满足的形态） | 通过 |
| 无驱动底线（I-6） | `TestSC9NoDriverBaseline`（零配置装配仅 human、L2 需求 needs-human + 审计、token 0）+ 0 Token 回放/批量既有守护（M4 observability gate 与 `test/invariants`） | 通过 |
| 坏驱动不阻断启动（I-6） | `TestSC9BadDriverProbeDoesNotBlockStartup`（Probe 失败→结构化告警→保留注册→运行期降级人工） | 通过 |
| 准入契约可替换性（8.3） | 四厂商适配器 + 既有 FakeAdapter/HumanEscalationAdapter 全部通过同一 `internal/cognition/contracttest` 套件；套件扩展向后兼容（既有调用点零修改全绿） | 通过 |
| I-5 否定用例（8.2） | 明文 `api_key` 拒载（config 既有 + 适配器第二层）、审计/错误串无明文断言、解析失败只含占位符名、Sanitizer 脱敏样本经 SC9 prompt guard 断言后端只见 `***` | 通过 |
| I-4 计量（8.5） | usage 归一化矩阵（缺失零值/负值归零/dialect 字段映射）、`AuditEntry.Usage` 与后端实报一致、无第二次出站（调用计数断言）、adapters 包禁 LLM SDK import（静态守护） | 通过 |
| 冻结面与依赖边界（8.6） | `internal/cognition` 冻结文件零 diff（git 核验）；`test/invariants/agentadapters_isolation_test.go`（import 边界 / SDK 类型不出导出面 / 裁剪单点 / 父包不 import 子包） | 通过 |
| 回滚（8.7） | 零配置行为与 M0 等价（仅 human 注册，`TestAssembly_ZeroConfigOnlyHuman`）；代码级回滚可行性由依赖方向守护（装配单点在 `cmd/praxisd/cognition.go`，父包零 adapters import）+ contracttest 缺省行为一致断言（`TestDefaultConfigUnchanged`）背书 | 通过 |

**6.2 gate 状态**：Cursor 真实会话接线待 `mcp-agent-interface` 实现落地（inbound 会话表须同时实现 `cognition.CallerSessionSource` 与 `adapters.CallbackSessionSource`，注入点在 `cmd/praxisd/cognition.go` 的 `assembleCognition(sessions …)`——换一个实参即接线，控制面零改动）。gate 满足前本 change 以 fake 会话交付全部功能与测试；真实 Cursor 支持面按 design Open Questions 在 gate 解除时实测记录。

第 4 节手动清单（真实 Codex CLI / Claude API / 本地模型 / openclaw）待真实环境复跑后回填「已验证模型组合」。

---

## 附：自查记录（tasks 7.4 交付自查）

- 配置示例 yaml key 与 `internal/cognition/config.go` 一致：顶层 `attached_prefer_caller | default_healer | default_explorer | adapters | fallback`；`default_healer` 子键 `adapter | model | budget_tokens_per_step`（explorer 为 `budget_tokens_per_run`）；adapters 条目 `type | sandbox` + 其余标量收进 `Params`；`fallback` 唯一合法取值 `human`。
- `%vault:...%` 占位形态与 `vaultRefPattern`（`^%vault:[^%]+%$`）一致，示例均为完整占位、无混嵌明文。
- 非法样本与 `codec_decode_test.go` 的 `validRawFor`/`TestDecodeReturn_InvalidMatrix` 对齐；预期错误统一为包装 `adapters.ErrDecode`。
