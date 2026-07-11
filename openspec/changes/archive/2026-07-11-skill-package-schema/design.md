# Design: skill-package-schema

## Context

技能包 schema 是 M0 三份地基契约之一（roadmap），是 crystallizer（写包）、replay interpreter（读包）、registry（存包/版本化）、batch（按 schema 生成参数模板）之间唯一的数据契约。仓库当前为空骨架：`openspec/specs/` 无现状 spec，`pkg/`、`internal/` 尚无实现代码，M0 其余三个 change（bootstrap/browsernode/cognition-port）与本变更并行，互不依赖。

硬约束：

- **I-2**：技能包只存"做什么"（语义动作+定位器+断言+变量），不含任何时序/轨迹——固定时序是机器人签名，且违反"回放时按身份画像重采样"的设计原则。
- **I-5**：机密只以 `%vault:...%` 占位进入技能包/日志，明文仅在运行时注入驱动内存。
- 蓝图 05 §8：存储 schema 必须在"本地 SQLite → 服务化 Postgres"之间保持不变。
- AGENTS.md：schema 校验、变量绑定等纯逻辑必须有单测；不变量转为可验证任务。

## Goals / Non-Goals

**Goals:**

- 冻结技能包 JSON Schema（蓝图 07 全字段面）与 Go 类型，作为跨组件契约。
- 交付校验器：结构校验 + 语义校验（图连通、变量可解析、定位器/断言约束）+ I-2/I-5 不变量守护。
- 交付 skill-registry 存储模型基础：SKILL / SKILL_VERSION / SITE_MEMORY 表、semver 递增规则、节点级结构化 diff、trust_score 存取、状态机与影子回放发布门禁、迁移脚本。

**Non-Goals:**

- 不实现结晶器/回放解释器/自愈（M1/M2 changes）；本变更只保证它们将来读写的契约与存储就绪。
- 不实现 trust_score 计算策略、SiteMemory 档位探测更新策略（仅数据模型与存取接口）。
- 不实现影子回放执行本身（M1 `replay-interpreter-zero-token`）；registry 只强制"发布必须携带影子回放通过凭据"这一门禁。
- 不做 RUN / HEAL_EVENT / IDENTITY 实体（M1/M4），仅在表设计上不阻碍其外键接入。
- 不提供 gRPC/MCP 对外接口（M5）；本阶段为进程内 Go API。

## Architecture Assessment

### Existing Design Reuse

- `openspec/specs/` 为空、无现有实现代码，无可直接复用的模块；本变更本身就是"被复用"的地基。
- 复用蓝图既有设计而非另行发明：schema 字段面完全取自蓝图 07 的 JSON 示例与各节规范；存储 ER 取自蓝图 05 §5；版本/diff/trust 语义取自蓝图 02 §7。不引入蓝图未涵盖的字段或实体。
- 与并行 change 的对齐点：`action_graph` 节点 type 枚举需与 `browsernode-contract` 的拟人原语可映射（navigate/click/type/select/scroll 等）。两者独立提案，最终在 M1 实现期做契约测试对齐；本变更在 tasks 中加入一次人工比对任务。

### Boundaries and Ownership

- `pkg/skillpkg/`（可复用公共库，AGENTS.md 目录约定）：拥有技能包 JSON Schema 文件、Go 类型、validator、diff 计算、semver 规则。**无状态、无 IO**，可被 crystallizer/interpreter/registry 及外部工具 import。
- `internal/registry/`：拥有存储接口 `Registry`（注册版本、查版本/diff、状态迁移、trust_score、SiteMemory）与 SQLite 实现、迁移脚本。**拥有数据与状态**；入库前调用 `pkg/skillpkg` 校验器（唯一入口，杜绝绕过校验的写路径）。
- 失败/并发职责：registry 写路径在单守护进程内以事务保证原子性（版本写入 + diff 计算同事务）；版本冲突/非法状态迁移以显式错误返回，由调用方决定重试。校验器纯函数无资源释放问题。
- diff 计算放 `pkg/skillpkg` 而非 registry：diff 是"两个技能包文档的纯函数"，未来 `diff_skill` MCP 工具与人类 CLI 都要用，不应绑死在存储层。

### Options and Rationale

**Schema 表达方式**：JSON Schema（draft 2020-12）作为规范载体 + Go 代码做语义校验。备选：(a) 纯 Go 结构体 + 手写校验——无语言中立契约，Python 驱动/外部 Agent 无法独立校验；(b) Protobuf——契约强，但表达 `output_schema` 这类开放结构与条件约束（"交互节点必须 ≥2 定位器"）笨拙，且技能包本质是文档不是 RPC 消息。JSON Schema 覆盖结构层，图连通性/变量解析/不变量守护等 JSON Schema 表达不了的规则放 Go 语义校验层——两层职责清晰。

**存储**：SQLite 起步（蓝图 05 §8 明示），经 `Registry` Go 接口抽象。schema 只用标准 SQL 类型 + TEXT 存 JSON 文档（SKILL_VERSION 整包、diff_from_prev），不用 SQLite 专有特性，保证迁到 Postgres 时 DDL 近乎不变。备选：(a) 纯文件系统存 JSON——版本查询/diff 关联/并发事务都要自造，得不偿失；(b) 直接上 Postgres——本地优先原则下引入外部服务依赖，违背单二进制 `praxisd` 形态。

**归一化程度**：ER 图中 ACTION_NODE / LOCATOR / ASSERTION / VARIABLE 不单独建表，随版本整包存 JSON；SKILL / SKILL_VERSION / SITE_MEMORY 建关系表。理由：技能包按版本整体读写（回放加载整包），节点级查询需求（如"哪些技能用了某 locator"）属 M2 `locator-repository` 范畴，届时再建索引表也不破坏现有 schema；过早归一化会让每次自愈回写变成多表级联写。

### Quality Attributes

- **安全**：I-5 守护在校验器强制（占位符白名单 + 明文机密启发式黑名单）；registry 拒收违规包，机密无入库路径。
- **可靠性**：版本写入事务化；状态机拒绝非法迁移；deprecated 不物理删除，可审计回滚。
- **可维护性**：schema 文件即文档；错误报告带 JSON Pointer 路径与类别，聚合报告便于结晶器一次修完。
- **可测试性**：validator/diff/semver 全部纯函数；registry 经接口可用内存 SQLite 单测。golden 用例库（合法包 + 各类违规包）作为契约测试资产，供下游 change 复用。
- **可部署性**：无新服务进程；SQLite 文件随 `praxisd` 数据目录。

### Complexity and Exceptions

新增两个外部依赖，均为控制复杂度后的最小选择：

1. **JSON Schema 校验库**（Go，选 `santhosh-tekuri/jsonschema` 一类支持 draft 2020-12 的成熟库）。必要性：自写 JSON Schema 引擎是纯浪费。风险：库废弃——缓解：schema 文件本身语言中立，换库只动一层薄封装。回滚：极端情况下退化为纯 Go 手写结构校验，schema 文件仍作为文档契约保留。
2. **SQLite 驱动**（优先纯 Go 的 `modernc.org/sqlite`，避免 CGO 破坏单二进制交叉编译）。必要性：蓝图明示 SQLite 起步。风险：纯 Go 实现性能低于 CGO 版——本场景（技能注册表，低频写）无影响。回滚：驱动可替换，`database/sql` 之上无绑定。

附带说明：`golang.org/x/text` 因 jsonschema v6 的错误文案 API（`ErrorKind.LocalizedString` 需要 `message.Printer`）成为直接 import；它本就在 jsonschema 的传递闭包内，不是新引入的第三方能力，随换库一并消失。

不新增：ORM（表少、查询简单，`database/sql` + 迁移脚本足够）、独立 schema registry 服务（speculative）。

## Decisions

- **D1 契约载体 = JSON Schema 文件 + Go 类型双源，以 JSON Schema 为规范源**。Go 类型与 schema 的一致性用测试守护（合法样例包必须同时通过 schema 校验与 Go 反序列化）。替代：单一 Go 源生成 schema——生成器本身是新依赖且生成的 schema 可读性差，放弃。
- **D2 I-2 以"否定式黑名单 + 封闭 schema"双重强制**：所有对象 `additionalProperties: false`（未知字段直接拒绝，未来新增时序字段必须显式改 schema 才可能混入），叠加语义层对已知时序/轨迹字段名（`trajectory`、`mouse_path`、`delay_ms`、`keystroke_intervals`、`timing`、`recorded_frames` 等）在任意层级的扫描（防御字段藏进开放结构如 `output_schema`）。`behavior_hint` 只允许语义档位枚举，禁止数值。替代：仅靠 review 约定——不可机器验证，放弃。
- **D3 I-5 以"格式白名单 + 启发式黑名单"强制**：`io.secrets` 元素与包内机密引用必须匹配 `%vault:<path>%`；同时全文扫描疑似明文凭据（常见 token 特征、凭据字段名+高熵值组合），命中即拒。启发式有漏报可能，因此定位为纵深防御的一层——运行期 Vault Broker 与日志脱敏（M4）是后续层。替代：只做白名单——无法拦"明文密码写进 args.text"，放弃。
- **D4 semver 兼容性判定自动化到"可判定子集"**：major 触发条件机器判定（必填输入变化、output_schema 结构变化）；minor/patch 边界（"新增可选能力" vs "自愈微调"）以 diff 类型自动判定（仅定位器/断言/rank 变化 → patch 允许，出现节点增删或 args 变化 → 至少 minor）。替代：完全人工声明版本——契约无强制力，放弃。
- **D5 影子回放门禁在 registry 落为"状态迁移需凭据"而非"registry 触发回放"**：registry 不依赖 interpreter（避免 M0 依赖 M1 的倒挂），只验证迁移请求携带的影子回放结果凭据。M1 的 interpreter 完成后由其调用 registry 完成发布。

## Risks / Trade-offs

- [I-5 启发式误报，把正常文本当机密拒收] -> 错误报告带明确位置与触发规则名，规则可配置阈值；golden 用例覆盖典型误报场景（如商品描述含大写混合串）。
- [I-2 黑名单漏掉未知时序字段名] -> 主防线是 `additionalProperties: false` 封闭 schema，黑名单只兜开放结构；schema evolution 时 review checklist 检查新增字段是否含时序语义。
- [schema 冻结过早，M1 实现期发现字段缺口] -> 技能包自带 `version`，schema 文件同样版本化；M0 冻结的是分层与既有字段语义，minor 级新增字段走后续 change 的 delta spec，不算破坏。
- [JSON 整包存储使节点级检索弱] -> 当前无此查询需求；M2 `locator-repository` 需要时加索引表，不改既有表。
- [diff 语义与 M2 自愈回写的实际形态不完全吻合] -> diff 数据结构按蓝图 07 §7 的节点级 add/remove/modify + 定位器/断言变化定义，是自愈回写的超集；tasks 中加入与 roadmap M2 依赖方的契约样例评审任务。

## Migration Plan

- 全新增量，无存量数据迁移。数据库以带版本号迁移脚本初始化（v1：SKILL / SKILL_VERSION / SITE_MEMORY）。
- 回滚：删除 `pkg/skillpkg/` 与 `internal/registry/` 即可，无其他组件依赖（M0 内无下游）；数据文件删除 SQLite 库文件。
- 服务化演进：换 Postgres 时仅替换 `Registry` 接口的实现与 DSN，DDL 微调（TEXT→JSONB 可选），schema 语义不变（守蓝图 05 §8）。

## Follow-ups（任务 6.5 契约对齐评审结论）

实现期比对 `action_graph` 节点 type 枚举与 `browsernode-contract` 的拟人原语（`api/proto/browsernode.proto`，14 方法）：

- 直接映射：`navigate→Navigate`、`click→HumanClick`、`type→HumanType`（`oneof text|secret_ref` 承接 `%vault:...%`，I-5 对齐）、`scroll→HumanScroll`、`extract→Extract`、`assert→Assert`、`http→Fetch`（走会话浏览器自身请求，JA4 一致）。
- 组合映射（无需驱动原语）：`wait` 由回放解释器轮询 `Snapshot`/`Assert` 实现；`loop`/`branch` 是解释器内部控制流；`human` 是编排层升级路径。
- **差异（follow-up）**：`select` 节点无专用拟人原语。M1 `replay-interpreter-zero-token` 实现期二选一：以 `HumanClick` 组合实现（点开下拉+点选项，原生 `<select>` 需驱动侧展开支持），或在 `browsernode-contract` 增补 `HumanSelect`。决策归 M1 change。
- 契约样例知会：`pkg/skillpkg/testdata/valid/`（含 README 消费约定）是 M1 `explore-record-crystallize` / `replay-interpreter-zero-token` 的契约测试资产，golden 合法包即结晶器产出与解释器输入的基准样例。

## Open Questions

- `visual` 定位器的 `value` 表达（锚点描述/模板引用）细化留给 M2 `multimodal-sensing`/`locator-repository`；本 schema 先按不透明字符串处理。
- `http` 节点的 `request` 字段面（method/url/headers 白名单）在 M1 结晶器落地时按实际采集能力细化，本阶段 schema 预留最小结构。
- 影子回放凭据的防伪强度（是否需要 run 签名）待 M4 `orchestration-governance` 的 Run 模型定型后决定；本阶段凭据为 run 引用 + 结果摘要。
