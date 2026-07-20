## ADDED Requirements

### Requirement: 行为合成保留语义动作边界
BehaviorSynthesizer MUST 根据完整 select/scroll/click/type intent 和 `(profile, seed)` 风格生成非瞬时输入与动作间 dwell；MUST 保留 direction/distance/container/scroll_into_view、键入目标与重要性，MUST NOT 改写控制流、option 或 postcondition。

#### Scenario: 滚动距离语义不被固定值覆盖
- **WHEN** scroll intent 声明向下 1200 CSS px 且指定容器
- **THEN** 合成器可把运动拆为带惯性分段和阅读停顿，但实际累计方向/距离与容器满足 intent 容差

#### Scenario: 每次 attempt 重采样但不改变结果
- **WHEN** 同一合法语义动作以不同 action_id 执行两次
- **THEN** 轨迹与时序不逐帧相同，目标/option/scroll 语义与 postcondition 保持一致，LLM 调用为 0

### Requirement: 生产语义不得使用测试加速冒充人类节奏
真实能力证据中的动作时长 MUST 使用生产时间尺度和 profile 参数；仅测试可通过显式 test-only 配置加速，结果 MUST 标注不可用于人类节奏或反检测声明。

#### Scenario: production 动作拒绝隐式加速
- **WHEN** daemon 以 production 配置执行行为合成
- **THEN** 采样时延不被隐藏常量压缩，outcome/evidence 标明实际行为风格与非机密 timing summary
