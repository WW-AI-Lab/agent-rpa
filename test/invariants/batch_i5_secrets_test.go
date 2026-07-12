// batch_i5_secrets_test.go 守护 batch-parameter-template 的 I-5 运行时半边
// （change 任务 8.3）：模板、错误报告、汇聚与三格式结果导出、失败行重试
// 模板的出口只见 %vault:...% 占位或 _identity 别名，不出现解引用明文。
//
// 零解引用调用边的编译期半边由 batch_isolation_test.go 保证：
// internal/batch 不得 import internal/vault；本文件通过让占位原样穿过完整
// 出口链路，锁定“batch 只透传占位/别名”的运行时语义。
package invariants

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

const (
	batchI5Plaintext   = "batch-i5-SuperSecret-9f7e"
	batchI5Placeholder = "%vault:ecom.login%"
	batchI5Alias       = "acct-ecom-a"
)

// batchI5Columns 构造机密技能派生后的合法列模型：机密不产生输入列，只有
// 普通 io.inputs 与 _identity 身份别名列。
func batchI5Columns() *batch.ColumnSet {
	return &batch.ColumnSet{
		SkillRef: "search@example.com",
		Version:  "1.0.0",
		Columns: []batch.Column{
			{Name: "query", Type: "string", Required: true},
			{Name: batch.ColIdentity, Type: "string", Identity: true,
				Desc: "Vault 身份别名（非机密明文）"},
		},
		Fingerprint: "batch-i5-fixture",
	}
}

func batchI5AssertNoPlaintext(t *testing.T, label string, data []byte) {
	t.Helper()
	if bytes.Contains(data, []byte(batchI5Plaintext)) {
		t.Fatalf("%s 泄漏机密明文 %q", label, batchI5Plaintext)
	}
}

// batchI5AssertMarker 先证明安全替换值/别名在场，避免“输入根本没经过出口”
// 导致的空否定断言。
func batchI5AssertMarker(t *testing.T, label string, data []byte, marker string) {
	t.Helper()
	if !bytes.Contains(data, []byte(marker)) {
		t.Fatalf("%s 未出现安全标记 %q，否定扫描可能空转", label, marker)
	}
}

// batchI5ZipText 解包 XLSX 的全部 OOXML entry，扫描隐藏 sheet、shared
// strings、comments 等全部文本面；只看可见 worksheet 会漏掉 _schema。
func batchI5ZipText(t *testing.T, data []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("打开 XLSX zip 失败: %v", err)
	}
	var out bytes.Buffer
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatalf("打开 XLSX entry %s 失败: %v", f.Name, err)
		}
		_, copyErr := io.Copy(&out, r)
		closeErr := r.Close()
		if copyErr != nil || closeErr != nil {
			t.Fatalf("读取 XLSX entry %s 失败: copy=%v close=%v", f.Name, copyErr, closeErr)
		}
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func batchI5Redactor(calls *int) func(string) string {
	return func(s string) string {
		*calls++
		return strings.ReplaceAll(s, batchI5Plaintext, batchI5Placeholder)
	}
}

// TestBatchI5TemplateSurfacesNoPlaintext 覆盖 CSV/XLSX 模板全文：列形态只
// 有普通输入 + _identity，XLSX 扫描含隐藏 _schema 与 comments 的 zip 全面。
func TestBatchI5TemplateSurfacesNoPlaintext(t *testing.T) {
	cs := batchI5Columns()
	opts := batch.TemplateOptions{ExampleInputs: []map[string]any{{"query": "机械键盘"}}}

	csvData, err := batch.GenerateCSV(cs, opts)
	if err != nil {
		t.Fatalf("GenerateCSV = %v", err)
	}
	batchI5AssertNoPlaintext(t, "CSV 模板", csvData)
	batchI5AssertMarker(t, "CSV 模板", csvData, batch.ColIdentity)
	batchI5AssertMarker(t, "CSV 模板", csvData, batchI5Alias[:len("acct-")])

	xlsxData, err := batch.GenerateXLSX(cs, opts)
	if err != nil {
		t.Fatalf("GenerateXLSX = %v", err)
	}
	xlsxText := batchI5ZipText(t, xlsxData)
	batchI5AssertNoPlaintext(t, "XLSX 模板全部 OOXML", xlsxText)
	batchI5AssertMarker(t, "XLSX 模板全部 OOXML", xlsxText, batch.ColIdentity)
	batchI5AssertMarker(t, "XLSX 模板全部 OOXML", xlsxText, batch.SchemaMarker)
}

// TestBatchI5ErrorReportRedactsPlaintext 直接把明文放入用户原始错误行，证明
// 错误报告出口的 RedactFunc 是有效的最后一道防线。
func TestBatchI5ErrorReportRedactsPlaintext(t *testing.T) {
	cs := batchI5Columns()
	raw := []batch.RawRow{{
		Line:  3,
		RowID: "1",
		Cells: map[string]string{
			"query":           "输入含 " + batchI5Plaintext,
			batch.ColIdentity: batchI5Alias,
		},
	}}
	errs := &batch.RowErrors{Errors: []batch.RowError{{
		Line: 3, RowID: "1", Column: "query",
		Reason: "疑似凭据 " + batchI5Plaintext,
		Raw:    batchI5Plaintext,
	}}}
	calls := 0
	report := batch.ErrorReportCSV(cs, errs, raw, batchI5Redactor(&calls))
	if calls == 0 {
		t.Fatal("错误报告未调用脱敏器")
	}
	batchI5AssertNoPlaintext(t, "CSV 错误报告", report)
	batchI5AssertMarker(t, "CSV 错误报告", report, batchI5Placeholder)
	batchI5AssertMarker(t, "CSV 错误报告", report, batchI5Alias)
}

type batchI5RunReader struct {
	runs map[string]*runmodel.Run
}

func (r batchI5RunReader) GetRun(_ context.Context, id string) (*runmodel.Run, error) {
	if run := r.runs[id]; run != nil {
		return run, nil
	}
	return nil, fmt.Errorf("run %s not found", id)
}

func (batchI5RunReader) ListHealEvents(context.Context, string) ([]*runmodel.HealEvent, error) {
	return nil, nil
}

// TestBatchI5AggregateAndExportsRedactPlaintext 把明文注入 inputs、嵌套
// outputs 与失败原因，经 Aggregate 脱敏后逐一扫描 CSV/XLSX/JSON 出口。
func TestBatchI5AggregateAndExportsRedactPlaintext(t *testing.T) {
	cs := batchI5Columns()
	runs := batchI5RunReader{runs: map[string]*runmodel.Run{
		"run-i5": {RunID: "run-i5", Mode: runmodel.ModeReplay, Status: runmodel.StatusSucceeded},
	}}
	rows := []batch.Row{
		{
			RowID: "1", Status: batch.RowSuccess, RunID: "run-i5",
			Inputs:   map[string]any{"query": "搜索 " + batchI5Plaintext},
			Identity: batchI5Alias,
			Outputs: map[string]any{"detail": map[string]any{
				"note": batchI5Plaintext,
				"tags": []any{"ok", batchI5Plaintext},
			}},
		},
		{
			RowID: "2", Status: batch.RowFailed,
			Inputs:   map[string]any{"query": batchI5Placeholder},
			Identity: batchI5Alias,
			Reason:   "assertion echoed " + batchI5Plaintext,
		},
	}
	calls := 0
	res, err := batch.Aggregate(context.Background(),
		&batch.Batch{BatchID: "batch-i5", SkillRef: cs.SkillRef}, cs, rows, runs,
		batch.AggregateOptions{Redact: batchI5Redactor(&calls), OutputFields: []string{"detail"}})
	if err != nil {
		t.Fatalf("Aggregate = %v", err)
	}
	if calls == 0 {
		t.Fatal("Aggregate 未调用脱敏器")
	}

	csvData := batch.ExportCSV(res)
	jsonData := batch.ExportJSON(res)
	xlsxData, err := batch.ExportXLSX(res)
	if err != nil {
		t.Fatalf("ExportXLSX = %v", err)
	}
	for _, tc := range []struct {
		label string
		data  []byte
	}{
		{label: "CSV 结果导出", data: csvData},
		{label: "JSON 结果导出", data: jsonData},
		{label: "XLSX 结果导出", data: batchI5ZipText(t, xlsxData)},
	} {
		batchI5AssertNoPlaintext(t, tc.label, tc.data)
		batchI5AssertMarker(t, tc.label, tc.data, batchI5Placeholder)
		batchI5AssertMarker(t, tc.label, tc.data, batchI5Alias)
	}
}

// TestBatchI5RetryTemplateOnlyCarriesPlaceholderAndAlias 锁定合法簿记态的重试
// 出口：即使簿记边界被污染为明文，显式脱敏器也必须在写文件前拦截；
// _identity 别名与安全占位仍按原值保留。
func TestBatchI5RetryTemplateRedactsPlaintext(t *testing.T) {
	calls := 0
	data := batch.RetryTemplateCSV(batchI5Columns(), []batch.Row{{
		RowID: "7", Status: batch.RowFailed,
		Inputs:   map[string]any{"query": "retry " + batchI5Plaintext},
		Identity: batchI5Alias,
	}}, batchI5Redactor(&calls))
	if calls == 0 {
		t.Fatal("重试模板未调用脱敏器")
	}
	batchI5AssertNoPlaintext(t, "失败行重试模板", data)
	batchI5AssertMarker(t, "失败行重试模板", data, batchI5Placeholder)
	batchI5AssertMarker(t, "失败行重试模板", data, batchI5Alias)
}
