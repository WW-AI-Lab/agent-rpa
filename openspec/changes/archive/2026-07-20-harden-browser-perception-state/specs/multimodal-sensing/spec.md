## ADDED Requirements

### Requirement: 跨模态阻断融合与背景候选抑制
`multimodal-sensing` MUST 在同一 snapshot 内确定性融合 screenshot、AX、DOM、OCR 与网络信号，产出 blocker/conflict/modal 分类；当 blocker 遮挡背景交互区时 MUST 在候选排序前抑制背景候选，且融合全程零 LLM。

#### Scenario: 视觉遮罩与 AX 背景冲突
- **WHEN** screenshot/OCR 表明存在全局登录遮罩而 AX 只包含背景页面控件
- **THEN** 融合结果标记 `login_required` 与 channel conflict，背景控件候选均为不可执行

#### Scenario: 缺少重通道时不乐观判定
- **WHEN** blocker 判定所需 screenshot/OCR 请求失败
- **THEN** 状态标为 `unknown/degraded` 并携带缺失通道，不推断页面无阻断

### Requirement: 候选安全分类具有确定性
对相同对齐快照与规则版本，候选的 included/excluded 结果、原因码和排序输入 MUST 字节级稳定；规则 MUST 至少考虑 viewport、bbox、visibility、occlusion、disabled、actionable role 与 modal 层级。

#### Scenario: 相同快照得到相同安全候选
- **WHEN** 以同一 snapshot 和规则版本执行两次候选安全分类
- **THEN** included refs、excluded reason counts 与安全元数据完全相同，LLM 调用为 0
