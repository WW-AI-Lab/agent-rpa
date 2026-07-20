## Why

2026-07-20 的 eBay → 1688 真实链路实测证明 `praxisd REST → driver-cdp → UDS → headful Chrome` 已能导航和执行基础动作，但感知结果还不能作为外部 Agent 的可信事实源：`extract` 只回显 schema，显式请求的 DOM 为空，1688 登录遮罩只出现在截图而未进入 AX/候选与结构化状态，系统仍把被遮挡的背景搜索框暴露为可操作候选，也没有升级 `NEEDS_HUMAN`。若继续让 Agent 基于这些结果行动，可能在未知页面状态下产生错误副作用。

现在需要先冻结“同一页面快照代表什么、哪些候选可安全操作、阻断与模态冲突如何表达、结构化抽取如何失败关闭”的契约。该能力是安全动作、自愈、技能结晶和真实站点 0 Token 回放的共同前置，且必须保持全程确定性、零内置 Agent 与零 LLM 调用。

## What Changes

- 新增统一 `page_state`：在同一快照 epoch 下返回 URL、title、文档/导航标识、模态框、登录/挑战/异常阻断、通道缺失、跨模态冲突与候选安全状态。
- 为快照与元素引用增加向后兼容的 `snapshot_id` / `epoch` / provenance 字段；BrowserNode 继续保持 14 个 RPC，不新增裸 DOM 操作或驱动专用方法。
- `observe` 必须把调用方声明的 channels 传到 `SnapshotRequest`，并对返回通道完整性、对齐性和缺失原因做显式诊断，不能用空值伪装成功。
- 规则化识别遮罩、登录要求、验证码/挑战和页面异常；阻断态抑制背景候选并返回 `NEEDS_HUMAN` 或结构化不可操作原因，不依赖 LLM 判断。
- `extract` 实际执行受限 schema，支持对象、列表、容器作用域、text/attribute、必填字段、基础类型转换和字段 provenance；不支持、缺字段或类型错误时 fail closed，禁止回显 schema 冒充结果。
- 对候选按视口、可见性、遮罩、可操作性和几何有效性过滤；保留可解释的排除原因与模态冲突信息。
- 增加 fake、受控真实 Chrome、REST/MCP 等价和 1688 未授权阻断场景的分层验收；真实站点变化不得被统一 `skip` 掩盖产品缺陷。

## Capabilities

### New Capabilities

- `browser-perception-state`: 定义对外可信的页面事实、快照 epoch、阻断分类、候选安全状态、抽取诊断与字段 provenance。

### Modified Capabilities

- `browsernode-contract`: 以向后兼容字段扩展快照、引用和抽取结果，保持 14 RPC 与 I-1 边界不变。
- `multimodal-sensing`: 将跨模态冲突从单纯降置信扩展为页面阻断分类、通道完整性和背景候选抑制。
- `explore`: 细化 `observe` channels 传递、真实 schema extraction、结构化阻断和零 Token 失败语义。
- `agent-tools`: 让 MCP/REST 低层工具等价投影 `page_state`、候选安全状态和 extraction diagnostics。
- `mcp-server`: 统一暴露页面阻断、通道缺失与抽取失败的错误/升级信封。
- `driver-cdp`: 真实采集 DOM、生成对齐快照并执行受限 schema extraction，禁止占位回显。

## Architecture Impact

- 共享契约先冻结：`api/proto/browsernode.proto` 只允许 additive message fields，旧 driver 缺字段时上层必须判为 `unknown/degraded`，不得乐观放行。
- 复用 `internal/sensing` 的确定性融合、现有 artifact store、`run-model` 错误/升级语义与 BrowserNode 传输抽象；不新建第二套感知服务、存储或 Agent planner。
- 规则化 blocker classifier 位于驱动/确定性感知层，外部 Agent 只消费结果；底座不内置页面理解 LLM，遵守 I-4/I-6。
- 该 change 只拥有感知事实和抽取语义，不拥有动作注入、stale-ref 行为、自愈编排、OS 原生输入或 eBay→1688 的翻译/匹配/供应商评分。
- 依赖 `browser-transport-runtime-wiring` 完成并归档；完成后解锁 `enforce-safe-semantic-browser-actions`。

## Impact

- 主要代码：`api/proto/**`、`drivers/driver-cdp/driver_cdp/perception.py`、`internal/sensing/**`、`internal/orchestrator/{explore,observe,extract}.go`、`internal/agenttools/**`、`internal/mcpserver/**`。
- 测试：BrowserNode 契约测试、driver 单元测试、受控真实 Chrome integration、REST/MCP 投影等价测试、1688 未授权只读阻断验收。
- API：仅 additive 字段；旧调用方可忽略新字段，安全敏感新调用方必须检查 `page_state`、`missing_channels` 与 diagnostics。
- 安全：截图、DOM、AX、日志和证据继续脱敏，不落 Vault 明文；感知/抽取路径 `token_cost` 必须为 0。
