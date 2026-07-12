package service

// 覆盖 tasks 3.3（spec service-mode「多执行节点注册、健康心跳与故障转移」
// 故障转移 scenario、design D9）：选节点委派（确定性选择）、失联故障转移
// （resumable Run 重调度到形状一致节点）、不可幂等步安全收尾与无节点可用
// 时不静默丢失。

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// failoverFakeRegistry 是固定可调度集合的 fake 注册表（节点注册/心跳
// 行为由 node_registry_test.go 覆盖，这里只关心选择与转移）。
type failoverFakeRegistry struct {
	schedulable []NodeInfo
}

func (r *failoverFakeRegistry) Register(context.Context, NodeID, string, core.CoherenceReport) error {
	return nil
}
func (r *failoverFakeRegistry) Heartbeat(context.Context, NodeID) error { return nil }
func (r *failoverFakeRegistry) Nodes(context.Context) []NodeInfo        { return r.schedulable }
func (r *failoverFakeRegistry) Schedulable(context.Context) []NodeInfo {
	return append([]NodeInfo(nil), r.schedulable...)
}
func (r *failoverFakeRegistry) ExpireStale(context.Context, time.Duration) ([]NodeInfo, error) {
	return nil, nil
}

// failoverFakeDelegate 记录每次委派的 (node, runID)。
type failoverFakeDelegate struct {
	mu    sync.Mutex
	calls []failoverDelegation
	fail  bool
}

type failoverDelegation struct {
	Node  NodeID
	RunID string
}

func (d *failoverFakeDelegate) Delegate(_ context.Context, node NodeInfo, runID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fail {
		return errors.New("delegate unavailable")
	}
	d.calls = append(d.calls, failoverDelegation{Node: node.ID, RunID: runID})
	return nil
}

// failoverFakeFinisher 记录安全收尾调用。
type failoverFakeFinisher struct {
	mu    sync.Mutex
	calls map[string][]string // runID -> reasons
}

func newFailoverFakeFinisher() *failoverFakeFinisher {
	return &failoverFakeFinisher{calls: make(map[string][]string)}
}

func (f *failoverFakeFinisher) FinishSafely(_ context.Context, runID, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[runID] = append(f.calls[runID], reason)
}

func failoverNode(id NodeID) NodeInfo {
	return NodeInfo{ID: id, Addr: string(id) + ":7443", Status: NodeAlive,
		Report: core.CoherenceReport{Coherent: true, GeoConsistent: true}}
}

// TestFailoverSelectNodeDelegatesDeterministically 覆盖「选节点委派」：
// 多节点时按最少在途 Run 数、再按 NodeID 字典序确定性选择，委派到达
// 选中节点；空集合返回 ErrNoEligibleNode。
func TestFailoverSelectNodeDelegatesDeterministically(t *testing.T) {
	ctx := context.Background()
	reg := &failoverFakeRegistry{schedulable: []NodeInfo{
		failoverNode("node-2"), failoverNode("node-1"), failoverNode("node-3"),
	}}
	delegate := &failoverFakeDelegate{}
	co := NewFailoverCoordinator(reg, delegate, newFailoverFakeFinisher(), nil)

	// 零负载时按 NodeID 字典序破平：node-1。
	picked, err := co.Selector().SelectNode(ctx)
	if err != nil {
		t.Fatalf("SelectNode: %v", err)
	}
	if picked.ID != "node-1" {
		t.Fatalf("零负载应按字典序选 node-1, got %s", picked.ID)
	}
	if err := delegate.Delegate(ctx, picked, "run-a"); err != nil {
		t.Fatalf("Delegate: %v", err)
	}
	co.Assign("run-a", picked.ID, true)
	if got := delegate.calls[0]; got.Node != "node-1" || got.RunID != "run-a" {
		t.Fatalf("委派应到达选中节点, got %+v", got)
	}

	// node-1 已有在途 Run，下一次选择转向最少负载的 node-2。
	picked2, err := co.Selector().SelectNode(ctx)
	if err != nil {
		t.Fatalf("SelectNode: %v", err)
	}
	if picked2.ID != "node-2" {
		t.Fatalf("负载感知应选空闲的 node-2, got %s", picked2.ID)
	}

	// 完成后负载释放，选择回到字典序首位。
	co.Complete("run-a")
	picked3, _ := co.Selector().SelectNode(ctx)
	if picked3.ID != "node-1" {
		t.Fatalf("负载释放后应回到 node-1, got %s", picked3.ID)
	}

	// 空集合：ErrNoEligibleNode。
	reg.schedulable = nil
	if _, err := co.Selector().SelectNode(ctx); !errors.Is(err, ErrNoEligibleNode) {
		t.Fatalf("空可调度集合应返回 ErrNoEligibleNode, got %v", err)
	}
}

// TestFailoverReschedulesResumableRuns 覆盖「失联故障转移」：node-1 失联后
// 其上 resumable 的 Run 被重调度到其它形状一致节点（Delegate 收到 node-2），
// 归属与负载随之迁移，不触发安全收尾。
func TestFailoverReschedulesResumableRuns(t *testing.T) {
	ctx := context.Background()
	reg := &failoverFakeRegistry{schedulable: []NodeInfo{failoverNode("node-1"), failoverNode("node-2")}}
	delegate := &failoverFakeDelegate{}
	finisher := newFailoverFakeFinisher()
	co := NewFailoverCoordinator(reg, delegate, finisher, nil)

	co.Assign("run-a", "node-1", true)
	co.Assign("run-b", "node-1", true)
	co.Assign("run-c", "node-2", true)

	// 心跳巡检语义：失联节点先被移出可调度集合，再触发 NodeLost。
	reg.schedulable = []NodeInfo{failoverNode("node-2")}
	co.NodeLost(ctx, failoverNode("node-1"))

	if len(delegate.calls) != 2 {
		t.Fatalf("node-1 上两个 resumable Run 均应被重调度, got %+v", delegate.calls)
	}
	for _, call := range delegate.calls {
		if call.Node != "node-2" {
			t.Errorf("重调度目标应为形状一致的 node-2, got %+v", call)
		}
	}
	if len(finisher.calls) != 0 {
		t.Errorf("resumable Run 不应走安全收尾, got %v", finisher.calls)
	}
	// 归属迁移到新节点：负载计入 node-2，node-1 清零。
	if got := co.InFlight("node-2"); got != 3 {
		t.Errorf("node-2 在途 Run = %d, want 3", got)
	}
	if got := co.InFlight("node-1"); got != 0 {
		t.Errorf("node-1 在途 Run = %d, want 0", got)
	}
	// 未受影响节点上的 Run 不被动。
	for _, call := range delegate.calls {
		if call.RunID == "run-c" {
			t.Errorf("node-2 上的 run-c 不应被重调度")
		}
	}
}

// TestFailoverFinishesSafelyAtIdempotencyBoundary 覆盖「不可幂等步安全收尾」
// 与「无可用节点不静默丢失」：resumable=false 的 Run 不被重调度、
// FinishSafely 恰好一次；无其它节点可用时 resumable Run 同样显式收尾。
func TestFailoverFinishesSafelyAtIdempotencyBoundary(t *testing.T) {
	ctx := context.Background()

	t.Run("不可幂等步保守收尾", func(t *testing.T) {
		reg := &failoverFakeRegistry{schedulable: []NodeInfo{failoverNode("node-1"), failoverNode("node-2")}}
		delegate := &failoverFakeDelegate{}
		finisher := newFailoverFakeFinisher()
		co := NewFailoverCoordinator(reg, delegate, finisher, nil)

		co.Assign("run-write", "node-1", false) // 不可幂等写步在途
		co.Assign("run-safe", "node-1", true)

		reg.schedulable = []NodeInfo{failoverNode("node-2")}
		co.NodeLost(ctx, failoverNode("node-1"))

		// 尽管 node-2 可用，不可幂等 Run 也不得重调度（不重复副作用）。
		for _, call := range delegate.calls {
			if call.RunID == "run-write" {
				t.Errorf("resumable=false 的 Run 不得被重调度: %+v", call)
			}
		}
		if got := len(finisher.calls["run-write"]); got != 1 {
			t.Fatalf("run-write 的 FinishSafely 应恰好一次, got %d", got)
		}
		// resumable 的同批 Run 正常转移，二者互不影响。
		if len(delegate.calls) != 1 || delegate.calls[0].RunID != "run-safe" {
			t.Errorf("run-safe 应被重调度, got %+v", delegate.calls)
		}
		// 重入同一失联事件不重复收尾（归属已摘除）。
		co.NodeLost(ctx, failoverNode("node-1"))
		if got := len(finisher.calls["run-write"]); got != 1 {
			t.Errorf("重入 NodeLost 不应重复收尾, got %d", got)
		}
	})

	t.Run("无可用节点时不静默丢失", func(t *testing.T) {
		reg := &failoverFakeRegistry{schedulable: []NodeInfo{failoverNode("node-1")}}
		delegate := &failoverFakeDelegate{}
		finisher := newFailoverFakeFinisher()
		co := NewFailoverCoordinator(reg, delegate, finisher, nil)

		co.Assign("run-a", "node-1", true)
		reg.schedulable = nil // 唯一节点失联，集群无候选
		co.NodeLost(ctx, failoverNode("node-1"))

		if len(delegate.calls) != 0 {
			t.Errorf("无候选节点不应发生委派, got %+v", delegate.calls)
		}
		if got := len(finisher.calls["run-a"]); got != 1 {
			t.Fatalf("resumable Run 无处可去时应显式安全收尾恰好一次, got %d", got)
		}
		if co.InFlight("node-1") != 0 {
			t.Errorf("收尾后不应残留归属（幽灵运行态）")
		}
	})

	t.Run("委派失败回落安全收尾", func(t *testing.T) {
		reg := &failoverFakeRegistry{schedulable: []NodeInfo{failoverNode("node-2")}}
		delegate := &failoverFakeDelegate{fail: true}
		finisher := newFailoverFakeFinisher()
		co := NewFailoverCoordinator(reg, delegate, finisher, nil)

		co.Assign("run-a", "node-1", true)
		co.NodeLost(ctx, failoverNode("node-1"))

		if got := len(finisher.calls["run-a"]); got != 1 {
			t.Fatalf("委派失败应回落安全收尾恰好一次, got %d", got)
		}
	})
}
