// import_csv.go 实现 CSV 导入编解码（tasks 3.1，spec parameter-template
// 「导入解析与模板漂移检测」）：标准库 encoding/csv，FieldsPerRecord=-1
// 宽松解析——用户在表格软件里增删单元格造成的参差行不该整文件报错，
// 列缺失/多余由表头对照与逐行校验兜底（design Risks「用户改坏模板」）。
//
// 刻意不用 csv.Reader 的 Comment 选项：规则注释行的单元格可能含逗号而被
// 生成侧引号包裹（如 "int(optional,default=10)"），Comment 只识别行首
// 裸 #，会漏掉引号包裹的注释行；改为解析后按首列判定，与 XLSX 侧同一
// 语义（isCommentRecord 单源）。
package batch

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
)

// utf8BOM：Excel 另存 CSV 常带 BOM，不剥会把首个表头名污染成未知列。
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// parseCSVTable 解析 CSV 为表头 + 数据记录：跳过注释行与全空行，第一条
// 非注释记录即表头。行号经 FieldPos 取物理行（引号内换行不错位）。
func parseCSVTable(data []byte) (header []string, records []rawRecord, err error) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, utf8BOM)))
	r.FieldsPerRecord = -1
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("batch: 解析导入 CSV: %w", err)
		}
		line, _ := r.FieldPos(0)
		if isEmptyRecord(rec) || isCommentRecord(rec) {
			continue
		}
		if header == nil {
			header = trimHeader(rec)
			continue
		}
		records = append(records, rawRecord{line: line, fields: rec})
	}
	if header == nil {
		return nil, nil, errors.New("batch: 导入 CSV 未找到表头行")
	}
	return header, records, nil
}
