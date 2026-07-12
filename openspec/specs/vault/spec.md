# vault Specification

## Purpose
机密治理能力（`internal/vault/`，蓝图 05 §4，I-5 所有者，SC8 机密侧）：Vault 加密静态存储凭据/身份画像/代理资产三类机密（AES-256-GCM 对称加密，主密钥进程外注入、绝不入配置/库/日志）；Secret Broker 实现 M1 冻结的 `interpreter.VaultResolver`——`%vault:...%` 占位按需解引用仅注入运行内存，解引用失败错误只含占位；日志/留痕/审计/statusz 默认脱敏（占位是机密唯一可见形态，页面回显机密主动擦除）；OTP/2FA 托管 TOTP 种子生成一次性码或暴露人工回填审批点，硬挑战一律升级人工、不自动对抗（蓝图 00 §6/N3）。

## Requirements

### Requirement: Vault 加密静态存储

`vault` SHALL 提供机密的加密静态存储（蓝图 05 §4），承载三类资产：凭据（站点账号/密码/OTP 种子）、身份画像（`(profile, seed)` + cookies + 行为参数，"身份即资产"）、代理资产（住宅出口凭据）。存储的机密 MUST 以加密形态落盘（对称加密，主密钥来自进程外——OS keychain/环境注入，MUST NOT 随技能包/配置/日志入库）；解密后的明文 MUST NOT 落任何持久化，只在运行内存存在。Vault 存储访问 MUST 经 Go 接口抽象并复用可移植存储（服务化不改 schema）。

#### Scenario: 机密加密落盘

- **WHEN** 向 Vault 写入一条站点凭据
- **THEN** 磁盘上该记录为密文，主密钥不在库内，直接读取存储文件 MUST NOT 得到明文

#### Scenario: 身份画像作为机密治理

- **WHEN** 一个身份的 cookies 与行为参数被写入 Vault
- **THEN** 它们按机密加密存储，可被"身份轮换池"按 `(profile, seed)` 取用

### Requirement: Secret Broker 解引用与注入

`vault` SHALL 提供 **Secret Broker**，实现 M1 冻结的 `interpreter.VaultResolver` 接口：把 `%vault:<key>%` 占位解引用为明文并**仅注入运行内存**（蓝图 05 §4，I-5）。解引用 MUST 只发生在运行时、按需进行；解引用结果 MUST NOT 写入技能包、日志、Run 记录、artifacts、审计或任何持久化。占位形态 `%vault:...%` MUST 是技能包与全部留痕中机密的唯一可见形态。解引用失败（key 不存在/无权限）MUST 返回结构化错误且错误信息只含占位引用、不含任何明文。

#### Scenario: 占位解引用仅入运行内存

- **WHEN** 回放解释器经 `VaultResolver` 请求解引用 `%vault:ecom.login%`
- **THEN** Secret Broker 返回明文注入运行内存，且技能包/日志/Run 记录中该值 MUST 只见 `%vault:ecom.login%` 占位

#### Scenario: 解引用失败不泄漏明文

- **WHEN** 请求解引用一个不存在的 `%vault:missing.key%`
- **THEN** 返回结构化错误，错误信息只含占位引用，不含任何机密明文

### Requirement: 日志与留痕脱敏

`vault` SHALL 保证经其治理的机密在日志/留痕默认脱敏（蓝图 05 §4，I-5）：任何经过 Secret Broker 的机密明文 MUST NOT 出现在 daemon 日志、Run Store 留痕、artifacts、审计条目、`/statusz` 输出中；页面回显的机密（被填入后又出现在抽取结果/截图文本）MUST 被主动擦除或遮罩为占位。脱敏 MUST 是默认行为而非可选开关。

#### Scenario: 日志不含解引用明文

- **WHEN** 一次涉及机密注入的回放产生日志与留痕
- **THEN** 全部日志、Run Store 留痕与审计条目中只见 `%vault:...%` 占位，不出现解引用后的明文

#### Scenario: 页面回显机密被擦除

- **WHEN** 抽取结果或截图文本中意外出现被注入的机密明文
- **THEN** 该值在留痕出口被擦除/遮罩为占位，磁盘留痕中不存在明文

### Requirement: OTP/2FA 托管与人工回填审批点

`vault` SHALL 支持二次验证：托管 TOTP 种子并按需生成一次性验证码（蓝图 05 §4），或在无法自动生成时把二次验证暴露为**人工回填审批点**（`NeedsHuman`，经 orchestrator 审批回环）。本能力 MUST NOT 把图形/音频验证码等硬挑战自动绕过为对抗手段（蓝图 00 §6/N3）——硬挑战一律升级人工。TOTP 种子 MUST 与其它机密同等加密治理。

#### Scenario: TOTP 种子生成一次性码

- **WHEN** 一个回放步骤需要 TOTP 验证码且 Vault 托管了对应种子
- **THEN** Secret Broker 生成当前一次性码注入运行内存，明文不落留痕

#### Scenario: 硬挑战升级人工而非自动对抗

- **WHEN** 回放命中图形验证码类硬挑战
- **THEN** 本能力 MUST NOT 尝试自动绕过，Run 经审批点升级人工（`NeedsHuman`）
