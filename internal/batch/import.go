// import.go 实现导入解析入口与格式无关的共享逻辑（tasks 3.1，spec
// parameter-template「导入解析与模板漂移检测」，design D6）：注释行忽略、
// 表头对照（退化路径）、未知列判定、行标识分配。格式编解码分别落
// import_csv.go / import_xlsx.go（excelize 只出现在后者，design D10）。
//
// 漂移检测双层（D6）：XLSX 经 `_schema` 指纹精确检测；CSV 或 `_schema`
// 被剥离的 XLSX 退化为表头列集合对照——imported 列 Type 留空走
// ColumnSet.Diff 的退化路径（缺必填列可检出），同名列的类型/枚举漂移
// 由逐行校验（validate.go）兜底。不兼容一律结构化报错（*DriftError /
// *UnknownColumnError），绝不以旧列语义静默执行。
// 全程纯确定性本地计算，零 LLM/Cognition 调用（I-4）。
package batch

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// RawRow 是解析出的一个原始数据行（未校验）。Cells 保留单元格原文
// （含首尾空格），规范化推迟到 ValidateRows——错误报告必须回显用户
// 原始输入（spec「逐行错误报告与增量重传」）。
type RawRow struct {
	// Line 是源文件物理行号（1 起，含表头/注释行计数，错误定位用）。
	Line int
	// RowID 采纳 _row_id 列值（错误报告/重试模板回传场景），该列不存在
	// 或为空时按数据行序 1 起分配十进制字符串（与 Row.RowID 同域）。
	RowID string
	// Cells 是列名 → 单元格原文。只含输入列与 _identity：_row_id 已提取
	// 为 RowID，其余保留列（_status/_error 等）是汇聚出口元数据，导入侧
	// 按定义忽略（保留列不算未知列，见 batch.go ReservedColumns）。
	Cells map[string]string
}

// ParsedImport 是导入解析产物：原始行 + 解析所用列模型。
type ParsedImport struct {
	// Columns 恒为当前 published 版本派生的列模型。XLSX 的 `_schema` 只
	// 作漂移检测锚点：通过兼容性检查后其语义与当前列模型等价，校验统一
	// 以当前 published 为单一真理源（避免旧模板 default 等残留语义）。
	Columns *ColumnSet
	Rows    []RawRow
}

// ParseImport 解析回传的 CSV/XLSX 文件。技能无 published 版本时透传
// *NotPublishedError（ResolvePublished 语义）；模板漂移返回 *DriftError；
// 未知列返回 *UnknownColumnError——三类错误下不产出任何可入队的行。
func ParseImport(ctx context.Context, reader SkillReader, skillRef string, format FileFormat, data []byte) (*ParsedImport, error) {
	current, err := DeriveColumns(ctx, reader, skillRef)
	if err != nil {
		return nil, err
	}
	switch format {
	case FormatCSV:
		header, records, err := parseCSVTable(data)
		if err != nil {
			return nil, err
		}
		if err := checkHeaderDegraded(current, header); err != nil {
			return nil, err
		}
		return &ParsedImport{Columns: current, Rows: assembleRawRows(header, records)}, nil
	case FormatXLSX:
		return parseXLSXImport(current, data)
	default:
		return nil, fmt.Errorf("batch: 不支持的导入格式 %q（仅 csv/xlsx）", format)
	}
}

// rawRecord 是格式编解码层产出的一条数据记录（物理行号 + 单元格序列）。
type rawRecord struct {
	line   int
	fields []string
}

// isCommentRecord 判定规则注释行：首列以 # 开头（蓝图 11 §2，导入 MUST
// 忽略）。容忍前导空格——表格软件编辑后常引入。
func isCommentRecord(fields []string) bool {
	return len(fields) > 0 && strings.HasPrefix(strings.TrimSpace(fields[0]), CommentPrefix)
}

// isEmptyRecord 判定全空行：Excel 导出常带尾部空行，不产生数据行。
func isEmptyRecord(fields []string) bool {
	for _, f := range fields {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}

// trimHeader 规范化表头单元格（去首尾空格）：表头是稳定键对照的锚点，
// 空格差异不应导致未知列误报；数据单元格原文保留、由校验层去空格。
func trimHeader(rec []string) []string {
	out := make([]string, len(rec))
	for i, c := range rec {
		out[i] = strings.TrimSpace(c)
	}
	return out
}

// unknownHeaderColumns 返回既非当前列模型派生、亦非保留列的表头（spec：
// 未知列 MUST 报错而非静默丢弃）。空表头单元格跳过（Excel 尾部空列）。
func unknownHeaderColumns(current *ColumnSet, header []string) []string {
	var unknown []string
	for _, name := range header {
		if name == "" {
			continue
		}
		if current.Column(name) == nil && !ReservedColumns[name] {
			unknown = append(unknown, name)
		}
	}
	return unknown
}

// checkHeaderDegraded 是无 `_schema` 元数据时的表头对照（design D6 退化
// 路径）：先拦未知列（无元数据时"旧模板残留列"与"用户新增列"不可分辨，
// 统一按未知列报错，语义更可操作），再以 Type 留空的列集合走 Diff 检出
// 缺失必填列（模板过期）。
func checkHeaderDegraded(current *ColumnSet, header []string) error {
	if unknown := unknownHeaderColumns(current, header); len(unknown) > 0 {
		return &UnknownColumnError{Columns: unknown}
	}
	imported := make([]Column, 0, len(header))
	for _, name := range header {
		if current.Column(name) != nil {
			imported = append(imported, Column{Name: name})
		}
	}
	if d := current.Diff(imported); d != nil {
		return d
	}
	return nil
}

// assembleRawRows 把数据记录按表头装配为 RawRow：_row_id 提取为行标识
// （空值退回行序分配），输出侧保留列忽略，_identity 保留进 Cells（校验层
// 把它归入 Row.Identity 而非 Inputs）。
func assembleRawRows(header []string, records []rawRecord) []RawRow {
	rows := make([]RawRow, 0, len(records))
	seq := 0
	for _, rec := range records {
		seq++
		id := strconv.Itoa(seq)
		cells := make(map[string]string, len(header))
		for i, name := range header {
			if name == "" || i >= len(rec.fields) {
				continue
			}
			if name == ColRowID {
				if v := strings.TrimSpace(rec.fields[i]); v != "" {
					id = v
				}
				continue
			}
			if ReservedColumns[name] && name != ColIdentity {
				continue
			}
			cells[name] = rec.fields[i]
		}
		rows = append(rows, RawRow{Line: rec.line, RowID: id, Cells: cells})
	}
	return rows
}
