# profile Specification

## Purpose
TBD - created by archiving change browser-runtime-lifecycle. Update Purpose after archive.
## Requirements
### Requirement: Identity Profile 库
系统 SHALL 维护一个 Identity Profile 库，每个身份由稳定的 `(profile, seed)` 标识（例如 `profile=mac-m4-chrome-stable`、`seed=identity-A`）。库 SHALL 支持身份的登记、按请求选取，并向生命周期在 `LaunchSession` 时提供该身份的 `IdentitySpec`。同一逻辑身份 SHALL 始终复用同一 `(profile, seed)`，保证其派生画像字节级稳定、可长期累积正常声誉。宿主 OS 匹配 SHALL 优先（本地 Mac 上默认选取 Mac 画像），使会话与真实宿主一致。

#### Scenario: 按身份选取稳定画像
- **WHEN** 会话请求指定身份 A
- **THEN** Profile 库返回身份 A 恒定的 `(profile, seed)`，两次请求得到字节级一致的画像标识

#### Scenario: 宿主 OS 匹配优先
- **WHEN** 在 darwin/arm64 宿主上请求一个未指定具体 profile 的新身份
- **THEN** Profile 库默认选取 Mac 家族画像（如 `mac-m4-chrome-stable`），而非与宿主矛盾的画像

### Requirement: 一身份一持久化状态与隔离
每个身份 SHALL 拥有独立的持久化状态（cookies、localStorage、用户数据目录/存储路径），由该身份专属，SHALL NOT 与其他身份共享，避免跨身份指纹/状态串味（一身份一进程）。持久化状态 SHALL 在会话回收（`Draining` 的 `SaveState`）与崩溃恢复（`Recovering`）之间保持连续，使身份"有历史"。任何机密 SHALL NOT 明文写入 Profile 持久化状态，只经 Vault 以 `%vault:...%` 占位引用（守 I-5）。

#### Scenario: 身份状态隔离不串味
- **WHEN** 身份 A 与身份 B 各自运行会话
- **THEN** 两者的 cookies/localStorage/用户数据目录互不可见、互不写入

#### Scenario: 跨会话状态连续
- **WHEN** 身份 A 的会话被回收后再次被复用或重建
- **THEN** 其 cookies/localStorage 从上次持久化状态延续，身份保留历史

#### Scenario: 机密不明文落盘
- **WHEN** 检查任一身份的持久化状态与相关日志
- **THEN** 不出现任何机密明文，凭据仅以 `%vault:...%` 占位形式存在

### Requirement: 身份轮换与地理一致性约束
Profile 库 SHALL 支持在长跑高频场景下从库中轮换身份（配合可选代理出口），以防止单身份声誉累积；轮换 SHALL 是"防声誉累积"而非"伪装地理"，因此被选身份的画像地理（时区/语言/`navigator`）SHALL 与该会话所用出口 IP 地理一致，冲突 SHALL 由生命周期自检门以 `GeoMismatch` 拒启（守 I-3）。轮换策略（触发阈值、候选身份集）SHALL 可配置。

#### Scenario: 长跑触发身份轮换
- **WHEN** 某任务长跑高频且达到配置的单身份使用阈值
- **THEN** Profile 库为后续会话从候选集轮换到另一身份，降低单身份声誉累积

#### Scenario: 身份与出口地理一致
- **WHEN** 为一个使用代理出口的会话选取身份
- **THEN** 所选身份画像的地理与出口 IP 地理一致；若不一致则该会话在自检门被 `GeoMismatch` 拒启并重选

