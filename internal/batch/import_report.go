// import_report.go 实现逐行错误报告与增量重传（tasks 3.3，spec
// parameter-template「逐行错误报告与增量重传」）：报告格式与模板同构
// （表头 + `#` 注释行 + 数据行），数据列布局与模板一致、可被 ParseImport
// 直接再解析——用户修正后原样重传该文件即可；修正行按 RowID 对齐合并进
// 原批次，已通过行不需重提。
package batch

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strings"
)

// RedactFunc 是报告出口脱敏注入点（I-5）：装配层可接 vault.Redactor。
// 缺省（nil）为恒等——本包零解引用调用边，报告只回显用户输入原文与
// %vault:...% 占位，"脱敏"语义是任何出口不出现解引用明文。
type RedactFunc func(string) string

// ErrorReportCSV 生成可下载错误报告：模板数据列 + 追加 `_row_id`（合并
// 对齐标识）与 `_error`（行号/列/原因说明）两个保留列。两列均为保留列，
// 再导入时 _row_id 被采纳为行标识、_error 被忽略，数据列布局与模板一致，
// 故报告文件天然可重传。只输出有错误的行（已通过行无需出现在报告中）。
func ErrorReportCSV(cs *ColumnSet, errs *RowErrors, raw []RawRow, redact RedactFunc) []byte {
	table := errorReportTable(cs, errs, raw, redact)

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.WriteAll(table) // bytes.Buffer 不产生写错误。
	return buf.Bytes()
}

// errorReportTable 构造格式无关的错误报告二维表。CSV/XLSX 共用这一语义核，
// 保证两种报告都与参数模板同构并可直接修正重传。
func errorReportTable(cs *ColumnSet, errs *RowErrors, raw []RawRow, redact RedactFunc) [][]string {
	if redact == nil {
		redact = func(s string) string { return s }
	}
	byRow := map[string][]RowError{}
	if errs != nil {
		for _, e := range errs.Errors {
			byRow[e.RowID] = append(byRow[e.RowID], e)
		}
	}

	header := make([]string, 0, len(cs.Columns)+2)
	for _, c := range cs.Columns {
		header = append(header, c.Name)
	}
	header = append(header, ColRowID, ColError)
	table := [][]string{header}

	comment := make([]string, 0, len(header))
	for i, c := range cs.Columns {
		rule := c.Rule()
		if i == 0 {
			rule = CommentPrefix + " " + rule
		}
		comment = append(comment, rule)
	}
	comment = append(comment, "行标识（勿改，合并对齐用）", "错误说明（修正左侧数据列后原样重传本文件）")
	table = append(table, comment)

	if errs != nil && errs.Truncated {
		// 截断提示走注释行：再导入时被忽略，不破坏重传语义。
		table = append(table, []string{fmt.Sprintf("%s 错误数已达聚合上限 %d，其余被截断，建议分批导入", CommentPrefix, MaxRowErrors)})
	}

	for _, rr := range raw {
		rowErrs, ok := byRow[rr.RowID]
		if !ok {
			continue
		}
		rec := make([]string, 0, len(header))
		for _, c := range cs.Columns {
			rec = append(rec, redact(rr.Cells[c.Name]))
		}
		reasons := make([]string, 0, len(rowErrs))
		for _, e := range rowErrs {
			reasons = append(reasons, fmt.Sprintf("第 %d 行 列 %s: %s", e.Line, e.Column, e.Reason))
		}
		rec = append(rec, rr.RowID, redact(strings.Join(reasons, "；")))
		table = append(table, rec)
	}
	return table
}

// MergeRetry 把修正行合并进原批次（spec：增量重传按行标识对齐）：RowID
// 已存在则原位替换（原失败行重新提交的场景该行本就不在 existing——不合法
// 行不产出 Row，走追加路径），不存在则按修正顺序追加；existing 中未被
// 修正的行原样保留、不需重提。
func MergeRetry(existing []Row, corrected []Row) []Row {
	out := append([]Row(nil), existing...)
	idx := make(map[string]int, len(out))
	for i, r := range out {
		idx[r.RowID] = i
	}
	for _, c := range corrected {
		if i, ok := idx[c.RowID]; ok {
			out[i] = c
			continue
		}
		idx[c.RowID] = len(out)
		out = append(out, c)
	}
	return out
}
