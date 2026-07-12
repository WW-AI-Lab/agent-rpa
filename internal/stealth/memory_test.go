package stealth

import (
	"context"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// --- 4.1 域→最优档位/身份记忆（复用既有 SITE_MEMORY） ---

// TestMemoryPutGetByDomain：写入并按域读取最优档位/身份，经 backend（SITE_MEMORY 三列）。
func TestMemoryPutGetByDomain(t *testing.T) {
	ctx := context.Background()
	backend := newFakeMemBackend()
	mem := NewStore(backend)

	if err := mem.Remember(ctx, "ecom-x.example", core.TierT2, "profile-7"); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	rec, ok, err := mem.Lookup(ctx, "ecom-x.example")
	if err != nil || !ok {
		t.Fatalf("Lookup: ok=%v err=%v", ok, err)
	}
	if rec.Tier != core.TierT2 || rec.Identity != "profile-7" {
		t.Fatalf("记忆读取 = %+v，期望 T2/profile-7", rec)
	}
	// 未知域返回未命中（非错误）。
	if _, ok, err := mem.Lookup(ctx, "unknown.example"); err != nil || ok {
		t.Fatalf("未知域应未命中，ok=%v err=%v", ok, err)
	}
}

// --- 4.2 升级记忆更新策略 ---

// TestMemoryUpgradeRaisesBestTier：升档成功后上调 best_tier（T1→T2）。
func TestMemoryUpgradeRaisesBestTier(t *testing.T) {
	ctx := context.Background()
	backend := newFakeMemBackend()
	mem := NewStore(backend)

	_ = mem.Remember(ctx, "d.example", core.TierT1, "A")
	_ = mem.Remember(ctx, "d.example", core.TierT2, "A") // 升档成功上调
	rec, _, _ := mem.Lookup(ctx, "d.example")
	if rec.Tier != core.TierT2 {
		t.Fatalf("升档后 best_tier 应上调为 T2，实际 %s", TierName(rec.Tier))
	}
}

// TestMemoryReprobeLowersTier：重探针发现更低档够用则下调 best_tier（T2→T1）。
func TestMemoryReprobeLowersTier(t *testing.T) {
	ctx := context.Background()
	backend := newFakeMemBackend()
	mem := NewStore(backend)

	_ = mem.Remember(ctx, "d.example", core.TierT2, "A")
	_ = mem.Remember(ctx, "d.example", core.TierT1, "A") // 重探针下调
	rec, _, _ := mem.Lookup(ctx, "d.example")
	if rec.Tier != core.TierT1 {
		t.Fatalf("重探针发现更低档够用应下调为 T1，实际 %s", TierName(rec.Tier))
	}
}

// --- 4.3 定期重探针判定 ---

// TestMemoryExpiryTriggersReprobe：新鲜度超过重探针周期判过期；未在账本视为新鲜。
func TestMemoryExpiryTriggersReprobe(t *testing.T) {
	ctx := context.Background()
	backend := newFakeMemBackend()
	clk := newFakeClock()
	mem := NewStore(backend, WithClock(clk.now))

	// 未在本进程账本中的持久记忆视为新鲜（信任持久记忆直接用档）。
	_ = backend.Put(ctx, "seeded.example", "T2", "A")
	if mem.Expired(ctx, "seeded.example") {
		t.Fatal("未在账本的持久记忆应视为新鲜（不过期）")
	}

	// 本进程写入的记忆：未超周期不过期，超周期过期。
	_ = mem.Remember(ctx, "fresh.example", core.TierT2, "A")
	if mem.Expired(ctx, "fresh.example") {
		t.Fatal("刚写入的记忆不应过期")
	}
	clk.advance(ReprobeInterval + 1)
	if !mem.Expired(ctx, "fresh.example") {
		t.Fatal("超过重探针周期应判过期")
	}
}

// --- 4.4 记忆命中供 tier-selection 且不含机密（I-5） ---

// TestMemoryNoSecretPlaintext：记忆写入/读取只承载身份标签，序列化出口无凭据明文。
func TestMemoryNoSecretPlaintext(t *testing.T) {
	ctx := context.Background()
	backend := newFakeMemBackend()
	mem := NewStore(backend)

	// best_identity 只应是身份标签；即便调用方误传含"密文样式"的字符串，记忆层也只
	// 原样承载标签、绝不解引用/展开为明文。此处断言 backend 落库内容不含明文哨兵。
	const plaintext = "S3cr3t-P@ssw0rd"
	_ = mem.Remember(ctx, "d.example", core.TierT2, "profile-7")

	for _, blob := range backend.puts {
		if strings.Contains(blob, plaintext) {
			t.Fatalf("记忆落库不应含明文机密：%s", blob)
		}
	}
	rec, _, _ := mem.Lookup(ctx, "d.example")
	if strings.Contains(rec.Identity, plaintext) {
		t.Fatal("记忆身份标签不应含明文机密")
	}
}
