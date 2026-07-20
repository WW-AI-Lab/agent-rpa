// fakeports_test.go 提供 tasks 2 系列单测共用的端口 fake：policy 准入、
// session-pool 会话（含暖复用/配额计数模拟）、replay-interpreter 回放与
// 可控时钟。真实实现的装配归 daemon（tasks 6.2），本包单测只验证编排语义。
package orchestrator

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// ---- policy 准入 fake ----

type fakeGate struct {
	mu     sync.Mutex
	calls  []AdmissionRequest
	decide func(req AdmissionRequest) (AdmissionDecision, error)
}

func (g *fakeGate) Admit(_ context.Context, req AdmissionRequest) (AdmissionDecision, error) {
	g.mu.Lock()
	g.calls = append(g.calls, req)
	g.mu.Unlock()
	if g.decide != nil {
		return g.decide(req)
	}
	return AdmissionDecision{Admitted: true}, nil
}

func (g *fakeGate) callCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

// ---- session-pool fake：模拟暖复用与并发配额计数 ----

type fakeLease struct {
	broker   *fakeBroker
	id       string
	identity runmodel.Identity
	released int
}

func (l *fakeLease) ID() string { return l.id }

func (l *fakeLease) BrowserSession() (browsernode.BrowserNodeClient, *browsernode.SessionHandle, *browsernode.PageRef) {
	return nil, nil, nil
}

func (l *fakeLease) Release(context.Context) error {
	b := l.broker
	b.mu.Lock()
	defer b.mu.Unlock()
	l.released++
	b.activeCount--
	// 归还即入 Parked：同身份下次 Acquire 暖复用（session-pool 语义模拟）。
	b.parked[l.identity] = append(b.parked[l.identity], l)
	return nil
}

type fakeBroker struct {
	mu          sync.Mutex
	err         error
	acquires    []AcquireRequest
	parked      map[runmodel.Identity][]*fakeLease
	activeCount int
	coldStarts  int
	warmHits    int
	nextID      int
}

func newFakeBroker() *fakeBroker {
	return &fakeBroker{parked: make(map[runmodel.Identity][]*fakeLease)}
}

func (b *fakeBroker) Acquire(_ context.Context, req AcquireRequest) (SessionLease, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.acquires = append(b.acquires, req)
	if b.err != nil {
		return nil, b.err
	}
	if slice := b.parked[req.Identity]; len(slice) > 0 {
		lease := slice[len(slice)-1]
		b.parked[req.Identity] = slice[:len(slice)-1]
		b.warmHits++
		b.activeCount++
		return lease, nil
	}
	b.nextID++
	b.coldStarts++
	b.activeCount++
	return &fakeLease{
		broker:   b,
		id:       fmt.Sprintf("sess_%d", b.nextID),
		identity: req.Identity,
	}, nil
}

func (b *fakeBroker) acquireCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.acquires)
}

func (b *fakeBroker) activeSessions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.activeCount
}

// ---- replay-interpreter fake ----

type fakeRunner struct {
	mu    sync.Mutex
	calls []ReplayRequest
	// script 按调用序号（从 1 起）决定结局；nil 时恒成功、token_cost=0。
	script func(call int, req ReplayRequest) (*ReplayResult, error)
}

func (r *fakeRunner) Replay(_ context.Context, req ReplayRequest) (*ReplayResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, req)
	n := len(r.calls)
	script := r.script
	r.mu.Unlock()
	if script != nil {
		return script(n, req)
	}
	return &ReplayResult{Succeeded: true}, nil
}

func (r *fakeRunner) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

// ---- 可控时钟 ----

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// ---- 装配辅助 ----

// newTestRunManager 用内存 SQLite（真实 runmodel.Store）装配 Run Manager：
// 单测同时覆盖"状态迁移经 Store 回写"的持久化面。
func newTestRunManager(t *testing.T, gate *fakeGate, broker *fakeBroker, runner *fakeRunner, opts ...RunManagerOption) (*RunManager, runmodel.Store) {
	t.Helper()
	store, err := runmodel.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("打开内存库: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	mgr := NewRunManager(store, gate, broker, runner, opts...)
	return mgr, store
}

func mustGetRun(t *testing.T, store runmodel.Store, runID string) *runmodel.Run {
	t.Helper()
	run, err := store.GetRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("GetRun(%s): %v", runID, err)
	}
	return run
}

// transitionPath 把迁移史压成 "queued>admitted>running>..." 形式便于断言。
func transitionPath(run *runmodel.Run) string {
	if len(run.Transitions) == 0 {
		return string(run.Status)
	}
	path := string(run.Transitions[0].From)
	for _, tr := range run.Transitions {
		path += ">" + string(tr.To)
	}
	return path
}
