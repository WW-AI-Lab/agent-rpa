package service

// 覆盖 tasks 3.1（spec service-mode「多执行节点注册、健康心跳与故障转移」）：
// 注册纳入可调度集合（被拒节点不入表）、心跳存活可查（超时失联与恢复）、
// 单节点崩溃不影响其它节点。时钟经注入的 fake 推进，测试不 sleep。

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// nodeFakeClock 是可手动推进的注入时钟。
type nodeFakeClock struct {
	t time.Time
}

func newNodeFakeClock() *nodeFakeClock {
	return &nodeFakeClock{t: time.Date(2026, 7, 12, 8, 0, 0, 0, time.UTC)}
}

func (c *nodeFakeClock) Now() time.Time          { return c.t }
func (c *nodeFakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

// nodeFakeGate 是可编程准入门：按 NodeID 决定拒绝，隔离注册表逻辑与
// 真实门禁判定（真实门禁由 admit_test.go 覆盖）。
type nodeFakeGate struct {
	reject map[NodeID]string
	calls  int
}

func (g *nodeFakeGate) Admit(_ context.Context, id NodeID, _ core.CoherenceReport) error {
	g.calls++
	if reason, ok := g.reject[id]; ok {
		return &AdmissionError{Node: id, Reason: reason}
	}
	return nil
}

func nodeUsableReport() core.CoherenceReport {
	return core.CoherenceReport{Coherent: true, GeoConsistent: true}
}

func nodeIDs(nodes []NodeInfo) []NodeID {
	out := make([]NodeID, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.ID)
	}
	return out
}

// TestNodeRegistryRegisterJoinsSchedulable 覆盖「注册纳入可调度集合」：
// 通过准入门的节点进入 Schedulable，被拒节点不入表也不可调度。
func TestNodeRegistryRegisterJoinsSchedulable(t *testing.T) {
	ctx := context.Background()
	clock := newNodeFakeClock()
	gate := &nodeFakeGate{reject: map[NodeID]string{"node-headless": "检出 HeadlessChrome 痕迹"}}
	reg := NewMemoryNodeRegistry(gate, clock.Now)

	if err := reg.Register(ctx, "node-1", "10.0.0.1:7443", nodeUsableReport()); err != nil {
		t.Fatalf("形状一致节点注册应通过: %v", err)
	}
	err := reg.Register(ctx, "node-headless", "10.0.0.2:7443", core.CoherenceReport{HeadlessTrace: true})
	if !IsAdmissionRejected(err) {
		t.Fatalf("被门禁拒绝的注册应返回 *AdmissionError, got %v", err)
	}

	sched := reg.Schedulable(ctx)
	if len(sched) != 1 || sched[0].ID != "node-1" {
		t.Fatalf("Schedulable = %v, want [node-1]", nodeIDs(sched))
	}
	if sched[0].Status != NodeAlive {
		t.Errorf("注册后状态 = %s, want %s", sched[0].Status, NodeAlive)
	}
	if !sched[0].RegisteredAt.Equal(clock.Now()) || !sched[0].LastHeartbeat.Equal(clock.Now()) {
		t.Errorf("RegisteredAt/LastHeartbeat 应为注册时刻")
	}
	// 被拒节点不入表：全量视图也不可见，对它心跳返回未注册。
	if all := reg.Nodes(ctx); len(all) != 1 {
		t.Errorf("Nodes = %v, 被拒节点不应入表", nodeIDs(all))
	}
	if err := reg.Heartbeat(ctx, "node-headless"); !errors.Is(err, ErrNodeNotFound) {
		t.Errorf("对未入表节点心跳应返回 ErrNodeNotFound, got %v", err)
	}
}

// TestNodeRegistryHeartbeatLivenessLifecycle 覆盖「心跳存活可查」全周期：
// 心跳内存活 → 超时转 Lost 且移出可调度集合（幂等不重复上报）→
// 恢复心跳重新准入转回 Alive。
func TestNodeRegistryHeartbeatLivenessLifecycle(t *testing.T) {
	ctx := context.Background()
	clock := newNodeFakeClock()
	gate := &nodeFakeGate{}
	reg := NewMemoryNodeRegistry(gate, clock.Now)
	timeout := 15 * time.Second

	if err := reg.Register(ctx, "node-1", "10.0.0.1:7443", nodeUsableReport()); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// 心跳在超时窗口内刷新，节点保持存活。
	clock.Advance(10 * time.Second)
	if err := reg.Heartbeat(ctx, "node-1"); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	clock.Advance(10 * time.Second)
	if lost, _ := reg.ExpireStale(ctx, timeout); len(lost) != 0 {
		t.Fatalf("心跳未超时不应失联, got %v", nodeIDs(lost))
	}

	// 超时后转 Lost：全量视图可查、可调度集合排除。
	clock.Advance(timeout)
	lost, err := reg.ExpireStale(ctx, timeout)
	if err != nil {
		t.Fatalf("ExpireStale: %v", err)
	}
	if len(lost) != 1 || lost[0].ID != "node-1" || lost[0].Status != NodeLost {
		t.Fatalf("超时节点应转 NodeLost, got %+v", lost)
	}
	if sched := reg.Schedulable(ctx); len(sched) != 0 {
		t.Errorf("失联节点不应可调度, got %v", nodeIDs(sched))
	}
	all := reg.Nodes(ctx)
	if len(all) != 1 || all[0].Status != NodeLost {
		t.Errorf("失联节点状态应可查询为 lost, got %+v", all)
	}
	// 幂等：已 Lost 的节点不重复出现在下一轮失联清单。
	if again, _ := reg.ExpireStale(ctx, timeout); len(again) != 0 {
		t.Errorf("已失联节点不应重复上报, got %v", nodeIDs(again))
	}

	// 恢复心跳：重新过准入门后转回 Alive、回到可调度集合。
	gateCallsBefore := gate.calls
	if err := reg.Heartbeat(ctx, "node-1"); err != nil {
		t.Fatalf("失联节点恢复心跳应成功: %v", err)
	}
	if gate.calls != gateCallsBefore+1 {
		t.Errorf("失联恢复必须重新过准入门（守 I-3/R7 单一接入路径）")
	}
	sched := reg.Schedulable(ctx)
	if len(sched) != 1 || sched[0].Status != NodeAlive {
		t.Fatalf("恢复心跳后应重新可调度, got %+v", sched)
	}
	if !sched[0].LastHeartbeat.Equal(clock.Now()) {
		t.Errorf("恢复心跳应刷新 LastHeartbeat")
	}
}

// TestNodeRegistrySingleNodeCrashKeepsOthersSchedulable 覆盖「单节点故障
// 不影响其它节点」：node-1 心跳停止失联后，持续心跳的 node-2/node-3
// 仍在可调度集合中。
func TestNodeRegistrySingleNodeCrashKeepsOthersSchedulable(t *testing.T) {
	ctx := context.Background()
	clock := newNodeFakeClock()
	reg := NewMemoryNodeRegistry(&nodeFakeGate{}, clock.Now)
	timeout := 15 * time.Second

	for _, id := range []NodeID{"node-1", "node-2", "node-3"} {
		if err := reg.Register(ctx, id, "10.0.0.1:7443", nodeUsableReport()); err != nil {
			t.Fatalf("Register %s: %v", id, err)
		}
	}

	// node-1 崩溃（不再心跳），其余节点周期心跳。
	for i := 0; i < 3; i++ {
		clock.Advance(10 * time.Second)
		if err := reg.Heartbeat(ctx, "node-2"); err != nil {
			t.Fatalf("Heartbeat node-2: %v", err)
		}
		if err := reg.Heartbeat(ctx, "node-3"); err != nil {
			t.Fatalf("Heartbeat node-3: %v", err)
		}
	}
	lost, err := reg.ExpireStale(ctx, timeout)
	if err != nil {
		t.Fatalf("ExpireStale: %v", err)
	}
	if len(lost) != 1 || lost[0].ID != "node-1" {
		t.Fatalf("只有 node-1 应失联, got %v", nodeIDs(lost))
	}
	sched := reg.Schedulable(ctx)
	if len(sched) != 2 || sched[0].ID != "node-2" || sched[1].ID != "node-3" {
		t.Fatalf("其它节点应保持可调度, got %v", nodeIDs(sched))
	}
}

// TestNodeRegistrySnapshotIsolation 覆盖快照语义：改写返回值不得影响
// 注册表内部状态（含 Report.Notes 底层数组）。
func TestNodeRegistrySnapshotIsolation(t *testing.T) {
	ctx := context.Background()
	clock := newNodeFakeClock()
	reg := NewMemoryNodeRegistry(&nodeFakeGate{}, clock.Now)
	report := nodeUsableReport()
	report.Notes = []string{"probe: ok"}
	if err := reg.Register(ctx, "node-1", "10.0.0.1:7443", report); err != nil {
		t.Fatalf("Register: %v", err)
	}

	snap := reg.Nodes(ctx)
	snap[0].Status = NodeLost
	snap[0].Report.Notes[0] = "tampered"

	fresh := reg.Nodes(ctx)
	if fresh[0].Status != NodeAlive {
		t.Errorf("改写快照不应影响注册表状态")
	}
	if fresh[0].Report.Notes[0] != "probe: ok" {
		t.Errorf("改写快照 Notes 不应影响注册表内部报告")
	}
}
