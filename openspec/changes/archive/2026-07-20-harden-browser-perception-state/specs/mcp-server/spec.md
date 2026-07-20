## ADDED Requirements

### Requirement: 页面阻断与感知诊断进入统一错误信封
MCP Server MUST 将 `login_required`、`captcha`、`challenge`、`page_error`、`channel_missing`、`multimodal_conflict` 与 extraction errors 映射为稳定 semantic code 和结构化 details；需要人工时 MUST 使用既有 `NEEDS_HUMAN` 信封并携带 reason、run/session 与 snapshot 标识，MCP/REST 映射 MUST 一致。

#### Scenario: 登录阻断返回可编程信封
- **WHEN** 感知层判定页面因登录遮罩阻断
- **THEN** MCP 与 REST 均返回 `NEEDS_HUMAN(reason=login_required)`、run/session 和 snapshot 标识，不折叠为自由文本或超时

#### Scenario: 抽取失败不伪装成功
- **WHEN** extraction 出现 required missing 或 schema unsupported
- **THEN** 两面返回对应稳定 semantic code、field path 与 diagnostics，data 不包含 schema 回显
