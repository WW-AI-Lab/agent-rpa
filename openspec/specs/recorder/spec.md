# recorder Specification

## Purpose
TBD - created by archiving change explore-record-crystallize. Update Purpose after archive.
## Requirements
### Requirement: 边探索边即时录制
Recorder SHALL 在探索 Run 内，对每个成功的 act/extract 动作**即时**追加一条录制条目到该 Run 的录制轨迹；录制不得延迟到 Run 结束批量重建，以保证轨迹与真实探索顺序一致。每条录制条目 SHALL 至少包含语义动作类型、意图描述、输入来源标注、定位器候选、断言候选四类原料。

#### Scenario: 成功动作即时进入录制轨迹
- **WHEN** 一次 `act` 拟人点击执行成功
- **THEN** Recorder 立即追加一条录制条目，包含该点击的语义类型、意图描述、目标元素定位器候选与断言候选

#### Scenario: 抽取动作记录字段 schema
- **WHEN** 一次 `extract` 执行成功
- **THEN** Recorder 记录该步的抽取字段 schema 与各字段定位，作为结晶期 extract 节点原料

### Requirement: 采集多模态定位器候选（≥2 种）
对每个交互动作，Recorder SHALL 采集至少 2 种不同 kind 的定位器候选（取自 `observe` 的 AX-tree `ref`/role/name、CSS、XPath、视觉锚点、text 等）；当页面可提供的稳定通道不足 2 种时，SHALL 显式标记该步定位器不足，供结晶期决定补采或降级处理。定位器候选的 kind 取值 SHALL 与 `skill-package` capability 定义的定位器 kind 集合一致。

#### Scenario: 交互步采集到多种定位器
- **WHEN** Recorder 记录一个 click 步且 `observe` 提供了 AX `ref` 与 CSS 选择器
- **THEN** 该录制条目至少包含 ax 与 css 两种定位器候选

#### Scenario: 定位器不足时显式标记
- **WHEN** 某交互步仅能得到 1 种可用定位器
- **THEN** Recorder 在该条目标记 `insufficient_locators`，不静默丢弃，供结晶期处理

### Requirement: 采集断言候选与页面指纹
Recorder SHALL 为每个成功动作采集断言候选（如 URL 变化、目标元素出现、值相等、抽取非空等可判据），并采集关键容器的 AX 子树摘要 hash 作为页面指纹。断言候选是回放校验与自愈触发的原料，页面指纹用于结晶期缓存键与漂移检测。

#### Scenario: 导航步采集 URL 断言候选
- **WHEN** 一次 `navigate` 或触发页面跳转的动作成功
- **THEN** Recorder 采集 `url_matches` 类断言候选与目标页关键容器的 AX 子树 hash

#### Scenario: 抽取步采集非空断言候选
- **WHEN** 一次 `extract` 返回非空结果
- **THEN** Recorder 采集 `nonempty` 类断言候选关联该抽取步

### Requirement: 只记录"做什么"，不记录时序/轨迹（I-2）
Recorder SHALL NOT 采集或持久化任何鼠标移动轨迹、点击时刻、按键节奏、停顿时长、滚动速度等时序/轨迹类信息。录制轨迹的字段集合 SHALL 是一个白名单：语义动作、意图、输入来源、定位器候选、断言候选、页面指纹、抽取 schema；不在白名单内的时序/行为采样数据一律不进入录制。"怎么做"由回放期按身份画像重合成，与录制无关。

#### Scenario: 录制条目不含时序字段
- **WHEN** 审查任意一条录制条目的字段
- **THEN** 不存在鼠标轨迹点序列、时间戳节奏、按键间隔、停顿时长等时序/轨迹字段

#### Scenario: 白名单外字段被拒绝
- **WHEN** 采集逻辑尝试写入白名单外的行为采样字段
- **THEN** 该写入 SHALL 被拒绝或忽略，录制轨迹保持只含"做什么"

### Requirement: 标注输入来源以支撑参数化
Recorder SHALL 为每个携带输入值的动作标注其输入来源：常量、来自意图参数、或来自上一步抽取输出（步间数据流）。该标注是 Crystallizer 参数化步骤区分"应提为变量"与"应固化为常量"的依据；机密类输入 SHALL 标注为机密来源以便结晶期占位化。

#### Scenario: 标注来自意图参数的输入
- **WHEN** Agent 在搜索框输入的值等于探索意图中的可变关键词
- **THEN** Recorder 把该步输入来源标注为"意图参数"，供结晶期提升为 `${inputs.*}` 变量

#### Scenario: 标注机密输入来源
- **WHEN** 某步输入以 `%vault:...%` 引用传入
- **THEN** Recorder 把输入来源标注为机密，且轨迹中只保留占位引用、不保留明文

