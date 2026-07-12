# Proposal: skill-package-schema

## Why

技能包是 Agent-RPA 的核心可复用产物与实现契约（蓝图 07）：Agent 探索一次后结晶出的技能，必须能被 0 Token 确定性回放、可自愈、可被任意 Agent 当 Skill 发现。路线图（M0）把技能包 schema 列为三份地基契约之一——`explore-record-crystallize`（结晶产出技能包）、`replay-interpreter-zero-token`（解释执行技能包）、后续 `locator-repository` / `batch-parameter-template` 全部依赖它。契约不先冻结，M1 垂直切片无法开工，且后续任何字段漂移都会造成跨组件返工。

同时，两条架构不变量必须在 schema 层面被机器强制，而非靠约定：**I-2**（技能包只存"做什么"，不含轨迹/时序——固定时序本身就是机器人签名）、**I-5**（机密只以 `%vault:...%` 占位出现，明文绝不落包）。这要求一个可校验的 JSON Schema + 校验器，而不仅是文档。

## What Changes

- **新增技能包 JSON Schema 定义**（`pkg/skillpkg/`）：覆盖蓝图 07 全部分层——
  - `manifest`：skill_ref / version（semver）/ site / name / description / when_to_use / status（draft|trialing|published|deprecated）/ trust_score / default_tier / default_identity_policy。
  - `io`：`inputs`（名称/type/required/default/desc）、`secrets`（仅 `%vault:...%` 占位引用）、`output_schema`。
  - `action_graph`：entry + nodes；节点类型 `navigate/click/type/select/scroll/wait/extract/assert/loop/branch/http/human`；控制流 `loop`（over/as/body_entry/collect_into/limit）与 `branch`（cond/then/else）。
  - `locators`：多模态定位器束（kind ∈ ax/css/xpath/attr/visual/text + value + rank + 可选 scope），交互节点 ≥2 个定位器。
  - `assertions`：kind + expr + `on_fail`（heal|skip|fail，默认 heal）。
  - `variables`：`${inputs.*}` / `${<loop-var>.*}` / `${steps.<id>.out.*}` 绑定语法与 `%vault:...%` 机密引用语法。
  - `provenance`：explored_by / page_fingerprint / heal_history。
- **新增技能包校验器（validator）**：结构校验（JSON Schema）+ 语义校验（图连通性、变量引用可解析、定位器数量、断言必备），并把 I-2/I-5 落为**否定式校验规则**：拒绝含时序/轨迹类字段的包、拒绝 `io.secrets` 之外出现疑似明文机密。
- **新增 skill-registry 存储模型基础**（schema 与接口定义，含最小实现）：SKILL / SKILL_VERSION（含 status、diff_from_prev）实体，版本 semver 规则（major=不兼容重构、minor=向后兼容新增、patch=自愈回写），节点级结构化 diff（add/remove/modify + 定位器/断言变化），trust_score 存取，SiteMemory（domain → best_tier/best_identity）关联，影子回放门禁的状态迁移规则（draft→trialing→published）。
- 不含：结晶器、回放解释器、自愈逻辑本身（分别属 M1/M2 changes）；本变更只交付契约 + 校验 + 存储模型基础。

## Capabilities

### New Capabilities

- `skill-package`: 技能包格式契约——分层结构（manifest/io/action_graph/provenance）、动作节点原语、多模态定位器、断言、变量与数据流、JSON Schema 定义与校验器；机器强制 I-2/I-5。
- `skill-registry`: 技能注册表存储模型基础——技能与版本实体、semver 与结构化 diff、trust_score、状态机（draft→trialing→published→deprecated）与影子回放发布门禁、SiteMemory 关联。

### Modified Capabilities

（无——`openspec/specs/` 当前为空，本变更全部为新增能力。）

## Architecture Impact

- **复用/对齐**：与 M0 并行的 `browsernode-contract`、`cognition-port-contract` 无直接依赖，但 `action_graph` 节点原语需与 `BrowserNode` 的拟人交互原语（humanClick/humanType 等，蓝图 04 §4）语义对齐，避免回放期出现无法映射的动作类型。
- **数据模型**：落地蓝图 05 §5 ER 模型中 SKILL / SKILL_VERSION / ACTION_NODE / LOCATOR / ASSERTION / VARIABLE / SITE_MEMORY 子集；RUN / HEAL_EVENT / IDENTITY 留给 M1/M4 changes，但外键位置需预留。
- **存储选型**：本地优先 SQLite + 文件系统，服务化换 Postgres 时 schema 不变（蓝图 05 §8）——本变更需保证 schema 不依赖 SQLite 特有能力。
- **代码位置**：技能包 schema 与类型放 `pkg/skillpkg/`（可复用公共库，供 crystallizer/interpreter/registry 共同 import）；注册表存储放 `internal/registry/`。
- **测试模式**：纯逻辑单测（AGENTS.md 测试策略：schema 校验、变量绑定解析必须有单测）+ 不变量守护测试（I-2/I-5 否定用例）。

## Impact

- 新增代码：`pkg/skillpkg/`（schema JSON、Go 类型、validator）、`internal/registry/`（存储模型、迁移、diff/trust_score/SiteMemory 接口与 SQLite 实现）。
- 新增依赖：JSON Schema 校验库（Go）、SQLite 驱动——在 design.md 论证选型。
- 下游解锁：`explore-record-crystallize`、`replay-interpreter-zero-token`（M1），`locator-repository`（M2），`batch-parameter-template`（M4）。
- 无破坏性变更（全新能力）。
