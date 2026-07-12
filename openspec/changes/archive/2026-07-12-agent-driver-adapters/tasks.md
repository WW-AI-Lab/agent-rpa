## 1. 共享基建：包骨架、codec、端口与注册表（主 agent 顺序，全部切片的共享 gate）

- [x] 1.1 建 `internal/cognition/adapters/` 包骨架并冻结包内共享接口面：SecretResolver 端口（`Resolve(ref string) (string, error)`，只认完整 `%vault:...%` 占位）、`CallbackSessionSource` 接口（按 `run_id` 取在场会话的反向回调通道句柄，供 Cursor 适配器消费、`mcp-agent-interface` 实现）、结构化错误类型（凭据解析失败/后端不可达/解码失败分类，错误串禁含明文）、能力覆写 params 约定（`vision`/`tool_use`/`long_context` 的 key 与解析）；上下文输入：design D1/D3/D7/D10、`internal/cognition/port.go`（冻结 `Adapter`/`AdapterConfig`/`TokenUsage`/`Result`）；完成标准：`go build ./internal/cognition/adapters/...` 通过，导出面不含任何第三方类型，`internal/cognition` 冻结文件零 diff。
- [x] 1.2 实现共享 envelope codec——渲染侧：`Envelope` → 认知提问（六种 `request_type` 语义说明、step/multimodal_ctx 文本化、`constraints.budget_tokens`/`allow_write_actions` 显式约束、`return_schema` 对应 JSON 形状逐字段声明与示例）；上下文输入：spec「共享信封翻译与返回归一化单源」、`internal/cognition/envelope.go`、contracttest `NewEnvelope` 字段全集；完成标准：六种请求类型渲染单测通过，渲染产物含预算与写权限约束、信封字段无丢失（对照 `CheckEnvelopePreserved` 字段清单）。
- [x] 1.3 实现共享 envelope codec——解码与归一化侧：Agent 输出 → 六返回类型严格 JSON 解码（未知形状/字段缺失即结构化错误，禁止启发式修补），解码产物必过 `cognition.NewReturnValidator`（判据单源）；各家 usage 形状 → `TokenUsage` 归一化（缺失上报零值、禁止估算）；上下文输入：spec 同上 + 「TokenUsage 归一化上报（I-4）」、`internal/cognition/schema.go`、contracttest `ValidReturnFor` 合法样例；完成标准：六 schema 合法/非法解码矩阵单测 + usage 归一化（含缺失零值）单测通过。
- [x] 1.4 实现 `AdapterRegistry` 内存实现（并发安全、重名拒注）、`AdapterConfig.Type → 构造器`工厂（未知 type 结构化报错）、开发用 SecretResolver 最小实现（环境变量映射、命名显式标注 dev-only）；上下文输入：design D7、`internal/cognition/port.go` `AdapterRegistry` 契约；完成标准：注册/解析/Names/重名拒注单测通过，工厂对四类型各返回可 `Configure` 的实例。
- [x] 1.5 contracttest 套件向后兼容扩展：`RunAdapterContract` 增加可选的适配器自有 `AdapterConfig` 与后端 fixture 生命周期注入（缺省行为与现状逐字节一致）；上下文输入：spec「适配器准入契约测试」、`internal/cognition/contracttest/suite.go`；完成标准：既有 `FakeAdapter`/`HumanEscalationAdapter` 调用点不修改全绿，新注入点有自测。

## 2. MCP client 适配器（Codex 形态；依赖 1.1–1.5，可并发切片 A）

- [x] 2.1 引入 MCP 协议 SDK 并封装 stdio client 连接管理：按 `command`/`args` 拉起子进程、initialize 握手、`ctx` 取消传递、`Close()` 终止子进程（幂等、无孤儿）；SDK 类型不出包导出面；上下文输入：design D2、spec「MCP client 适配器（Codex 会话保持）」；完成标准：进程内 fake MCP server 上连接/取消/Close 单测通过，`go.mod` 仅新增该一项直接依赖。
- [x] 2.2 实现 Codex 会话语义：`run_id → threadId` 并发安全映射（容量上界 + LRU 逐出，逐出后重建会话）、首请求经会话创建工具（缺省 `codex`）、后续经续写工具（缺省 `codex-reply`）携带 threadId、threadId 失效自动重建、工具名/会话参数经 params 覆写、`approval-policy`/`sandbox` 保守受控下发（不授权本地执行/文件写入）；上下文输入：spec 同上、design D8、Risks（并发串扰/映射无界）；完成标准：同 Run 续写/失效重建/受控参数/LRU 逐出四组单测通过。
- [x] 2.3 接 codec 完成 `Invoke` 全链路（渲染 → 工具调用 → 严格解码 → usage 归一化 → `Result`）与 `Capabilities()`（MCP 类基线 + params 覆写）、`Probe`（握手探测）；完成标准：六 `request_type` 经 fake MCP server 闭环单测 + 契约套件（1.5 注入）全绿。

## 3. OpenAI 兼容 HTTP 适配器（依赖 1.1–1.5，可并发切片 B）

- [x] 3.1 实现 chat-completions 缺省 dialect：标准库 `net/http` 客户端、`base_url`/`model` params、`api_key` 经 SecretResolver 出站瞬间解析并只写入鉴权 header（`Configure` 不解析不缓存）、`ctx` 超时/取消、无静默重试、响应 usage 字段归一化；上下文输入：spec「OpenAI 兼容 HTTP 适配器」「凭据解析边界（I-5）」、design D6/D7；完成标准：`httptest.Server` 上六 `request_type` 闭环 + ctx 取消中断 + 凭据解析失败结构化降级（错误串只含占位符名）单测通过。
- [x] 3.2 实现 `anthropic-messages` dialect：路径/鉴权 header/请求响应形状/`max_tokens` 必填/usage 字段名（`input_tokens`/`output_tokens`）差异全部封装在 dialect 内；结构化输出增强（原生特性可用时叠加，失败判定仍只看严格解码）；完成标准：dialect 切换单测通过，信封与返回值中无任何 dialect 痕迹（否定断言），usage 归一化正确。
- [x] 3.3 实现 `Capabilities()`（`structured_output` 恒 true、`vision` 缺省 false 经 params 开启）与 `Probe`（轻量端点探测）；完成标准：能力覆写单测 + 契约套件（1.5 注入，`httptest` fixture）全绿。

## 4. openclaw CLI 适配器（依赖 1.1–1.5，可并发切片 C）

- [x] 4.1 实现 `Configure` 三重隔离强制：`sandbox: isolated` 缺失拒绝装配、`endpoint` 仅接受 loopback/UDS（解析并拒绝非本机地址）、错误信息含隔离约束说明且不回显凭据值；上下文输入：spec「openclaw CLI 适配器沙箱强制」、design Quality Attributes（R11 四重防线）、`internal/cognition/config.go` 既有 `validateDriverRef` CLI 规则；完成标准：三条约束的正/反用例单测通过。
- [x] 4.2 实现最小交互面 `Invoke`（本地 gateway 文本进/文本出 + usage，经 codec 渲染与严格解码；Agent 输出中任何命令式建议只归一化为结构化返回、本机零执行）、`Capabilities()`、`Probe`、`Close()`；完成标准：fake 本地 gateway 上闭环单测 + "建议不被本地执行"守护断言（适配器代码无 `os/exec` 对返回内容的调用路径）+ 契约套件全绿。

## 5. Cursor outbound 回调适配器（依赖 1.1–1.5，可并发切片 D；真实会话 gate 见 6.2）

- [x] 5.1 实现 Cursor 回调适配器：经注入的 `CallbackSessionSource` 按 `run_id` 取在场会话通道，经 MCP 反向请求（sampling 类 server→client 语义）发出 codec 渲染的认知请求并严格解码返回；无在场会话/会话未声明反向能力时返回结构化错误（Router 既有降级承接）；不建立任何独立出站连接、不定义任何 inbound 业务工具；上下文输入：spec「Cursor outbound 回调适配器（attached 专属）」、design D3、`internal/cognition/session.go`（M0 冻结的在场性约定）；完成标准：fake 会话上回调闭环/无会话结构化失败/取消响应单测 + 契约套件（fake 会话 fixture）全绿。
- [x] 5.2 attached 专属启动校验：`internal/cognition/config.go` 的 `validateDriverRef` 追加分支——`default_healer`/`default_explorer` 引用 `type: mcp-server-inbound` 适配器时启动校验失败（既有规则与错误风格零改动）；上下文输入：design D4、spec 该 requirement 第三 scenario；完成标准：正/反配置用例单测通过，`config.go` 既有测试不修改全绿。

## 6. 装配接线与跨 change 集成（主 agent 顺序）

- [x] 6.1 `cognition.Service` 装配接线（`internal/cognition/component.go`，非冻结面）：Start 期 `ParseConfig → Validate → 工厂构造 → Configure → 注册 → NewRouter 装配`（sanitizer/validator/audit/sessions 复用既有实现；`human` 恒注册 `HumanEscalationAdapter`；`Probe` 失败降级结构化告警不阻断启动）；Stop 期逐一 `Close()`；零配置（无 `cognition` 段）装配成功仅含 human；上下文输入：spec「装配注册与零配置降级（I-6）」、design D9、`internal/daemon/component.go` 生命周期契约；完成标准：零配置启动/Probe 失败降级/Stop 释放三组集成风格单测通过，`go build ./... && go test ./internal/cognition/...` 全绿。
- [x] 6.2 【跨 change 实施 gate】Cursor 真实会话接线：依赖 M5 `mcp-agent-interface` 实现落地（inbound MCP server 真实会话表同时满足 `cognition.CallerSessionSource` 与本 change `CallbackSessionSource`——该协调点已写入本 change design「Boundaries and Ownership」，其提案时须遵守）。gate 满足前本 change 以 fake 会话交付全部功能与测试；gate 满足后把真实会话源注入装配（6.1）并跑通 attached 端到端；完成标准：真实 Cursor 会话下一次 outbound 回调闭环（或按 design Open Questions 记录 Cursor 实际支持面并验收降级行为）。〔本 change 侧已交付：fake 会话全功能与测试 + 装配注入点 `cmd/praxisd/cognition.go` `assembleCognition(sessions …)`（换一个实参即接线，控制面零改动）；真实会话接线随 `mcp-agent-interface` 实施完成，gate 状态记录于 `docs/acceptance/sc9-agent-drivers.md` §5〕
- [x] 6.3 SC9 验收资产：自动化侧——"真实适配器 + 本地 fake Agent 后端"的 detached 自愈协议闭环测试（`Relocate` 信封经 `Router.Dispatch` → default_healer 适配器 → `LocatorBundle` 归一化 → schema 校验通过 → 审计条目含适配器标识/模型/TokenUsage），对 mcp-client / openai-compatible（两 dialect）/ cli 逐一参数化执行，换驱动只改配置断言；手动侧——产出可复跑的真实 Agent 验收清单（Codex CLI、Claude API、本地模型、openclaw，含已验证模型组合与预期产物）；上下文输入：spec「M5 里程碑验收（SC9 驱动侧）」、`self-heal-tiered` design（L2 消费方语义）；完成标准：参数化闭环测试全绿，清单入库。

## 7. Parallelization Plan

- [x] 7.1 主 agent 顺序完成第 1 节（包骨架、codec、端口、注册表、契约套件扩展）作为包内并发 gate：codec 与共享接口面是四个适配器切片的共同依赖，先冻结再并发；不并发。
- [x] 7.2 gate 通过后并发派发四个独立切片：sub-agent A = 第 2 节（MCP client/Codex）、sub-agent B = 第 3 节（OpenAI 兼容两 dialect）、sub-agent C = 第 4 节（openclaw CLI）、sub-agent D = 第 5 节（Cursor 回调 + 校验扩展）；共享上下文文件（只读）：proposal.md、design.md、specs/agent-adapters/spec.md、`internal/cognition/port.go`+`envelope.go`+`returns.go`+`schema.go`+`router.go`+`config.go`、`internal/cognition/contracttest/suite.go`+`fake.go`、蓝图 `docs/blueprint/10-agent-driver-plugin.md`；允许编辑范围：A 限 `internal/cognition/adapters/mcpclient*`、B 限 `adapters/openaicompat*`、C 限 `adapters/openclaw*`、D 限 `adapters/cursor*` 与 `internal/cognition/config.go` 的 `validateDriverRef` 追加分支（config.go 仅 D 可改，改动限追加）；四者均禁止改第 1 节冻结的包内接口与 codec（需改先回主 agent 决策）、禁止触碰 `internal/cognition` 其余冻结文件；预期产出：适配器实现 + fake 后端 + scenario 单测 + 契约套件接入；主 agent 汇总：合并后统一 `go build ./... && go test ./internal/cognition/...` 解决冲突。
- [x] 7.3 跨 change 实施 gate 标注：第 1–5 节与 6.1/6.3 **无任何跨 change gate，可立即动工**（cognition 冻结面 M0 已实现，消费方 self-heal-tiered 不阻塞本 change）；仅 6.2（Cursor 真实会话接线）gate 在 `mcp-agent-interface` 实现落地，由主 agent 在 gate 满足后顺序完成（涉及跨 change 装配，不并发）。
- [x] 7.4 测试矩阵起草（六 `request_type` × 四适配器闭环矩阵、解码非法样本集、I-5 否定用例清单、SC9 手动验收清单初稿）可由 sub-agent 与第 2–5 节并行完成，主 agent 审核后纳入 6.3 与第 8 节。

## 8. Architecture Verification

- [x] 8.1 不变量 I-6 守护测试（无驱动优雅升级人工）：零 `cognition` 配置、无任何 LLM 密钥环境——`praxisd` 装配成功且确定性回放/批量照常（`token_cost == 0`）；触发 L2 需求时经 human fallback 产生 needs-human 结果与审计记录，全程 LLM 调用次数为 0、进程不崩溃；Probe 失败的坏驱动环境同样不阻断启动（对应 spec「装配注册与零配置降级（I-6）」全部 scenario）。
- [x] 8.2 不变量 I-5 守护测试（凭据只经 Vault + 上下文脱敏，否定用例）：(a) 明文 `api_key` 配置被启动校验拒载且错误输出无值回显（复验既有规则在新装配链下生效）；(b) `%vault:...%` 适配器完成 Invoke 后，抓取其全部日志/审计条目/`EscalationEvent`/错误串/`/statusz` 输出断言只见占位符、无解析明文（各适配器逐一执行）；(c) 凭据解析失败路径的错误串只含占位符名；(d) 发往 fake 后端的信封上下文已经 Router Sanitizer 脱敏（含密码输入框遮罩样本），适配器不解除脱敏；可由 sub-agent 并发实现。
- [x] 8.3 契约测试可替换性验证：四个厂商适配器 + 既有 fake/human 全部通过同一 `internal/cognition/contracttest` 套件（信封不丢字段、返回过 `return_schema`、token 非负、ctx 取消、Close 幂等），套件运行零真实网络零 LLM；套件扩展的向后兼容性以"既有调用点不修改全绿"断言；可由 sub-agent 并发实现。
- [x] 8.4 openclaw 沙箱声明校验验证（R11）：缺 `sandbox: isolated` 时 `Configure` 拒绝装配（适配器层）与"未隔离 CLI 不得任 detached 默认驱动"启动校验（既有 config 层）双层各自独立断言；非 loopback/UDS endpoint 拒绝；`mcp-server-inbound` 不得任默认驱动的新增校验正/反用例（对应 design D4）。
- [x] 8.5 不变量 I-4 计量守护测试：各适配器 usage 归一化正确（dialect 字段映射、缺失零值不估算、非负）；一次经适配器的认知请求后 `AuditEntry.Usage` 与后端实报一致；适配器代码无隐性辅助 LLM 调用点（解码失败路径静态审查 + 无第二次出站断言）。
- [x] 8.6 冻结面与依赖边界静态校验：`internal/cognition` 冻结文件（`port.go`/`envelope.go`/`returns.go`/`schema.go`/`router*.go`/`sanitize.go`/`audit.go`/`session.go`/`errors.go`/`adapter_human.go`/`mcpstub.go`）零 diff；`adapters` 包导出面无 MCP SDK/第三方类型泄漏；`adapters` 不 import `internal/interpreter`/`internal/selfheal`/`internal/transport`/驱动库；裁剪逻辑只存在于 Router（适配器内无第二套按 caps 裁剪实现）；可由 sub-agent 并发实现。
- [x] 8.7 回滚验证：清空 `cognition.adapters` 配置后行为与 M0 逐字节等价（仅 human 注册、无驱动语义）；移除 `internal/cognition/adapters/` 包与 `component.go` 装配接线、还原 contracttest 扩展后 `go build ./...` 与既有测试全绿、`go.mod` 无残留依赖；无持久化副作用（对应 design Migration Plan）。
- [x] 8.8 SC9 驱动侧验收汇总（对应 spec「M5 里程碑验收（SC9 驱动侧）」）：6.3 的参数化换驱动闭环测试 + 8.1 的无驱动底线 + 6.2 gate 后的 attached 闭环（或降级行为记录）汇总为验收报告，连同手动验收清单交付 M5 里程碑评审。
