// import_report_xlsx.go 实现 XLSX 错误报告（tasks 3.3）：与 XLSX 参数模板
// 同构（表头/规则注释/隐藏 `_schema`），用户只修正错误单元格后即可直接
// 回传 ParseImport。excelize 依赖仍隔离在 XLSX 编解码文件内（design D10）。
package batch

import (
	"fmt"

	"github.com/xuri/excelize/v2"
)

// ErrorReportXLSX 生成可下载的 XLSX 错误报告。数据区只含错误行；
// `_row_id` 用于增量合并，`_error` 再导入时作为保留列忽略。
func ErrorReportXLSX(cs *ColumnSet, errs *RowErrors, raw []RawRow, redact RedactFunc) ([]byte, error) {
	f := excelize.NewFile()
	defer f.Close()

	sheet := f.GetSheetName(0)
	for i, row := range errorReportTable(cs, errs, raw, redact) {
		// 全部按字符串写入，避免表格库把原始错误内容自动改型；修正后的值
		// 在再次导入时按 `_schema` / 当前列模型做严格转换。
		for j, value := range row {
			columnCell, err := excelize.CoordinatesToCellName(j+1, i+1)
			if err != nil {
				return nil, fmt.Errorf("batch: 错误报告 XLSX 单元格坐标: %w", err)
			}
			if err := f.SetCellStr(sheet, columnCell, value); err != nil {
				return nil, fmt.Errorf("batch: 写错误报告 XLSX %s: %w", columnCell, err)
			}
		}
	}
	if err := writeSchemaSheet(f, cs); err != nil {
		return nil, err
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, fmt.Errorf("batch: 写错误报告 XLSX: %w", err)
	}
	return buf.Bytes(), nil
}
