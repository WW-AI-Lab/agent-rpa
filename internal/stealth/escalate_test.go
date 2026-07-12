package stealth

import (
	"context"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

func acquireAt(t *testing.T, sel *Selector, pool *fakePool, domain, seed string) *Escalation {
	t.Helper()
	esc, err := sel.Acquire(context.Background(), core.IdentityRequest{Domain: domain, Identity: seed})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	return esc
}

// --- 3.3 被拦升档状态机 ---

// TestUpgradeOnBlockSwapsSession：被拦（软挑战）升一档并换会话（Release 旧 + Acquire
// 新档），写记忆上调 best_tier。
func TestUpgradeOnBlockSwapsSession(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	backend := newFakeMemBackend()
	mem := NewStore(backend)
	// 无探针：初始按 GateNone 选 T0；此处直接从 T1 起以贴合 spec 场景，先探针到 T1。
	probe := &fakeProbe{sig: ProbeSignal{RequiresJS: true}} // → T1
	sel := NewSelector(pool, WithMemory(mem), WithProbe(probe))

	esc := acquireAt(t, sel, pool, "shop.example", "A")
	if esc.Tier() != core.TierT1 {
		t.Fatalf("初始档应为 T1，实际 %s", TierName(esc.Tier()))
	}
	oldID := esc.Session().ID()

	// 运行中被拦（挑战页软拦截）→ 升到 T2 换会话。
	if err := esc.OnFailure(ctx, ProbeSignal{ChallengePage: true}); err != nil {
		t.Fatalf("OnFailure（软拦截）: %v", err)
	}
	if esc.Tier() != core.TierT2 {
		t.Fatalf("被拦应升到 T2，实际 %s", TierName(esc.Tier()))
	}
	if esc.Session().ID() == oldID {
		t.Fatal("升档应换会话（新会话 ID）")
	}
	if pool.releaseCount() != 1 {
		t.Fatalf("升档应 Release 旧会话 1 次，实际 %d", pool.releaseCount())
	}
	// 记忆上调 best_tier=T2。
	tierStr, _, ok, _ := backend.Get(ctx, "shop.example")
	if !ok || tierStr != "T2" {
		t.Fatalf("升档后应写记忆 best_tier=T2，实际 ok=%v tier=%s", ok, tierStr)
	}
}

// TestUpgradeStrictMonotonicNoSkip：升档严格单调不跳级（T1→T2，不直接到 T3）。
func TestUpgradeStrictMonotonicNoSkip(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	sel := NewSelector(pool, WithProbe(&fakeProbe{sig: ProbeSignal{RequiresJS: true}})) // T1
	esc := acquireAt(t, sel, pool, "d.example", "A")

	_ = esc.OnFailure(ctx, ProbeSignal{ChallengePage: true})
	if esc.Tier() != core.TierT2 {
		t.Fatalf("T1 被拦应升 T2（不跳级到 T3），实际 %s", TierName(esc.Tier()))
	}
	_ = esc.OnFailure(ctx, ProbeSignal{ChallengePage: true})
	if esc.Tier() != core.TierT3 {
		t.Fatalf("T2 再被拦才升 T3，实际 %s", TierName(esc.Tier()))
	}
	// Acquire 序列应为 T1（初始）→ T2 → T3，逐档单调。
	want := []core.Tier{core.TierT1, core.TierT2, core.TierT3}
	got := pool.tiers()
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("Acquire 档位序列 = %v，期望 %v（严格单调不跳级）", got, want)
	}
}

// TestUpgradeTopTierEscalates：已达阶梯顶（T3）仍被拦不再升档，转升级人工。
func TestUpgradeTopTierEscalates(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	var events []EscalationEvent
	sel := NewSelector(pool,
		WithProbe(&fakeProbe{sig: ProbeSignal{}}),
		WithPolicy(func(string) SitePolicy { return SitePolicy{ReputationRisk: true} }), // → T3
		WithEscalationSink(func(e EscalationEvent) { events = append(events, e) }),
	)
	esc := acquireAt(t, sel, pool, "hard.example", "A")
	if esc.Tier() != core.TierT3 {
		t.Fatalf("声誉风险应起于 T3，实际 %s", TierName(esc.Tier()))
	}
	err := esc.OnFailure(ctx, ProbeSignal{ChallengePage: true}) // T3 仍被拦
	if !errors.Is(err, ErrEscalatedToHuman) {
		t.Fatalf("达顶仍被拦应转升级人工，实际 err=%v", err)
	}
	if len(events) != 1 || events[0].Tier != core.TierT3 {
		t.Fatalf("应产出 1 条 T3 升级事件，实际 %+v", events)
	}
}

// --- 3.4 硬挑战 onEscalation 升级人工 ---

// TestHardChallengeEscalatesNotUpgrade：硬挑战直接升级人工，不靠升档硬闯（档位不变）。
func TestHardChallengeEscalatesNotUpgrade(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	var events []EscalationEvent
	sel := NewSelector(pool,
		WithProbe(&fakeProbe{sig: ProbeSignal{RequiresJS: true}}), // T1
		WithEscalationSink(func(e EscalationEvent) { events = append(events, e) }),
	)
	esc := acquireAt(t, sel, pool, "captcha.example", "A")
	startTier := esc.Tier()

	err := esc.OnFailure(ctx, ProbeSignal{HardChallenge: true})
	if !errors.Is(err, ErrEscalatedToHuman) {
		t.Fatalf("硬挑战应升级人工，实际 err=%v", err)
	}
	if esc.Tier() != startTier {
		t.Fatalf("硬挑战不应升档硬闯，档位应不变 %s，实际 %s", TierName(startTier), TierName(esc.Tier()))
	}
	if pool.releaseCount() != 0 {
		t.Fatalf("硬挑战不应换会话，Release 次数应为 0，实际 %d", pool.releaseCount())
	}
	if len(events) != 1 || events[0].Reason != "hard-challenge" {
		t.Fatalf("应产出 1 条硬挑战升级事件，实际 %+v", events)
	}
	// 升级事件含域/档/原因，且无明文机密。
	if events[0].Domain != "captcha.example" {
		t.Fatalf("升级事件应含域，实际 %q", events[0].Domain)
	}
}

// TestEscalationWithoutSink：无 sink（无 Agent）时仍确定性产出升级事件并止损（I-6）。
func TestEscalationWithoutSink(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	sel := NewSelector(pool, WithProbe(&fakeProbe{sig: ProbeSignal{RequiresJS: true}}))
	esc := acquireAt(t, sel, pool, "d.example", "A")

	var escErr *EscalationError
	err := esc.OnFailure(ctx, ProbeSignal{HardChallenge: true})
	if !errors.As(err, &escErr) {
		t.Fatalf("无 sink 时仍应返回结构化 *EscalationError，实际 %v", err)
	}
	if escErr.Event.Reason != "hard-challenge" {
		t.Fatalf("升级事件原因应为 hard-challenge，实际 %q", escErr.Event.Reason)
	}
}

// TestOnFailureNonBlock：既非硬挑战也非被拦时返回 nil（非升档场景）。
func TestOnFailureNonBlock(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	sel := NewSelector(pool, WithProbe(&fakeProbe{sig: ProbeSignal{RequiresJS: true}}))
	esc := acquireAt(t, sel, pool, "d.example", "A")
	if err := esc.OnFailure(ctx, ProbeSignal{}); err != nil {
		t.Fatalf("非被拦场景应返回 nil，实际 %v", err)
	}
	if esc.Tier() != core.TierT1 {
		t.Fatalf("非升档场景档位不应变，实际 %s", TierName(esc.Tier()))
	}
}

// TestSuccessRemembersMinimalTier：成功完成后记忆最小够用 best_tier + 成功身份标签。
func TestSuccessRemembersMinimalTier(t *testing.T) {
	ctx := context.Background()
	pool := &fakePool{}
	backend := newFakeMemBackend()
	mem := NewStore(backend)
	sel := NewSelector(pool, WithMemory(mem), WithProbe(&fakeProbe{sig: ProbeSignal{}})) // T0
	esc := acquireAt(t, sel, pool, "static.example", "identity-A")
	if err := esc.Success(ctx); err != nil {
		t.Fatalf("Success: %v", err)
	}
	tierStr, identity, ok, _ := backend.Get(ctx, "static.example")
	if !ok || tierStr != "T0" || identity != "identity-A" {
		t.Fatalf("成功应记忆 best_tier=T0/best_identity=identity-A，实际 ok=%v tier=%s id=%s", ok, tierStr, identity)
	}
}

// TestAcquireNoPool：未装配池时 Acquire 返回 ErrNoPool（空池形态回落显式档位，I-6）。
func TestAcquireNoPool(t *testing.T) {
	sel := NewSelector(nil, WithProbe(&fakeProbe{sig: ProbeSignal{}}))
	if _, err := sel.Acquire(context.Background(), core.IdentityRequest{Domain: "d", Identity: "A"}); !errors.Is(err, ErrNoPool) {
		t.Fatalf("无池应返回 ErrNoPool，实际 %v", err)
	}
}
