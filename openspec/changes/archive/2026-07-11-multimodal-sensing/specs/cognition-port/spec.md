## MODIFIED Requirements

### Requirement: 认知请求使用厂商无关的统一信封
所有认知请求 SHALL 使用统一的请求信封（envelope），至少包含字段：`request_type`（枚举：`plan | decide_step | relocate | repair_subflow | validate | assist_crystallize`）、`run_id`、`skill_ref`、`step`（含 `idx` 与 `intent`）、`multimodal_ctx`、`constraints`、`return_schema`。信封 MUST 不包含任何厂商私有字段；`multimodal_ctx` 的形状为：`screenshot_artifact`（artifact 引用）、`ax_tree`、`dom_excerpt`、`ocr`（`OcrSpan{text, bbox}`）、`candidates`（`Candidate{ref, role, name, bbox}`），其采集与打包由 `multimodal-sensing` capability 提供（不再是占位结构）。

`Candidate` SHALL 追加向后兼容的 `bbox` 字段（`[x, y, w, h]`，与 `OcrSpan.bbox` 同一截图坐标系），支撑 canvas/纯视觉控件页的坐标定位与无视觉 Agent 的文本化坐标上下文（蓝图 12 §4）。该字段为可选追加：不携带 `bbox` 的既有 `Candidate` MUST 仍合法，旧适配器忽略该字段 MUST 不影响解析与归一化。

#### Scenario: 信封字段齐备
- **WHEN** 底座构造任一 `request_type` 的认知请求
- **THEN** 信封包含 `request_type`、`run_id`、`constraints`、`return_schema` 字段，且 `request_type` 与所调用操作一致

#### Scenario: 信封不泄漏厂商细节
- **WHEN** 审查信封的 proto/Go 类型定义
- **THEN** 不存在任何特定 Agent 厂商（Cursor/Codex/Claude/openclaw 等）的专有字段；厂商差异全部由适配器在信封之外翻译

#### Scenario: Candidate 携带包围盒支撑 canvas 页
- **WHEN** `multimodal-sensing` 打包 canvas/纯视觉控件页的候选
- **THEN** `Candidate` 携带截图坐标系的 `bbox`，与 `OcrSpan.bbox` 可交叉印证同一区域

#### Scenario: bbox 字段向后兼容
- **WHEN** 旧适配器收到携带 `bbox` 的 `Candidate`，或新消费方收到不带 `bbox` 的既有 `Candidate`
- **THEN** 双向均可正常解析与归一化，不产生错误
