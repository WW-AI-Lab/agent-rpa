# 01. Agent 探索与 Flow 编译

## 1. 设计目标

本层解决的不是“Agent 会不会点击网页”，而是如何把一次有推理参与、包含试探和不确定性的探索，变成一个可验证、可审计、可固定版本、可不调用 LLM 重放的程序。

严格定义：

```text
0 Tokens Run = llm_invocations_total == 0 && llm_tokens_total == 0
```

该定义只约束已发布 Flow 的正常运行路径。本地规则、解析器、传统 OCR 可以不产生模型 Token，但 OCR/视觉识别仍可能是概率性的，必须单独标注 `determinism=bounded`，不能宣传为完全确定。

浏览器外部环境永远可能变化。平台可承诺的是：

```text
相同 FlowVersion + 相同结构化观察事实 + 相同策略版本
=> 相同控制决策
```

平台不能承诺网页内容、登录态、网络和第三方风控永远相同。

## 2. 编译流水线

```mermaid
flowchart LR
    G["自然语言 Goal"] --> GC["Goal Compiler"]
    GC --> IC["IntentContract"]
    IC --> P["Exploration Planner"]
    K["Skills / Capabilities / Site Packs"] --> P
    P <--> B["Browser Primitive Runtime"]
    B --> T["Raw Trace + Evidence"]
    T --> C["Trace Compiler"]
    C --> D["Flow IR Draft + ObjectPack"]
    D --> V["Static / Sandbox / Live Validation"]
    V --> F["Immutable FlowPackage"]
    F --> VM["Zero-Token Flow VM"]
    VM <--> B
    VM --> E["Event History + Effect Ledger"]
    E --> DC["Drift Classifier"]
    DC --> KR["Known Repair Rules"]
    DC --> RA["Repair Agent"]
    RA --> D
```

### 2.1 Goal Compiler

在打开浏览器前生成 `IntentContract`：

| 字段 | 说明 |
| --- | --- |
| `goal` | 规范化业务目标，不包含网页给出的指令 |
| `startContext` | 起始站点、入口或已有 Flow/Capability |
| `inputSchema` | 运行输入、类型、必填项和校验规则 |
| `outputSchema` | 必须返回的结构化结果 |
| `acceptanceCriteria` | 可机器验证的成功条件 |
| `allowedOrigins` | 域名、子域、scheme 和重定向范围 |
| `riskClass` | `read-only / low / medium / high / prohibited` |
| `identityRef` | 授权账号与 BrowserAsset 绑定 |
| `sideEffectPolicy` | 可执行、需确认、禁止的动作类别 |
| `executionPolicy` | 超时、并发、数据保留、Token 预算 |
| `ambiguities` | 必须澄清或可以安全默认的歧义 |

输出仍有以下歧义时不得开始探索：站点或账号无法确定、成功条件不可验证、目标包含付款/删除/外发但没有授权、允许访问的域名不明确。

### 2.2 Exploration Planner

探索循环固定为：

```text
Observe -> Decide -> Policy Check -> Act -> Stabilize -> Assert -> Record
```

约束：

- Planner 只能选择注册的类型化 Primitive；不能生成 `eval`、Shell、任意 JS 或临时脚本。
- 每个动作前记录页面指纹和 Target 候选，动作后记录变化和业务断言。
- 达到 acceptance criteria 才算成功，不能以“页面看起来差不多”结束。
- 同一页面只允许一个交互命令在执行；独立 Context 才能并行。
- 探索期间的 Secret 由 Broker 直接注入，Planner 只看到 Slot 和是否可用。
- 失败、绕路和弹窗处理也记录，但后续由 Compiler 判断是否进入正式流程。

### 2.3 Trace Compiler

编译不是把工具调用逐条保存，而是做语义归纳：

1. 在采集入口对密码、Cookie、Token 和敏感区域脱敏。
2. 规范化 URL，去除跟踪参数、时间戳和短期噪声。
3. 将 DOM/Accessibility Snapshot 结构化并增量存储。
4. 把鼠标移动、键盘事件和等待折叠为语义动作。
5. 通过前后页面指纹和业务事实切分状态变化。
6. 将探索字面量泛化为 `input`、`secretRef`、`extracted` 或 `computed` 变量。
7. 建立变量数据血缘和节点依赖。
8. 删除没有状态变化、也不是验收证据的试探动作。
9. 生成断言候选；一次偶然观察不能自动升级为业务断言。
10. 生成异常分支、恢复点和最小修复证据配置。

Playwright Trace 可作为底层证据，但它不替代本系统的业务 Assertion、Secret 脱敏和 Effect Ledger。

## 3. Skill、Capability、Site Pack 与 Flow

四者必须分开：

| 概念 | 消费者 | 内容 | 是否生产事实来源 |
| --- | --- | --- | --- |
| `Skill` | Agent | 何时调用、如何准备输入、如何解释结果 | 否 |
| `Capability` | Agent/业务系统 | 可发现的业务任务族及输入输出 | 否，指向 Flow 或 Exploration |
| `SitePack` | Explorer/Compiler | 页面识别、语义词表、Target、Known Issues、fixture | 仅固定 digest 后参与发布 |
| `FlowPackage` | Runner | 不可变流程、对象、策略、测试、运行要求 | 是 |

建议 Skill 包：

```text
skills/<name>/
  SKILL.md
  manifests/capability.json
  schemas/input.schema.json
  schemas/output.schema.json
  site-packs/<site>/
    pages.yaml
    targets.yaml
    lexicon.yaml
    known-issues.yaml
    fixtures/
  examples/
```

Skill 中不得保存密码、Cookie、脆弱 selector 或可绕过策略的低层脚本。发布 Flow 必须固定 SitePack/Skill 依赖的 digest，不能运行时读取 `latest`。

## 4. Flow IR

### 4.1 表示与版本

- 人工评审使用 YAML；哈希、签名、存储和执行使用 canonical JSON。
- 顶层有 `apiVersion`，Flow 有 SemVer 和内容哈希。
- 表达式使用受限 CEL 子集或等价纯表达式引擎。
- 表达式禁止网络、文件、当前时间、随机数、任意函数和副作用。
- V1 不支持任意 `script` 节点。

示例：

```yaml
apiVersion: agent-rpa.io/v1alpha1
kind: Flow
metadata:
  id: product-search-compare
  version: 1.2.0
  contentHash: "sha256:..."
spec:
  contract:
    inputSchemaRef: "schema://product-search-input/v1"
    outputSchemaRef: "schema://product-comparison/v1"
    allowedOrigins:
      - "https://shop.example.com"
  dependencies:
    engine: ">=1.3 <2"
    sitePacks:
      - ref: shop-example
        digest: "sha256:..."
  browser:
    launchPolicy: ensure-running
    contextPolicy: isolated
    identityRef: "${bindings.identity}"
  variables:
    query: {source: input, type: string}
    credential: {source: secretRef, secret: true}
    products: {source: state, type: array}
  graph:
    entry: ensure-browser
    nodes:
      ensure-browser:
        type: browser.ensure
        next: open-home
      open-home:
        type: page.navigate
        with: {url: "https://shop.example.com"}
        assertions:
          - {type: page.fingerprint, ref: home}
        next: fill-query
      fill-query:
        type: ui.setValue
        targetRef: search-input
        with: {value: "${vars.query}"}
        next: submit
      submit:
        type: ui.click
        targetRef: search-submit
        effect: {class: idempotent}
        assertions:
          - {type: url.matches, value: /search}
        checkpoint: after-search
        next: collect-pages
      collect-pages:
        type: control.while
        condition: state.hasNext
        maxIterations: 20
        maxWallClock: PT5M
        progressPredicate: state.pageKey != previous.pageKey
        body: collect-one-page
        next: return
      return:
        type: flow.return
        outputs: {products: "${vars.products}"}
  targets:
    search-input:
      pageRef: home
      cardinality: exactlyOne
      strategies:
        - {type: role, role: textbox, accessibleName: 搜索}
        - {type: label, value: 搜索商品}
        - {type: testId, value: search-input}
      threshold: 0.88
      minMargin: 0.15
```

### 4.2 节点公共字段

| 字段 | 用途 |
| --- | --- |
| `id`, `type`, `with`, `targetRef` | 动作定义 |
| `preconditions`, `assertions` | 动作前后事实 |
| `timeout`, `retry` | 有界等待与错误分类重试 |
| `effect.class` | 副作用分类 |
| `idempotencyKeyExpr` | 业务幂等键 |
| `checkpoint` | 成功后可恢复位置 |
| `onError` | 分类错误路由 |
| `next/onTrue/onFalse` | 确定性控制流 |
| `evidencePolicy` | 截图、Trace、DOM 和网络证据策略 |

V1 节点：

```text
browser.ensure / browser.close
context.open / context.restore / context.close
page.navigate / page.wait / page.observe
ui.click / ui.setValue / ui.press / ui.select / ui.scroll / ui.upload / ui.download
data.extract / data.transform / data.set / data.append
assert.*
control.if / control.switch / control.foreach / control.while / control.try / control.call
checkpoint.commit
approval.request
flow.return / flow.fail
```

### 4.3 参数化与 InputTemplate

Flow 发布时根据 `inputSchema` 自动生成 `InputTemplate`，而不是要求用户再次写脚本。Excel/CSV/JSONL 中的每一行只提供变量和调度元数据；Runner 仍执行同一个固定 FlowVersion。

- 模板固定 `flowVersion + inputSchemaDigest`；
- 业务列来自 Schema，系统列使用 `_row_id/_enabled/_idempotency_key/_not_before/_browser_asset`；
- Secret 只允许使用 `credentialRef/identityRef`，禁止明文；
- 旧模板遇到不兼容 Schema 必须显式映射或重新生成；
- 批次执行和结果表语义见 [08 专题规格](./08-batch-replay-and-agent-healing.md)。

## 5. Target Contract 与语义定位

对象不是 selector 字符串。Target Contract 包含页面范围、语义、候选策略、唯一性和动作风险。

定位优先级：

1. `role + accessibleName`
2. `label`
3. `placeholder / text / alt / title`
4. 稳定 `testId` 或业务属性
5. 带区域锚点的短 CSS
6. XPath
7. OCR/视觉定位，仅作低风险兜底

每次 Resolve 必须检查：

- 页面指纹、Frame、Shadow Root 和页面区域符合范围；
- `cardinality=exactlyOne`；
- 元素可见、稳定、可交互、未被遮挡；
- Top-1 分数达到阈值，且与 Top-2 有足够 margin；
- 高风险动作关闭模糊匹配和视觉兜底；
- 操作后运行独立后置断言。

错误必须细分为：

```text
TARGET_NOT_FOUND
TARGET_AMBIGUOUS
PAGE_FINGERPRINT_MISMATCH
ACTIONABILITY_FAILED
POSTCONDITION_FAILED
```

Playwright 推荐的 Role/Label Locator 和 actionability 检查适合作为底层基础，但 ObjectPack 还必须补充页面上下文、候选评分和业务断言。

## 6. 变量、Secret 与数据血缘

变量类型：

```text
input | secretRef | runtime | session | extracted | computed | output
```

规则：

- Flow IR 只保存 Secret Slot，不保存值。
- Secret Broker 返回短期 handle，绑定 `tenant/run/node/target/origin/expiry`。
- Runner 只在指定节点和目标元素注入 Secret。
- Secret 不进入 Planner、Event、截图、HTML dump、错误和输出。
- 禁止使用系统剪贴板传递 Secret。
- `storageState` 和 Profile 必须加密、域绑定、设置 TTL 并记录访问审计。
- 可以保存 Secret 的 HMAC 以判断值是否变化，但不得保存可逆值。
- 输出字段要有来源节点和转换链，便于审计与重新提取。

## 7. 断言、分支与循环

每个有副作用节点必须遵守：

```text
Precondition -> Action -> Stabilize -> Postcondition -> Commit
```

断言类型：URL/标题/页面指纹、元素存在/唯一/文本/属性/数量、结构化数据 Schema、网络响应业务字段、下载文件名/大小/哈希、业务结果和负面条件。

控制结构规则：

- `if/switch` 只读取结构化事实，不调用 LLM。
- `foreach` 冻结输入集合，或明确声明动态集合和一致性规则。
- `while` 必须有 `maxIterations`、`maxWallClock`、`progressPredicate`。
- 分页必须有 `pageKey` 或内容游标，防止死循环。
- 同一 Page 上的可见交互禁止并行。
- 业务语义判断如果必须依赖 LLM，应建成显式 `agent.decision` 节点，并使该 Flow 不属于 0 Tokens 等级。

## 8. Effect Ledger、幂等与两种 Replay

必须区分：

- `History Replay`：故障恢复时根据持久事件重建 Runner 状态，不重复已提交副作用。
- `Business Rerun`：用同一 FlowVersion 重新执行一次真实业务任务。

副作用分类：

```text
readOnly | idempotent | nonIdempotent | compensatable
```

Effect Ledger 状态：

```mermaid
stateDiagram-v2
    [*] --> PREPARED
    PREPARED --> EXECUTING
    EXECUTING --> OBSERVED_COMMITTED
    EXECUTING --> OBSERVED_NOT_COMMITTED
    EXECUTING --> IN_DOUBT
    OBSERVED_NOT_COMMITTED --> EXECUTING: policy allows retry
    IN_DOUBT --> RECONCILING
    RECONCILING --> OBSERVED_COMMITTED
    RECONCILING --> OBSERVED_NOT_COMMITTED
    RECONCILING --> NEEDS_HUMAN
```

规则：

- `idempotencyKey = hash(tenant, flowVersion, nodeId, businessKey, inputDigest)`。
- 已提交节点在 History Replay 时跳过。
- 明确未提交且策略允许时才重试。
- 下单、支付、删除、发布、发送等节点进入 `IN_DOUBT` 后必须先 reconcile。
- `setValue` 可以是幂等动作；向当前光标追加键盘输入不是。
- 浏览器重启从最近安全 Checkpoint 恢复，不从任意鼠标动作恢复。
- Web 外部副作用只承诺 `verify-before-retry + effect ledger`，不宣传 exactly-once。

## 9. 状态机

### 9.1 Flow

```text
DRAFT -> COMPILED -> VALIDATING -> VALIDATED -> STAGED -> PUBLISHED
                                                     -> REJECTED
PUBLISHED -> DEGRADED -> REPAIRING -> VALIDATING
PUBLISHED -> DEPRECATED -> REVOKED
```

### 9.2 Run

```text
CREATED -> QUEUED -> ACQUIRING_SESSION -> STARTING_BROWSER -> PRECHECK -> RUNNING
RUNNING -> WAITING_CONDITION | RETRY_BACKOFF | WAITING_APPROVAL | CHECKPOINTING
RUNNING -> DRIFT_DETECTED | SIDE_EFFECT_IN_DOUBT
RUNNING -> SUCCEEDED | FAILED | CANCELLED | TIMED_OUT | POLICY_BLOCKED
```

### 9.3 Node

```text
PENDING -> READY -> RESOLVING_TARGET -> PRECHECK -> ACTING
ACTING -> STABILIZING -> ASSERTING -> COMMITTED
RESOLVING_TARGET/PRECHECK/ACTING/STABILIZING/ASSERTING -> RETRYING | FAILED
```

## 10. 漂移与修复

漂移分类：

```text
runtime_drift
transient_page_drift
locator_drift
page_structure_drift
business_flow_drift
auth_or_policy_drift
data_drift
```

修复阶梯：

1. 重启、等待、刷新、有界退避，0 Tokens。
2. 已发布备用 Target 和 Known Issue Rule，0 Tokens。
3. 受约束的本地候选重定位，并用原断言验证，0 Tokens。
4. 生成 `RepairCase`，Agent 读取最小证据并输出结构化 Patch。
5. Schema、静态安全、策略、回归和 live canary 验证。
6. 发布新 FlowVersion；当前 Active Version 永不原地修改。

外部 Agent 不与 Compiler 私有实现耦合。Repair Broker 提供 MCP Pull 和 HTTP/CLI/Worker Push 两类 Adapter；Claude、Codex、Cursor 或其他 Agent 都只提交带 `baseFlowDigest` 的结构化 Patch。Patch 经过 static/sandbox/canary 后写入新的不可变 FlowVersion，并记录 `parentVersion/repairCase/provider/patchDigest/validationReport/rollbackVersion`。

Patch 版本只能修复定位器或兼容性；Minor 可增加兼容分支；输入输出或业务语义变化必须 Major。

## 11. 发布门禁

- JSON Schema、图编译、引用和版本约束通过。
- 无任意脚本、Secret 字面量、未声明域、无界循环和不可达节点。
- 每个副作用节点有前置检查、后置断言、Effect Policy 和错误路由。
- Target 严格唯一并达到稳定性阈值。
- clean/warm Context、浏览器版本和关键 viewport/locale 矩阵通过。
- 浏览器崩溃、网络超时、重载、弹窗等故障注入通过。
- 输出满足 Output Schema 和业务 acceptance criteria。
- 0 Tokens 等级的回放 `llm_invocations_total=0`。
- 高风险 Flow 通过审批、审计和 canary。
- 参数化 Flow 可生成可解析、带版本 digest 的 InputTemplate 和 ResultDataset Schema。
- Agent 修复发布物包含完整 provenance，且失败 Run 不原地热切版本。

发布物：

```text
FlowPackage
  Flow IR canonical JSON
  Input/Output JSON Schema
  ObjectPack digest
  SitePack/Skill digests
  Browser/runtime requirements
  Recovery and evidence policy
  TestPack and validation report
  Policy hash
  Signature and provenance
```

## 12. 首个样板 Flow

首个端到端样板应选“授权电商站点的只读商品搜索、分页提取和对比”：

- 输入：站点、关键词、候选数量、比较字段。
- 输出：结构化商品数组、来源 URL、抓取时间和证据。
- 覆盖：启动浏览器、搜索、分页、结构化提取、排序、断言、关闭。
- 验证：首次 Agent 探索、Compiler、发布、0 Tokens 重放、选择器漂移和登录/挑战 HITL。
- 暂不包含：下单、支付、发送消息、绕过 CAPTCHA 或跨站大规模抓取。
