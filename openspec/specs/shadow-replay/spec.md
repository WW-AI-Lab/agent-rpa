# shadow-replay Specification

## Purpose
发布前影子回放门禁：用探索期输入对 `draft` 技能包做纯确定性回放（复用 replay-interpreter），全断言通过且 `token_cost==0` 才经 skill-registry 状态机迁移到 `published`；失败回退结晶并产出结构化失败报告。落地 Draft→Trialing→Published 三态门禁（蓝图 02 §1 / 07 §8）。（源自 change replay-interpreter-zero-token）
## Requirements

### Requirement: 影子回放作为发布门禁

影子回放 SHALL 是技能从 `draft` 迁移到 `published` 的强制门禁：对 `draft` 技能包，用探索期记录的输入做一次纯确定性回放（复用 `replay-interpreter`），当且仅当全部断言通过时才把 `status` 迁移到 `published`。任何断言失败 MUST 阻止发布，`status` 保持在 `draft`/`trialing` 并回退结晶（补采定位器/断言或重探索）。状态迁移 MUST 经 `skill-package`（skill-registry）契约的状态机执行，不得绕过。

#### Scenario: 全断言通过则发布

- **WHEN** 对 `draft` 技能包用探索期输入做影子回放且全部断言通过
- **THEN** 门禁 SHALL 经状态机把 `status` 迁移到 `published`

#### Scenario: 任一断言失败则阻止发布

- **WHEN** 影子回放中任一节点断言失败
- **THEN** 门禁 MUST 阻止迁移到 `published`，保持技能不发布，并标记需回退结晶

#### Scenario: 未经影子回放不得发布

- **WHEN** 技能未经过影子回放门禁
- **THEN** 系统 MUST NOT 允许其 `status` 变为 `published`

### Requirement: 影子回放使用探索期输入且确定性

影子回放 MUST 使用探索期记录的原始输入（来自技能包 provenance / 结晶产物），以验证"能探索成功"确实等于"能确定性复现"（SC2/SC7）。影子回放路径 MUST 是纯确定性的，MUST NOT 发起任何 LLM / Cognition Port 调用；回放期时序仍经重采样（守 I-2）。

#### Scenario: 复用探索期输入回放

- **WHEN** 触发某 `draft` 技能包的影子回放
- **THEN** 门禁 SHALL 使用探索期记录的输入值发起确定性回放，而非要求新输入

#### Scenario: 影子回放不复刻探索轨迹

- **WHEN** 影子回放执行交互原语
- **THEN** 其时序 MUST 经重采样而非复刻探索期固定轨迹（守 I-2）

### Requirement: 影子回放 token_cost 断言为 0

影子回放 SHALL 记录并断言 `token_cost == 0`（守 I-4）。若门禁流程中出现任何非零 token 消耗，该门禁 MUST 判定为不合规并拒绝发布，以防回放路径被意外接入 LLM。

#### Scenario: 门禁通过时 token_cost 为 0

- **WHEN** 影子回放门禁判定某技能可发布
- **THEN** 该次影子回放的 `token_cost` MUST 等于 0

#### Scenario: 出现非零 token 消耗则门禁不合规

- **WHEN** 影子回放过程中记录到非零 `token_cost`
- **THEN** 门禁 MUST 拒绝发布并报告 I-4 违规

### Requirement: 影子回放失败报告

影子回放失败时 SHALL 产出结构化、可读的失败报告，至少包含失败节点、失败断言、尝试过的定位器与建议的下一步（补采定位器/断言或重探索），供人类 Review 与回退结晶消费。

#### Scenario: 断言失败产出可读报告

- **WHEN** 影子回放因某节点断言失败而阻止发布
- **THEN** 门禁 SHALL 产出含失败节点、失败断言与尝试定位器的结构化报告

#### Scenario: 报告指向回退结晶

- **WHEN** 影子回放失败
- **THEN** 报告 SHALL 指明需回退结晶（补采/重探索），使技能不停留在无法解释的失败态
