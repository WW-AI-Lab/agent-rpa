# stealth-selfcheck Specification

## Purpose
TBD - created by archiving change transport-driver-cdp-t2. Update Purpose after archive.
## Requirements
### Requirement: SelfCheck 产出一致性报告
`SelfCheck` SHALL 在会话启动（Warming）后运行一组内部探针，产出 `CoherenceReport`：包含逐项探针结果（每项含名称、通过与否、观测值/期望值）与一个整体 `usable` 布尔判定。报告 SHALL 可被会话生命周期在 Warming→Ready 阶段消费以决定是否投用。

#### Scenario: 启动后返回可消费的报告
- **WHEN** 会话完成 Warming 后控制面调用 `SelfCheck`
- **THEN** 返回 `CoherenceReport`，含逐项探针结果与整体 `usable` 判定；`usable=false` 时列出至少一条失败探针及原因

### Requirement: 探针核对无自动化痕迹
`SelfCheck` 探针 SHALL 核对页面上下文中不存在自动化痕迹：`navigator.webdriver` 为 `false`/`undefined`、`navigator.userAgent` 与相关字符串不含 `HeadlessChrome`、不存在明显的自动化注入全局变量。任一项命中痕迹 SHALL 使该探针失败并令整体 `usable=false`。

#### Scenario: 无 webdriver 与 headless 痕迹通过
- **WHEN** 在真实 headful Chrome 会话上运行 `SelfCheck`
- **THEN** `navigator.webdriver` 探针与 `HeadlessChrome` 探针均通过

#### Scenario: 存在 webdriver 痕迹时判定不可投用
- **WHEN** 探针检测到 `navigator.webdriver === true`
- **THEN** 该探针失败，`CoherenceReport.usable` 为 `false`，会话不被投用

### Requirement: 探针核对传输形状（无 TCP 端口、无 Runtime.enable）
`SelfCheck` SHALL 核对传输层形状符合 T2 约束：会话所属 Chrome 未开放任何 CDP TCP 调试端口，且本会话生命周期内未调用过 `Runtime.enable`。任一项不满足 SHALL 使整体 `usable=false`。

#### Scenario: 传输形状合规
- **WHEN** 对以 `--remote-debugging-pipe` 启动、且全程未调用 `Runtime.enable` 的会话运行 `SelfCheck`
- **THEN** "无 TCP 调试端口"与"无 Runtime.enable"两项探针均通过

#### Scenario: 检出 TCP 调试端口则不可投用
- **WHEN** 探针发现存在 CDP TCP 调试端口
- **THEN** 该探针失败且 `CoherenceReport.usable` 为 `false`

### Requirement: 探针核对指纹面自洽
`SelfCheck` SHALL 核对已注入的指纹面在跨面上自洽（例如 UA/UA-CH 的 OS 家族与 WebGL/ANGLE renderer、平台字段一致，不出现"Mac UA 配 Linux WebGL"式矛盾）。检出跨面矛盾 SHALL 使整体 `usable=false`。本 change 依据当前注入的占位画像执行一致性核对，具体派生规则由 `fingerprint-coherence` 提供。

#### Scenario: 指纹面跨面一致通过
- **WHEN** 注入画像为 `mac-*-chrome-stable` 且 WebGL/平台字段同属 macOS 家族
- **THEN** 指纹自洽探针通过

#### Scenario: 跨面矛盾判定不可投用
- **WHEN** 探针检出 UA 声明的 OS 家族与 WebGL renderer 所属 OS 家族不一致
- **THEN** 指纹自洽探针失败，`CoherenceReport.usable` 为 `false`

### Requirement: 自检不通过则拒绝投用
当 `CoherenceReport.usable` 为 `false` 时，会话 SHALL NOT 从 Warming 进入 Ready 被投入使用；驱动 SHALL 将该会话标记为不可用（供池换身份/换出口重试），且 SHALL NOT 静默降低标准继续使用。

#### Scenario: 自检失败阻止投用
- **WHEN** `SelfCheck` 返回 `usable=false`
- **THEN** 该会话不进入 `Ready`、不接受执行请求，并向上层上报失败原因供重试决策
