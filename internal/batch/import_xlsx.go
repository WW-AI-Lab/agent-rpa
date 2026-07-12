// import_xlsx.go 实现 XLSX 导入编解码（tasks 3.1，spec parameter-template
// 「导入解析与模板漂移检测」，design D6/D10）。excelize 依赖只允许出现在
// 本文件（生成侧另有 template_xlsx.go），语义层（import.go/validate.go）
// 零 OOXML 依赖——新增格式不动语义层（design「Quality Attributes」）。
//
// 精确解析路径：`_schema` sheet 存在且 A1 marker 匹配布局版本时，读 A2 的
// SchemaMeta JSON，以其 Fingerprint 与当前 published 列模型指纹比对——
// 指纹覆盖完整列语义；不一致先经 ColumnSet.Diff 产出逐列差异，Diff 无法
// 表达的 default/required/指纹损坏等差异由 SchemaDriftError 承载。
// `_schema` 缺失（被表格软件剥离）才退化为 CSV 同款表头对照；sheet 存在
// 但 marker/JSON 不可信时拒绝导入，不静默绕过精确解析（D6 双层）。
package batch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"
)

// SchemaDriftError 表示 `_schema` 元数据本身与当前导入目标不一致或不可信。
// ColumnSet.Diff 承载逐列差异；本类型补足无法落到单列的差异（skill_ref、
// 指纹损坏、同列集合但 default/required 等完整语义指纹变化）。两者都是
// 结构化“模板过期”错误，调用方无需解析错误文案。
type SchemaDriftError struct {
	SkillRef            string
	TemplateSkillRef    string
	TemplateVersion     string
	TemplateFingerprint string
	CurrentFingerprint  string
	Reason              string
}

func (e *SchemaDriftError) Error() string {
	return fmt.Sprintf("batch: 模板过期（技能 %s 的 _schema 与当前 published io.inputs 不兼容，请重新生成模板）：%s",
		e.SkillRef, e.Reason)
}

// parseXLSXImport 解析导入 XLSX：漂移检测（精确或退化）→ 表头对照 →
// 装配原始行。列模型统一取当前 published（见 ParsedImport.Columns 注释）。
func parseXLSXImport(current *ColumnSet, data []byte) (*ParsedImport, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("batch: 打开导入 XLSX: %w", err)
	}
	defer f.Close()

	meta, hasSchema, err := readImportSchema(f)
	if err != nil {
		return nil, err
	}
	if hasSchema {
		if err := checkSchemaMeta(current, meta); err != nil {
			return nil, err
		}
	}

	header, records, err := readXLSXTable(f)
	if err != nil {
		return nil, err
	}
	// `_schema` 通过兼容检查只说明"模板出身"没过期；数据 sheet 表头仍需
	// 对照——用户可能在表格软件里新增列（未知列）或删掉必填列。
	if err := checkHeaderDegraded(current, header); err != nil {
		return nil, err
	}
	return &ParsedImport{Columns: current, Rows: assembleRawRows(header, records)}, nil
}

// checkSchemaMeta 先验证元数据自洽，再与当前 published 列模型比对。marker
// v1 的指纹算法已冻结，故指纹不同即代表完整列语义不同；不能仅依赖
// ColumnSet.Diff，因为后者刻意只报告类型/枚举/范围/缺必填等可读差异，
// default 或 required 变化可能列集合相同但仍必须触发精确漂移检测。
func checkSchemaMeta(current *ColumnSet, meta SchemaMeta) error {
	base := SchemaDriftError{
		SkillRef:            current.SkillRef,
		TemplateSkillRef:    meta.SkillRef,
		TemplateVersion:     meta.Version,
		TemplateFingerprint: meta.Fingerprint,
		CurrentFingerprint:  current.Fingerprint,
	}
	if meta.SkillRef != current.SkillRef {
		base.Reason = fmt.Sprintf("skill_ref 不一致（模板 %q，导入目标 %q）", meta.SkillRef, current.SkillRef)
		return &base
	}
	if meta.Version == "" {
		base.Reason = "_schema 缺少生成时依据的技能 version，元数据不完整"
		return &base
	}
	if meta.Fingerprint == "" || fingerprint(meta.Columns) != meta.Fingerprint {
		base.Reason = "_schema 指纹与其逐列 schema 不自洽，元数据可能损坏或被篡改"
		return &base
	}
	if meta.Fingerprint == current.Fingerprint {
		return nil
	}
	if d := current.Diff(meta.Columns); d != nil {
		return d
	}
	base.Reason = "模板指纹与当前列 schema 指纹不同（default/required 等完整列语义已变化）"
	return &base
}

// readImportSchema 读隐藏 `_schema` sheet 的模板元数据（生成侧
// ReadSchemaSheet 同源复用）。sheet 缺失 → (zero, false, nil) 走退化路径；
// marker 不符或 A2 JSON 损坏 → 报错（有元数据但不可信时绝不静默退化，
// 元数据被篡改比降级解析更值得暴露）。
func readImportSchema(f *excelize.File) (SchemaMeta, bool, error) {
	var meta SchemaMeta
	idx, err := f.GetSheetIndex(SchemaSheetName)
	if err != nil {
		return meta, false, fmt.Errorf("batch: 查找 _schema sheet: %w", err)
	}
	if idx < 0 {
		return meta, false, nil
	}
	marker, err := f.GetCellValue(SchemaSheetName, "A1")
	if err != nil {
		return meta, false, fmt.Errorf("batch: 读取 _schema 格式标记: %w", err)
	}
	if marker != SchemaMarker {
		return meta, false, fmt.Errorf("batch: _schema sheet 格式标记 %q 不符（期望 %q），元数据不可信",
			marker, SchemaMarker)
	}
	payload, err := f.GetCellValue(SchemaSheetName, "A2")
	if err != nil {
		return meta, false, fmt.Errorf("batch: 读取 _schema 元数据: %w", err)
	}
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber() // 与 skillpkg.Parse/模板指纹的 default 数值形态保持同构。
	if err := dec.Decode(&meta); err != nil {
		return meta, false, fmt.Errorf("batch: 解析 _schema 元数据 JSON: %w", err)
	}
	return meta, true, nil
}

// readXLSXTable 从首个非 `_schema` sheet 提取表头与数据记录：跳过注释行
// 与全空行（判定与 CSV 侧单源共享），行号为 sheet 物理行号（1 起）。
func readXLSXTable(f *excelize.File) (header []string, records []rawRecord, err error) {
	var sheet string
	for _, name := range f.GetSheetList() {
		if name != SchemaSheetName {
			sheet = name
			break
		}
	}
	if sheet == "" {
		return nil, nil, errors.New("batch: 导入 XLSX 无数据 sheet")
	}
	rows, err := f.GetRows(sheet)
	if err != nil {
		return nil, nil, fmt.Errorf("batch: 读取 XLSX 数据 sheet %s: %w", sheet, err)
	}
	for i, rec := range rows {
		if isEmptyRecord(rec) || isCommentRecord(rec) {
			continue
		}
		if header == nil {
			header = trimHeader(rec)
			continue
		}
		records = append(records, rawRecord{line: i + 1, fields: rec})
	}
	if header == nil {
		return nil, nil, errors.New("batch: 导入 XLSX 未找到表头行")
	}
	return header, records, nil
}
