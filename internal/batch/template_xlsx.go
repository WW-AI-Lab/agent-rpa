// template_xlsx.go 实现 XLSX 模板编解码（tasks 2.2，spec parameter-template
// 「XLSX 模板生成与 _schema 元数据」，design D10）：数据 sheet 在 CSV 语义
// （表头/`#` 注释行/示例行）上叠加数据校验（枚举下拉/数值范围）与列注释
// （规则悬浮说明）；隐藏 _schema sheet 承载 SchemaMeta，是导入侧精确解析
// 与漂移检测的锚点（design D6）。
//
// excelize import 只允许出现在本文件与其测试（design D10 依赖隔离）：
// 语义层（template.go）与其余切片零 OOXML 依赖，新增格式不动语义层。
package batch

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// GenerateXLSX 生成 XLSX 参数模板。与 GenerateCSV 同为纯确定性本地计算
// （I-4），数据 sheet 行语义与 CSV 完全一致。
func GenerateXLSX(cs *ColumnSet, opts TemplateOptions) ([]byte, error) {
	rows, err := templateRows(cs, opts)
	if err != nil {
		return nil, err
	}
	f := excelize.NewFile()
	defer f.Close()
	if err := f.SetSheetName("Sheet1", DataSheetName); err != nil {
		return nil, fmt.Errorf("batch: 初始化数据 sheet: %w", err)
	}
	for i, row := range rows {
		cell, err := excelize.CoordinatesToCellName(1, i+1)
		if err != nil {
			return nil, fmt.Errorf("batch: 定位第 %d 行: %w", i+1, err)
		}
		values := xlsxRowValues(cs, i, row)
		if err := f.SetSheetRow(DataSheetName, cell, &values); err != nil {
			return nil, fmt.Errorf("batch: 写第 %d 行: %w", i+1, err)
		}
	}
	if err := addColumnComments(f, cs); err != nil {
		return nil, err
	}
	if err := addDataValidations(f, cs); err != nil {
		return nil, err
	}
	if err := writeSchemaSheet(f, cs); err != nil {
		return nil, err
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, fmt.Errorf("batch: 序列化 XLSX 模板: %w", err)
	}
	return buf.Bytes(), nil
}

// xlsxRowValues 把行文本转为单元格值：表头/注释行保持文本；示例行按列
// 类型落原生值（int/number/bool），使数据校验与表格软件的数值语义对示例
// 行同样生效（spec：非法值在表格软件中即时可见）。
func xlsxRowValues(cs *ColumnSet, rowIdx int, row []string) []any {
	values := make([]any, len(row))
	for j, cell := range row {
		if rowIdx < 2 {
			values[j] = cell
			continue
		}
		values[j] = typedCell(cs.Columns[j], cell)
	}
	return values
}

// typedCell 按声明类型显式解析，解析失败退回文本（生成期已校验，正常
// 不可达）。
func typedCell(col Column, raw string) any {
	if raw == "" {
		return nil
	}
	switch col.Type {
	case "int":
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return v
		}
	case "number":
		if v, err := strconv.ParseFloat(raw, 64); err == nil {
			return v
		}
	case "bool":
		if v, err := strconv.ParseBool(raw); err == nil {
			return v
		}
	}
	return raw
}

// addColumnComments 在表头单元格挂列注释：悬浮呈现 Column.Rule() 规则与
// desc（spec「列级注释（规则的悬浮说明）」）。
func addColumnComments(f *excelize.File, cs *ColumnSet) error {
	for j, col := range cs.Columns {
		cell, err := excelize.CoordinatesToCellName(j+1, 1)
		if err != nil {
			return fmt.Errorf("batch: 定位列 %s 表头: %w", col.Name, err)
		}
		text := col.Rule()
		if col.Desc != "" {
			text += "\n" + col.Desc
		}
		if err := f.AddComment(DataSheetName, excelize.Comment{
			Cell:      cell,
			Author:    "praxis",
			Paragraph: []excelize.RichTextRun{{Text: text}},
		}); err != nil {
			return fmt.Errorf("batch: 列 %s 注释: %w", col.Name, err)
		}
	}
	return nil
}

// addDataValidations 逐列落数据校验：枚举列下拉、数值范围列 whole/decimal
// 校验；范围覆盖数据区整列（第 3 行起到 XLSX 行上限——模板无法预知用户
// 填多少行）。
func addDataValidations(f *excelize.File, cs *ColumnSet) error {
	for j, col := range cs.Columns {
		dv, err := columnValidation(col, j)
		if err != nil {
			return fmt.Errorf("batch: 列 %s 数据校验: %w", col.Name, err)
		}
		if dv == nil {
			continue
		}
		if err := f.AddDataValidation(DataSheetName, dv); err != nil {
			return fmt.Errorf("batch: 列 %s 数据校验: %w", col.Name, err)
		}
	}
	return nil
}

func columnValidation(col Column, idx int) (*excelize.DataValidation, error) {
	name, err := excelize.ColumnNumberToName(idx + 1)
	if err != nil {
		return nil, err
	}
	sqref := fmt.Sprintf("%s3:%s%d", name, name, excelize.TotalRows)

	if len(col.Enum) > 0 {
		dv := excelize.NewDataValidation(true)
		dv.SetSqref(sqref)
		if err := dv.SetDropList(col.Enum); err != nil {
			return nil, err
		}
		dv.SetError(excelize.DataValidationErrorStyleStop, "枚举外取值",
			"取值必须是: "+strings.Join(col.Enum, ", "))
		return dv, nil
	}
	if (col.Type == "int" || col.Type == "number") && (col.Min != nil || col.Max != nil) {
		dv := excelize.NewDataValidation(true)
		dv.SetSqref(sqref)
		t := excelize.DataValidationTypeDecimal
		if col.Type == "int" {
			t = excelize.DataValidationTypeWhole
		}
		var op excelize.DataValidationOperator
		var f1, f2 float64
		switch {
		case col.Min != nil && col.Max != nil:
			op, f1, f2 = excelize.DataValidationOperatorBetween, *col.Min, *col.Max
		case col.Min != nil:
			op, f1, f2 = excelize.DataValidationOperatorGreaterThanOrEqual, *col.Min, *col.Min
		default:
			op, f1, f2 = excelize.DataValidationOperatorLessThanOrEqual, *col.Max, *col.Max
		}
		if err := dv.SetRange(f1, f2, t, op); err != nil {
			return nil, err
		}
		dv.SetError(excelize.DataValidationErrorStyleStop, "取值越界",
			"取值范围: "+rangeLabel(col.Min, col.Max))
		return dv, nil
	}
	return nil, nil
}

// writeSchemaSheet 写隐藏 _schema sheet：A1 = SchemaMarker（布局版本标记），
// A2 = SchemaMeta JSON（逐列 schema + skill_ref + version + 指纹）。JSON 超出
// OOXML 单元格上限（excelize.TotalCellChars）说明列数异常膨胀，拒绝生成
// 而不是静默截断出损坏元数据。
func writeSchemaSheet(f *excelize.File, cs *ColumnSet) error {
	if _, err := f.NewSheet(SchemaSheetName); err != nil {
		return fmt.Errorf("batch: 建 %s sheet: %w", SchemaSheetName, err)
	}
	raw, err := json.Marshal(cs.Meta())
	if err != nil {
		return fmt.Errorf("batch: 序列化模板元数据: %w", err)
	}
	if len(raw) > excelize.TotalCellChars {
		return fmt.Errorf("batch: 模板元数据 %d 字节超出单元格上限 %d，列数异常",
			len(raw), excelize.TotalCellChars)
	}
	if err := f.SetCellStr(SchemaSheetName, "A1", SchemaMarker); err != nil {
		return fmt.Errorf("batch: 写 %s 标记: %w", SchemaSheetName, err)
	}
	if err := f.SetCellStr(SchemaSheetName, "A2", string(raw)); err != nil {
		return fmt.Errorf("batch: 写 %s 元数据: %w", SchemaSheetName, err)
	}
	if err := f.SetSheetVisible(SchemaSheetName, false); err != nil {
		return fmt.Errorf("batch: 隐藏 %s sheet: %w", SchemaSheetName, err)
	}
	return nil
}

// ReadSchemaSheet 读回 XLSX 模板的 _schema 元数据（往返测试与导入侧复用，
// tasks 2.2/3.1 接缝）。sheet 不存在返回 (nil, false, nil)——CSV 或被剥离
// _schema 的 XLSX 走表头对照退化路径；marker 不符或 JSON 损坏返回错误——
// 有元数据但不可信时绝不静默退化（design D6 不静默原则）。
// 读取语义与导入编解码单源（readImportSchema，import_xlsx.go），生成/导入
// 两侧不各持一套解析规则。
func ReadSchemaSheet(data []byte) (*SchemaMeta, bool, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, false, fmt.Errorf("batch: 打开 XLSX: %w", err)
	}
	defer f.Close()
	meta, ok, err := readImportSchema(f)
	if err != nil || !ok {
		return nil, ok, err
	}
	return &meta, true, nil
}
