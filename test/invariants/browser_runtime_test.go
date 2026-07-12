package invariants

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/lifecycle"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/pool"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/profile"
)

// TestInvariantReadyOnlyThroughSelfCheckGate 守护 I-3（任务 6.4）：任何进入 Ready 的
// 会话——冷启动与崩溃恢复两条路径——都必须经过 Warming 一致性自检门，绝无绕过。
//
// 正面：自洽节点下 Launch 到达 Ready 且确实调用了 SelfCheck。
// 反面：自检恒不自洽的节点，任何路径都不得产生 Ready 会话（含恢复复检）。
func TestInvariantReadyOnlyThroughSelfCheckGate(t *testing.T) {
	ctx := context.Background()

	t.Run("冷启动经自检门达 Ready", func(t *testing.T) {
		node := core.NewFakeNode()
		mgr := lifecycle.New(node, core.DefaultRuntimeConfig(), discardLogger())
		sess, err := mgr.Launch(ctx, core.Identity{Spec: core.IdentitySpec{Profile: "p", Seed: "A"}}, core.TierT2, nil)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if sess.State() != core.StateReady {
			t.Fatalf("状态 = %s, want Ready", sess.State())
		}
		if node.SelfCheckCount == 0 {
			t.Error("进入 Ready 前必须调用 SelfCheck（I-3）")
		}
	})

	t.Run("自检恒失败则任何路径都不得 Ready", func(t *testing.T) {
		node := core.NewFakeNode()
		node.SelfCheckFunc = func(core.SessionHandle) (core.CoherenceReport, error) {
			return core.CoherenceFailReport(), nil
		}
		mgr := lifecycle.New(node, core.DefaultRuntimeConfig(), discardLogger())

		// 冷启动路径：必被自检门拦下，返回拒启，不产生 Ready 会话。
		if _, err := mgr.Launch(ctx, core.Identity{Spec: core.IdentitySpec{Seed: "A"}}, core.TierT2, nil); err == nil {
			t.Fatal("自检恒失败时 Launch 不得成功")
		}
		if node.LiveCount() != 0 {
			t.Errorf("被拒会话不得残留存活句柄，LiveCount = %d", node.LiveCount())
		}
	})

	t.Run("恢复路径必须复检不得跳过", func(t *testing.T) {
		node := core.NewFakeNode()
		cfg := core.DefaultRuntimeConfig()
		cfg.Recovery.MaxRetries = 2
		mgr := lifecycle.New(node, cfg, discardLogger())
		sess, err := mgr.Launch(ctx, core.Identity{Spec: core.IdentitySpec{Seed: "A"}}, core.TierT2, nil)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		_ = sess.MarkBusy(ctx)

		// 恢复期自检恒失败 → 不得进入 Ready，最终判 Failed。
		node.SelfCheckFunc = func(core.SessionHandle) (core.CoherenceReport, error) {
			return core.GeoMismatchReport(), nil
		}
		countBefore := node.SelfCheckCount
		if err := sess.Recover(ctx, core.Checkpoint{URL: "https://x/y"}); err == nil {
			t.Fatal("恢复期自检恒失败应返回错误")
		}
		if sess.State() == core.StateReady {
			t.Error("恢复路径不得绕过自检门进入 Ready（I-3）")
		}
		if node.SelfCheckCount <= countBefore {
			t.Error("恢复路径必须再次经过自检门（I-3）")
		}
	})
}

// TestInvariantNoPlaintextSecretInRuntime 守护 I-5（任务 6.5）：机密只以 %vault:...%
// 占位流转；跑通一轮"冷启动（带代理凭据占位）→ 归还（SaveState）"后，运行日志、
// SaveState 状态引用、Profile 持久化状态目录中都不得出现机密明文或代理凭据/URL。
func TestInvariantNoPlaintextSecretInRuntime(t *testing.T) {
	const (
		vaultRef      = "%vault:proxy.cred%"
		proxyURL      = "http://residential.example:8080"
		fakePlaintext = "P@ssw0rd-PLAINTEXT-DO-NOT-LEAK"
	)

	buf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(buf, nil))

	cfg := core.DefaultRuntimeConfig()
	cfg.Proxy.Enabled = true

	node := core.NewFakeNode()
	profiles := profile.New(cfg, logger)
	mgr := lifecycle.New(node, cfg, logger)
	// 出口分配器返回一个只带 %vault:...% 凭据占位的代理（凭据绝不明文，I-5）。
	egress := staticEgress{proxy: &core.ProxySpec{
		URL:                 proxyURL,
		CredentialSecretRef: vaultRef,
		Geo:                 core.Geo{Country: "US", Timezone: "America/Los_Angeles", Language: "en-US"},
	}}
	p := pool.New(cfg, mgr, profiles, logger, pool.WithEgressAllocator(egress))
	ctx := context.Background()

	sess, err := p.Acquire(ctx, core.IdentityRequest{Domain: "shop.example", Identity: "identity-A"}, core.TierT2)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	stateDir := sess.Identity().StateDir
	if err := p.Release(ctx, sess); err != nil {
		t.Fatalf("Release: %v", err)
	}
	savedRef := sess.(interface{ Checkpoint() core.Checkpoint }).Checkpoint().State
	p.Drain(ctx)

	logs := buf.String()

	// 明文机密哨兵：任何输出中都绝不允许出现。
	if strings.Contains(logs, fakePlaintext) {
		t.Errorf("日志出现明文机密哨兵 %q", fakePlaintext)
	}
	// 代理凭据引用与 URL 都不得被记入日志（运行时不 spill 代理/机密材料）。
	if strings.Contains(logs, vaultRef) {
		t.Errorf("日志不得记录代理凭据占位 %q", vaultRef)
	}
	if strings.Contains(logs, proxyURL) {
		t.Errorf("日志不得记录代理 URL %q", proxyURL)
	}
	// SaveState 状态引用必须是不透明引用、不含明文机密（I-5）。
	if strings.Contains(savedRef.Path, fakePlaintext) || strings.Contains(savedRef.Path, "proxy.cred") {
		t.Errorf("SaveState 状态引用不得含机密：%q", savedRef.Path)
	}
	if savedRef.Path == "" || !strings.HasPrefix(savedRef.Path, "state://") {
		t.Errorf("SaveState 应返回不透明状态引用，got %q", savedRef.Path)
	}
	// Profile 持久化状态目录（一身份一目录）不得含明文机密或 seed 明文（由 hash 派生）。
	if strings.Contains(stateDir, fakePlaintext) || strings.Contains(stateDir, vaultRef) {
		t.Errorf("Profile 状态目录不得含机密：%q", stateDir)
	}
}

// staticEgress 是固定返回同一代理的出口分配器（I-5 测试用）。
type staticEgress struct{ proxy *core.ProxySpec }

func (e staticEgress) Allocate(core.IdentityRequest) (*core.ProxySpec, bool) {
	return e.proxy, true
}

// TestInvariantRuntimeRollbackCleanStartStop 守护回滚验证（任务 6.7）：运行时组件退回
// "空实现占位"（无驱动空池，即本 change 的生产形态）时，praxisd 仍能正常启停、
// /healthz 200，且停机后无残留 Parked 进程。
func TestInvariantRuntimeRollbackCleanStartStop(t *testing.T) {
	cfg := config.Default()
	cfg.Daemon.Listen = "127.0.0.1:0"
	d, srv := assembleDaemon(t, cfg, discardLogger())
	sigs, errCh := startDaemon(t, d, srv)

	// /healthz 就绪即 200（startDaemon 已等待就绪，这里再显式断言一次）。
	code, _ := httpGetBody(t, "http://"+srv.Addr()+"/healthz")
	if code != http.StatusOK {
		t.Fatalf("/healthz = %d, want 200", code)
	}
	// transport 组件必须在 /statusz 中可见且处于运行态。
	_, statusz := httpGetBody(t, "http://"+srv.Addr()+"/statusz")
	if !strings.Contains(statusz, `"transport"`) {
		t.Errorf("/statusz 未见 transport 组件:\n%s", statusz)
	}

	// 干净停机：无残留、无超时（空池 Drain 返回 0）。
	stopDaemon(t, sigs, errCh)
}
