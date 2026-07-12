// dispatch_recover_test.go 覆盖断点续跑与对账（tasks 4.3 完成标准）：
// 中断续跑不重复（终态行不再入队）/ 对账重入队（pending 无队列项）/
// 写失败降级（告警不 panic 不改变执行结果），另含在途 Run 存活状态对账。
package batch

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// TestRecoverDoesNotReExecuteTerminalRows 覆盖 spec「中断后从未完成行续跑」：
// 恢复时已终态（success/failed/skipped）的行绝不重新入队，未完成行继续
// 直至批次收敛含全部行结果。
func TestRecoverDoesNotReExecuteTerminalRows(t *testing.T) {
	done := dispatchRowFixture("1", "")
	done.Status = RowSuccess
	done.RunID = "run-1"
	failed := dispatchRowFixture("2", "")
	failed.Status = RowFailed
	failed.Reason = "断言失败"
	skipped := dispatchRowFixture("3", "")
	skipped.Status = RowSkipped
	skipped.Reason = "重复业务键"
	rows := []*Row{done, failed, skipped, dispatchRowFixture("4", ""), dispatchRowFixture("5", "")}

	b := dispatchBatch("b1", 0, nil)
	b.Status = BatchRunning // 中断前已在全量执行相位
	env := newDispatchEnv(t, b, rows, 10)

	// 模拟进程重启：全新 Dispatcher 内存状态，直接 Recover。
	if err := env.d.Recover(env.ctx, "b1"); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if got := env.enqueuedRowIDs(); !reflect.DeepEqual(got, []string{"4", "5"}) {
		t.Fatalf("续跑入队 = %v, want [4 5]（终态行不重复执行）", got)
	}
	env.consume()
	env.d.ApplyOutcome(env.ctx, successOutcome("4"))
	env.d.ApplyOutcome(env.ctx, successOutcome("5"))
	if got := env.batchStatus(); got != BatchCompleted {
		t.Fatalf("批次状态 = %s, want completed（汇聚含全部行结果）", got)
	}
	// 终态行结果原样保留。
	if r := env.row("2"); r.Status != RowFailed || r.Reason != "断言失败" {
		t.Fatalf("终态行被改写: %+v", r)
	}
}

// TestRecoverReenqueuesPendingWithoutQueueItem 覆盖 design Risks「崩溃窗口
// 不一致」对账：pending 且队列无对应项的行重新入队（业务键幂等兜底重复）；
// 队列仍有在途项的行不重复入队、等回执。
func TestRecoverReenqueuesPendingWithoutQueueItem(t *testing.T) {
	rows := []*Row{dispatchRowFixture("1", ""), dispatchRowFixture("2", "")}
	b := dispatchBatch("b1", 0, nil)
	b.Status = BatchRunning
	env := newDispatchEnv(t, b, rows, 10)

	// 崩溃前行 1 已入队未消费（队列在途）；行 2 簿记先行已落但入队丢失。
	env.queue.mu.Lock()
	env.queue.pending["b1"] = []string{"1"}
	env.queue.mu.Unlock()

	if err := env.d.Recover(env.ctx, "b1"); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if got := env.enqueuedRowIDs(); !reflect.DeepEqual(got, []string{"2"}) {
		t.Fatalf("对账入队 = %v, want [2]（在途行不重复入队）", got)
	}
	env.consume()
	env.d.ApplyOutcome(env.ctx, successOutcome("1"))
	env.d.ApplyOutcome(env.ctx, successOutcome("2"))
	if got := env.batchStatus(); got != BatchCompleted {
		t.Fatalf("批次状态 = %s, want completed", got)
	}
}

// TestRecoverReconcilesLiveRuns 覆盖 running 行的对账语义：Run 处 Healing
// 态则恢复暂缓下发（自愈期流控的恢复半边）；Run 处 needs_human 则挂起
// 等处置不阻塞其余行；Run 不可查（在途中断）则重入队。
func TestRecoverReconcilesLiveRuns(t *testing.T) {
	t.Run("Healing 态暂缓下发", func(t *testing.T) {
		healingRow := dispatchRowFixture("1", "")
		healingRow.Status = RowRunning
		healingRow.RunID = "run-1"
		rows := []*Row{healingRow, dispatchRowFixture("2", "")}
		b := dispatchBatch("b1", 0, nil)
		b.Status = BatchRunning
		env := newDispatchEnv(t, b, rows, 10)
		env.runs.putRun(&runmodel.Run{RunID: "run-1", Status: runmodel.StatusHealing})

		if err := env.d.Recover(env.ctx, "b1"); err != nil {
			t.Fatalf("Recover: %v", err)
		}
		if got := env.enqueuedRowIDs(); len(got) != 0 {
			t.Fatalf("自愈进行中恢复不得下发, got %v", got)
		}
		// 自愈终结回执 → 恢复下发。
		env.d.ApplyOutcome(env.ctx, successOutcome("1"))
		if got := env.enqueuedRowIDs(); !reflect.DeepEqual(got, []string{"2"}) {
			t.Fatalf("自愈终结后应下发行 2, got %v", got)
		}
	})

	t.Run("needs_human 挂起不阻塞", func(t *testing.T) {
		waiting := dispatchRowFixture("1", "")
		waiting.Status = RowRunning
		waiting.RunID = "run-1"
		rows := []*Row{waiting, dispatchRowFixture("2", "")}
		b := dispatchBatch("b1", 0, nil)
		b.Status = BatchRunning
		env := newDispatchEnv(t, b, rows, 10)
		env.runs.putRun(&runmodel.Run{RunID: "run-1", Status: runmodel.StatusNeedsHuman})

		if err := env.d.Recover(env.ctx, "b1"); err != nil {
			t.Fatalf("Recover: %v", err)
		}
		if got := env.enqueuedRowIDs(); !reflect.DeepEqual(got, []string{"2"}) {
			t.Fatalf("挂起行不阻塞其余行, got %v", got)
		}
	})

	t.Run("Run 不可查重入队", func(t *testing.T) {
		orphan := dispatchRowFixture("1", "")
		orphan.Status = RowRunning
		orphan.RunID = "run-lost"
		rows := []*Row{orphan}
		b := dispatchBatch("b1", 0, nil)
		b.Status = BatchRunning
		env := newDispatchEnv(t, b, rows, 10)

		if err := env.d.Recover(env.ctx, "b1"); err != nil {
			t.Fatalf("Recover: %v", err)
		}
		if got := env.enqueuedRowIDs(); !reflect.DeepEqual(got, []string{"1"}) {
			t.Fatalf("在途中断行应对账重入队, got %v", got)
		}
	})
}

// flakyStore 包装真实 Store，failWrites 打开后全部写路径失败（模拟磁盘满/
// 锁冲突），读路径照常——验证簿记写入失败只降级告警。
type flakyStore struct {
	Store
	failWrites bool
}

var errBookkeeping = errors.New("disk full")

func (f *flakyStore) UpdateRow(ctx context.Context, batchID string, r *Row) error {
	if f.failWrites {
		return errBookkeeping
	}
	return f.Store.UpdateRow(ctx, batchID, r)
}

func (f *flakyStore) UpdateBatchStatus(ctx context.Context, batchID string, s BatchStatus) error {
	if f.failWrites {
		return errBookkeeping
	}
	return f.Store.UpdateBatchStatus(ctx, batchID, s)
}

// TestBookkeepingFailureDegradesToAlert 覆盖 spec「行状态与簿记写入失败
// MUST 降级为告警」：回执落库失败经 AlertFunc 告警、不 panic、不向执行
// 路径传播（回放结果不受影响）。
func TestBookkeepingFailureDegradesToAlert(t *testing.T) {
	rows := []*Row{dispatchRowFixture("1", "")}
	env := newDispatchEnv(t, dispatchBatch("b1", 0, nil), rows, 10)

	flaky := &flakyStore{Store: env.store}
	d, err := NewDispatcher(DispatcherConfig{
		Store:       flaky,
		Enqueuer:    env.queue,
		RunReader:   env.runs,
		SkillReader: env.skills,
		Alert: func(msg string, err error) {
			env.alerts = append(env.alerts, msg+": "+err.Error())
		},
		Budget:  env.budget,
		Columns: env.cols,
	})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	if err := d.Start(env.ctx, "b1"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	env.consume()

	// 回放已成功完成，簿记落库开始失败：只告警，不 panic、不吞回执流程。
	flaky.failWrites = true
	d.ApplyOutcome(env.ctx, successOutcome("1"))

	if len(env.alerts) == 0 {
		t.Fatal("簿记写入失败必须经 AlertFunc 降级告警")
	}
	found := false
	for _, a := range env.alerts {
		// 告警携带原始错误，便于运维定位。
		if strings.Contains(a, "disk full") {
			found = true
		}
	}
	if !found {
		t.Fatalf("告警应携带原始错误: %v", env.alerts)
	}
}
