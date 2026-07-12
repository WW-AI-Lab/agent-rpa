// validate_dryrun.go 实现 dry-run 放量门槛的纯判定逻辑（tasks 3.4，spec
// parameter-template「dry-run 放量门槛」，design D7）：前 N 行验证技能
// 仍有效，全部成功才放开全量；失败不自动放量，停批等用户处置。执行
// 衔接（下发流控）归切片 C，本文件只做行状态 → 判定的映射。
package batch

// DryRunVerdict 是 dry-run 阶段判定结果。
type DryRunVerdict string

const (
	// DryRunProceed dry-run 行全部成功，放开其余行下发。
	DryRunProceed DryRunVerdict = "proceed"
	// DryRunStop 有行最终失败（含触发自愈仍失败），批次停在 dry-run
	// 阶段产出失败报告，等待用户处置（修正后重试或放弃），不自动放量。
	DryRunStop DryRunVerdict = "stop"
	// DryRunWait 尚有行未到终态，继续等待。
	DryRunWait DryRunVerdict = "wait"
)

// DryRunGate 是 dry-run 声明。Rows<=0 取包内保守缺省 DefaultDryRunRows
// （design Open Questions 初值 3，蓝图 11 §3「先跑 1–3 行」）。
type DryRunGate struct {
	Rows int
}

const maxDryRunRows = 3

// Count 返回实际 dry-run 行数：声明值（或缺省）与批次总行数取小。
func (g DryRunGate) Count(totalRows int) int {
	if totalRows <= 0 {
		return 0
	}
	n := g.Rows
	if n <= 0 {
		n = DefaultDryRunRows
	}
	// 蓝图 11 §3 / spec 把 dry-run 明确限定为前 1–3 行；调用方声明更大
	// 数字时取保守上限，不得把 dry-run 偷偷扩成大批执行。
	if n > maxDryRunRows {
		n = maxDryRunRows
	}
	if n > totalRows {
		n = totalRows
	}
	return n
}

// Verdict 依 dry-run 行的簿记状态判定：任一终态非 success → 停批；未完成 →
// 等待；只有全部 success 才放量。业务键去重产生的 skipped 行应由切片 C
// 在选择 dry-run 行时排除；若误传进本判定，作为终态非成功安全停批，绝不
// 在未实际成功 N 行时放量。dry-run 行结果计入汇聚且不重复执行（D7）。
func (g DryRunGate) Verdict(dryRows []Row) DryRunVerdict {
	for _, r := range dryRows {
		if r.Status.Terminal() && r.Status != RowSuccess {
			return DryRunStop
		}
	}
	for _, r := range dryRows {
		if r.Status != RowSuccess {
			return DryRunWait
		}
	}
	return DryRunProceed
}
