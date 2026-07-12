// export_xlsx_test.go 覆盖 tasks 5.2 的 XLSX 侧：excelize 读回与 CSV 逐格
// 对比（三格式语义一致的机器可验证锚点）。excelize 依赖与 export_xlsx.go
// 同名配对隔离，语义层与其余测试零 OOXML 依赖。
package batch

import (
	"bytes"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestExportXLSXParityWithCSV(t *testing.T) {
	res := exportTestResult(t)

	data, err := ExportXLSX(res)
	if err != nil {
		t.Fatalf("ExportXLSX: %v", err)
	}
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("XLSX 读回失败: %v", err)
	}
	defer f.Close()
	xlsxRows, err := f.GetRows(ResultSheetName)
	if err != nil {
		t.Fatalf("读 %s 表失败: %v", ResultSheetName, err)
	}

	header, csvRows := parseExportCSV(t, ExportCSV(res))
	if len(xlsxRows) != len(csvRows)+1 {
		t.Fatalf("XLSX 行数 = %d, want %d（表头+数据行）", len(xlsxRows), len(csvRows)+1)
	}
	// GetRows 会裁掉行尾空单元格，补齐到表头宽度后逐格对比。
	pad := func(row []string) []string {
		for len(row) < len(header) {
			row = append(row, "")
		}
		return row
	}
	got := pad(xlsxRows[0])
	for j := range header {
		if got[j] != header[j] {
			t.Fatalf("XLSX 表头[%d] = %q, want %q", j, got[j], header[j])
		}
	}
	for i, csvRow := range csvRows {
		got := pad(xlsxRows[i+1])
		for j := range header {
			if got[j] != csvRow[j] {
				t.Errorf("XLSX 行 %d 列 %s = %q, CSV = %q（取值语义须一致）",
					i, header[j], got[j], csvRow[j])
			}
		}
	}
}
