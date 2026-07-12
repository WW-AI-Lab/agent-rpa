// export_test.go 覆盖 tasks 5.2 的完成标准：三格式行集合/字段/取值语义
// 一致（CSV/JSON 侧，XLSX 读回对比在 export_xlsx_test.go——excelize 依赖
// 隔离）、WriteExport 流式落盘与 CleanupBatchFiles 按批次清理。
package batch

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// exportTestResult 构造覆盖全部取值形态的汇聚结果：int64/float64/bool/
// array/object 产出、含逗号引号的字符串、失败/跳过行空值——三格式对比的
// 共同数据源。
func exportTestResult(t *testing.T) *Result {
	t.Helper()
	cs := aggTestColumnSet(t, nil)
	runs := newFakeRunReader()
	runs.putRun(&runmodel.Run{RunID: "run_1", Mode: runmodel.ModeReplay, TokenCost: 0,
		Status: runmodel.StatusSucceeded})
	rows := []Row{
		{
			RowID:  "1",
			Inputs: map[string]any{"query": `he said "hi", ok`, "topN": int64(10), "category": "digital"},
			Outputs: map[string]any{
				"items_count": int64(10),
				"score":       float64(0.5),
				"in_stock":    true,
				"tags":        []any{"a", "b"},
				"meta":        map[string]any{"k": "v"},
			},
			Status: RowSuccess, RunID: "run_1", Duration: 1500 * time.Millisecond,
		},
		{
			RowID:  "2",
			Inputs: map[string]any{"query": "机械键盘", "topN": int64(20)},
			Status: RowFailed, Reason: `assertion: 结果列表为空, 详见 "run"`,
		},
		{
			RowID:  "3",
			Inputs: map[string]any{"query": "重复行", "topN": int64(5)},
			Status: RowSkipped, Reason: "duplicate business key",
		},
	}
	res, err := Aggregate(context.Background(), aggTestBatch(), cs, rows, runs, AggregateOptions{})
	if err != nil {
		t.Fatalf("构造汇聚结果失败: %v", err)
	}
	return res
}

// parseExportCSV 读回 CSV 导出为 表头+记录。
func parseExportCSV(t *testing.T, data []byte) ([]string, [][]string) {
	t.Helper()
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatalf("CSV 读回失败: %v", err)
	}
	if len(records) == 0 {
		t.Fatal("CSV 导出为空")
	}
	return records[0], records[1:]
}

// normalizedJSONRows 读回 JSON 导出并把每行归一为 cellText 字符串形态
// （json 数值统一 float64，经 cellText 与 CSV 单元格可逐格对比）。
func normalizedJSONRows(t *testing.T, data []byte, columns []string) [][]string {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatalf("JSON 读回失败: %v", err)
	}
	out := make([][]string, len(rows))
	for i, row := range rows {
		if len(row) != len(columns) {
			t.Fatalf("JSON 行 %d 键数 = %d, want %d（键集合 = Columns）", i, len(row), len(columns))
		}
		record := make([]string, len(columns))
		for j, name := range columns {
			v, ok := row[name]
			if !ok {
				t.Fatalf("JSON 行 %d 缺键 %q", i, name)
			}
			record[j] = cellText(v)
		}
		out[i] = record
	}
	return out
}

func TestExportCSVJSONSemanticParity(t *testing.T) {
	res := exportTestResult(t)

	header, csvRows := parseExportCSV(t, ExportCSV(res))
	if len(header) != len(res.Columns) {
		t.Fatalf("CSV 表头 = %v, want %v", header, res.Columns)
	}
	for i := range res.Columns {
		if header[i] != res.Columns[i] {
			t.Fatalf("CSV 表头[%d] = %q, want %q（保留列+输入列+输出列同序）", i, header[i], res.Columns[i])
		}
	}
	jsonRows := normalizedJSONRows(t, ExportJSON(res), res.Columns)

	if len(csvRows) != len(res.Rows) || len(jsonRows) != len(res.Rows) {
		t.Fatalf("行集合不一致: csv=%d json=%d want=%d", len(csvRows), len(jsonRows), len(res.Rows))
	}
	for i := range res.Rows {
		for j, name := range res.Columns {
			want := cellText(res.Rows[i][name])
			if csvRows[i][j] != want {
				t.Errorf("CSV 行 %d 列 %s = %q, want %q", i, name, csvRows[i][j], want)
			}
			if jsonRows[i][j] != want {
				t.Errorf("JSON 行 %d 列 %s = %q, want %q", i, name, jsonRows[i][j], want)
			}
		}
	}

	// 抽查取值语义锚点：_duration 毫秒整数、_heal bool、空值空串/null。
	var jsonRaw []map[string]any
	if err := json.Unmarshal(ExportJSON(res), &jsonRaw); err != nil {
		t.Fatalf("JSON 读回失败: %v", err)
	}
	if got := jsonRaw[0][ColDuration]; got != float64(1500) {
		t.Errorf("JSON _duration = %v, want 1500（毫秒整数）", got)
	}
	if got := jsonRaw[0][ColHeal]; got != false {
		t.Errorf("JSON _heal = %v (%T), want 原生 bool", got, got)
	}
	if got, present := jsonRaw[1]["items_count"]; !present || got != nil {
		t.Errorf("JSON 失败行产出 = %v, want null", got)
	}
	for j, name := range res.Columns {
		if name == "items_count" && csvRows[1][j] != "" {
			t.Errorf("CSV 失败行产出单元格 = %q, want 空串", csvRows[1][j])
		}
	}
}

func TestWriteExportAndCleanup(t *testing.T) {
	res := exportTestResult(t)
	dir := t.TempDir()

	refs := make([]ExportRef, 0, 3)
	for _, format := range []FileFormat{FormatCSV, FormatXLSX, FormatJSON} {
		path := filepath.Join(dir, ExportFileName(res.BatchID, format))
		if err := WriteExport(res, format, path); err != nil {
			t.Fatalf("WriteExport(%s): %v", format, err)
		}
		refs = append(refs, ExportRef{BatchID: res.BatchID, Format: format, Path: path})
	}
	// 重试模板与另一批次的文件一并落盘：清理必须只删本批次。
	retryPath := filepath.Join(dir, RetryFileName(res.BatchID))
	if err := os.WriteFile(retryPath, RetryTemplateCSV(aggTestColumnSet(t, nil), nil, nil), 0o644); err != nil {
		t.Fatalf("写重试模板: %v", err)
	}
	otherPath := filepath.Join(dir, ExportFileName("batch_other", FormatCSV))
	if err := WriteExport(res, FormatCSV, otherPath); err != nil {
		t.Fatalf("写他批次文件: %v", err)
	}

	// 落盘内容与内存导出逐字节一致（WriteExport 只是流式出口，语义单点）。
	for _, ref := range refs {
		data, err := os.ReadFile(ref.Path)
		if err != nil {
			t.Fatalf("读回 %s: %v", ref.Path, err)
		}
		if len(data) == 0 {
			t.Fatalf("%s 落盘为空", ref.Path)
		}
		switch ref.Format {
		case FormatCSV:
			if !bytes.Equal(data, ExportCSV(res)) {
				t.Error("CSV 落盘内容与内存导出不一致")
			}
		case FormatJSON:
			if !bytes.Equal(data, ExportJSON(res)) {
				t.Error("JSON 落盘内容与内存导出不一致")
			}
		}
	}

	if err := CleanupBatchFiles(dir, res.BatchID); err != nil {
		t.Fatalf("CleanupBatchFiles: %v", err)
	}
	for _, ref := range refs {
		if _, err := os.Stat(ref.Path); !os.IsNotExist(err) {
			t.Errorf("%s 未被清理", ref.Path)
		}
	}
	if _, err := os.Stat(retryPath); !os.IsNotExist(err) {
		t.Errorf("重试模板 %s 未被清理", retryPath)
	}
	if _, err := os.Stat(otherPath); err != nil {
		t.Errorf("他批次文件被误删: %v", err)
	}
	// 幂等：重复清理（文件已不存在）不报错。
	if err := CleanupBatchFiles(dir, res.BatchID); err != nil {
		t.Errorf("重复清理应幂等成功: %v", err)
	}
}
