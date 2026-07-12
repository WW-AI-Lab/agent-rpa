// export_retry.go 实现失败行重试模板（batch-parameter-template tasks 5.3；
// spec batch-execution「导出与失败行重试模板」）：仅 _status == failed 的
// 行 → 与参数模板同构的 CSV（第 1 行表头、第 2 行 `#` 规则注释），可被
// parameter-template 导入侧直接再导入形成重试批次（SC10「部分失败可重试」）。
//
// 与模板生成切片（template*.go）不共享编码代码：同构性由冻结的布局契约
// （format.go 的 CommentPrefix + Column.Rule() 注释形态、蓝图 11 §2 表头/
// 注释行布局）保证，跨切片往返联测归主 agent 汇总（tasks 7.2）。
package batch

import (
	"bytes"
	"encoding/csv"
	"fmt"
)

// retryRowIDRule 是 _row_id 列的规则注释单元格（与 Column.Rule() 的
// type(label) 形态同构；导入侧整行忽略注释，仅供用户理解）。
const retryRowIDRule = "string(原批次行标识，重试导入按此对齐)"

// RetryTemplateCSV 生成失败行重试模板：列 = _row_id + 全部输入列（含
// _identity 若列模型有），数据取行规范化 Inputs 序列化回 CSV 字符串形态
// （cellText，与导入按声明类型解析往返一致）。业务键列属输入列，键值
// 天然保留——重试批次行沿用原业务键，幂等语义跨批次一致。
//
// redact 是出口最后一道防线（daemon 注入 vault.Redactor）；nil 仅适用于已
// 证明只含占位/别名的内部测试。显式参数避免调用方忘记考虑 I-5 出口脱敏。
func RetryTemplateCSV(cs *ColumnSet, rows []Row, redact RedactFunc) []byte {
	if redact == nil {
		redact = func(s string) string { return s }
	}
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)

	header := make([]string, 0, len(cs.Columns)+1)
	header = append(header, ColRowID)
	for _, c := range cs.Columns {
		header = append(header, c.Name)
	}
	writeRetryRecord(cw, header)

	comment := make([]string, 0, len(header))
	comment = append(comment, CommentPrefix+" "+retryRowIDRule)
	for _, c := range cs.Columns {
		comment = append(comment, c.Rule())
	}
	writeRetryRecord(cw, comment)

	record := make([]string, len(header))
	for _, row := range sortRowsByRowID(rows) {
		if row.Status != RowFailed {
			continue
		}
		record[0] = row.RowID
		for i, c := range cs.Columns {
			record[i+1] = redact(cellText(inputCell(&row, c)))
		}
		writeRetryRecord(cw, record)
	}

	cw.Flush()
	if err := cw.Error(); err != nil {
		// bytes.Buffer 不产生写错误；至此失败意味着编码器契约被破坏。
		panic(fmt.Sprintf("batch: 重试模板编码失败: %v", err))
	}
	return buf.Bytes()
}

func writeRetryRecord(cw *csv.Writer, record []string) {
	if err := cw.Write(record); err != nil {
		panic(fmt.Sprintf("batch: 重试模板写记录失败: %v", err))
	}
}
