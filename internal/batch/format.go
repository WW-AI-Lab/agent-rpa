// format.go 冻结模板/导入/导出的格式共享契约（tasks 1.1 补充面）：文件
// 格式枚举、CSV 规则注释行前缀、XLSX `_schema` 元数据 sheet 布局。模板
// 生成（切片 A）与导入解析（切片 B）、导出（切片 D）据此互操作——本文件
// 归主 agent，切片只依赖不修改。
package batch

// FileFormat 是模板/导出文件格式。
type FileFormat string

const (
	FormatCSV  FileFormat = "csv"
	FormatXLSX FileFormat = "xlsx"
	FormatJSON FileFormat = "json"
)

// CommentPrefix 是规则注释行前缀（蓝图 11 §2）：CSV/XLSX 中首列以 `#`
// 起头的记录为注释行，导入时 MUST 忽略。
const CommentPrefix = "#"

// SchemaSheetName 是 XLSX 隐藏元数据 sheet 名（spec「XLSX 模板生成与
// _schema 元数据」）。
const SchemaSheetName = "_schema"

// SchemaMarker 是 `_schema` sheet A1 单元格的格式标记；A2 单元格承载
// SchemaMeta 的 JSON 序列化。导入侧凭 marker 识别布局版本做精确解析。
const SchemaMarker = "praxis-template-schema/v1"

// SchemaMeta 是 `_schema` sheet 承载的模板元数据：逐列 schema + skill_ref
// + 生成依据版本 + 模板指纹（漂移检测锚点，design D6）。
type SchemaMeta struct {
	SkillRef    string   `json:"skill_ref"`
	Version     string   `json:"version"`
	Fingerprint string   `json:"fingerprint"`
	Columns     []Column `json:"columns"`
}

// Meta 从列模型构造 `_schema` 元数据。
func (cs *ColumnSet) Meta() SchemaMeta {
	return SchemaMeta{
		SkillRef:    cs.SkillRef,
		Version:     cs.Version,
		Fingerprint: cs.Fingerprint,
		Columns:     cs.Columns,
	}
}

// ColumnSetOf 从 `_schema` 元数据还原列模型（导入精确解析消费）。
func ColumnSetOf(meta SchemaMeta) *ColumnSet {
	return &ColumnSet{
		SkillRef:    meta.SkillRef,
		Version:     meta.Version,
		Columns:     meta.Columns,
		Fingerprint: meta.Fingerprint,
	}
}
