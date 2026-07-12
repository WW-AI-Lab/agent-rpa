package transport

import (
	"context"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/stealth"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// Test_SiteMemoryBackend_RoundTripViaRegistry 守护 site-memory「复用既有 SITE_MEMORY
// 不改 schema」（tasks 4.1，spec site-memory R1）：stealth.Store 经真实 skill-registry
// SITE_MEMORY 存取接口按域往返读写，未新建表/未改 Registry 接口。
func Test_SiteMemoryBackend_RoundTripViaRegistry(t *testing.T) {
	ctx := context.Background()
	reg, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer reg.Close()

	mem := stealth.NewStore(NewSiteMemoryBackend(reg))

	// 未命中：新库无该域记忆。
	if _, ok, err := mem.Lookup(ctx, "ecom-x.example"); err != nil || ok {
		t.Fatalf("空库应未命中，ok=%v err=%v", ok, err)
	}

	// 经 stealth 策略层写入 → 经真实 registry SITE_MEMORY 落库。
	if err := mem.Remember(ctx, "ecom-x.example", core.TierT2, "profile-7"); err != nil {
		t.Fatalf("Remember: %v", err)
	}

	// stealth 层按域读取往返一致。
	rec, ok, err := mem.Lookup(ctx, "ecom-x.example")
	if err != nil || !ok {
		t.Fatalf("Lookup: ok=%v err=%v", ok, err)
	}
	if rec.Tier != core.TierT2 || rec.Identity != "profile-7" {
		t.Fatalf("往返记忆 = %+v，期望 T2/profile-7", rec)
	}

	// 直接经 registry 既有接口读取同一行，证明"经既有 SITE_MEMORY 存取完成"。
	raw, err := reg.GetSiteMemory(ctx, "ecom-x.example")
	if err != nil {
		t.Fatalf("registry.GetSiteMemory: %v", err)
	}
	if raw.BestTier != "T2" || raw.BestIdentity != "profile-7" {
		t.Fatalf("registry 落库 = %+v，期望 best_tier=T2/best_identity=profile-7", raw)
	}

	// 升档上调：经同一 SITE_MEMORY upsert，不新建行。
	if err := mem.Remember(ctx, "ecom-x.example", core.TierT3, "profile-7"); err != nil {
		t.Fatalf("Remember 升档: %v", err)
	}
	raw2, _ := reg.GetSiteMemory(ctx, "ecom-x.example")
	if raw2.BestTier != "T3" {
		t.Fatalf("升档后 best_tier 应上调为 T3，实际 %s", raw2.BestTier)
	}
}
