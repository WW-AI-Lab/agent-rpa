package transport

import (
	"context"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/fingerprint"
	"github.com/WW-AI-Lab/Agent-RPA/internal/stealth"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// --- 5.2 整体选档真实接线：档位组合规则接真实 fingerprint 派生 ---

// Test_BuildLaunchRequestForTier_T2T3CarryRealFingerprint：T2/T3 会话据组合规则
// （FPFullCoherent）携带 fingerprint-coherence 派生的真实 FingerprintSpec。
func Test_BuildLaunchRequestForTier_T2T3CarryRealFingerprint(t *testing.T) {
	e := fingerprint.NewEngine()
	for _, tier := range []core.Tier{core.TierT1, core.TierT2, core.TierT3} {
		req, err := BuildLaunchRequestForTier(e, macIdentity("identity-A"), tier, nil)
		if err != nil {
			t.Fatalf("%s BuildLaunchRequestForTier: %v", stealth.TierName(tier), err)
		}
		if req.GetFingerprint() == nil {
			t.Fatalf("%s 应携带真实 FingerprintSpec（组合规则 != FPNone）", stealth.TierName(tier))
		}
		if req.GetFingerprint().GetUserAgent() == "" {
			t.Fatalf("%s 携带的指纹应为真实派生（非空 UA）", stealth.TierName(tier))
		}
	}
}

// Test_BuildLaunchRequestForTier_T0NoFingerprint：T0 组合规则 FPNone（无浏览器指纹面），
// 不携带 FingerprintSpec（回退占位语义）。
func Test_BuildLaunchRequestForTier_T0NoFingerprint(t *testing.T) {
	e := fingerprint.NewEngine()
	req, err := BuildLaunchRequestForTier(e, macIdentity("identity-A"), core.TierT0, nil)
	if err != nil {
		t.Fatalf("T0 BuildLaunchRequestForTier: %v", err)
	}
	if req.GetFingerprint() != nil {
		t.Fatal("T0 无浏览器指纹面，不应携带 FingerprintSpec")
	}
	if req.GetTier() != toProtoTier(core.TierT0) {
		t.Fatal("T0 请求档位应为 T0")
	}
}

// --- 5.4 升级人工 cognition fallback 桥接 ---

// Test_EscalationBridge_ForwardsToCognition：stealth 升级事件经桥接翻译为
// cognition.EscalationEvent 交 human fallback 记录，含域/档/原因、无明文。
func Test_EscalationBridge_ForwardsToCognition(t *testing.T) {
	var got []cognition.EscalationEvent
	fixed := time.Date(2026, 7, 12, 1, 2, 3, 0, time.UTC)
	sink := NewEscalationBridge(func(e cognition.EscalationEvent) { got = append(got, e) },
		func() time.Time { return fixed })

	sink(stealth.EscalationEvent{Domain: "captcha.example", Tier: core.TierT3, Reason: "hard-challenge"})
	if len(got) != 1 {
		t.Fatalf("应记录 1 条升级事件，实际 %d", len(got))
	}
	ev := got[0]
	if ev.ContextRef != "captcha.example" {
		t.Fatalf("ContextRef 应为域，实际 %q", ev.ContextRef)
	}
	if !contains(ev.Reason, "hard-challenge") || !contains(ev.Reason, "T3") {
		t.Fatalf("Reason 应含原因与档位，实际 %q", ev.Reason)
	}
	if !ev.At.Equal(fixed) {
		t.Fatalf("At 应为注入时钟，实际 %v", ev.At)
	}
}

// Test_EscalationBridge_NilRecordSafe：record 为 nil 时桥接安全（无 Agent 照常止损，I-6）。
func Test_EscalationBridge_NilRecordSafe(t *testing.T) {
	sink := NewEscalationBridge(nil, nil)
	sink(stealth.EscalationEvent{Domain: "d", Tier: core.TierT3, Reason: "x"}) // 不 panic 即通过
}

// --- 5.6 选档接入会话请求入口装配 ---

// Test_AcquireForRequest_RoutesThroughSelection：装配选档器后请求经选档 → Acquire
// （探针判定 gate → 最小够用档），落地档位与探针 gate 期望一致。
func Test_AcquireForRequest_RoutesThroughSelection(t *testing.T) {
	launcher := &wireLauncher{}
	svc := New(core.DefaultRuntimeConfig(), discardLogger(),
		WithBrowser(launcher, &wireProfiles{}),
		WithSelector(stealth.WithProbe(&wireProbe{sig: stealth.ProbeSignal{RequiresJS: true}})), // → T1
	)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	esc, err := svc.AcquireForRequest(context.Background(),
		core.IdentityRequest{Domain: "js.example", Identity: "A"}, core.TierUnspecified)
	if err != nil {
		t.Fatalf("AcquireForRequest: %v", err)
	}
	if esc.Tier() != core.TierT1 {
		t.Fatalf("选档应据探针 gate 选 T1，实际 %s", stealth.TierName(esc.Tier()))
	}
	if launcher.lastTier != core.TierT1 {
		t.Fatalf("池应以选定档位 T1 冷启动，实际 %s", stealth.TierName(launcher.lastTier))
	}
}

// Test_AcquireForRequest_FallbackExplicitTier：未装配选档器时回落"调用方显式传 tier"
// （不探针/不选档），池以显式档位落地（tasks 5.6 回落 / 7.11 回滚）。
func Test_AcquireForRequest_FallbackExplicitTier(t *testing.T) {
	launcher := &wireLauncher{}
	svc := New(core.DefaultRuntimeConfig(), discardLogger(), WithBrowser(launcher, &wireProfiles{}))
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	esc, err := svc.AcquireForRequest(context.Background(),
		core.IdentityRequest{Domain: "d.example", Identity: "A"}, core.TierT2)
	if err != nil {
		t.Fatalf("AcquireForRequest（回落）: %v", err)
	}
	if esc.Tier() != core.TierT2 {
		t.Fatalf("回落应以显式档位 T2 落地，实际 %s", stealth.TierName(esc.Tier()))
	}
	if launcher.lastTier != core.TierT2 {
		t.Fatalf("池应以显式档位 T2 冷启动，实际 %s", stealth.TierName(launcher.lastTier))
	}
}

// Test_AcquireForRequest_NoPool：Start 前调用返回 ErrNoPool。
func Test_AcquireForRequest_NoPool(t *testing.T) {
	svc := New(core.DefaultRuntimeConfig(), discardLogger())
	if _, err := svc.AcquireForRequest(context.Background(),
		core.IdentityRequest{Domain: "d", Identity: "A"}, core.TierT2); err == nil {
		t.Fatal("Start 前应返回错误")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ---- 5.6 装配测试用 fake（transport 白盒测试，池经真实 pool.New + fake 驱动） ----

type wireLauncher struct {
	seq      int
	lastTier core.Tier
}

func (l *wireLauncher) Launch(ctx context.Context, id core.Identity, tier core.Tier, proxy *core.ProxySpec) (core.Session, error) {
	l.seq++
	l.lastTier = tier
	return &wireSession{id: id, tier: tier, seq: l.seq}, nil
}

type wireProfiles struct{}

func (wireProfiles) Select(req core.IdentityRequest) (core.Identity, error) {
	return core.Identity{Spec: core.IdentitySpec{Profile: "p", Seed: req.Identity}}, nil
}

type wireProbe struct{ sig stealth.ProbeSignal }

func (p *wireProbe) Run(ctx context.Context, domain string) (stealth.ProbeSignal, error) {
	return p.sig, nil
}

type wireSession struct {
	id   core.Identity
	tier core.Tier
	seq  int
}

func (s *wireSession) ID() string                                            { return "sess" }
func (s *wireSession) State() core.State                                     { return core.StateReady }
func (s *wireSession) Identity() core.Identity                               { return s.id }
func (s *wireSession) Tier() core.Tier                                       { return s.tier }
func (s *wireSession) MarkBusy(ctx context.Context) error                    { return nil }
func (s *wireSession) Complete(ctx context.Context) error                    { return nil }
func (s *wireSession) Recover(ctx context.Context, cp core.Checkpoint) error { return nil }
func (s *wireSession) Reuse(ctx context.Context) error                       { return nil }
func (s *wireSession) Drain(ctx context.Context) error                       { return nil }
func (s *wireSession) Close(ctx context.Context) error                       { return nil }
func (s *wireSession) Node() core.BrowserNode                                { return nil }
func (s *wireSession) Handle() core.SessionHandle                            { return core.SessionHandle{ID: "sess"} }
func (s *wireSession) Page() core.PageRef                                    { return core.PageRef{} }
