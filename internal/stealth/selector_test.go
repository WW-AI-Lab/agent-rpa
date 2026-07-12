package stealth

import (
	"context"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// --- 3.2 按站点策略与探针选最小够用档 ---

// TestSelectMinimalTier：四类 gate → 期望档位映射，且不默认最强档。
func TestSelectMinimalTier(t *testing.T) {
	cases := []struct {
		name   string
		gate   GateLayer
		policy SitePolicy
		want   core.Tier
	}{
		{"no js -> T0", GateNone, SitePolicy{}, core.TierT0},
		{"js gate -> T1", GateJSFingerprint, SitePolicy{}, core.TierT1},
		{"tls -> T2", GateTLSNetwork, SitePolicy{}, core.TierT2},
		{"protocol -> T2", GateAutomationProtocol, SitePolicy{}, core.TierT2},
		{"reputation risk -> T3", GateNone, SitePolicy{ReputationRisk: true}, core.TierT3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectTier(tc.gate, tc.policy); got != tc.want {
				t.Fatalf("SelectTier(%v,%+v)=%s，期望 %s", tc.gate, tc.policy, TierName(got), TierName(tc.want))
			}
		})
	}
}

// TestSelectNotDefaultStrongest：无声誉风险时静态站点选 T0（不上更高档），JS gate
// 选 T1（不无脑上 T2/T3）——不默认最强档断言。
func TestSelectNotDefaultStrongest(t *testing.T) {
	if got := SelectTier(GateNone, SitePolicy{}); got == core.TierT3 || got == core.TierT2 {
		t.Fatalf("静态站不应上高档，实际 %s", TierName(got))
	}
	if got := SelectTier(GateJSFingerprint, SitePolicy{}); got != core.TierT1 {
		t.Fatalf("JS gate 应选 T1，实际 %s", TierName(got))
	}
}

// --- 3.5 整体选档消费与命中记忆 ---

// TestResolveProbePathNoMemory：无记忆则探针判定 gate → 选档 → 组合按档位确定性给出。
func TestResolveProbePathNoMemory(t *testing.T) {
	probe := &fakeProbe{sig: ProbeSignal{RequiresJS: true}}
	sel := NewSelector(nil, WithProbe(probe))
	plan, err := sel.Resolve(context.Background(), "js.example")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Tier != core.TierT1 {
		t.Fatalf("JS gate 应选 T1，实际 %s", TierName(plan.Tier))
	}
	if plan.FromMemory {
		t.Fatal("无记忆不应标记 FromMemory")
	}
	if plan.Composition != ComposeFor(core.TierT1) {
		t.Fatal("组合应按选定档位确定性给出")
	}
	if probe.count() != 1 {
		t.Fatalf("无记忆应运行探针 1 次，实际 %d", probe.count())
	}
}

// TestResolveMemoryHitSkipsProbe：命中未过期记忆直接用档、跳过闸门探针。
func TestResolveMemoryHitSkipsProbe(t *testing.T) {
	backend := newFakeMemBackend()
	_ = backend.Put(context.Background(), "ecom.example", "T2", "profile-7")
	mem := NewStore(backend)
	probe := &fakeProbe{sig: ProbeSignal{RequiresJS: true}}
	sel := NewSelector(nil, WithMemory(mem), WithProbe(probe))

	plan, err := sel.Resolve(context.Background(), "ecom.example")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.Tier != core.TierT2 || !plan.FromMemory {
		t.Fatalf("应命中记忆直接用 T2，实际 tier=%s fromMemory=%v", TierName(plan.Tier), plan.FromMemory)
	}
	if plan.Identity != "profile-7" {
		t.Fatalf("应携带记忆身份标签，实际 %q", plan.Identity)
	}
	if probe.count() != 0 {
		t.Fatalf("命中记忆应跳过探针，探针被调用 %d 次", probe.count())
	}
}

// TestResolveExpiredMemoryReprobes：记忆过期则重探针复核，不盲信过期档位。
func TestResolveExpiredMemoryReprobes(t *testing.T) {
	ctx := context.Background()
	backend := newFakeMemBackend()
	clk := newFakeClock()
	mem := NewStore(backend, WithClock(clk.now))
	// 经 Remember 写入使其进入新鲜度账本，再推进时钟超过重探针周期使之过期。
	_ = mem.Remember(ctx, "drift.example", core.TierT2, "profile-7")
	clk.advance(ReprobeInterval + 1)

	probe := &fakeProbe{sig: ProbeSignal{}} // 重探针发现现在无 gate（更低档够用）
	sel := NewSelector(nil, WithMemory(mem), WithProbe(probe))
	plan, err := sel.Resolve(ctx, "drift.example")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if probe.count() != 1 {
		t.Fatalf("记忆过期应重探针 1 次，实际 %d", probe.count())
	}
	if plan.FromMemory {
		t.Fatal("过期记忆不应标记 FromMemory（走重探针路径）")
	}
	if plan.Tier != core.TierT0 {
		t.Fatalf("重探针发现无 gate 应选更低档 T0，实际 %s", TierName(plan.Tier))
	}
}

// TestGuardDispatch：T0 不派发需 JS 动作（返回 ErrUnsupportedAction），T1+ 可派发。
func TestGuardDispatch(t *testing.T) {
	if err := GuardDispatch(core.TierT0, true); err == nil {
		t.Fatal("T0 需 JS 动作应返回 ErrUnsupportedAction")
	}
	if err := GuardDispatch(core.TierT0, false); err != nil {
		t.Fatalf("T0 不需 JS 动作应可派发，实际 %v", err)
	}
	if err := GuardDispatch(core.TierT2, true); err != nil {
		t.Fatalf("T2 需 JS 动作应可派发，实际 %v", err)
	}
}
