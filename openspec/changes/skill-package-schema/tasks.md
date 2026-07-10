# Tasks: skill-package-schema

## 1. 契约与骨架

- [ ] 1.1 建立 `pkg/skillpkg/` 包骨架：Go module 内包结构、`go.mod` 依赖（JSON Schema 校验库 `santhosh-tekuri/jsonschema`、纯 Go SQLite 驱动 `modernc.org/sqlite`）；完成标准：`go build ./...` 通过。
- [ ] 1.2 编写技能包 JSON Schema 文件（draft 2020-12，`pkg/skillpkg/schema/skill-package.schema.json`）：覆盖 manifest（skill_ref/version/status 枚举/trust_score/default_tier/default_identity_policy）、io（inputs 类型枚举/required-default 互斥/secrets 占位格式/output_schema）、action_graph（12 种节点 type 枚举、loop/branch 控制流字段、target_locators、assertions、behavior_hint 语义档位枚举）、locator（kind 枚举/value/rank [0,1]/scope）、assertion（kind 枚举/expr/on_fail 枚举默认 heal）、provenance（explored_by/page_fingerprint/heal_history）；所有对象 `additionalProperties: false`（设计 D2）。完成标准：蓝图 07 §2 示例包通过 schema 校验。
- [ ] 1.3 定义 Go 类型（`pkg/skillpkg/types.go`）：SkillPackage 及各分层结构体，与 JSON Schema 双源一致（设计 D1）；完成标准：示例包可无损反序列化/序列化往返。

## 2. 校验器（validator）

- [ ] 2.1 实现结构校验层：加载嵌入的 JSON Schema 校验输入文档，错误转为统一报告格式（JSON Pointer 路径 + 类别 `structural` + 消息），聚合不首错即停。
- [ ] 2.2 实现语义校验——动作图：`entry` 存在、`next/body_entry/then/else` 引用可解析、全节点从 entry 可达、交互节点（click/type/select/scroll）`target_locators` ≥2 个且 kind 互异、非控制流动作节点至少 1 条断言、loop 必含 over/as/body_entry。
- [ ] 2.3 实现语义校验——变量绑定：解析 `${inputs.*}` / `${<loop-var>.*}` / `${steps.<id>.out.*}` 语法；验证 inputs 引用已声明、loop 变量在循环体作用域内、steps 引用节点存在、`%vault:...%` 引用已在 `io.secrets` 声明。
- [ ] 2.4 实现 I-2 守护（invariant-i2）：任意层级扫描时序/轨迹字段名黑名单（`trajectory`、`mouse_path`、`delay_ms`、`keystroke_intervals`、`timing`、`recorded_frames` 等，覆盖开放结构如 output_schema 内部）；`behavior_hint` 拒绝数值时序参数。完成标准：**含任何时序/轨迹字段的技能包被拒绝**，错误类别为 `invariant-i2`。
- [ ] 2.5 实现 I-5 守护（invariant-i5）：`%vault:<path>%` 格式白名单校验 + 全文疑似明文机密启发式（凭据字段名+高熵值、常见 token/Bearer 特征）。完成标准：**机密只能以 `%vault:...%` 占位符出现，明文凭据样例被拒绝**，错误类别为 `invariant-i5`。
- [ ] 2.6 建立 golden 用例库（`pkg/skillpkg/testdata/`）：≥1 个完整合法包（含 loop/branch/extract/步间数据流）+ 每类违规各 ≥1 个用例（缺分层、未知顶层字段、非法枚举、悬空引用、不可达节点、单定位器、缺断言、未声明变量、I-2 各字段、I-5 明文/未声明 vault 引用、误报边界样例）；作为下游 change 的契约测试资产。
- [ ] 2.7 校验器单测：golden 用例全覆盖，验证聚合报告的路径/类别/多错误行为；完成标准：`go test ./pkg/skillpkg/...` 通过且 spec 场景逐条有对应用例。

## 3. diff 与 semver（pkg/skillpkg）

- [ ] 3.1 实现节点级结构化 diff 纯函数：两包对比产出 add/remove/modify 节点列表 + modify 内定位器变化（增删/rank）与断言变化列表；首版 diff 为空。
- [ ] 3.2 实现 semver 递增规则判定（设计 D4）：major 触发（必填输入变化/output_schema 结构变化）机器判定；仅定位器/断言/rank 变化 → 允许 patch（且要求 heal_history 新条目）；节点增删或 args 变化 → 至少 minor；新版本号必须严格大于当前最大版本。
- [ ] 3.3 diff/semver 单测：覆盖定位器重排 patch、节点增删 minor、output_schema 变化强制 major、版本回退拒绝等 spec 场景。

## 4. skill-registry 存储模型

- [ ] 4.1 定义 `internal/registry/` 的 `Registry` Go 接口：注册版本（含校验+diff 计算）、按 skill_ref+version 查询、diff 查询、状态迁移（含影子回放凭据参数）、trust_score 读写、SiteMemory 读写与按技能 site 关联查询。
- [ ] 4.2 编写 v1 迁移脚本：SKILL（skill_ref PK/site/trust_score）、SKILL_VERSION（version/status/diff_from_prev/整包 JSON 文档，skill_ref+version 唯一）、SITE_MEMORY（domain PK/best_tier/best_identity）；只用可移植标准 SQL（无 SQLite 专有特性），迁移带版本号且可重复执行。
- [ ] 4.3 实现 SQLite 存储：写路径事务化（版本写入+diff 同事务）、入库前强制调用 `pkg/skillpkg` 校验器（唯一写入口）、版本冲突/越界 trust_score 显式错误。
- [ ] 4.4 实现版本状态机：`draft→trialing→published→deprecated` 合法迁移表；`trialing→published` 必须携带影子回放通过凭据（run 引用+结果摘要，设计 D5），失败凭据/跳级迁移拒绝；`trialing→draft` 回退允许；deprecated 保留可查、禁止物理删除。
- [ ] 4.5 registry 单测（内存 SQLite）：覆盖两份 spec 的全部注册表场景——合法入库/校验失败拒收/重复版本、semver 拒绝路径、diff 持久化与查询、trust_score 读写与越界、状态机全部合法与非法迁移、SiteMemory 写查与关联、迁移幂等。

## 5. Parallelization Plan

- [ ] 5.1 **Wave 1（主 agent 顺序完成，冻结共享契约）**：任务 1.1–1.3 与 4.1（包骨架、JSON Schema、Go 类型、Registry 接口签名）。这些是全部并发工作的共享契约与同文件边界，必须先由主 agent 定稿，之后不再被 sub-agent 修改。
- [ ] 5.2 **Wave 2（3 个 sub-agent 并发）**，context inputs 均为 proposal.md、design.md、两份 spec 与 Wave 1 产物：
  - sub-agent A「validator」：任务 2.1–2.5；编辑范围限 `pkg/skillpkg/`（validator 相关文件）；产出校验器实现。
  - sub-agent B「diff/semver」：任务 3.1–3.2；编辑范围限 `pkg/skillpkg/`（diff/semver 独立文件，不触碰 validator 文件）；产出纯函数实现。
  - sub-agent C「golden 用例 + registry 存储」：任务 2.6、4.2–4.4；编辑范围限 `pkg/skillpkg/testdata/` 与 `internal/registry/`；产出用例库、迁移脚本与 SQLite 实现（依赖 4.1 接口签名，不改接口）。
  - 冲突边界：A/B/C 无同文件交集；任何需要改动共享类型（types.go）或 Registry 接口的发现，必须上报主 agent 决策，sub-agent 不得自行修改。
- [ ] 5.3 **Wave 3（sub-agent 并发写测试，主 agent 汇总）**：任务 2.7、3.3、4.5 可按同边界分派给对应 sub-agent；主 agent 负责合并、跑全量 `go test ./...`、解决交叉失败，并核对每条 spec 场景都有对应测试。
- [ ] 5.4 主 agent 最终集成：统一错误报告风格、审查 sub-agent 产出与 design Decisions（D1–D5）一致性、完成第 6 节全部验证任务。

## 6. Architecture Verification

- [ ] 6.1 **不变量守护测试（I-2）**：自动化断言"技能包不含时序字段"——golden 违规用例（mouse_path/delay_ms/keystroke_intervals/timing 等，含藏于嵌套结构的变体）全部被拒且类别为 `invariant-i2`；同时验证封闭 schema（任意未知字段被拒）作为主防线。可由 sub-agent A 随 2.7 并发执行。
- [ ] 6.2 **不变量守护测试（I-5）**：自动化断言"机密只出现占位符"——明文凭据/token 特征用例被拒且类别为 `invariant-i5`；`%vault:...%` 合法引用通过；误报边界样例（普通高熵商品文本）不被误拒。可由 sub-agent A 随 2.7 并发执行。
- [ ] 6.3 **发布门禁验证**：集成测试走通 `draft→trialing→published` 全链路——无凭据发布被拒、失败凭据被拒、通过凭据成功、deprecated 后仍可查询与 diff（守 SC2 影子回放门禁语义）。可由 sub-agent C 随 4.5 并发执行。
- [ ] 6.4 **存储可移植性检查**：静态检查迁移脚本与查询只用可移植 SQL；调用方（测试代码）只经 `Registry` 接口访问、不 import SQLite 驱动包（`grep` 断言纳入 CI 脚本）。主 agent 执行。
- [ ] 6.5 **契约对齐评审**：人工比对 `action_graph` 节点 type 枚举与 `browsernode-contract` change 的拟人原语可映射性（蓝图 04 §4），差异记录到本 change 或对方 change 的 follow-up；并将 golden 合法包作为契约样例知会 M1 `explore-record-crystallize` / `replay-interpreter-zero-token` 依赖方。主 agent 顺序执行（跨 change 决策）。
- [ ] 6.6 **蓝图验收检查表核对**（蓝图 07 末尾）：分层齐备且机密只在 io 占位（I-5）、动作图无时序轨迹（I-2）、每交互节点 ≥2 定位器带 rank、断言默认 on_fail=heal、变量/步间数据流/输出 schema/loop/branch 齐备、版本/diff/heal_history 支持回写与回滚、Trialing 影子回放为发布门禁——逐项对照实现与测试打勾。主 agent 最终执行。
- [ ] 6.7 全量回归：`go build ./... && go vet ./... && go test ./...` 通过；确认无对 `internal/registry` 之外组件的意外依赖（回滚边界＝删除两个新目录即可，验证 design Migration Plan）。主 agent 最终执行。
