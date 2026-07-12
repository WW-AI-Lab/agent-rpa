// import_report_test.go 覆盖错误报告与增量重传（tasks 3.3 完成标准，spec
// parameter-template「逐行错误报告与增量重传」三组 scenario）：报告生成可
// 修正重传（3 个错误行 → 报告 → 修正 → 再导入合并，原合法行不重提）/
// 合并语义/报告出口 RedactFunc 生效。
package batch

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// TestErrorReportCorrectAndRetry 覆盖 spec「错误报告可下载且可修正重传」
// 全闭环：一次导入 3 个错误行 → 报告含行号/列/原因/原始内容 → 用户只改
// 错误单元格后原样重传报告文件 → ParseImport 再解析（同构性）→ 校验通过
// → MergeRetry 按 RowID 合并进原批次，原合法行无需重提。
func TestErrorReportCorrectAndRetry(t *testing.T) {
	reader := newSearchReader(t)
	ctx := context.Background()
	first, err := ParseImport(ctx, reader, testSkill, FormatCSV, []byte(`query,topN,category
laptop,abc,digital
phone,5,home
,7,office
tablet,4,furniture
`))
	if err != nil {
		t.Fatalf("首次 ParseImport: %v", err)
	}
	okRows, errs := ValidateRows(first.Columns, first.Rows)
	if len(okRows) != 1 || errs == nil || len(errs.Errors) != 3 {
		t.Fatalf("首次校验 = (%d 合法, %v), want 1 合法 + 3 错误", len(okRows), errs)
	}

	report := string(ErrorReportCSV(first.Columns, errs, first.Rows, nil))
	for _, want := range []string{ColRowID, ColError, CommentPrefix, "第 2 行", "topN", "abc", "furniture"} {
		if !strings.Contains(report, want) {
			t.Errorf("报告缺少 %q：\n%s", want, report)
		}
	}
	if strings.Contains(report, "phone") {
		t.Error("已通过行不应出现在错误报告中")
	}

	// 模拟用户只修正错误单元格，_row_id/_error 列与布局原样保留（报告
	// 数据列序 = 列模型序：category,query,topN）。
	corrected := strings.NewReplacer(
		"abc", "9", // 行 1：topN 类型错 → 9
		"office,,7,3", "office,pad,7,3", // 行 3：补必填 query
		"furniture", "home", // 行 4：category 改回枚举内
	).Replace(report)
	retry, err := ParseImport(ctx, reader, testSkill, FormatCSV, []byte(corrected))
	if err != nil {
		t.Fatalf("重传 ParseImport（报告必须与模板同构可再解析）: %v", err)
	}
	if len(retry.Rows) != 3 {
		t.Fatalf("重传行数 = %d, want 3（只重提错误行）", len(retry.Rows))
	}
	for i, wantID := range []string{"1", "3", "4"} {
		if retry.Rows[i].RowID != wantID {
			t.Errorf("重传行[%d].RowID = %q, want %q（_row_id 列被采纳对齐）", i, retry.Rows[i].RowID, wantID)
		}
	}
	fixedRows, verrs := ValidateRows(retry.Columns, retry.Rows)
	if verrs != nil {
		t.Fatalf("修正后仍有校验错误: %v", verrs)
	}

	merged := MergeRetry(okRows, fixedRows)
	if len(merged) != 4 {
		t.Fatalf("合并后行数 = %d, want 4", len(merged))
	}
	byID := map[string]Row{}
	for _, r := range merged {
		byID[r.RowID] = r
	}
	if got, ok := byID["1"].Inputs["topN"].(int64); !ok || got != 9 {
		t.Errorf("行 1 topN = %v, want 修正后 int64(9)", byID["1"].Inputs["topN"])
	}
	if byID["2"].Inputs["query"] != "phone" {
		t.Errorf("原合法行 2 = %+v, want 原样保留", byID["2"])
	}
	if byID["3"].Inputs["query"] != "pad" || byID["4"].Inputs["category"] != "home" {
		t.Errorf("修正行未合并: 行3=%+v 行4=%+v", byID["3"], byID["4"])
	}
}

// TestErrorReportXLSXCorrectAndRetry 覆盖“格式与模板同构”的 XLSX 半边：报告
// 保留隐藏 `_schema`，只含错误行；用户修正后直接回传 ParseImport，RowID
// 保持不变并通过严格校验。
func TestErrorReportXLSXCorrectAndRetry(t *testing.T) {
	reader := newSearchReader(t)
	ctx := context.Background()
	first, err := ParseImport(ctx, reader, testSkill, FormatCSV, []byte(`query,topN,category
laptop,abc,digital
phone,5,home
`))
	if err != nil {
		t.Fatalf("首次 ParseImport: %v", err)
	}
	_, errs := ValidateRows(first.Columns, first.Rows)
	if errs == nil || len(errs.Errors) != 1 {
		t.Fatalf("首次校验错误 = %v, want 1", errs)
	}
	report, err := ErrorReportXLSX(first.Columns, errs, first.Rows, nil)
	if err != nil {
		t.Fatalf("ErrorReportXLSX: %v", err)
	}
	meta, ok, err := ReadSchemaSheet(report)
	if err != nil || !ok || meta.Fingerprint != first.Columns.Fingerprint {
		t.Fatalf("报告 _schema = (%+v, %v, %v), want 隐藏精确元数据", meta, ok, err)
	}

	f, err := excelize.OpenReader(bytes.NewReader(report))
	if err != nil {
		t.Fatalf("打开报告: %v", err)
	}
	dataSheet := ""
	for _, name := range f.GetSheetList() {
		if name != SchemaSheetName {
			dataSheet = name
			break
		}
	}
	// 列模型按 category,query,topN 排序，报告第 3 行是唯一错误行。
	if err := f.SetCellStr(dataSheet, "C3", "9"); err != nil {
		t.Fatalf("修正 topN: %v", err)
	}
	fixed, err := f.WriteToBuffer()
	f.Close()
	if err != nil {
		t.Fatalf("写修正报告: %v", err)
	}

	retry, err := ParseImport(ctx, reader, testSkill, FormatXLSX, fixed.Bytes())
	if err != nil {
		t.Fatalf("修正报告重传: %v", err)
	}
	rows, verrs := ValidateRows(retry.Columns, retry.Rows)
	if verrs != nil || len(rows) != 1 || rows[0].RowID != "1" || rows[0].Inputs["topN"] != int64(9) {
		t.Fatalf("重传校验 = (rows=%+v, errs=%v), want RowID=1 topN=9", rows, verrs)
	}
}

// TestMergeRetrySemantics 覆盖合并语义本体：同 RowID 原位替换（顺序保持）、
// 新 RowID 追加、existing 不被修改方影响。
func TestMergeRetrySemantics(t *testing.T) {
	existing := []Row{
		{RowID: "1", Status: RowPending, Inputs: map[string]any{"query": "old"}},
		{RowID: "2", Status: RowPending, Inputs: map[string]any{"query": "keep"}},
	}
	merged := MergeRetry(existing, []Row{
		{RowID: "1", Status: RowPending, Inputs: map[string]any{"query": "new"}},
		{RowID: "9", Status: RowPending, Inputs: map[string]any{"query": "added"}},
	})
	if len(merged) != 3 {
		t.Fatalf("合并后行数 = %d, want 3", len(merged))
	}
	if merged[0].RowID != "1" || merged[0].Inputs["query"] != "new" {
		t.Errorf("行 1 = %+v, want 原位替换为 new", merged[0])
	}
	if merged[1].RowID != "2" || merged[1].Inputs["query"] != "keep" {
		t.Errorf("行 2 = %+v, want 原样保留", merged[1])
	}
	if merged[2].RowID != "9" {
		t.Errorf("行 3 = %+v, want 追加 RowID=9", merged[2])
	}
	if existing[0].Inputs["query"] != "old" {
		t.Error("MergeRetry 不得原地修改 existing 切片")
	}
}

// TestErrorReportRedact 覆盖 spec「错误报告脱敏」：注入 RedactFunc 后报告
// 出口不出现被脱敏值；缺省（nil）恒等回显用户原文，%vault:...% 占位保持
// 原样（本包零解引用，I-5）。
func TestErrorReportRedact(t *testing.T) {
	reader := newSearchReader(t)
	parsed, err := ParseImport(context.Background(), reader, testSkill, FormatCSV, []byte(`query,topN,category
secret-token-abc123,abc,digital
%vault:ecom-x.login%,def,home
`))
	if err != nil {
		t.Fatalf("ParseImport: %v", err)
	}
	_, errs := ValidateRows(parsed.Columns, parsed.Rows)
	if errs == nil {
		t.Fatal("构造行应产生校验错误")
	}

	plain := string(ErrorReportCSV(parsed.Columns, errs, parsed.Rows, nil))
	if !strings.Contains(plain, "%vault:ecom-x.login%") {
		t.Error("缺省报告应保持 vault 占位原样")
	}

	redacted := string(ErrorReportCSV(parsed.Columns, errs, parsed.Rows, func(s string) string {
		if strings.Contains(s, "secret-token") {
			return "[REDACTED]"
		}
		return s
	}))
	if strings.Contains(redacted, "secret-token-abc123") {
		t.Error("注入 RedactFunc 后报告仍出现被脱敏值")
	}
	if !strings.Contains(redacted, "[REDACTED]") {
		t.Error("RedactFunc 替换值未出现在报告中")
	}
}
