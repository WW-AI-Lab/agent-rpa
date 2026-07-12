// template_csv.go 实现 CSV 模板编解码的生成半边（tasks 2.1，spec
// parameter-template「CSV 模板生成」，蓝图 11 §2）：标准库 encoding/csv
// 写出表头 + `#` 规则注释行 + 示例行。规则文本内的逗号（如
// int(optional,default=10,range=1..50)）由 CSV 引号规则转义，导入侧
// 标准解析即可还原，不需要私有转义约定。
package batch

import (
	"bytes"
	"encoding/csv"
	"fmt"
)

// GenerateCSV 生成 CSV 参数模板。纯确定性本地计算（I-4）：列模型即全部
// 输入——published 版本解析与列派生已在 DeriveColumns 完成，本函数零
// 外部调用。
func GenerateCSV(cs *ColumnSet, opts TemplateOptions) ([]byte, error) {
	rows, err := templateRows(cs, opts)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.WriteAll(rows); err != nil {
		return nil, fmt.Errorf("batch: 写 CSV 模板: %w", err)
	}
	return buf.Bytes(), nil
}
