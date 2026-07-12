// export_xlsx.go 实现汇聚结果的 XLSX 编码（batch-parameter-template tasks
// 5.2；design D10）：excelize 依赖只允许出现在本文件（模板侧另有其编解码
// 文件），语义层（aggregate.go/export.go）零 OOXML 依赖。
//
// 取值语义与 CSV 对齐：数值列写原生数值单元格（用户可直接排序/筛选），
// bool 与复合值写 cellString 文本形态——读回的字符串形态与 CSV 逐格一致
// （三格式语义一致的机器可验证锚点）。
package batch

import (
	"fmt"
	"io"

	"github.com/xuri/excelize/v2"
)

// ResultSheetName 是结果导出工作表名。
const ResultSheetName = "result"

// ExportXLSX 把汇聚结果编码为 XLSX 字节（行集合/字段/取值语义与 CSV/JSON
// 一致，spec「三格式导出语义一致」）。
func ExportXLSX(res *Result) ([]byte, error) {
	f, err := buildResultXLSX(res)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, fmt.Errorf("batch: XLSX 导出编码失败: %w", err)
	}
	return buf.Bytes(), nil
}

// writeResultXLSX 是 WriteExport 的 XLSX 分支（export.go 经本函数流出，
// 不触 excelize 类型）。
func writeResultXLSX(res *Result, w io.Writer) error {
	f, err := buildResultXLSX(res)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Write(w)
}

func buildResultXLSX(res *Result) (*excelize.File, error) {
	f := excelize.NewFile()
	if err := f.SetSheetName(f.GetSheetName(0), ResultSheetName); err != nil {
		f.Close()
		return nil, fmt.Errorf("batch: XLSX 结果表初始化: %w", err)
	}
	for c, name := range res.Columns {
		if err := setResultCell(f, c, 0, name); err != nil {
			f.Close()
			return nil, err
		}
	}
	for r, row := range res.Rows {
		for c, name := range res.Columns {
			v := row[name]
			if v == nil {
				// 空值不落单元格：读回为空串，与 CSV 空串语义一致。
				continue
			}
			if err := setResultCell(f, c, r+1, v); err != nil {
				f.Close()
				return nil, err
			}
		}
	}
	return f, nil
}

// setResultCell 写第 col 列、第 row 行（0 起）单元格：int64/float64 保持
// 原生数值单元格，其余（含 bool/array/object）写 cellText 文本，保证读回
// 字符串形态与 CSV 逐格一致。
func setResultCell(f *excelize.File, col, row int, v any) error {
	cell, err := excelize.CoordinatesToCellName(col+1, row+1)
	if err != nil {
		return fmt.Errorf("batch: XLSX 单元格坐标 (%d,%d): %w", col, row, err)
	}
	switch x := v.(type) {
	case int64:
		err = f.SetCellValue(ResultSheetName, cell, x)
	case int:
		err = f.SetCellValue(ResultSheetName, cell, x)
	case float64:
		err = f.SetCellValue(ResultSheetName, cell, x)
	default:
		err = f.SetCellStr(ResultSheetName, cell, cellText(v))
	}
	if err != nil {
		return fmt.Errorf("batch: XLSX 写单元格 %s: %w", cell, err)
	}
	return nil
}
