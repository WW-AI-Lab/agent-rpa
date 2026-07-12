package mcpserver

// 会话表单测（mcp-agent-interface 任务 2.2 完成标准：在场/关闭/程序化三态 +
// 并发安全 + 无会话等价桩语义 + 容量上界 + 终态清理；spec「真实会话表与
// attached 在场性」、design D5）。

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

func testTableConfig() Config {
	return Config{
		Enabled:     true,
		Listen:      DefaultListen,
		MaxSessions: 4,
		MaxRuns:     8,
		AdapterName: DefaultAdapterName,
	}
}

// Scenario: 三态——在场会话发起的 Run 可查得归属；会话关闭后同 Run 回落
// not found（等价 detached）；程序化调用（未登记 runID）恒 not found。
func TestSessionForRunThreeStates(t *testing.T) {
	table := NewSessionTable(testTableConfig())

	// 在场：AddSession + RegisterRun → Present: true，字段正确。
	if err := table.AddSession("s1", "cursor/s1"); err != nil {
		t.Fatalf("AddSession: %v", err)
	}
	table.RegisterRun("run-1", "s1")
	got, ok := table.SessionForRun("run-1")
	if !ok {
		t.Fatal("在场会话发起的 Run 必须可查得归属")
	}
	if !got.Present {
		t.Error("Present = false, want true")
	}
	if got.CallerID != "cursor/s1" {
		t.Errorf("CallerID = %q, want %q", got.CallerID, "cursor/s1")
	}
	if got.AdapterName != DefaultAdapterName {
		t.Errorf("AdapterName = %q, want %q", got.AdapterName, DefaultAdapterName)
	}

	// 会话关闭：RemoveSession 后同 runID → not found（等价 detached）。
	table.RemoveSession("s1")
	if _, ok := table.SessionForRun("run-1"); ok {
		t.Error("会话关闭后同 Run 必须 not found（回落 detached）")
	}

	// 程序化：从未登记的 runID → not found。
	if _, ok := table.SessionForRun("run-programmatic"); ok {
		t.Error("未登记 Run 必须 not found")
	}
}

// Scenario: 已关闭会话不接受新 Run 登记（RegisterRun 静默不登记，等价
// detached），且不影响其它在场会话。
func TestRegisterRunOnClosedSession(t *testing.T) {
	table := NewSessionTable(testTableConfig())
	if err := table.AddSession("s1", "a"); err != nil {
		t.Fatalf("AddSession: %v", err)
	}
	table.RemoveSession("s1")
	table.RegisterRun("run-x", "s1")
	if _, ok := table.SessionForRun("run-x"); ok {
		t.Error("已关闭会话的 RegisterRun 不得产生归属")
	}
}

// Scenario: 并发安全——多 goroutine 并发全部操作，go test -race 无竞态。
func TestSessionTableConcurrency(t *testing.T) {
	cfg := testTableConfig()
	cfg.MaxSessions = 64
	cfg.MaxRuns = 128
	table := NewSessionTable(cfg)

	const workers = 8
	const iters = 200
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				sid := fmt.Sprintf("s-%d-%d", w, i%4)
				rid := fmt.Sprintf("run-%d-%d", w, i)
				_ = table.AddSession(sid, "caller-"+sid)
				table.RegisterRun(rid, sid)
				table.SessionForRun(rid)
				table.SessionForRun(fmt.Sprintf("run-%d-%d", (w+1)%workers, i))
				table.Counts()
				if i%3 == 0 {
					table.ReleaseRun(rid)
				}
				if i%7 == 0 {
					table.RemoveSession(sid)
				}
			}
		}(w)
	}
	wg.Wait()
	table.Clear()
	if s, r := table.Counts(); s != 0 || r != 0 {
		t.Errorf("Clear 后 Counts = (%d, %d), want (0, 0)", s, r)
	}
}

// Scenario: 无会话时与 M0 骨架桩语义逐一等价（I-6）——空表的 SessionForRun
// 与 cognition.NewMCPServerStub 对任意 runID 返回完全一致。
func TestEmptyTableEquivalentToStub(t *testing.T) {
	table := NewSessionTable(testTableConfig())
	stub := cognition.NewMCPServerStub()

	for _, runID := range []string{
		"", "run-1", "run-programmatic", "任意-run", "run-1/../etc",
	} {
		gotSess, gotOK := table.SessionForRun(runID)
		wantSess, wantOK := stub.SessionForRun(runID)
		if gotOK != wantOK {
			t.Errorf("runID %q: found = %v, stub = %v", runID, gotOK, wantOK)
		}
		if gotSess != wantSess {
			t.Errorf("runID %q: session = %+v, stub = %+v", runID, gotSess, wantSess)
		}
	}
}

// Scenario: Run 归属容量上界——max_runs 满后 RegisterRun FIFO 逐出最旧，
// 被逐出 Run 回落 not found（安全侧偏移，不失败）。
func TestRegisterRunFIFOEviction(t *testing.T) {
	cfg := testTableConfig()
	cfg.MaxRuns = 3
	table := NewSessionTable(cfg)
	if err := table.AddSession("s1", "a"); err != nil {
		t.Fatalf("AddSession: %v", err)
	}

	for _, rid := range []string{"run-1", "run-2", "run-3"} {
		table.RegisterRun(rid, "s1")
	}
	table.RegisterRun("run-4", "s1")

	if _, ok := table.SessionForRun("run-1"); ok {
		t.Error("容量满后最旧 run-1 必须被 FIFO 逐出")
	}
	for _, rid := range []string{"run-2", "run-3", "run-4"} {
		if _, ok := table.SessionForRun(rid); !ok {
			t.Errorf("%s 必须仍在场", rid)
		}
	}
}

// Scenario: 会话容量上界——max_sessions 满后 AddSession 返回
// ErrSessionCapacity。
func TestAddSessionCapacity(t *testing.T) {
	cfg := testTableConfig()
	cfg.MaxSessions = 2
	table := NewSessionTable(cfg)

	if err := table.AddSession("s1", "a"); err != nil {
		t.Fatalf("AddSession s1: %v", err)
	}
	if err := table.AddSession("s2", "b"); err != nil {
		t.Fatalf("AddSession s2: %v", err)
	}
	if err := table.AddSession("s3", "c"); !errors.Is(err, ErrSessionCapacity) {
		t.Errorf("容量满 AddSession = %v, want ErrSessionCapacity", err)
	}

	// 会话注销释放容量后可再登记。
	table.RemoveSession("s1")
	if err := table.AddSession("s3", "c"); err != nil {
		t.Errorf("释放容量后 AddSession 应成功: %v", err)
	}
}

// Scenario: Run 终态清理——ReleaseRun 后 not found；会话关闭连带清理其
// 全部 Run 且不波及其它会话。
func TestRunCleanupPaths(t *testing.T) {
	table := NewSessionTable(testTableConfig())
	if err := table.AddSession("s1", "a"); err != nil {
		t.Fatalf("AddSession: %v", err)
	}
	if err := table.AddSession("s2", "b"); err != nil {
		t.Fatalf("AddSession: %v", err)
	}
	table.RegisterRun("run-1", "s1")
	table.RegisterRun("run-2", "s1")
	table.RegisterRun("run-3", "s2")

	// Run 终态路径。
	table.ReleaseRun("run-1")
	if _, ok := table.SessionForRun("run-1"); ok {
		t.Error("ReleaseRun 后必须 not found")
	}
	if _, ok := table.SessionForRun("run-2"); !ok {
		t.Error("ReleaseRun 不得波及其它 Run")
	}

	// 会话关闭连带清理路径。
	table.RemoveSession("s1")
	if _, ok := table.SessionForRun("run-2"); ok {
		t.Error("会话关闭必须连带清理其全部 Run")
	}
	if _, ok := table.SessionForRun("run-3"); !ok {
		t.Error("会话关闭不得波及其它会话的 Run")
	}
	if _, runs := table.Counts(); runs != 1 {
		t.Errorf("Counts runs = %d, want 1", runs)
	}
}
