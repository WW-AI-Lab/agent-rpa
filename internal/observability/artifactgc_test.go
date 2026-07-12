package observability

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeStateView 是 RunStateView 的测试替身。
type fakeStateView struct {
	terminal map[string]bool
	pending  map[string]bool
}

func (f *fakeStateView) IsTerminal(_ context.Context, runID string) (bool, error) {
	return f.terminal[runID], nil
}

func (f *fakeStateView) HasPendingEscalation(_ context.Context, runID string) (bool, error) {
	return f.pending[runID], nil
}

// writeArtifact 按冻结布局 baseDir/run_<id>/step<N>.png 写测试文件并回拨
// 修改时刻模拟年龄。
func writeArtifact(t *testing.T, baseDir, runID, name string, size int, mtime time.Time) string {
	t.Helper()
	dir := filepath.Join(baseDir, "run_"+runID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// TestArtifactRetentionSweep 覆盖 spec「保留期到期清理」：超龄终态 Run 的
// artifacts 被删，未超龄的不受影响，文件布局（URI 契约的落地形态）不变。
func TestArtifactRetentionSweep(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Now()

	oldStep0 := writeArtifact(t, baseDir, "old", "step0.png", 100, now.Add(-10*24*time.Hour))
	oldStep1 := writeArtifact(t, baseDir, "old", "step1.png", 100, now.Add(-10*24*time.Hour))
	freshStep0 := writeArtifact(t, baseDir, "fresh", "step0.png", 100, now.Add(-time.Hour))

	view := &fakeStateView{terminal: map[string]bool{"old": true, "fresh": true}}
	gc := NewArtifactGC(baseDir, view, Options{ArtifactRetention: 7 * 24 * time.Hour})

	report, err := gc.Sweep(context.Background(), now)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}

	if exists(oldStep0) || exists(oldStep1) {
		t.Fatal("超龄终态 Run 的 artifacts 应被清理")
	}
	if !exists(freshStep0) {
		t.Fatal("未超龄 Run 的 artifacts 不应受影响")
	}
	if len(report.DeletedRuns) != 1 || report.DeletedRuns[0] != "old" {
		t.Fatalf("清理报告不对: %+v", report)
	}
	if report.FreedFiles != 2 || report.FreedBytes != 200 {
		t.Fatalf("回收量不对: %+v", report)
	}

	// URI 契约的落地布局不变：留存文件仍在 baseDir/run_<id>/step<N>.png，
	// 即 artifact://run_fresh/step0.png 仍可按原路径回读。
	if !exists(filepath.Join(baseDir, "run_fresh", "step0.png")) {
		t.Fatal("留存 artifact 的文件布局被改变")
	}
}

// TestArtifactReferencedNotSwept 覆盖 spec「引用中的 artifact 不被清理」：
// 非终态 Run 与有 pending 审批点的 Run 即使超龄也保留。
func TestArtifactReferencedNotSwept(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Now()
	stale := now.Add(-30 * 24 * time.Hour)

	runningStep := writeArtifact(t, baseDir, "running", "step0.png", 100, stale)
	pendingStep := writeArtifact(t, baseDir, "pendingesc", "step0.png", 100, stale)
	doneStep := writeArtifact(t, baseDir, "done", "step0.png", 100, stale)

	view := &fakeStateView{
		// running 非终态；pendingesc 终态但有未处置审批点；done 可清理。
		terminal: map[string]bool{"pendingesc": true, "done": true},
		pending:  map[string]bool{"pendingesc": true},
	}
	gc := NewArtifactGC(baseDir, view, Options{ArtifactRetention: 7 * 24 * time.Hour})

	if _, err := gc.Sweep(context.Background(), now); err != nil {
		t.Fatalf("Sweep: %v", err)
	}

	if !exists(runningStep) {
		t.Fatal("非终态 Run 的 artifact 不得被清理")
	}
	if !exists(pendingStep) {
		t.Fatal("pending 审批点引用的 artifact 不得被清理")
	}
	if exists(doneStep) {
		t.Fatal("无保护的超龄终态 Run 应被清理")
	}

	// 审批处置、Run 到终态后，下一轮清理才回收。
	view.pending["pendingesc"] = false
	view.terminal["running"] = true
	if _, err := gc.Sweep(context.Background(), now); err != nil {
		t.Fatalf("Sweep(解除保护后): %v", err)
	}
	if exists(runningStep) || exists(pendingStep) {
		t.Fatal("保护解除后超龄 artifacts 应被清理")
	}
}

// TestArtifactQuotaSweep 覆盖配额策略：总量超配额时从最老的可清理 Run 起
// 回收，受保护 Run 宁超配额不删。
func TestArtifactQuotaSweep(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Now()

	oldest := writeArtifact(t, baseDir, "a", "step0.png", 400, now.Add(-3*time.Hour))
	middle := writeArtifact(t, baseDir, "b", "step0.png", 400, now.Add(-2*time.Hour))
	newest := writeArtifact(t, baseDir, "c", "step0.png", 400, now.Add(-time.Hour))

	view := &fakeStateView{terminal: map[string]bool{"a": true, "b": true, "c": true}}
	// 保留期宽松（不触发超龄），只靠配额（800 字节）驱动回收。
	gc := NewArtifactGC(baseDir, view, Options{
		ArtifactRetention:     365 * 24 * time.Hour,
		ArtifactMaxTotalBytes: 800,
	})

	report, err := gc.Sweep(context.Background(), now)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if exists(oldest) {
		t.Fatal("超配额时最老的可清理 Run 应先被回收")
	}
	if !exists(middle) || !exists(newest) {
		t.Fatal("达标后不应继续回收")
	}
	if report.RemainingBytes != 800 {
		t.Fatalf("剩余量不对: %+v", report)
	}

	// 受保护 Run 不参与配额回收：即使全部超配额也保留。
	view.terminal["b"] = false // b 回到非终态（模拟保护）
	gc2 := NewArtifactGC(baseDir, view, Options{
		ArtifactRetention:     365 * 24 * time.Hour,
		ArtifactMaxTotalBytes: 100,
	})
	if _, err := gc2.Sweep(context.Background(), now); err != nil {
		t.Fatalf("Sweep(保护下超配额): %v", err)
	}
	if !exists(middle) {
		t.Fatal("受保护 Run 宁超配额不得删除")
	}
	if exists(newest) {
		t.Fatal("可清理 Run 应为配额让位")
	}
}
