// validate.go 实现逐行严格校验与规范化（tasks 3.2，spec parameter-template
// 「逐行严格校验与规范化」）：类型/必填/范围/枚举逐行校验，合法行规范化
// （去首尾空格、按声明类型转换、可选列空值 default 填充），一次运行聚合
// 全部错误不首错即停（超 MaxRowErrors 截断）。纯确定性本地计算（I-4）。
//
// 与解释器入口校验双层同源（design D11，契约测试见 tasks 8.10）：
//   - 转换产物逐类型对齐 internal/interpreter 的 typeMatches 判定分支——
//     string→string、number→float64、array→[]any、object→map[string]any
//     命中对应严格分支；契约类型 "int"/"bool" 在解释器 typeMatches 中走
//     default 分支宽容通过（其 case 只列 "integer"/"boolean"），导入侧
//     按声明严格转换（int→int64、bool→bool）——更严的一侧在前，
//     "同一行导入通过 ⇒ 解释器校验必通过"方向成立；
//   - default 原样绑定 col.Default（不做二次转换），与解释器 validateInputs
//     的 `bound[name] = spec.Default` 逐字同语义；
//   - Inputs 只含列模型声明的键（表头对照已拦未知列，_identity 入
//     Row.Identity 不入 Inputs），解释器的 Undeclared 拒绝不会触发。
package batch

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ValidateRows 逐行校验并规范化：合法行产出 Row（Status=pending），不合法
// 行只产出错误、绝不产出可入队绑定。全部行错误聚合在一个 *RowErrors 返回
// （无错误时为 nil），合法行不受错误行影响。
func ValidateRows(cs *ColumnSet, raw []RawRow) ([]Row, *RowErrors) {
	var rows []Row
	agg := &RowErrors{}
	for _, rr := range raw {
		inputs := make(map[string]any, len(cs.Columns))
		identity := ""
		rowOK := true
		for _, col := range cs.Columns {
			cell := rr.Cells[col.Name]
			v := strings.TrimSpace(cell)
			if col.Identity {
				// _identity 是身份别名不是输入变量：空值合法（取批次
				// 身份池），别名只透传不解引用（I-5）。
				identity = v
				continue
			}
			if v == "" {
				if col.Required {
					rowOK = false
					appendRowError(agg, RowError{Line: rr.Line, RowID: rr.RowID,
						Column: col.Name, Reason: "缺必填（required 列不允许为空）", Raw: cell})
				} else if col.Default != nil {
					inputs[col.Name] = col.Default
				}
				// Default 为 nil 的可选列空值不绑定该键（与解释器一致）。
				continue
			}
			val, reason := convertCell(col, v)
			if reason != "" {
				rowOK = false
				appendRowError(agg, RowError{Line: rr.Line, RowID: rr.RowID,
					Column: col.Name, Reason: reason, Raw: cell})
				continue
			}
			inputs[col.Name] = val
		}
		if !rowOK {
			continue
		}
		rows = append(rows, Row{
			RowID:    rr.RowID,
			Line:     rr.Line,
			Inputs:   inputs,
			Identity: identity,
			Status:   RowPending,
		})
	}
	if len(agg.Errors) == 0 && !agg.Truncated {
		return rows, nil
	}
	return rows, agg
}

// appendRowError 聚合一条行错误，超 MaxRowErrors 置 Truncated 不再记录
// （行本身仍被判不合法，只是不再膨胀报告，design Risks「错误报告膨胀」）。
func appendRowError(agg *RowErrors, e RowError) {
	if len(agg.Errors) >= MaxRowErrors {
		agg.Truncated = true
		return
	}
	agg.Errors = append(agg.Errors, e)
}

// convertCell 校验并转换一个非空单元格（已去首尾空格）。返回 (值, "") 或
// (nil, 原因)。原因不内嵌原始值——原始值单点承载在 RowError.Raw，报告出口
// 统一脱敏（I-5）。
func convertCell(col Column, v string) (any, string) {
	if len(col.Enum) > 0 && !enumContains(col.Enum, v) {
		return nil, fmt.Sprintf("枚举外取值（允许: %s）", strings.Join(col.Enum, "|"))
	}
	switch col.Type {
	case "string":
		return v, ""
	case "int":
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, "类型错误：期望 int（十进制整数）"
		}
		if reason := checkRange(col, float64(n)); reason != "" {
			return nil, reason
		}
		return n, ""
	case "number":
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, "类型错误：期望 number（十进制数值）"
		}
		// NaN/Inf 虽能被 ParseFloat 接受，却不是 JSON number，后续统一
		// schema 汇聚/JSON 导出也无法编码；严格导入期必须拦截。
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, "类型错误：期望有限 number（不允许 NaN/Inf）"
		}
		if reason := checkRange(col, f); reason != "" {
			return nil, reason
		}
		return f, ""
	case "bool":
		// 大小写不敏感：Excel 布尔单元格导出为 TRUE/FALSE。
		switch {
		case strings.EqualFold(v, "true"):
			return true, ""
		case strings.EqualFold(v, "false"):
			return false, ""
		}
		return nil, "类型错误：期望 bool（true/false，大小写不敏感）"
	case "array":
		var arr []any
		if err := json.Unmarshal([]byte(v), &arr); err != nil || arr == nil {
			return nil, "类型错误：期望 array（JSON 数组字面量）"
		}
		return arr, ""
	case "object":
		var obj map[string]any
		if err := json.Unmarshal([]byte(v), &obj); err != nil || obj == nil {
			return nil, "类型错误：期望 object（JSON 对象字面量）"
		}
		return obj, ""
	}
	// 契约外类型：schema 已在 registry 入库时强制枚举合法，此处与解释器
	// typeMatches 同样宽进（原样字符串绑定），避免与契约演进脱节。
	return v, ""
}

func enumContains(enum []string, v string) bool {
	for _, e := range enum {
		if e == v {
			return true
		}
	}
	return false
}

// checkRange 校验数值范围（约束来自 desc 约定式标注，见 columns.go）。
func checkRange(col Column, f float64) string {
	if (col.Min != nil && f < *col.Min) || (col.Max != nil && f > *col.Max) {
		return fmt.Sprintf("超出范围（允许 range=%s）", rangeLabel(col.Min, col.Max))
	}
	return ""
}
