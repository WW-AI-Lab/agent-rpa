// validate_dedup_test.go 覆盖业务键去重与 dry-run 判定（tasks 3.4 完成标准，
// spec parameter-template「业务键去重」「dry-run 放量门槛」五组 scenario）：
// 同批 skipped/键透传/不指定不隐式去重/dry-run 通过放量/失败不放量。
package batch

import "testing"

func pendingRow(id, query string, topN int64) Row {
	return Row{RowID: id, Status: RowPending,
		Inputs: map[string]any{"query": query, "topN": topN}}
}

// TestDedupRowsMarksDuplicateSkipped 覆盖 spec「同批重复业务键标记 skipped」：
// 指定 query 为业务键、两行 query 相同——首行保留 pending，第二行置
// skipped（原因为业务键重复），不入队。
func TestDedupRowsMarksDuplicateSkipped(t *testing.T) {
	rows := DedupRows([]Row{
		pendingRow("1", "laptop", 5),
		pendingRow("2", "laptop", 9),
		pendingRow("3", "phone", 5),
	}, []string{"query"})

	if rows[0].Status != RowPending {
		t.Errorf("首行 Status = %q, want pending（首个保留）", rows[0].Status)
	}
	if rows[1].Status != RowSkipped || rows[1].Reason == "" {
		t.Errorf("重复行 = %+v, want skipped 且 Reason 说明业务键重复", rows[1])
	}
	if rows[2].Status != RowPending {
		t.Errorf("不同键行 Status = %q, want pending", rows[2].Status)
	}
}

// TestDedupRowsBusinessKeyPassthrough 覆盖 spec「业务键透传工作项」的本切片
// 半边：键值写入 Row.BusinessKey（切片 C 映射进 WorkItem.BusinessKey）；
// 组合键分隔符不可碰撞——("a","bc") 与 ("ab","c") 必须是不同键。
func TestDedupRowsBusinessKeyPassthrough(t *testing.T) {
	rows := DedupRows([]Row{
		pendingRow("1", "laptop", 5),
		{RowID: "2", Status: RowPending, Inputs: map[string]any{"query": "a", "topN": int64(1), "category": "bc"}},
		{RowID: "3", Status: RowPending, Inputs: map[string]any{"query": "ab", "topN": int64(1), "category": "c"}},
	}, []string{"query", "category"})

	for i := range rows {
		if rows[i].BusinessKey == "" {
			t.Errorf("行 %s BusinessKey 为空，须随行透传", rows[i].RowID)
		}
	}
	if rows[1].BusinessKey == rows[2].BusinessKey {
		t.Errorf("组合键碰撞: (a,bc) 与 (ab,c) 同键 %q", rows[1].BusinessKey)
	}
	if rows[1].Status != RowPending || rows[2].Status != RowPending {
		t.Error("不同组合键的行不得被去重")
	}
}

func TestDedupRowsBusinessKeyCanonicalCompositeValues(t *testing.T) {
	rows := DedupRows([]Row{
		{RowID: "1", Status: RowPending, Inputs: map[string]any{"query": "a\x1fb", "meta": map[string]any{"x": float64(1), "y": "z"}}},
		{RowID: "2", Status: RowPending, Inputs: map[string]any{"query": "a", "meta": map[string]any{"x": float64(1), "y": "b\x1fz"}}},
		{RowID: "3", Status: RowPending, Inputs: map[string]any{"query": "a\x1fb", "meta": map[string]any{"y": "z", "x": float64(1)}}},
	}, []string{"query", "meta"})
	if rows[0].BusinessKey == rows[1].BusinessKey {
		t.Fatal("键值含旧分隔符时不得发生组合键碰撞")
	}
	if rows[0].BusinessKey != rows[2].BusinessKey || rows[2].Status != RowSkipped {
		t.Errorf("等价 object 不同插入顺序应得稳定同键并去重: row0=%q row2=%q/%s",
			rows[0].BusinessKey, rows[2].BusinessKey, rows[2].Status)
	}
}

// TestDedupRowsNoImplicitDedup 覆盖 spec「未指定业务键不隐式去重」：
// keyColumns 空、两行完全相同——两行都保持 pending、BusinessKey 为空。
func TestDedupRowsNoImplicitDedup(t *testing.T) {
	rows := DedupRows([]Row{
		pendingRow("1", "laptop", 5),
		pendingRow("2", "laptop", 5),
	}, nil)

	for i := range rows {
		if rows[i].Status != RowPending {
			t.Errorf("行 %s Status = %q, want pending（不隐式去重）", rows[i].RowID, rows[i].Status)
		}
		if rows[i].BusinessKey != "" {
			t.Errorf("行 %s BusinessKey = %q, want 空（未指定业务键）", rows[i].RowID, rows[i].BusinessKey)
		}
	}
}

// TestDryRunGateProceeds 覆盖 spec「dry-run 通过后放量」的判定半边：dry-run
// 行全部终态 success → proceed；未全部终态 → wait（执行衔接归切片 C）。
func TestDryRunGateProceeds(t *testing.T) {
	gate := DryRunGate{Rows: 3}

	running := []Row{
		{RowID: "1", Status: RowSuccess},
		{RowID: "2", Status: RowSuccess},
		{RowID: "3", Status: RowRunning},
	}
	if got := gate.Verdict(running); got != DryRunWait {
		t.Errorf("未全部终态 Verdict = %q, want wait", got)
	}

	done := []Row{
		{RowID: "1", Status: RowSuccess},
		{RowID: "2", Status: RowSuccess},
		{RowID: "3", Status: RowSuccess},
	}
	if got := gate.Verdict(done); got != DryRunProceed {
		t.Errorf("全部成功 Verdict = %q, want proceed（放开其余行）", got)
	}
}

// TestDryRunGateStopsOnFailure 覆盖 spec「dry-run 失败不放量」：任一行
// failed → stop（停批等用户处置），即便其余行尚未终态也立即停。
func TestDryRunGateStopsOnFailure(t *testing.T) {
	gate := DryRunGate{}
	rows := []Row{
		{RowID: "1", Status: RowSuccess},
		{RowID: "2", Status: RowFailed, Reason: "断言失败（自愈后仍失败）"},
		{RowID: "3", Status: RowRunning},
	}
	if got := gate.Verdict(rows); got != DryRunStop {
		t.Errorf("含 failed Verdict = %q, want stop（不自动放量）", got)
	}
}

// TestDryRunGateCount 覆盖行数取值：0 取 DefaultDryRunRows；声明超过 3
// 按蓝图 11 §3 的 1–3 行上限收敛；再与总行数取小。
func TestDryRunGateCount(t *testing.T) {
	cases := []struct {
		declared, total, want int
	}{
		{0, 100, DefaultDryRunRows},
		{0, 2, 2},
		{5, 100, 3},
		{5, 2, 2},
		{2, 100, 2},
		{3, 0, 0},
	}
	for _, c := range cases {
		if got := (DryRunGate{Rows: c.declared}).Count(c.total); got != c.want {
			t.Errorf("Count(declared=%d, total=%d) = %d, want %d", c.declared, c.total, got, c.want)
		}
	}
}

func TestDryRunGateDoesNotReleaseOnSkipped(t *testing.T) {
	rows := []Row{
		{RowID: "1", Status: RowSuccess},
		{RowID: "2", Status: RowSkipped, Reason: "业务键重复"},
	}
	if got := (DryRunGate{Rows: 2}).Verdict(rows); got != DryRunStop {
		t.Errorf("含未实际执行的 skipped 行 Verdict = %q, want stop（只允许全 success 放量）", got)
	}
}
