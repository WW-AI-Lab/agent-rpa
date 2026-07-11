# skillpkg golden 用例库（任务 2.6）

本目录是技能包契约的 golden 测试资产，供本 change 的 Wave 3 测试（任务 2.7 / 6.1 / 6.2）
与下游 change（crystallizer / interpreter / registry）的契约测试消费。

## 目录约定

```
testdata/
  blueprint-example.json      蓝图 07 §2 示例包（契约测试用，保留在根目录，勿动）
  valid/<case>.json           必须通过全部校验的包（skillpkg.Validate 报告为空）
  invalid/<case>.json         必须被拒绝的包
  invalid/<case>.expect.json  同名期望文件，声明该用例必须产生哪些错误
```

## expect 文件格式

```json
{
  "want": [
    { "category": "invariant-i2", "path_contains": "mouse_path", "rule": "" }
  ]
}
```

- `category`（必填）：`structural | semantic | invariant-i2 | invariant-i5`，对应
  `skillpkg.Category`。
- `path_contains`（可选）：对错误 `Issue.Path`（JSON Pointer 风格）的**子串**断言；
  为空或缺省表示不约束路径。
- `rule`（可选）：对 `Issue.Rule`（I-5 启发式规则名）的断言；为空表示不约束。
- 一个用例可有多条 `want`（如节点层的 I-2 字段同时触发封闭 schema 的 structural
  与黑名单扫描的 invariant-i2，各写各的 category）。

**消费语义（Wave 3 测试作者请遵守）**：`want` 是最小断言集——报告中必须能为每条
`want` 找到至少一条匹配的 Issue（category 相等、path 含 path_contains、rule 相等
如声明）；报告允许出现 want 之外的额外 Issue（校验器聚合报告多层错误，invalid 包
常同时命中多条规则）。valid 用例则要求 `Report.Valid() == true`，一条都不能报。

## valid 用例

| 文件 | 覆盖场景 |
|---|---|
| `valid/full-featured.json` | 完整合法包：loop（over/as/body_entry/collect_into，limit 用 `${inputs.topN}`）、branch（cond/then/else）、extract 字段级 locator/type/regex/attr、步间数据流 `${steps.n10.out.url}`、机密 `%vault:ecom-x.login.password%`（io.secrets 声明 + type 节点 args.text 引用）、behavior_hint 语义档位、heal_history、page_fingerprint；全部交互节点 ≥2 个 kind 互异定位器且 ≥1 断言 |
| `valid/false-positive-boundary.json` | I-5 误报边界（design Risks）：商品描述含大写混合串（XKB9920PROMAXULTRA2026）、长跟踪参数 URL、SKU 编码——全部是**无凭据上下文**的高熵普通文本，必须不被 I-5 误拒 |

## invalid 用例

| 文件 | 覆盖场景 | 期望类别 |
|---|---|---|
| `missing-io.json` | 顶层缺 `io` 分层 | structural |
| `unknown-top-level-trajectory.json` | 未知顶层字段 `trajectory` | structural |
| `illegal-enum-status.json` | `status: "active"` 非法枚举 | structural |
| `illegal-enum-node-type-drag.json` | 节点 `type: "drag"` 非法枚举 | structural |
| `illegal-enum-on-fail-retry.json` | `on_fail: "retry"` 非法枚举 | structural |
| `illegal-semver.json` | `version: "v1.0"` 非法 semver | structural |
| `required-input-with-default.json` | 必填输入携带 `default` | structural |
| `secrets-bad-format.json` | secrets 元素缺 `%vault:...%` 包裹 | structural |
| `rank-out-of-range.json` | 定位器 `rank: 1.5` 越界 | structural |
| `dangling-next-ref.json` | `next` 指向不存在的 `n99` | semantic |
| `unreachable-node.json` | 节点 n3 从 entry 不可达 | semantic |
| `single-locator.json` | 交互节点仅 1 个定位器 | semantic |
| `duplicate-kind-locators.json` | 交互节点 2 个定位器但 kind 相同 | semantic |
| `action-node-no-assertion.json` | 动作节点无断言 | semantic |
| `undeclared-input-var.json` | 引用未声明的 `${inputs.city}` | semantic |
| `steps-ref-missing-node.json` | `${steps.n9.out.url}` 引用不存在节点 | semantic |
| `loop-var-out-of-scope.json` | 循环体外引用 `${card.title}` | semantic |
| `i2-mouse-path-node.json` | 节点层 `mouse_path`（封闭 schema + 黑名单双命中） | structural + invariant-i2 |
| `i2-delay-ms-open-structure.json` | `delay_ms` 藏进 output_schema | invariant-i2 |
| `i2-keystroke-intervals-open-structure.json` | `keystroke_intervals` 藏进 output_schema | invariant-i2 |
| `i2-timing-open-structure.json` | `timing` 藏进 output_schema | invariant-i2 |
| `i2-recorded-frames-open-structure.json` | `recorded_frames` 藏进 output_schema | invariant-i2 |
| `i2-trajectory-nested-output-schema.json` | `trajectory` 深藏 output_schema 多层嵌套 | invariant-i2 |
| `i2-behavior-hint-numeric.json` | behavior_hint 含数值 `tempo_ms`（未知字段 + 数值检查双命中） | structural + invariant-i2 |
| `i5-plaintext-password.json` | 明文密码进 args.text（intent/定位器含 password 特征） | invariant-i5 |
| `i5-bearer-token.json` | http 头明文 Bearer JWT 特征串 | invariant-i5 |
| `undeclared-vault-ref.json` | `%vault:...%` 引用未在 io.secrets 声明（变量绑定校验） | semantic |

## 新增用例的规则

- 文件名 kebab-case、达意（一眼看出违规点）；invalid 必须配同名 `.expect.json`。
- invalid 用例应**只违反目标规则**，其余部分保持合法，避免噪声掩盖被测规则
  （节点层 I-2 字段这类必然双命中的除外，双命中要在 want 里显式列全）。
- I-2 类新用例注意：会被封闭 schema 以 structural 拒绝的位置（manifest/节点等封闭
  对象）放的字段要同时写 structural want；要单测 invariant-i2 类别就把字段藏进开放
  结构（output_schema）。
- valid 用例必须逐条对照 `schema/skill-package.schema.json` 的封闭约束（未知字段
  即拒；交互节点才允许 target_locators；loop/branch/extract/assert/http/human 有
  条件必填）。
