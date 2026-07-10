## 1. 脚手架与接口边界（主 agent 顺序，作为并发前置）

- [ ] 1.1 建 `internal/interpreter/` 包骨架与 `RunContext`（绑定变量、迭代变量、步输出、抽取累积、token_cost、断言结果、机密内存），回放结束清零机密；上下文输入：design.md「Boundaries and Ownership」；完成标准：`go build ./internal/interpreter/...` 通过。
- [ ] 1.2 定义 `BehaviorSynthesizer` 接口（收动作意图 + `behavior_hint`，执行经 `BrowserNode` 的拟人动作并每次重采样时序）与满足 I-2 的最小占位实现；上下文输入：spec「回放期时序重采样」、design D2；完成标准：接口 + 占位可编译，占位不消费任何逐帧轨迹字段。
- [ ] 1.3 定义 `SelfHealHook` 接口与失败上下文契约（失败步意图、定位器束、可用多模态上下文 → 返回修复定位器/判据）；未注册时的 `fail` 退化在解释器中兜底；上下文输入：spec「自愈挂载点接口」、design D3；完成标准：接口可编译，无 L1/L2/L3 实现。
- [ ] 1.4 确认回放器构造函数**不接受**任何 LLM/Cognition 依赖（编译期隔离 I-4）；上下文输入：design D1/D5；完成标准：`internal/interpreter` 不 import cognition 包（后续 3.3 静态校验）。

## 2. 变量绑定与 Vault（依赖 1.1）

- [ ] 2.1 实现输入 schema 校验（必填缺失/类型不匹配拒绝启动、可选取 default）；对应 spec「技能包加载与输入校验」；完成标准：三个 scenario 单测通过。
- [ ] 2.2 实现入口变量绑定：`${inputs.*}` / `${<loop-var>.*}` / `${steps.<id>.out.*}` 解析，无法解析的引用报错而非置空；对应 spec「入口变量绑定与 Vault 解引用」；完成标准：绑定解析单测通过。
- [ ] 2.3 实现 `%vault:...%` 解引用仅入运行内存 + 机密脱敏包装类型；完成标准：I-5 否定用例——日志/报告/产出中不出现明文机密（3.4 守护）。

## 3. 解释执行引擎（依赖 1.x、2.x）

- [ ] 3.1 实现 `action_graph` 从 `entry` 遍历与顺序原语 `navigate/click/type/select/scroll/wait/assert`（交互原语经 `BehaviorSynthesizer`），未知节点类型报错；对应 spec「action_graph 遍历与节点原语执行」；完成标准：顺序遍历 + 未知类型报错 + 交互经合成 三个 scenario 单测通过。
- [ ] 3.2 实现定位器有序束按 rank 尝试、命中即用、全 miss 触发失败流程；对应 spec「定位器有序束尝试」；完成标准：高 rank 命中 / 回退低 rank / 全 miss 触发 三个 scenario 单测通过。
- [ ] 3.3 实现 `extract` 字段级抽取（locator/type/regex/attr/scope）与 `output_schema` 汇总；对应 spec「抽取与输出汇总」；完成标准：抽取类型转换 + 顶层汇总 scenario 单测通过。
- [ ] 3.4 实现控制流 `loop`（over/as/body_entry/collect_into/limit 顺序迭代）、`branch`（cond→then/else）、`http`（仅走浏览器自身请求已验证端点）；确定性求值不引入时间/随机；对应 spec「控制流 loop 与 branch」；完成标准：loop 收集 / limit 截断 / branch 分支 三个 scenario 单测通过。
- [ ] 3.5 实现断言校验与 `on_fail` 分流（fail 中止 / skip 跳过 / heal 移交 hook，未注册退化 fail）；对应 spec「断言校验与失败分流」+「自愈挂载点接口」；完成标准：通过/fail/skip/heal 未注册退化 scenario 单测通过。

## 4. token 计量与影子回放门禁（依赖 3.x）

- [ ] 4.1 实现 `token_cost` 运行时计量与回放完成后 `token_cost == 0` 断言机制；对应 spec「token_cost 计量与零断言」；完成标准：纯确定性回放 token_cost=0 单测通过。
- [ ] 4.2 建 `internal/interpreter/shadow/`，实现影子回放门禁：用探索期输入（provenance/结晶产物）做确定性回放，全断言通过才经 skill-registry 状态机迁移 `draft→published`，失败保持不发布；对应 spec shadow-replay「影子回放作为发布门禁」+「使用探索期输入且确定性」；完成标准：全过发布 / 任一失败阻止 / 未经门禁不得 published 三个 scenario 单测通过。
- [ ] 4.3 实现影子回放 `token_cost==0` 断言与结构化失败报告（失败节点/断言/尝试定位器/下一步建议，指向回退结晶）；对应 spec shadow-replay「token_cost 断言为 0」+「失败报告」；完成标准：门禁 token_cost=0 + 失败报告 scenario 单测通过。

## 5. Parallelization Plan

- [ ] 5.1 主 agent 顺序完成第 1 节（接口边界与 RunContext），因其为共享契约与同包基础，是所有并发切片的前置 gate；不并发。
- [ ] 5.2 gate 通过后并发派发三个独立实现切片：sub-agent A = 第 2 节（变量绑定/Vault）、sub-agent B = 第 3.1–3.2（遍历+定位器）、sub-agent C = 第 3.3–3.4（extract+控制流）；共享上下文文件：proposal.md、design.md、specs/replay-interpreter/spec.md；允许编辑范围各自限定到对应文件，禁止改第 1 节接口；预期产出：实现 + 对应 scenario 单测；主 agent 汇总方式：合并后统一编译 + 跑全量单测解决冲突。
- [ ] 5.3 第 3.5（断言/heal 分流）、第 4 节（token/影子回放）依赖前述切片，由主 agent 顺序整合，不并发（涉及跨切片状态与状态机调用）。
- [ ] 5.4 测试矩阵设计（不变量守护用例枚举：token_cost=0、重采样非复刻、I-5 脱敏）可由 sub-agent 先行起草，主 agent 审核纳入 3.x/4.x。

## 6. Architecture Verification

- [ ] 6.1 不变量 I-4 静态校验：加 lint/static check 断言 `internal/interpreter/**` 不 import cognition/LLM 包（对应 design D5 编译期隔离）；可由 sub-agent 并发实现。
- [ ] 6.2 不变量 I-4 运行时守护测试：回放/影子回放 `token_cost == 0` 断言用例（对应 spec 两处 token 要求）。
- [ ] 6.3 不变量 I-2 守护测试：同技能同输入两次回放时序不逐帧相同（重采样非复刻），且拒绝消费固定轨迹字段（对应 spec「回放期时序重采样」）。
- [ ] 6.4 不变量 I-5 守护测试：机密解引用后日志/报告/产出中不含明文（对应 spec「入口变量绑定与 Vault 解引用」）。
- [ ] 6.5 契约测试：解释器仅接受 `skill-package` 契约定义的节点类型/断言 kind/变量语法，未知类型报错；用 fake `BrowserNode` 保证守 I-1 不依赖具体驱动库。
- [ ] 6.6 e2e 验证（对齐蓝图 SC1/SC2）：探索→结晶→影子回放（0 Token）串起 `explore-record-crystallize` 产出的 `draft`，经本变更门禁迁移到 `published`，断言全过且 token_cost=0；作为 M1 垂直切片里程碑验收，主 agent 顺序执行。
- [ ] 6.7 回滚验证：确认移除 `internal/interpreter/` 与 `internal/interpreter/shadow/` 无持久化副作用、不影响 skill-registry 已存技能数据（对应 design Migration Plan）。
