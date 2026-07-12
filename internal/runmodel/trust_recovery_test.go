package runmodel

import (
	"context"
	"testing"
	"time"
)

// 覆盖 tasks 1.5：trust_score 数据面与崩溃恢复检查点。

// TestConsecutiveSuccesses 覆盖 spec「聚合连续成功回放数」scenario：
// 连续 5 次回放成功聚合为 5；一次失败后连击归零重计。
func TestConsecutiveSuccesses(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	skill := "ecom-x.example/checkout@1.2.0"

	mkRun := func(id string, status Status, offset time.Duration) {
		r := sampleRun(id, status)
		r.CreatedAt = t0.Add(offset)
		if err := store.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	// 一次早期失败 + 5 次连续成功。
	mkRun("r0", StatusFailed, 0)
	for i := 1; i <= 5; i++ {
		mkRun(sprint("r", i), StatusSucceeded, time.Duration(i)*time.Minute)
	}

	n, err := store.ConsecutiveSuccesses(ctx, skill)
	if err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("连续成功数 = %d, want 5", n)
	}

	// 最近一次失败使连击归零。
	mkRun("r6", StatusFailed, 6*time.Minute)
	n, err = store.ConsecutiveSuccesses(ctx, skill)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("失败后连续成功数 = %d, want 0", n)
	}

	// 进行中的 Run 不计入连击。
	mkRun("r7", StatusRunning, 7*time.Minute)
	n, err = store.ConsecutiveSuccesses(ctx, skill)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("running 不应改变连击 = %d, want 0", n)
	}
}

// TestHealFrequencyWindow 覆盖 spec「聚合近期自愈频率」scenario：
// 只统计滑动窗口内的自愈事件与回放 Run，窗口外不计。
func TestHealFrequencyWindow(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	skill := "ecom-x.example/checkout@1.2.0"
	now := t0.Add(24 * time.Hour)

	// 窗口内两个回放 Run，其一有 2 次自愈；窗口外一个 Run 带 1 次自愈。
	old := sampleRun("r_old", StatusSucceeded)
	old.CreatedAt = t0 // 窗口（12h）之外
	if err := store.CreateRun(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendHealEvent(ctx, &HealEvent{
		ID: "h_old", RunID: "r_old", Step: "n1", Level: HealL1, Outcome: HealSucceeded, At: t0,
	}); err != nil {
		t.Fatal(err)
	}

	for i, healCount := range []int{2, 0} {
		r := sampleRun(sprint("r_new", i), StatusSucceeded)
		r.CreatedAt = now.Add(-time.Hour * time.Duration(i+1))
		if err := store.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < healCount; j++ {
			if err := store.AppendHealEvent(ctx, &HealEvent{
				ID: sprint("h", i*10+j), RunID: r.RunID, Step: "n1",
				Level: HealL2, Outcome: HealSucceeded, At: r.CreatedAt,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}

	freq, err := store.HealFrequencyWindow(ctx, skill, 12*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if freq.HealEvents != 2 {
		t.Fatalf("窗口内自愈事件 = %d, want 2（窗口外不计）", freq.HealEvents)
	}
	if freq.ReplayRuns != 2 {
		t.Fatalf("窗口内回放 Run = %d, want 2", freq.ReplayRuns)
	}
}

// TestListRecoverable 覆盖 spec「崩溃后枚举未完成 Run」与「终态 Run 不被
// 误判为待恢复」两个 scenario。
func TestListRecoverable(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	states := map[string]Status{
		"r_queued":  StatusQueued,
		"r_running": StatusRunning,
		"r_healing": StatusHealing,
		"r_human":   StatusNeedsHuman,
		"r_ok":      StatusSucceeded,
		"r_fail":    StatusFailed,
		"r_reject":  StatusRejected,
	}
	for id, st := range states {
		if err := store.CreateRun(ctx, sampleRun(id, st)); err != nil {
			t.Fatal(err)
		}
	}

	// 给 running Run 写检查点：恢复所需的步进度与已耗预算。
	cp := Checkpoint{NodeID: "n7", Progress: "step:7", BudgetUsed: 120, At: t0.Add(time.Minute)}
	if err := store.SaveCheckpoint(ctx, "r_running", cp); err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}

	got, err := store.ListRecoverable(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*Run{}
	for _, r := range got {
		byID[r.RunID] = r
	}
	for _, id := range []string{"r_queued", "r_running", "r_healing", "r_human"} {
		if byID[id] == nil {
			t.Fatalf("非终态 %s 应出现在待恢复集合", id)
		}
	}
	for _, id := range []string{"r_ok", "r_fail", "r_reject"} {
		if byID[id] != nil {
			t.Fatalf("终态 %s 不应被误判为待恢复", id)
		}
	}
	if len(got) != 4 {
		t.Fatalf("待恢复集合大小 = %d, want 4", len(got))
	}

	rec := byID["r_running"]
	if rec.Checkpoint == nil || rec.Checkpoint.NodeID != "n7" || rec.Checkpoint.BudgetUsed != 120 {
		t.Fatalf("检查点未随待恢复 Run 返回: %+v", rec.Checkpoint)
	}
}

func sprint(prefix string, i int) string {
	return prefix + "_" + string(rune('a'+i))
}
