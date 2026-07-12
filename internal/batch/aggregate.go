// aggregate.go 实现结果汇聚统一 schema（batch-parameter-template tasks 5.1；
// spec batch-execution「结果汇聚统一 schema」「批量正常路径零 Token（I-4）」；
// design D12）：行集合 → 统一表（保留列 + 输入列 + output_schema 产出列）
// 与批次 Token 账目（回放/heal 分账）。
//
// 事实单源（design D12）：_heal/_run_id/token 对有 RunID 的行一律经注入的
// RunReader 从 run-model 的 Run 与 HEAL_EVENT 回填，本文件不自建 token/
// 自愈事实存储；Row 冗余字段（Duration/Reason/Outputs）只作行级缺省与
// 产出载体。查询失败显式报错——静默降级会让 I-4 账目断言失真。
//
// 出口脱敏（I-5）：全部字符串单元格（含 _error 原因、嵌套 array/object
// 内的字符串）经注入的 Redact；本包不解引用机密，脱敏器由装配层注入
// （vault.Redactor），缺省恒等。
package batch

import (
	"context"
	"fmt"
	"sort"
	"strconv"
)

// AggregateOptions 是汇聚可选项。
type AggregateOptions struct {
	// Redact 是出口脱敏注入点（装配层接 vault.Redactor）；nil = 恒等。
	Redact func(string) string
	// OutputFields 显式指定产出列集合与顺序（装配层传 output_schema 字段
	// 名，保证全行失败时产出列仍完整呈现）；空则从成功行 Outputs 键并集
	// 按字典序派生。与保留列/输入列同名的字段被跳过，保证表头唯一。
	OutputFields []string
}

// TokenAccount 是批次 Token 账目（spec「批量正常路径零 Token（I-4）」）：
// 回放与自愈分账呈现——正常路径批次 ReplayTokens 可机器断言为 0；heal
// token 只入 HealTokens（HEAL_EVENT 的 Agent 侧计量），不污染回放账目。
type TokenAccount struct {
	ReplayTokens int64
	HealTokens   int64
}

// Result 是汇聚产物：统一表 + Token 账目。Columns 固定列序 = 保留列 +
// 输入列（含 _identity 若列模型有）+ 产出列；每行与 Columns 同键集合
// （缺值为 nil），行序按 RowID 数值序。
type Result struct {
	BatchID string
	Columns []string
	Rows    []map[string]any
	Tokens  TokenAccount
}

// reservedResultColumns 是汇聚表保留列的固定顺序（spec：`_` 前缀与
// output_schema 字段隔离；导出三格式表头同序消费）。
var reservedResultColumns = []string{ColRowID, ColStatus, ColHeal, ColError, ColRunID, ColDuration}

// Aggregate 把批次全部行汇聚为统一表：成功行产出取 Row.Outputs（按
// output_schema），失败/跳过行产出字段为空、_error 承载结构化原因，
// 部分成功共存一表（spec「结果汇聚统一 schema」）。
func Aggregate(ctx context.Context, b *Batch, cs *ColumnSet, rows []Row, runs RunReader, opts AggregateOptions) (*Result, error) {
	redact := opts.Redact
	if redact == nil {
		redact = func(s string) string { return s }
	}
	sorted := sortRowsByRowID(rows)

	used := make(map[string]bool, len(reservedResultColumns)+len(cs.Columns))
	columns := make([]string, 0, len(reservedResultColumns)+len(cs.Columns)+len(opts.OutputFields))
	columns = append(columns, reservedResultColumns...)
	for _, c := range cs.Columns {
		columns = append(columns, c.Name)
	}
	for _, name := range columns {
		used[name] = true
	}
	outCols := outputColumnNames(sorted, opts.OutputFields, used)
	columns = append(columns, outCols...)

	res := &Result{
		BatchID: b.BatchID,
		Columns: columns,
		Rows:    make([]map[string]any, 0, len(sorted)),
	}
	for i := range sorted {
		row := &sorted[i]
		healed := false
		if row.RunID != "" {
			run, err := runs.GetRun(ctx, row.RunID)
			if err != nil {
				return nil, fmt.Errorf("batch: 汇聚回填第 %s 行的 Run %s: %w", row.RowID, row.RunID, err)
			}
			res.Tokens.ReplayTokens += run.TokenCost
			evs, err := runs.ListHealEvents(ctx, row.RunID)
			if err != nil {
				return nil, fmt.Errorf("batch: 汇聚回填第 %s 行的自愈事件: %w", row.RowID, err)
			}
			for _, ev := range evs {
				res.Tokens.HealTokens += ev.TokenCost
			}
			// 存在 HEAL_EVENT 即视为发生过自愈（L1 事件 token 为 0 也算）。
			healed = len(evs) > 0
		}

		cells := make(map[string]any, len(columns))
		cells[ColRowID] = row.RowID
		cells[ColStatus] = string(row.Status)
		cells[ColHeal] = healed
		cells[ColError] = nilIfEmpty(row.Reason)
		cells[ColRunID] = nilIfEmpty(row.RunID)
		cells[ColDuration] = row.Duration.Milliseconds()
		for _, c := range cs.Columns {
			cells[c.Name] = inputCell(row, c)
		}
		for _, name := range outCols {
			var v any
			// 非成功行即使簿记残留 Outputs 也不呈现：产出只对成功行有意义。
			if row.Status == RowSuccess {
				v = row.Outputs[name]
			}
			cells[name] = v
		}
		for k, v := range cells {
			cells[k] = redactValue(v, redact)
		}
		res.Rows = append(res.Rows, cells)
	}
	return res, nil
}

// inputCell 取行的一个输入列单元格：_identity 列优先取 Row.Identity 字段
// （导入规范化把别名提出 Inputs 时的权威载体），Inputs 兜底；缺值为 nil。
func inputCell(row *Row, c Column) any {
	if c.Identity && row.Identity != "" {
		return row.Identity
	}
	if v, ok := row.Inputs[c.Name]; ok {
		return v
	}
	return nil
}

// outputColumnNames 定产出列集合与顺序；used 内已占用的列名跳过，保证
// 统一表列名唯一（保留列以 `_` 前缀天然隔离，输入/输出同名是技能编写
// 问题，这里只保证表结构良构）。
func outputColumnNames(rows []Row, declared []string, used map[string]bool) []string {
	if len(declared) > 0 {
		out := make([]string, 0, len(declared))
		for _, name := range declared {
			if used[name] {
				continue
			}
			used[name] = true
			out = append(out, name)
		}
		return out
	}
	set := make(map[string]bool)
	for i := range rows {
		if rows[i].Status != RowSuccess {
			continue
		}
		for name := range rows[i].Outputs {
			if !used[name] {
				set[name] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// sortRowsByRowID 返回按 RowID 数值序的行副本（RowID 是导入分配的十进制
// 行序字符串，数值序避免 "10" < "2" 的字典序错乱）；不可解析的 RowID 排
// 在数值行之后按字符串序兜底。不改写调用方切片。
func sortRowsByRowID(rows []Row) []Row {
	sorted := append([]Row(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, aok := rowIDValue(sorted[i].RowID)
		b, bok := rowIDValue(sorted[j].RowID)
		switch {
		case aok && bok:
			return a < b
		case aok != bok:
			return aok
		default:
			return sorted[i].RowID < sorted[j].RowID
		}
	})
	return sorted
}

func rowIDValue(id string) (int64, bool) {
	v, err := strconv.ParseInt(id, 10, 64)
	return v, err == nil
}

// nilIfEmpty 把空串归一为 nil：导出侧空值语义单点（CSV/XLSX 空串、JSON null）。
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// redactValue 对单元格值做递归脱敏：字符串经 Redact，array/object 深拷贝
// 后逐元素处理（不改写原始行数据），其余类型原样。
func redactValue(v any, redact func(string) string) any {
	switch x := v.(type) {
	case string:
		return redact(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, vv := range x {
			out[k] = redactValue(vv, redact)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, vv := range x {
			out[i] = redactValue(vv, redact)
		}
		return out
	default:
		return v
	}
}
