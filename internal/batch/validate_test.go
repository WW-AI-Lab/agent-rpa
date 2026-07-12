// validate_test.go 覆盖逐行严格校验与规范化（tasks 3.2 完成标准，spec
// parameter-template「逐行严格校验与规范化」四组 scenario）：类型错/缺必填/
// 默认填充/多行聚合，另覆盖范围越界、去空格转换与 bool/array/object/number
// 的类型转换矩阵（tasks 7.4 校验边界用例）。
package batch

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// parseSearchCSV 经 ParseImport 走完整解析路径拿 RawRow（行号按物理行计，
// 与 spec scenario 的"第 N 行"表述对齐）。
func parseSearchCSV(t *testing.T, csvData string) (*ColumnSet, []RawRow) {
	t.Helper()
	reader := newSearchReader(t)
	parsed, err := ParseImport(context.Background(), reader, testSkill, FormatCSV, []byte(csvData))
	if err != nil {
		t.Fatalf("ParseImport: %v", err)
	}
	return parsed.Columns, parsed.Rows
}

// TestValidateRowsTypeError 覆盖 spec「类型错误行被标记」：topN="abc"
// （声明 int）→ 行号+列+原因标记，该行不产出可入队绑定。
func TestValidateRowsTypeError(t *testing.T) {
	cs, raw := parseSearchCSV(t, `query,topN,category
laptop,abc,digital
`)
	rows, errs := ValidateRows(cs, raw)
	if len(rows) != 0 {
		t.Errorf("不合法行产出了 Row: %+v", rows)
	}
	if errs == nil || len(errs.Errors) != 1 {
		t.Fatalf("errs = %v, want 恰 1 条", errs)
	}
	e := errs.Errors[0]
	if e.Line != 2 || e.Column != "topN" || e.Raw != "abc" {
		t.Errorf("错误 = %+v, want Line=2 Column=topN Raw=abc", e)
	}
}

// TestValidateRowsMissingRequired 覆盖 spec「缺必填行被标记」：query 为空
// （required: true）→ 缺必填错误，不进入批量执行。
func TestValidateRowsMissingRequired(t *testing.T) {
	cs, raw := parseSearchCSV(t, `query,topN,category
,5,digital
`)
	rows, errs := ValidateRows(cs, raw)
	if len(rows) != 0 {
		t.Errorf("缺必填行产出了 Row: %+v", rows)
	}
	if errs == nil || len(errs.Errors) != 1 || errs.Errors[0].Column != "query" {
		t.Fatalf("errs = %v, want query 列缺必填 1 条", errs)
	}
}

// TestValidateRowsDefaultFill 覆盖 spec「可选列空值填充默认值」：topN 空 →
// 绑定 default（原样绑定契约 Default 值，与解释器 validateInputs 的
// `bound[name] = spec.Default` 同语义，design D11）；category 空且无
// default → 不绑定该键。
func TestValidateRowsDefaultFill(t *testing.T) {
	cs, raw := parseSearchCSV(t, `query,topN,category
notebook,,
`)
	rows, errs := ValidateRows(cs, raw)
	if errs != nil {
		t.Fatalf("校验错误: %v", errs)
	}
	if len(rows) != 1 {
		t.Fatalf("行数 = %d, want 1", len(rows))
	}
	if got := rows[0].Inputs["topN"]; !reflect.DeepEqual(got, json.Number("10")) {
		t.Errorf("topN = %[1]v (%[1]T), want default json.Number(10)", got)
	}
	if _, bound := rows[0].Inputs["category"]; bound {
		t.Error("无 default 的可选列空值不得绑定该键")
	}
	if rows[0].Status != RowPending {
		t.Errorf("Status = %q, want pending", rows[0].Status)
	}
}

// TestValidateRowsAggregatesErrors 覆盖 spec「多行多列错误一次聚合」：
// 第 3 行类型错、第 7 行缺必填、第 9 行枚举外——单次校验返回三条错误
// （各含行号/列/原因），合法行不受影响。
func TestValidateRowsAggregatesErrors(t *testing.T) {
	cs, raw := parseSearchCSV(t, `query,topN,category
# string(required),"int(optional,default=10,range=1..50)",string(enum=digital|home|office)
laptop,abc,digital
phone,5,home
tablet,7,office
monitor,9,digital
,10,home
keyboard,3,office
mouse,4,furniture
`)
	rows, errs := ValidateRows(cs, raw)
	if errs == nil || len(errs.Errors) != 3 {
		t.Fatalf("errs = %v, want 恰 3 条一次聚合", errs)
	}
	want := []struct {
		line   int
		column string
	}{{3, "topN"}, {7, "query"}, {9, "category"}}
	for i, w := range want {
		e := errs.Errors[i]
		if e.Line != w.line || e.Column != w.column || e.Reason == "" {
			t.Errorf("错误[%d] = %+v, want Line=%d Column=%s 且原因非空", i, e, w.line, w.column)
		}
	}
	if errs.Truncated {
		t.Error("3 条错误不应触发截断")
	}
	if len(rows) != 4 {
		t.Fatalf("合法行数 = %d, want 4（不受错误行影响）", len(rows))
	}
	for i, wantID := range []string{"2", "3", "4", "6"} {
		if rows[i].RowID != wantID {
			t.Errorf("合法行[%d].RowID = %q, want %q", i, rows[i].RowID, wantID)
		}
	}
}

// TestValidateRowsRangeAndTrim 覆盖范围越界与去空格规范化：topN=99 超出
// range=1..50 被标记；合法行单元格去首尾空格后转换。
func TestValidateRowsRangeAndTrim(t *testing.T) {
	cs, raw := parseSearchCSV(t, `query,topN,category
laptop,99,digital
  phone  , 5 ,home
`)
	rows, errs := ValidateRows(cs, raw)
	if errs == nil || len(errs.Errors) != 1 {
		t.Fatalf("errs = %v, want 范围越界 1 条", errs)
	}
	if e := errs.Errors[0]; e.Column != "topN" || e.Raw != "99" {
		t.Errorf("错误 = %+v, want topN 越界（Raw=99）", e)
	}
	if len(rows) != 1 {
		t.Fatalf("合法行数 = %d, want 1", len(rows))
	}
	if got := rows[0].Inputs["query"]; got != "phone" {
		t.Errorf("query = %q, want 去空格后 phone", got)
	}
	if got, ok := rows[0].Inputs["topN"].(int64); !ok || got != 5 {
		t.Errorf("topN = %[1]v (%[1]T), want int64(5)", rows[0].Inputs["topN"])
	}
}

// TestValidateRowsTypeConversionMatrix 覆盖 bool/array/object/number 的
// 转换语义：产物形态逐类型对齐解释器 typeMatches 的严格分支（design D11
// ——number→float64、array→[]any、object→map[string]any；int/bool 解释器
// 宽容、导入侧更严）；非法字面量逐列标记。
func TestValidateRowsTypeConversionMatrix(t *testing.T) {
	typedInputs := map[string]skillpkg.InputSpec{
		"flag":  {Type: "bool", Required: true},
		"tags":  {Type: "array"},
		"meta":  {Type: "object"},
		"score": {Type: "number"},
	}
	pkg, err := skillpkg.Parse(testSkillDoc(t, "typed@x", "1.0.0", typedInputs, nil, nil))
	if err != nil {
		t.Fatalf("解析技能包: %v", err)
	}
	cs := DeriveColumnsFromPackage(pkg, "1.0.0")

	rows, errs := ValidateRows(cs, []RawRow{{Line: 3, RowID: "1", Cells: map[string]string{
		"flag":  "TRUE", // Excel 布尔导出为大写：大小写不敏感
		"tags":  `["a","b"]`,
		"meta":  `{"k":1}`,
		"score": "3.5",
	}}})
	if errs != nil {
		t.Fatalf("校验错误: %v", errs)
	}
	in := rows[0].Inputs
	if got, ok := in["flag"].(bool); !ok || !got {
		t.Errorf("flag = %[1]v (%[1]T), want bool(true)", in["flag"])
	}
	if got, ok := in["tags"].([]any); !ok || len(got) != 2 || got[0] != "a" {
		t.Errorf("tags = %[1]v (%[1]T), want []any{a b}", in["tags"])
	}
	if got, ok := in["meta"].(map[string]any); !ok || got["k"] != float64(1) {
		t.Errorf("meta = %[1]v (%[1]T), want map[string]any", in["meta"])
	}
	if got, ok := in["score"].(float64); !ok || got != 3.5 {
		t.Errorf("score = %[1]v (%[1]T), want float64(3.5)", in["score"])
	}

	bad, errs := ValidateRows(cs, []RawRow{{Line: 4, RowID: "2", Cells: map[string]string{
		"flag":  "yes",
		"tags":  "not-json",
		"meta":  "[1,2]",
		"score": "abc",
	}}})
	if len(bad) != 0 {
		t.Errorf("非法行产出了 Row: %+v", bad)
	}
	if errs == nil || len(errs.Errors) != 4 {
		t.Fatalf("errs = %v, want 4 列各 1 条", errs)
	}
}

// TestValidateRowsRejectsNonJSONTypeLookalikes 覆盖严格类型边界：Go 解析器会
// 接受 NaN/Inf 为 float64、json.Unmarshal 会把 null 解为 nil slice/map，
// 但三者都不属于契约的 JSON number/array/object，必须在导入期聚合拦截。
func TestValidateRowsRejectsNonJSONTypeLookalikes(t *testing.T) {
	typedInputs := map[string]skillpkg.InputSpec{
		"score": {Type: "number", Required: true},
		"tags":  {Type: "array", Required: true},
		"meta":  {Type: "object", Required: true},
	}
	pkg, err := skillpkg.Parse(testSkillDoc(t, "strict@x", "1.0.0", typedInputs, nil, nil))
	if err != nil {
		t.Fatalf("解析技能包: %v", err)
	}
	cs := DeriveColumnsFromPackage(pkg, "1.0.0")

	rows, errs := ValidateRows(cs, []RawRow{{Line: 2, RowID: "1", Cells: map[string]string{
		"score": "NaN",
		"tags":  "null",
		"meta":  "null",
	}}})
	if len(rows) != 0 {
		t.Errorf("非 JSON 严格类型行产出了绑定: %+v", rows)
	}
	if errs == nil || len(errs.Errors) != 3 {
		t.Fatalf("errs = %v, want 三列错误一次聚合", errs)
	}
}

// TestValidateRowsTruncatesErrorAggregation 覆盖错误上限保护：超过上限后仍
// 完成逐行判定（无非法行混入可入队结果），报告只保留上限条目并明确标记
// Truncated，避免万行坏表把内存/报告无限放大。
func TestValidateRowsTruncatesErrorAggregation(t *testing.T) {
	pkg, err := skillpkg.Parse(testSkillDoc(t, "limit@x", "1.0.0", map[string]skillpkg.InputSpec{
		"query": {Type: "string", Required: true},
	}, nil, nil))
	if err != nil {
		t.Fatalf("解析技能包: %v", err)
	}
	cs := DeriveColumnsFromPackage(pkg, "1.0.0")
	raw := make([]RawRow, MaxRowErrors+7)
	for i := range raw {
		raw[i] = RawRow{Line: i + 2, RowID: fmt.Sprint(i + 1), Cells: map[string]string{"query": ""}}
	}
	rows, errs := ValidateRows(cs, raw)
	if len(rows) != 0 {
		t.Fatalf("非法行混入可入队结果: %d", len(rows))
	}
	if errs == nil || !errs.Truncated || len(errs.Errors) != MaxRowErrors {
		t.Fatalf("errs = %+v, want %d 条且 Truncated=true", errs, MaxRowErrors)
	}
}
