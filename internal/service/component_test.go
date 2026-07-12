package service

// 覆盖 tasks 1.1：组件以 daemon.Component 形态接入，缺省本地模式空转
// （对齐 transport 组件"无驱动空池"形态，守 I-6）。

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// TestLocalModeIsNoop 覆盖「缺省本地模式空转」：service 段未配置时
// Start/Stop 无害空转，不启动任何循环。
func TestLocalModeIsNoop(t *testing.T) {
	settings, err := ParseConfig(nil)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	svc := New(settings, nil)
	if svc.Name() != "service" {
		t.Errorf("Name = %q, want service", svc.Name())
	}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("本地模式 Start 应空转成功: %v", err)
	}
	if err := svc.Stop(context.Background()); err != nil {
		t.Fatalf("本地模式 Stop 应空转成功: %v", err)
	}
}

// sweepRegistry 是心跳巡检的最小 fake 注册表。
type sweepRegistry struct {
	mu      sync.Mutex
	expired []NodeInfo
	calls   int
}

func (r *sweepRegistry) Register(context.Context, NodeID, string, core.CoherenceReport) error {
	return nil
}
func (r *sweepRegistry) Heartbeat(context.Context, NodeID) error { return nil }
func (r *sweepRegistry) Nodes(context.Context) []NodeInfo        { return nil }
func (r *sweepRegistry) Schedulable(context.Context) []NodeInfo  { return nil }
func (r *sweepRegistry) ExpireStale(_ context.Context, _ time.Duration) ([]NodeInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.calls == 1 {
		return r.expired, nil
	}
	return nil, nil
}

type lostRecorder struct {
	mu   sync.Mutex
	seen []NodeID
	ch   chan struct{}
}

func (l *lostRecorder) NodeLost(_ context.Context, node NodeInfo) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, node.ID)
	select {
	case l.ch <- struct{}{}:
	default:
	}
}

// TestServiceModeSweepDispatchesNodeLost 覆盖「心跳巡检把失联节点交给
// 故障转移入口」：注册表报告失联节点后 NodeLostHandler 被调用。
func TestServiceModeSweepDispatchesNodeLost(t *testing.T) {
	settings, err := ParseConfig(map[string]any{
		"mtls": map[string]any{
			"ca_cert": "%vault:c.ca%", "cert": "%vault:c.cert%", "key": "%vault:c.key%",
		},
		"cluster": map[string]any{
			"heartbeat_interval": "10ms", "heartbeat_timeout": "30ms",
		},
	})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	reg := &sweepRegistry{expired: []NodeInfo{{ID: "node-1", Status: NodeLost}}}
	lost := &lostRecorder{ch: make(chan struct{}, 1)}
	svc := New(settings, nil, WithNodes(reg), WithNodeLostHandler(lost))
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case <-lost.ch:
	case <-time.After(2 * time.Second):
		t.Fatal("心跳巡检未把失联节点交给 NodeLostHandler")
	}
	if err := svc.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	lost.mu.Lock()
	defer lost.mu.Unlock()
	if len(lost.seen) == 0 || lost.seen[0] != "node-1" {
		t.Errorf("NodeLost 记录 = %v, want [node-1]", lost.seen)
	}
}
