// aggregate_test.go 覆盖 tasks 5.1 的五组完成标准：保留列齐备 / 部分成功 /
// 自愈行标记 / Token 账目断言（I-4）/ 出口脱敏（I-5）。全部依赖 fake
// （fakeRunReader/testSkillDoc）离线运行。
package batch

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// aggTestColumnSet 从共享技能文档构造列模型（secrets 非空时含 _identity 列）。
func aggTestColumnSet(t *testing.T, secrets []string) *ColumnSet {
	t.Helper()
	doc := testSkillDoc(t, "search@example.com", "1.0.0", searchInputs(), secrets,
		map[string]any{"items_count": "int"})
	pkg, err := skillpkg.Parse(doc)
	if err != nil {
		t.Fatalf("解析测试技能文档失败: %v", err)
	}
	return DeriveColumnsFromPackage(pkg, "1.0.0")
}

func aggTestBatch() *Batch {
	return &Batch{BatchID: "batch_test", SkillRef: "search@example.com"}
}

// successRow 构造一个成功行并把 0 Token 的 Run 事实注入 runs。
func successRow(runs *fakeRunReader, rowID, query string) Row {
	runID := "run_" + rowID
	runs.putRun(&runmodel.Run{RunID: runID, Mode: runmodel.ModeReplay, TokenCost: 0,
		Status: runmodel.StatusSucceeded})
	return Row{
		RowID:    rowID,
		Inputs:   map[string]any{"query": query, "topN": int64(10), "category": "digital"},
		Outputs:  map[string]any{"items_count": int64(10)},
		Status:   RowSuccess,
		RunID:    runID,
		Duration: 1500 * time.Millisecond,
	}
}

func TestAggregateReservedColumns(t *testing.T) {
	cs := aggTestColumnSet(t, []string{"login"}) // 含 _identity 列
	runs := newFakeRunReader()
	row := successRow(runs, "1", "无线降噪耳机")
	row.Identity = "acct-a"

	res, err := Aggregate(context.Background(), aggTestBatch(), cs, []Row{row}, runs,
		AggregateOptions{OutputFields: []string{"items_count"}})
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}

	wantCols := []string{ColRowID, ColStatus, ColHeal, ColError, ColRunID, ColDuration,
		"category", "query", "topN", ColIdentity, "items_count"}
	if len(res.Columns) != len(wantCols) {
		t.Fatalf("Columns = %v, want %v", res.Columns, wantCols)
	}
	for i, name := range wantCols {
		if res.Columns[i] != name {
			t.Fatalf("Columns[%d] = %q, want %q（列序 = 保留列+输入列+输出列）", i, res.Columns[i], name)
		}
	}
	got := res.Rows[0]
	checks := map[string]any{
		ColRowID: "1", ColStatus: "success", ColHeal: false,
		ColRunID: "run_1", ColDuration: int64(1500),
		"query": "无线降噪耳机", "topN": int64(10), "category": "digital",
		ColIdentity: "acct-a", "items_count": int64(10),
	}
	for col, want := range checks {
		if got[col] != want {
			t.Errorf("单元格 %s = %v (%T), want %v (%T)", col, got[col], got[col], want, want)
		}
	}
	if got[ColError] != nil {
		t.Errorf("成功行 _error = %v, want nil（成功行为空）", got[ColError])
	}
}

func TestAggregatePartialSuccess(t *testing.T) {
	cs := aggTestColumnSet(t, nil)
	runs := newFakeRunReader()

	var rows []Row
	for i := 1; i <= 8; i++ {
		rows = append(rows, successRow(runs, fmt.Sprintf("%d", i), fmt.Sprintf("商品%d", i)))
	}
	failed := Row{
		RowID:  "9",
		Inputs: map[string]any{"query": "人体工学椅", "topN": int64(5)},
		Status: RowFailed, RunID: "run_9",
		Reason: "assertion: 结果列表为空", Duration: 900 * time.Millisecond,
	}
	runs.putRun(&runmodel.Run{RunID: "run_9", Mode: runmodel.ModeReplay, TokenCost: 0,
		Status: runmodel.StatusFailed})
	skipped := Row{
		RowID:  "10",
		Inputs: map[string]any{"query": "商品1", "topN": int64(10)},
		Status: RowSkipped, Reason: "duplicate business key: 商品1",
	}
	// 乱序输入：断言行序按 RowID 数值序（"10" 不得字典序插在 "2" 前）。
	rows = append([]Row{skipped, failed}, rows...)

	res, err := Aggregate(context.Background(), aggTestBatch(), cs, rows, runs, AggregateOptions{})
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	if len(res.Rows) != 10 {
		t.Fatalf("汇聚行数 = %d, want 10（部分成功共存一表）", len(res.Rows))
	}
	for i, want := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"} {
		if got := res.Rows[i][ColRowID]; got != want {
			t.Fatalf("行序[%d] _row_id = %v, want %s（RowID 数值序）", i, got, want)
		}
	}
	// 产出列从成功行 Outputs 派生（未显式声明 OutputFields）。
	if res.Columns[len(res.Columns)-1] != "items_count" {
		t.Fatalf("末列 = %q, want items_count", res.Columns[len(res.Columns)-1])
	}
	for _, row := range res.Rows {
		switch row[ColStatus] {
		case "success":
			if row["items_count"] == nil || row[ColError] != nil {
				t.Errorf("成功行 %v：产出应齐备且 _error 为空，got items_count=%v _error=%v",
					row[ColRowID], row["items_count"], row[ColError])
			}
		case "failed":
			if row["items_count"] != nil {
				t.Errorf("失败行产出字段应为空，got %v", row["items_count"])
			}
			if row[ColError] != "assertion: 结果列表为空" {
				t.Errorf("失败行 _error = %v, want 结构化原因", row[ColError])
			}
		case "skipped":
			if row["items_count"] != nil || row[ColRunID] != nil {
				t.Errorf("跳过行产出与 _run_id 应为空，got items_count=%v _run_id=%v",
					row["items_count"], row[ColRunID])
			}
			if row[ColError] != "duplicate business key: 商品1" {
				t.Errorf("跳过行 _error = %v, want 结构化原因", row[ColError])
			}
		}
	}
}

func TestAggregateHealMarking(t *testing.T) {
	cs := aggTestColumnSet(t, nil)
	runs := newFakeRunReader()
	plain := successRow(runs, "1", "机械键盘")
	healed := successRow(runs, "2", "无线鼠标")
	// L1 事件 token 为 0 也算发生过自愈；L2 事件带 Agent 侧 heal token。
	runs.putHeal(&runmodel.HealEvent{ID: "heal_1", RunID: healed.RunID,
		Level: runmodel.HealL1, Outcome: runmodel.HealFailed, TokenCost: 0})
	runs.putHeal(&runmodel.HealEvent{ID: "heal_2", RunID: healed.RunID,
		Level: runmodel.HealL2, Outcome: runmodel.HealSucceeded, TokenCost: 800})

	res, err := Aggregate(context.Background(), aggTestBatch(), cs, []Row{plain, healed}, runs,
		AggregateOptions{})
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	if got := res.Rows[0][ColHeal]; got != false {
		t.Errorf("未自愈行 _heal = %v, want false", got)
	}
	if got := res.Rows[1][ColHeal]; got != true {
		t.Errorf("自愈行 _heal = %v, want true（HEAL_EVENT 存在即标记）", got)
	}
	if res.Tokens.HealTokens != 800 {
		t.Errorf("HealTokens = %d, want 800（HealEvent.TokenCost 求和）", res.Tokens.HealTokens)
	}
}

func TestAggregateTokenAccount(t *testing.T) {
	cs := aggTestColumnSet(t, nil)

	t.Run("正常路径批次账目为零", func(t *testing.T) {
		runs := newFakeRunReader()
		rows := []Row{successRow(runs, "1", "a"), successRow(runs, "2", "b"), successRow(runs, "3", "c")}
		res, err := Aggregate(context.Background(), aggTestBatch(), cs, rows, runs, AggregateOptions{})
		if err != nil {
			t.Fatalf("Aggregate: %v", err)
		}
		// I-4 验收抓手：正常路径批次 ReplayTokens 机器断言为 0。
		if res.Tokens.ReplayTokens != 0 || res.Tokens.HealTokens != 0 {
			t.Errorf("Tokens = %+v, want 全零（正常路径零 Token，I-4）", res.Tokens)
		}
	})

	t.Run("含自愈批次分账正确", func(t *testing.T) {
		runs := newFakeRunReader()
		rows := []Row{successRow(runs, "1", "a"), successRow(runs, "2", "b")}
		runs.putHeal(&runmodel.HealEvent{ID: "heal_1", RunID: "run_2",
			Level: runmodel.HealL2, Outcome: runmodel.HealSucceeded, TokenCost: 500})
		runs.putHeal(&runmodel.HealEvent{ID: "heal_2", RunID: "run_2",
			Level: runmodel.HealL3, Outcome: runmodel.HealSucceeded, TokenCost: 250})
		res, err := Aggregate(context.Background(), aggTestBatch(), cs, rows, runs, AggregateOptions{})
		if err != nil {
			t.Fatalf("Aggregate: %v", err)
		}
		// heal token 只入 heal 账目，不污染回放侧计量（分账呈现）。
		if res.Tokens.ReplayTokens != 0 {
			t.Errorf("ReplayTokens = %d, want 0（heal token 不得混入回放账目）", res.Tokens.ReplayTokens)
		}
		if res.Tokens.HealTokens != 750 {
			t.Errorf("HealTokens = %d, want 750", res.Tokens.HealTokens)
		}
	})
}

func TestAggregateRedaction(t *testing.T) {
	const plaintext = "hunter2-secret"
	cs := aggTestColumnSet(t, []string{"login"})
	runs := newFakeRunReader()

	row := successRow(runs, "1", "含 "+plaintext+" 的查询")
	row.Identity = "acct-" + plaintext
	row.Outputs = map[string]any{
		"items_count": int64(3),
		"detail": map[string]any{
			"note": plaintext,
			"tags": []any{plaintext, "ok"},
		},
	}
	failed := Row{RowID: "2", Status: RowFailed,
		Inputs: map[string]any{"query": "q", "topN": int64(1)},
		Reason: "assertion failed: 页面含 " + plaintext}

	redact := func(s string) string { return strings.ReplaceAll(s, plaintext, "%vault:login%") }
	res, err := Aggregate(context.Background(), aggTestBatch(), cs, []Row{row, failed}, runs,
		AggregateOptions{Redact: redact})
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}

	// 全出口扫描：任何单元格（含嵌套 array/object 与 _error）不得残留明文。
	for i, r := range res.Rows {
		for col, v := range r {
			if strings.Contains(cellText(v), plaintext) {
				t.Errorf("行 %d 列 %s 残留明文: %v", i, col, v)
			}
		}
	}
	if got := res.Rows[1][ColError]; got != "assertion failed: 页面含 %vault:login%" {
		t.Errorf("_error 未经脱敏: %v", got)
	}
	// 脱敏是导出侧变换，不得改写簿记行原始数据。
	if row.Outputs["detail"].(map[string]any)["note"] != plaintext {
		t.Errorf("Aggregate 改写了原始行数据: %v", row.Outputs)
	}
}

// TestAggregateRunReadFailure 覆盖事实单源的失败语义：有 RunID 的行查不到
// Run 记录必须显式报错——静默跳过会让 I-4 账目断言失真（design D12）。
func TestAggregateRunReadFailure(t *testing.T) {
	cs := aggTestColumnSet(t, nil)
	runs := newFakeRunReader() // 未注入任何 Run
	row := Row{RowID: "1", Status: RowSuccess, RunID: "run_missing",
		Inputs: map[string]any{"query": "q", "topN": int64(1)}}
	if _, err := Aggregate(context.Background(), aggTestBatch(), cs, []Row{row}, runs,
		AggregateOptions{}); err == nil {
		t.Fatal("Run 记录缺失时 Aggregate 应报错，got nil")
	}
}
