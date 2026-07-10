# cognition-port-contract · Tasks

## 1. 契约定义（proto + Go 接口）

- [ ] 1.1 编写 `api/proto/cognition.proto`：`CognitionEnvelope`（`request_type`/`run_id`/`skill_ref`/`step`/`multimodal_ctx`/`constraints{budget_tokens, allow_write_actions}`/`return_schema`）、六种返回类型（`SubTasks`/`ActionDecision`/`LocatorBundle`/`ActionGraphPatch`/`VerdictWithReason`/`NamingAndAssertions`）、`AgentCaps{vision, tool_use, long_context, structured_output}`、七操作 service 定义；`multimodal_ctx` 各通道为可选字段并用 artifact 引用。完成标准：`protoc` 编译通过，无厂商私有字段（依赖：与 `browsernode-contract` 共享的 protobuf codegen 约定；若其尚未落地，先在本变更内建立最小 codegen 脚本并标注待合并）。
- [ ] 1.2 在 `internal/cognition` 定义 Go 接口镜像：`Port`（七操作）、`Adapter`（`Configure`/`Probe`/`Invoke`/`Capabilities`/`Close`）、`Router` 接口、`AdapterRegistry` 接口、审计条目类型（模型/token/耗时/`request_type`/`run_id`/schema 校验结果/技能变更引用）与记录钩子接口。完成标准：`go build ./...` 通过，接口面与 1.1 的 proto 一一对应。
- [ ] 1.3 定义 `CallerSession` 类型与 inbound MCP server 骨架桩（组件占位、注册点、在场状态查询），MUST NOT 含任何 MCP 工具实现。完成标准：桩组件可经 `bootstrap-praxisd-skeleton` 的 Component 机制注册，`praxisd` 启动正常。
- [ ] 1.4 定义 `return_schema` 校验器：按声明类型校验适配器归一化返回，失败返回结构化错误（不做自由文本兜底）。完成标准：六种类型的合法/非法样例单测通过。

## 2. 路由模型与降级

- [ ] 2.1 实现路由器骨架：attached（`attached_prefer_caller=true` 时回发起 Agent，会话结束转 detached）/ detached（healer 类 `relocate|repair_subflow|validate` → `default_healer`；explorer 类 `plan|decide_step|assist_crystallize` → `default_explorer`）/ 无驱动（→ human fallback）三分支；重试与降级策略单点收敛在路由器。完成标准：路由决策纯逻辑单测覆盖三分支与会话结束转换。
- [ ] 2.2 实现能力协商裁剪：选定适配器后按 `AgentCaps` 裁剪信封（如 `vision=false` 移除 `screenshot`、保留 `ax_tree`/`ocr`）；`structured_output=false` 时允许路由器拒选并降级。完成标准：裁剪逻辑单测覆盖各能力位组合。
- [ ] 2.3 实现 Human Escalation 内置适配器：实现完整 `Adapter` 接口，生成含 `run_id`/`request_type`/失败上下文引用的升级事件，返回 needs-human；零 LLM 调用、零网络。完成标准：契约测试通过 + 审计 token 恒为 0。
- [ ] 2.4 实现信封护栏：`allow_write_actions` 默认 `false`；对返回中的写动作建议在 `false` 时拦截并标记 NeedsHuman（事件类型占位，完整审批流属 M4）。完成标准：越权写动作拦截单测通过。
- [ ] 2.5 实现上下文脱敏层（Port 层集中）：`%vault:...%` 占位不解析、凭据输入框 value 遮罩、机密值不入 `ax_tree`/`dom_excerpt`/`ocr` 文本通道。完成标准：脱敏规则单测（含占位符透传与遮罩用例）通过。

## 3. 配置模型

- [ ] 3.1 落实 `praxis.config` `cognition` 段 schema：`attached_prefer_caller`、`default_healer{adapter, model(缺省 fable-5), budget_tokens_per_step}`、`default_explorer{adapter, model(缺省 fable-5), budget_tokens_per_run}`、`adapters{name: {type: mcp-server-inbound|mcp-client|openai-compatible|cli, ..., sandbox}}`、`fallback(缺省 human)`；整段可省略（等效无驱动）。完成标准：schema 解析与缺省值单测通过（依赖 `bootstrap-praxisd-skeleton` 的 config 框架；未落地时以本模块局部解析实现并标注待接入）。
- [ ] 3.2 实现启动校验：悬空 adapter 引用报错、非法 `type` 报错、机密字段非 `%vault:...%` 形式拒载、`type: cli` 未声明 `sandbox: isolated` 时禁止担任 detached 默认驱动（openclaw 安全约束）。完成标准：每条校验规则有对应失败用例单测。
- [ ] 3.3 确认配置日志/`statusz` 输出只见 `%vault:...%` 占位符（I-5）。完成标准：日志脱敏单测通过。

## 4. 契约测试与不变量守护

- [ ] 4.1 实现 fake adapter（纯标准库、零网络）并建立适配器契约测试套件：信封字段不丢失（含 `constraints.budget_tokens` 透传）、返回归一化符合 `return_schema`、token 用量上报存在且非负、`ctx` 取消及时响应、`Close()` 无资源泄漏。完成标准：fake 与 Human Escalation 两个适配器全部通过，且套件对"丢字段/坏返回"的反例用例判失败。
- [ ] 4.2 I-6 守护测试：`cognition` 配置为空 + 无任何 LLM 密钥时，(a) `praxisd` 正常启动，(b) 模拟的确定性回放桩路径 `token_cost` 断言为 0，(c) 触发 L2/L3 认知需求时路由到 human fallback 并留审计记录，进程不崩溃、无外部调用。完成标准：三个断言进入 `go test ./...` 常规运行。
- [ ] 4.3 I-4 守护测试：任一经 Port 的认知调用产生完整审计条目（适配器标识、模型、token、耗时、`run_id`、schema 校验结果）；底座自身组件无 LLM 调用路径（静态检查 `internal/` 无 LLM SDK import + 依赖清单断言）。完成标准：审计断言与依赖断言测试通过。
- [ ] 4.4 端到端桩路径演练（设计风险项验证）：用 fake adapter 走通 (a) detached `relocate`（L2 自愈桩时序：信封→裁剪→Invoke→schema 校验→审计）与 (b) detached `plan`（explorer 分流），确认七操作签名与信封形状无缺口。完成标准：两条桩路径集成测试通过。

## 5. Parallelization Plan

- [ ] 5.1 **Wave 1（主 agent 顺序，不可并发）**：任务 1.1/1.2 是共享契约面，由主 agent 先行完成并冻结；期间同步核对并行 M0 变更（`bootstrap-praxisd-skeleton` 的 Component/config 约定、`browsernode-contract` 的 protobuf codegen 约定）三个窄面依赖，冲突时主 agent 裁决。
- [ ] 5.2 **Wave 2（契约冻结后，3 个 sub-agent 并发）**：sub-agent A 承接 2.1/2.2/2.4（路由与护栏，读写范围 `internal/cognition/router*`）；sub-agent B 承接 2.3/2.5 + 1.3/1.4（兜底适配器、脱敏、桩与校验器，读写范围 `internal/cognition/{adapter,sanitize,mcpstub,schema}*`）；sub-agent C 承接第 3 组（配置模型，读写范围 `internal/cognition/config*` 与配置样例）。共享上下文输入：`proposal.md`、`design.md`、两份 spec、已冻结的 1.1/1.2 产物；各自产出代码 + 单测；边界约束：不得修改 1.1/1.2 冻结的接口文件，需要改动时报回主 agent。
- [ ] 5.3 **Wave 3（汇总与验证）**：主 agent 合并三个 sub-agent 产物、解决装配冲突后，将第 4 组（契约测试与不变量守护）委派给独立 sub-agent D 执行（只读实现代码、可写 `*_test.go`）；4.4 端到端桩路径由主 agent最终跑通并确认签名无缺口。

## 6. Architecture Verification

- [ ] 6.1 契约封闭性检查：审查 `cognition.proto` 与 `internal/cognition` 导出面，确认无厂商私有字段/类型、无 LLM SDK 依赖（`go list -deps` 断言），并出具与蓝图 10 §4 信封字段的逐项对照。可由 sub-agent 并发执行。
- [ ] 6.2 可替换性验证：契约测试套件对 fake 与 Human Escalation 适配器全绿，证明接口不泄漏实现细节，可作为 M5 厂商适配器准入门槛归档进 CI（`go test ./...`）。
- [ ] 6.3 回滚验证：确认删除 `api/proto/cognition.proto` + `internal/cognition/` + 配置校验后 `praxisd` 其余部分仍可编译启动（脚本化演练一次），佐证 design 的回滚方案。可由 sub-agent 并发执行。
- [ ] 6.4 边界不侵入检查：确认本变更未实现任何 MCP 工具、任何厂商适配器、任何 multimodal 采集逻辑（目录与导出面 review），防止提前吞掉 M2/M5 范围。主 agent 执行并签字。
