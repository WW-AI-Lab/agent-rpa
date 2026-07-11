# agent-adapter-contract Specification

## Purpose
TBD - created by archiving change cognition-port-contract. Update Purpose after archive.
## Requirements
### Requirement: Agent Driver Adapter 抽象接口
系统 SHALL 定义厂商无关的 Agent Driver Adapter 抽象接口，职责为：接收统一认知请求信封 → 翻译为具体 Agent 的调用形态（MCP 工具调用 / HTTP API / CLI 进程交互）→ 把 Agent 输出归一化为 `return_schema` 声明的结构化类型并上报 token 用量。接口 MUST 至少包含：`Configure(config)`（装配与校验配置）、`Probe(ctx)`（连通性/就绪探测）、`Invoke(ctx, envelope)`（执行一次认知请求）、`Capabilities()`（能力声明）、`Close()`（释放会话/进程资源）。超时、取消经 `ctx` 传递，重试策略由路由器持有，适配器 MUST NOT 自行静默重试。

#### Scenario: 接口不依赖厂商 SDK 即可实现
- **WHEN** 用纯 Go 标准库实现一个 fake adapter 并注册
- **THEN** 该 adapter 通过全部适配器契约测试，证明接口未泄漏任何厂商 SDK 类型

#### Scenario: 取消与超时由调用方控制
- **WHEN** 路由器取消 `Invoke` 的 `ctx`
- **THEN** 适配器及时返回取消错误并释放挂起资源，不遗留孤儿子进程/连接

### Requirement: 能力协商与请求裁剪
适配器 SHALL 通过 `Capabilities()` 声明其 Agent 的能力，至少包含：`vision`（视觉/截图理解）、`tool_use`（工具调用）、`long_context`（长上下文）、`structured_output`（结构化输出）。底座 MUST 依据能力声明裁剪认知请求：例如对 `vision=false` 的适配器不发送 `screenshot`，改以 `ax_tree` + `ocr` 文本通道承载上下文。

#### Scenario: 无视觉能力时裁剪截图
- **WHEN** 目标适配器声明 `vision=false`，底座发起含截图的 `relocate` 请求
- **THEN** 发往该适配器的信封中 `multimodal_ctx.screenshot` 被移除，文本通道（`ax_tree`/`ocr`）保留

#### Scenario: 能力声明可被路由决策使用
- **WHEN** 某 `request_type` 需要结构化输出而适配器声明 `structured_output=false`
- **THEN** 路由器可拒绝选用该适配器并按配置降级（其它适配器或人工）

### Requirement: 适配器注册与配置模型
适配器 SHALL 作为配置项（而非代码依赖）经 `praxis.config` 的 `cognition` 段声明，schema 至少支持：`attached_prefer_caller`、`default_healer`（`adapter`/`model`/`budget_tokens_per_step`）、`default_explorer`（`adapter`/`model`/`budget_tokens_per_run`）、`adapters`（命名适配器表，`type` 取值 `mcp-server-inbound | mcp-client | openai-compatible | cli`，含各自连接参数与可选 `sandbox`）、`fallback`（缺省 `human`）。配置引用不存在的适配器名或非法 `type` 时 MUST 在启动校验期报错。

#### Scenario: 合法配置装配成功
- **WHEN** 配置声明 `default_healer.adapter` 指向 `adapters` 中已定义的条目
- **THEN** 启动校验通过，适配器注册表可按名称解析该适配器

#### Scenario: 悬空引用启动即报错
- **WHEN** `default_healer.adapter` 引用了 `adapters` 中不存在的名称
- **THEN** `praxisd` 启动校验失败并给出明确错误，而非运行期才发现

#### Scenario: cognition 段可完全省略
- **WHEN** 配置中不含 `cognition` 段
- **THEN** 底座以"无驱动"模式启动（等效 `fallback: human`），确定性能力不受影响

### Requirement: 适配器凭据只经 Vault 引用
适配器配置中的任何机密（API key、endpoint token 等）MUST 以 `%vault:...%` 占位符引用，禁止明文；配置加载、日志与审计输出中 MUST 只出现占位符（I-5）。

#### Scenario: 明文密钥被拒绝
- **WHEN** 适配器配置的 `api_key` 字段为非 `%vault:...%` 形式的疑似明文机密
- **THEN** 启动校验失败或告警拒载（按配置 schema 约定），且该值不出现在日志中

#### Scenario: 日志只见占位符
- **WHEN** 适配器配置被打印到 `/statusz` 或日志
- **THEN** 机密字段仅显示 `%vault:...%` 占位符

### Requirement: 人工升级适配器为内置兜底
系统 SHALL 内置一个 Human Escalation 适配器作为 `fallback: human` 的实现载体：它实现同一 Adapter 接口，但把认知请求转为待人工处理的升级事件（记录、通知占位），并立即向路由器返回"needs-human"结果。该适配器 MUST 不产生任何 LLM 调用，是无驱动环境下 L2/L3 优雅降级（I-6）的落点。

#### Scenario: 升级事件被记录
- **WHEN** 请求被路由到 Human Escalation 适配器
- **THEN** 生成一条含 `run_id`、`request_type`、失败上下文引用的升级事件，且返回结果标记为 needs-human

#### Scenario: 兜底适配器零 Token
- **WHEN** 审计 Human Escalation 适配器处理的任意请求
- **THEN** token 用量为 0，无外部网络调用

### Requirement: CLI 类适配器声明沙箱要求
`type: cli` 的适配器配置 SHALL 支持 `sandbox` 字段（如 `isolated`）；契约层 MUST 规定：具系统级权限的 CLI/守护类 Agent（如 openclaw）在未声明隔离沙箱时不得被选为 detached 默认驱动。具体沙箱实现属于 M5 `agent-driver-adapters`，本变更只冻结配置字段与校验规则。

#### Scenario: 未隔离的 CLI 适配器不得做默认驱动
- **WHEN** `default_healer.adapter` 指向一个 `type: cli` 且未设置 `sandbox: isolated` 的适配器
- **THEN** 启动校验失败并提示需要隔离配置

#### Scenario: 沙箱字段随契约冻结
- **WHEN** 检查 `cognition.adapters` 的配置 schema
- **THEN** `sandbox` 字段及其合法取值在本变更中已定义并被校验

### Requirement: 适配器契约测试保证可替换性
系统 SHALL 提供适配器契约测试套件：任何适配器实现（含 fake、Human Escalation 及未来的厂商适配器）MUST 通过同一套测试——信封翻译不丢字段、返回归一化符合 `return_schema`、token 用量上报、`ctx` 取消响应、`Close()` 资源释放。该套件是 M5 各厂商适配器的准入门槛。

#### Scenario: 契约测试对 fake 与兜底适配器通过
- **WHEN** 对 fake adapter 与 Human Escalation adapter 运行契约测试套件
- **THEN** 两者全部通过，证明套件不依赖任何真实 LLM/网络

#### Scenario: 违反契约的适配器被测试拦截
- **WHEN** 某适配器实现丢弃了信封中的 `constraints.budget_tokens` 或返回不符合 `return_schema`
- **THEN** 契约测试失败并指出违反的具体条款

