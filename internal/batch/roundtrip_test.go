// roundtrip_test.go 是跨切片联测（tasks 7.2 主 agent 汇总职责）：
//   - 2.1↔3.1 模板往返自洽：生成的 CSV/XLSX 模板（未修改示例行）回传导入，
//     全部示例行通过解析与逐行校验（spec「示例行通过自身导入校验」）；
//   - 5.3↔3.1 重试模板再导入：失败行重试模板可被导入侧直接再导入形成重试
//     批次，行标识与业务键沿用（spec「失败行重试模板闭环」）。
package batch

import (
	"context"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// roundtripReader 构造含 published 版本的 fake registry（含机密技能变体）。
func roundtripReader(t *testing.T, secrets []string) *fakeSkillReader {
	t.Helper()
	reader := newFakeSkillReader()
	reader.add(testSkill, "1.0.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.0.0", searchInputs(), secrets, nil))
	return reader
}

// TestTemplateRoundtripCSV 覆盖「模板生成 → 导入」CSV 往返：示例行全过。
func TestTemplateRoundtripCSV(t *testing.T) {
	ctx := context.Background()
	reader := roundtripReader(t, nil)
	cs, err := DeriveColumns(ctx, reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}
	doc, err := GenerateCSV(cs, TemplateOptions{
		ExampleInputs: []map[string]any{{"query": "无线降噪耳机", "topN": 10, "category": "digital"}},
	})
	if err != nil {
		t.Fatalf("GenerateCSV: %v", err)
	}

	parsed, err := ParseImport(ctx, reader, testSkill, FormatCSV, doc)
	if err != nil {
		t.Fatalf("模板回传导入失败: %v", err)
	}
	if len(parsed.Rows) == 0 {
		t.Fatal("模板示例行未被解析出任何数据行")
	}
	rows, verrs := ValidateRows(parsed.Columns, parsed.Rows)
	if verrs != nil {
		t.Fatalf("示例行未通过自身导入校验（违反模板自洽）: %v", verrs.Errors)
	}
	if len(rows) != len(parsed.Rows) {
		t.Errorf("校验通过行 = %d, want %d", len(rows), len(parsed.Rows))
	}
	// 预填行规范化后语义还原：topN 声明 int，绑定值必须是整数形态。
	if got := rows[0].Inputs["query"]; got != "无线降噪耳机" {
		t.Errorf("预填 query 往返 = %v", got)
	}
}

// TestTemplateRoundtripXLSX 覆盖 XLSX 往返：经 `_schema` 精确解析路径，
// 示例行全过；机密技能变体 _identity 别名入 Row.Identity 不入 Inputs。
func TestTemplateRoundtripXLSX(t *testing.T) {
	ctx := context.Background()
	reader := roundtripReader(t, []string{"%vault:ecom-x.login%"})
	cs, err := DeriveColumns(ctx, reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}
	doc, err := GenerateXLSX(cs, TemplateOptions{})
	if err != nil {
		t.Fatalf("GenerateXLSX: %v", err)
	}

	parsed, err := ParseImport(ctx, reader, testSkill, FormatXLSX, doc)
	if err != nil {
		t.Fatalf("XLSX 模板回传导入失败: %v", err)
	}
	rows, verrs := ValidateRows(parsed.Columns, parsed.Rows)
	if verrs != nil {
		t.Fatalf("XLSX 示例行未通过自身导入校验: %v", verrs.Errors)
	}
	var aliasSeen bool
	for _, r := range rows {
		if _, ok := r.Inputs[ColIdentity]; ok {
			t.Errorf("行 %s 的 _identity 进入 Inputs（应归 Row.Identity）", r.RowID)
		}
		if r.Identity != "" {
			aliasSeen = true
		}
	}
	if !aliasSeen {
		t.Error("XLSX 示例行未携带 _identity 别名样例")
	}
}

// TestRetryTemplateReimportRoundtrip 覆盖「失败行重试模板导出 → 再导入」
// 闭环：仅 failed 行、行标识/业务键沿用、再导入通过校验形成重试批次。
func TestRetryTemplateReimportRoundtrip(t *testing.T) {
	ctx := context.Background()
	reader := roundtripReader(t, nil)
	cs, err := DeriveColumns(ctx, reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}

	rows := []Row{
		{RowID: "1", Status: RowSuccess, Inputs: map[string]any{"query": "机械键盘", "topN": int64(20), "category": "office"}},
		{RowID: "2", Status: RowFailed, Reason: "assertion: 结果列表为空",
			Inputs: map[string]any{"query": "人体工学椅", "topN": int64(5), "category": "home"}},
		{RowID: "3", Status: RowSkipped, Reason: "业务键重复",
			Inputs: map[string]any{"query": "机械键盘", "topN": int64(20), "category": "office"}},
		{RowID: "4", Status: RowFailed, Reason: "回放失败",
			Inputs: map[string]any{"query": "显示器支架", "topN": int64(3), "category": "office"}},
	}
	retry := RetryTemplateCSV(cs, rows, nil)

	parsed, err := ParseImport(ctx, reader, testSkill, FormatCSV, retry)
	if err != nil {
		t.Fatalf("重试模板再导入失败: %v", err)
	}
	if len(parsed.Rows) != 2 {
		t.Fatalf("重试批次行数 = %d, want 2（仅 failed 行）", len(parsed.Rows))
	}
	// 行标识沿用：_row_id 列被导入侧采纳，跨批次幂等语义一致（R13）。
	if parsed.Rows[0].RowID != "2" || parsed.Rows[1].RowID != "4" {
		t.Errorf("重试行标识 = %s/%s, want 2/4（沿用原 _row_id）",
			parsed.Rows[0].RowID, parsed.Rows[1].RowID)
	}

	revalidated, verrs := ValidateRows(parsed.Columns, parsed.Rows)
	if verrs != nil {
		t.Fatalf("重试模板行未通过校验: %v", verrs.Errors)
	}
	// 业务键沿用：同列组合在重试批次上产生与原批次一致的键值。
	orig := DedupRows([]Row{rows[1], rows[3]}, []string{"query"})
	redo := DedupRows(revalidated, []string{"query"})
	for i := range redo {
		if redo[i].BusinessKey != orig[i].BusinessKey {
			t.Errorf("行 %s 业务键 = %q, want %q（沿用原键）",
				redo[i].RowID, redo[i].BusinessKey, orig[i].BusinessKey)
		}
	}
	if got := revalidated[0].Inputs["topN"]; got != int64(5) {
		t.Errorf("重试行 topN 往返 = %v (%T), want int64(5)", got, got)
	}
}
