package transport

import (
	"context"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/stealth"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// Test_StealthRollbackDecoupling 守护 7.11（回滚验证，对齐 design Migration Plan）：
//
//   - 撤选档装配（不调用 WithSelector）后请求回落"调用方显式传 tier"、经 Acquire 落地；
//   - 不注入真实驱动（不调用 WithBrowser）即回落空池形态（I-6 合法形态，Start/Stop 无害）；
//   - transport.New 无 Option 时与既有签名行为等价（main.go 调用点不受影响）。
//
// 无 proto / 持久化 schema / 配置顶层段变更：本 change 只新增 internal/stealth 包 +
// 接口内 Tier.Compatible 细化 + 装配缝，撤下装配即回退既有行为。
func Test_StealthRollbackDecoupling(t *testing.T) {
	ctx := context.Background()

	// 1) 撤选档装配 + 真实驱动：空池形态照常启停（I-6）。
	empty := New(core.DefaultRuntimeConfig(), discardLogger())
	if err := empty.Start(ctx); err != nil {
		t.Fatalf("空池 Start: %v", err)
	}
	if empty.selector != nil {
		t.Fatal("未装配 WithSelector 时不应构造选档器")
	}
	if err := empty.Stop(ctx); err != nil {
		t.Fatalf("空池 Stop: %v", err)
	}

	// 2) 有驱动、撤选档：请求回落显式档位（不探针/不选档）。
	launcher := &wireLauncher{}
	svc := New(core.DefaultRuntimeConfig(), discardLogger(), WithBrowser(launcher, &wireProfiles{}))
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	esc, err := svc.AcquireForRequest(ctx, core.IdentityRequest{Domain: "d", Identity: "A"}, core.TierT2)
	if err != nil {
		t.Fatalf("回落 AcquireForRequest: %v", err)
	}
	if esc.Tier() != core.TierT2 || launcher.lastTier != core.TierT2 {
		t.Fatalf("撤选档应回落显式档位 T2，实际 esc=%s launch=%s",
			stealth.TierName(esc.Tier()), stealth.TierName(launcher.lastTier))
	}
}
