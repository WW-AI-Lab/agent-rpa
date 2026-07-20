package nodeadapter_test

import (
	"context"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/lifecycle"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/nodeadapter"
)

// TestAdapterFiveMethods 断言适配器把 BrowserNodeClient 的 5 方法子集正确转为
// core.BrowserNode 领域调用（对应 spec「BrowserNodeClient 到 core.BrowserNode
// 适配」的方法互转正确性，tasks 4.1）。
func TestAdapterFiveMethods(t *testing.T) {
	// fake 声明 T2 语义（含 T0/T1/T2），验证 Caps.SupportedTiers 的枚举互转。
	client := newFakeClientForTier(t, browsernode.Tier_TIER_T2)
	adapter := nodeadapter.New(client)
	ctx := context.Background()

	caps, err := adapter.Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	if !caps.JSExecution {
		t.Error("T2 fake 应声明 JSExecution=true")
	}
	if !containsTier(caps.SupportedTiers, core.TierT2) {
		t.Errorf("SupportedTiers 应含 T2，实际 %+v", caps.SupportedTiers)
	}

	handle, err := adapter.LaunchSession(ctx, core.Identity{Spec: core.IdentitySpec{Profile: "p", Seed: "A"}}, core.TierT2, nil)
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	if handle.ID == "" {
		t.Fatal("LaunchSession 应返回非空会话句柄")
	}

	report, err := adapter.SelfCheck(ctx, handle)
	if err != nil {
		t.Fatalf("SelfCheck: %v", err)
	}
	// 未携带指纹时 fake 恒返回自洽 + 地理一致。
	if !report.Coherent || !report.GeoConsistent {
		t.Errorf("默认自检应自洽且地理一致，实际 %+v", report)
	}

	ref, err := adapter.SaveState(ctx, handle)
	if err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	if ref.Path == "" {
		t.Error("SaveState 应返回非空状态引用")
	}

	if err := adapter.CloseSession(ctx, handle); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
}

// TestAdapterUsesLaunchRequestBuilder 锁定生产 fingerprint 接缝不会被适配器
// 默认请求覆盖：注入 builder 后 LaunchSession 必须逐次调用它。
func TestAdapterUsesLaunchRequestBuilder(t *testing.T) {
	client := newFakeClientForTier(t, browsernode.Tier_TIER_T2)
	called := false
	adapter := nodeadapter.New(client, nodeadapter.WithLaunchRequestBuilder(
		func(id core.Identity, tier core.Tier, proxy *core.ProxySpec) (*browsernode.LaunchSessionRequest, error) {
			called = true
			return &browsernode.LaunchSessionRequest{
				Identity: &browsernode.IdentitySpec{Profile: id.Spec.Profile, Seed: id.Spec.Seed},
				Tier:     browsernode.Tier_TIER_T2,
				Fingerprint: &browsernode.FingerprintSpec{
					OsFamily:  "macOS",
					UserAgent: "deliberately-incomplete",
				},
			}, nil
		},
	))
	h, err := adapter.LaunchSession(context.Background(), core.Identity{Spec: core.IdentitySpec{Profile: "p", Seed: "A"}}, core.TierT2, nil)
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	if !called {
		t.Fatal("注入的 LaunchRequestBuilder 未被调用")
	}
	report, err := adapter.SelfCheck(context.Background(), h)
	if err != nil {
		t.Fatalf("SelfCheck: %v", err)
	}
	if report.Coherent {
		t.Fatal("fake 未收到 builder 注入的故意不自洽 fingerprint")
	}
}

// TestAdapterRawClient 断言适配器暴露原始 14 方法客户端（回放借用出口，D1）。
func TestAdapterRawClient(t *testing.T) {
	client := newFakeClientForTier(t, browsernode.Tier_TIER_T2)
	adapter := nodeadapter.New(client)
	if adapter.RawClient() == nil {
		t.Fatal("RawClient 应返回可用的完整契约客户端")
	}
	if _, err := adapter.RawClient().Capabilities(context.Background(), &browsernode.CapabilitiesRequest{}); err != nil {
		t.Fatalf("RawClient 应透明转发未覆盖的契约方法: %v", err)
	}
}

// TestAdapterTracksCurrentPage 验证完整契约客户端的 Navigate 响应会更新
// session→page 只读视图，CloseSession 后清除；这是 lifecycle.Session.Page 与
// SessionLease.BrowserSession 不再恒返回 nil 的底层接缝。
func TestAdapterTracksCurrentPage(t *testing.T) {
	adapter := nodeadapter.New(newFakeClientForTier(t, browsernode.Tier_TIER_T2))
	ctx := context.Background()

	launched, err := adapter.RawClient().LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: "p", Seed: "A"},
		Tier:     browsernode.Tier_TIER_T2,
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	h := launched.GetSession()
	if got := adapter.CurrentPage(core.SessionHandle{ID: h.GetId()}); got.ID != "" {
		t.Fatalf("尚未导航时 PageRef 应为零值，got %q", got.ID)
	}

	navigated, err := adapter.RawClient().Navigate(ctx, &browsernode.NavigateRequest{
		Session: h,
		Url:     "https://example.com",
	})
	if err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	want := navigated.GetPage().GetId()
	if want == "" {
		t.Fatal("fake Navigate 应返回非空 PageRef")
	}
	if got := adapter.CurrentPage(core.SessionHandle{ID: h.GetId()}); got.ID != want {
		t.Fatalf("CurrentPage = %q, want %q", got.ID, want)
	}

	if _, err := adapter.RawClient().CloseSession(ctx, &browsernode.CloseSessionRequest{Session: h}); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
	if got := adapter.CurrentPage(core.SessionHandle{ID: h.GetId()}); got.ID != "" {
		t.Fatalf("关闭会话后 PageRef 应清除，got %q", got.ID)
	}
}

// TestAdapterLifecycleParityWithFakeNode 是 I-1 契约测试（tasks 4.2，spec
// 「适配后走通生命周期核心方法」「承载/驱动替换契约不变」）：适配器包装的
// core.BrowserNode 与 in-memory core.FakeNode 过同一 lifecycle 冷启动用例，
// 两者都应抵达 Ready，行为一致——证明换驱动（真实 client→adapter）无需改动
// 生命周期/池代码。
func TestAdapterLifecycleParityWithFakeNode(t *testing.T) {
	cfg := core.DefaultRuntimeConfig()
	id := core.Identity{Spec: core.IdentitySpec{Profile: "p", Seed: "A"}}

	nodes := map[string]core.BrowserNode{
		"fakeNode": core.NewFakeNode(),
		"adapter":  nodeadapter.New(newFakeClientForTier(t, browsernode.Tier_TIER_T2)),
	}
	for name, node := range nodes {
		t.Run(name, func(t *testing.T) {
			mgr := lifecycle.New(node, cfg, nil)
			sess, err := mgr.Launch(context.Background(), id, core.TierT2, nil)
			if err != nil {
				t.Fatalf("Launch 应经 Warming 自检门抵达 Ready: %v", err)
			}
			if sess.State() != core.StateReady {
				t.Errorf("会话状态应为 Ready，实际 %s", sess.State())
			}
			if sess.Node() == nil {
				t.Error("会话应暴露其底层 BrowserNode（D1 接缝）")
			}
			if err := sess.Drain(context.Background()); err != nil {
				t.Fatalf("Drain: %v", err)
			}
			if err := sess.Close(context.Background()); err != nil {
				t.Fatalf("Close: %v", err)
			}
		})
	}
}

func newFakeClientForTier(t *testing.T, tier browsernode.Tier) browsernode.BrowserNodeClient {
	t.Helper()
	return fake.HarnessForTier(tier)(t)
}

func containsTier(tiers []core.Tier, want core.Tier) bool {
	for _, tr := range tiers {
		if tr == want {
			return true
		}
	}
	return false
}
