// template.go 实现参数模板的语义层（tasks 2.1–2.3 共享骨架，spec
// parameter-template「CSV 模板生成」「机密不进模板（I-5 身份别名列）」，
// design D5，蓝图 11 §2）：表头行/规则注释行/示例行的构造与示例值合成。
// 格式编解码器（template_csv.go / template_xlsx.go）在其上叠加——新增
// 格式不动语义层（design「Quality Attributes」）。
//
// 约束（design「Boundaries and Ownership」）：
//   - 生成全程纯确定性本地计算，零 LLM/Cognition 调用（I-4）：本文件与
//     两个编解码文件都不 import internal/cognition 或任何 Agent 适配器；
//   - 生成路径零 %vault:...% 解引用（I-5）：列模型只承载 _identity 别名
//     列（columns.go 已保证机密不产生输入列），本包不 import internal/vault；
//   - 示例行必须通过导入校验（spec「示例行通过自身导入校验」）：切片 B
//     的完整校验器（tasks 3.2）就绪前，以包内最小检查 checkTemplateCell
//     在生成期兜底——非法预填在生成期失败，绝不产出违规模板。
package batch

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// TemplateOptions 是模板生成可选项。
type TemplateOptions struct {
	// ExampleInputs 是结晶期探索输入预填（spec：技能文档可提供时以真实
	// 探索输入预填示例行）：每条 map 为 变量名 → 值。缺失的必填列以合成
	// 样例补齐（示例行必须自洽）、可选列留空（展示导入时的默认填充）。
	ExampleInputs []map[string]any
}

// DataSheetName 是 XLSX 模板数据 sheet 名（表头/注释/示例所在面），与
// 隐藏的 SchemaSheetName 元数据面区分。
const DataSheetName = "data"

// identityAliasSample 是 _identity 列示例行的别名样例：别名即 Vault key
// 的最小语义（design Open Questions），只演示取值形态，绝非机密明文（I-5）。
const identityAliasSample = "acct-a"

// syntheticRowCount 是合成样例行数：第 1 行全列填充展示完整形态，第 2 行
// 仅必填列（可选列留空，展示导入侧的 default 填充语义，蓝图 11 §2 示例
// 第三行形态）。
const syntheticRowCount = 2

// templateRows 构造模板全部行（表头 + `#` 规则注释 + 示例），CSV/XLSX
// 共享同一语义。
func templateRows(cs *ColumnSet, opts TemplateOptions) ([][]string, error) {
	if len(cs.Columns) == 0 {
		return nil, fmt.Errorf("batch: 技能 %s 无输入列，无法生成参数模板", cs.SkillRef)
	}
	rows := [][]string{templateHeader(cs), templateCommentRow(cs)}
	examples, err := templateExampleRows(cs, opts)
	if err != nil {
		return nil, err
	}
	return append(rows, examples...), nil
}

// templateHeader 渲染表头行：列名逐字 = ColumnSet.Columns 顺序（稳定键）。
func templateHeader(cs *ColumnSet) []string {
	names := make([]string, len(cs.Columns))
	for i, c := range cs.Columns {
		names[i] = c.Name
	}
	return names
}

// templateCommentRow 渲染规则注释行（蓝图 11 §2）：首列以 CommentPrefix
// 前缀标记整行为注释（导入时忽略），逐列放 Column.Rule() 规则文本；规则
// 文本内的逗号由编解码器（CSV 引号转义/XLSX 单元格）自然承载。
func templateCommentRow(cs *ColumnSet) []string {
	cells := make([]string, len(cs.Columns))
	for i, c := range cs.Columns {
		cells[i] = c.Rule()
	}
	cells[0] = CommentPrefix + " " + cells[0]
	return cells
}

// templateExampleRows 构造示例数据行：探索输入预填行在前、合成样例行在后，
// 全部行经 checkTemplateCell 自洽检查后返回。
func templateExampleRows(cs *ColumnSet, opts TemplateOptions) ([][]string, error) {
	rows := make([][]string, 0, len(opts.ExampleInputs)+syntheticRowCount)
	for i, inputs := range opts.ExampleInputs {
		row := make([]string, len(cs.Columns))
		for j, col := range cs.Columns {
			v, ok := inputs[col.Name]
			switch {
			case ok:
				cell, err := renderCell(col, v)
				if err != nil {
					return nil, fmt.Errorf("batch: 探索输入预填第 %d 条: %w", i+1, err)
				}
				row[j] = cell
			case col.Identity:
				// 探索输入不含 _identity（结晶期机密走占位不走别名），
				// 补别名样例演示取值形态。
				row[j] = identityAliasSample
			case col.Required:
				row[j] = synthesizeValue(col, i)
			}
			// 可选列缺失留空：导入侧按 default 填充。
		}
		rows = append(rows, row)
	}
	for v := 0; v < syntheticRowCount; v++ {
		row := make([]string, len(cs.Columns))
		for j, col := range cs.Columns {
			switch {
			case col.Identity:
				if v == 0 {
					row[j] = identityAliasSample
				}
				// 第 2 行留空：演示"留空取批次身份池"。
			case v == 0 || col.Required:
				row[j] = synthesizeValue(col, v)
			}
		}
		rows = append(rows, row)
	}
	// 模板自洽（spec：示例行 MUST 通过导入校验）：合成值与调用方预填一并
	// 检查，宁可生成期报错也不产出违规模板。
	for i, row := range rows {
		for j, col := range cs.Columns {
			if err := checkTemplateCell(col, row[j]); err != nil {
				return nil, fmt.Errorf("batch: 示例行 %d 列 %s: %w", i+1, col.Name, err)
			}
		}
	}
	return rows, nil
}

// synthesizeValue 从列规则合成一个必然通过校验的样例值。variant 区分同列
// 多行的样例差异（仅 string 变体，数值/枚举取确定安全值）。
func synthesizeValue(col Column, variant int) string {
	if len(col.Enum) > 0 {
		return col.Enum[0]
	}
	if col.Default != nil {
		if s, err := renderCell(col, col.Default); err == nil {
			return s
		}
	}
	switch col.Type {
	case "int":
		return strconv.FormatInt(synthesizeInt(col), 10)
	case "number":
		return strconv.FormatFloat(synthesizeNumber(col), 'f', -1, 64)
	case "bool":
		return "true"
	case "array":
		return `["a","b"]`
	case "object":
		return `{"key":"value"}`
	default: // string（类型集合与 skillpkg 单源，此处只剩 string）
		if variant == 0 {
			return col.Name + "-示例"
		}
		return fmt.Sprintf("%s-示例-%d", col.Name, variant+1)
	}
}

// synthesizeInt 取范围内整数：优先下界（向上取整保证在界内），无下界取
// 上界（向下取整），无范围取 1。
func synthesizeInt(col Column) int64 {
	switch {
	case col.Min != nil:
		return int64(math.Ceil(*col.Min))
	case col.Max != nil:
		return int64(math.Floor(*col.Max))
	default:
		return 1
	}
}

func synthesizeNumber(col Column) float64 {
	switch {
	case col.Min != nil:
		return *col.Min
	case col.Max != nil:
		return *col.Max
	default:
		return 1
	}
}

// renderCell 把绑定值渲染为单元格文本：标量直写，array/object 落 JSON
// 字面量（导入侧按声明类型解析 JSON）。
func renderCell(col Column, v any) (string, error) {
	switch t := v.(type) {
	case nil:
		return "", nil
	case string:
		return t, nil
	case json.Number:
		return t.String(), nil
	case bool:
		return strconv.FormatBool(t), nil
	case int:
		return strconv.Itoa(t), nil
	case int64:
		return strconv.FormatInt(t, 10), nil
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), nil
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return "", fmt.Errorf("列 %s 的示例值无法渲染: %w", col.Name, err)
		}
		return string(raw), nil
	}
}

// checkTemplateCell 是示例行的最小自洽检查（类型/必填/枚举/范围）。完整
// 导入校验器（规范化/聚合报错/默认填充，tasks 3.2）归切片 B——本检查只
// 保证"生成的模板示例行必然通过导入校验"这一 spec 承诺的生成侧半边，
// 判定语义与列模型单源，不另立规则。
func checkTemplateCell(col Column, raw string) error {
	v := strings.TrimSpace(raw)
	if v == "" {
		if col.Required {
			return errors.New("必填列不允许为空")
		}
		return nil // 可选列留空：导入侧按 default 填充
	}
	if len(col.Enum) > 0 && !slices.Contains(col.Enum, v) {
		return fmt.Errorf("值 %q 不在枚举 %v 内", v, col.Enum)
	}
	switch col.Type {
	case "string":
	case "int":
		i, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("值 %q 不是合法 int", v)
		}
		return checkNumericRange(col, float64(i))
	case "number":
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fmt.Errorf("值 %q 不是合法 number", v)
		}
		return checkNumericRange(col, f)
	case "bool":
		if _, err := strconv.ParseBool(v); err != nil {
			return fmt.Errorf("值 %q 不是合法 bool", v)
		}
	case "array":
		var a []any
		if err := json.Unmarshal([]byte(v), &a); err != nil {
			return fmt.Errorf("值 %q 不是合法 JSON 数组", v)
		}
	case "object":
		var m map[string]any
		if err := json.Unmarshal([]byte(v), &m); err != nil {
			return fmt.Errorf("值 %q 不是合法 JSON 对象", v)
		}
	default:
		// 类型集合由 skillpkg schema 在入库时强制，此处属防御。
		return fmt.Errorf("未知列类型 %q", col.Type)
	}
	return nil
}

func checkNumericRange(col Column, f float64) error {
	if col.Min != nil && f < *col.Min {
		return fmt.Errorf("值 %v 低于下界 %v", f, *col.Min)
	}
	if col.Max != nil && f > *col.Max {
		return fmt.Errorf("值 %v 高于上界 %v", f, *col.Max)
	}
	return nil
}
