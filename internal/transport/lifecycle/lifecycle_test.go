package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// testIdentity 是各用例共用的稳定身份（地理自洽），避免每处重复构造。
func testIdentity() core.Identity {
	return core.Identity{
		Spec: core.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "identity-A"},
		Geo:  core.Geo{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US"},
		// StateDir 是该身份专属目录引用，不含明文机密（I-5）。
		StateDir: "/tmp/praxis-state/identity-A",
	}
}

// discardLogger 用于不关心日志内容的用例，静默转移日志避免污染测试输出。
func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func newManager(node core.BrowserNode) *Manager {
	return New(node, core.DefaultRuntimeConfig(), discardLogger())
}

// --- 2.2 Launching→Warming→Ready 正常路径 ---

func TestLaunchHappyPath(t *testing.T) {
	fake := core.NewFakeNode()
	mgr := newManager(fake)

	sess, err := mgr.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err != nil {
		t.Fatalf("正常路径 Launch 不应报错: %v", err)
	}
	if got := sess.State(); got != core.StateReady {
		t.Fatalf("Launch 后状态 = %s, want Ready", got)
	}
	// 会话 ID 必须是驱动分配的 SessionHandle.ID（fake 首个句柄为 fake-sess-1）。
	if got := sess.ID(); got != "fake-sess-1" {
		t.Errorf("会话 ID = %q, want fake-sess-1（须用 SessionHandle.ID）", got)
	}
	if fake.LaunchCount != 1 || fake.SelfCheckCount != 1 {
		t.Errorf("LaunchCount=%d SelfCheckCount=%d, want 1/1（须经 LaunchSession + SelfCheck）",
			fake.LaunchCount, fake.SelfCheckCount)
	}
	if fake.LiveCount() != 1 {
		t.Errorf("LiveCount=%d, want 1（Ready 会话应持有存活句柄）", fake.LiveCount())
	}
}

// --- 2.3 Warming 自检门三分支 + LaunchSession 失败 ---

func TestWarmingGateCoherenceFail(t *testing.T) {
	fake := core.NewFakeNode()
	fake.SelfCheckFunc = func(core.SessionHandle) (core.CoherenceReport, error) {
		return core.CoherenceFailReport(), nil
	}
	mgr := newManager(fake)

	sess, err := mgr.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err == nil {
		t.Fatal("指纹不自洽应拒启并返回错误")
	}
	if sess != nil {
		t.Errorf("拒启时不应返回会话, got %v", sess)
	}
	reason, ok := core.RejectReasonOf(err)
	if !ok || reason != core.RejectCoherenceFail {
		t.Errorf("拒启原因 = (%q,%v), want (CoherenceFail,true)", reason, ok)
	}
	// 拒启后须清理：CloseSession 关闭进程、无句柄泄漏（守无泄漏）。
	if fake.LiveCount() != 0 {
		t.Errorf("LiveCount=%d, want 0（拒启会话须被关闭）", fake.LiveCount())
	}
	if fake.CloseCount != 1 {
		t.Errorf("CloseCount=%d, want 1（LaunchFailed→Idle 须 CloseSession）", fake.CloseCount)
	}
}

func TestWarmingGateGeoMismatch(t *testing.T) {
	fake := core.NewFakeNode()
	fake.SelfCheckFunc = func(core.SessionHandle) (core.CoherenceReport, error) {
		return core.GeoMismatchReport(), nil
	}
	mgr := newManager(fake)

	_, err := mgr.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err == nil {
		t.Fatal("地理不一致应拒启并返回错误")
	}
	reason, ok := core.RejectReasonOf(err)
	if !ok || reason != core.RejectGeoMismatch {
		t.Errorf("拒启原因 = (%q,%v), want (GeoMismatch,true)", reason, ok)
	}
	if fake.LiveCount() != 0 {
		t.Errorf("LiveCount=%d, want 0", fake.LiveCount())
	}
}

func TestWarmingGatePass(t *testing.T) {
	fake := core.NewFakeNode()
	// 显式注入"自洽 + 地理一致"报告，断言放行进入 Ready。
	fake.SelfCheckFunc = func(core.SessionHandle) (core.CoherenceReport, error) {
		return core.CoherenceReport{Coherent: true, GeoConsistent: true}, nil
	}
	mgr := newManager(fake)

	sess, err := mgr.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err != nil {
		t.Fatalf("自检通过不应报错: %v", err)
	}
	if got := sess.State(); got != core.StateReady {
		t.Errorf("自检通过后状态 = %s, want Ready", got)
	}
}

func TestLaunchSessionErrorNoLeak(t *testing.T) {
	fake := core.NewFakeNode()
	fake.LaunchFunc = func(core.IdentitySpec, core.Tier, *core.ProxySpec) (core.SessionHandle, error) {
		return core.SessionHandle{}, errors.New("driver launch boom")
	}
	mgr := newManager(fake)

	sess, err := mgr.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err == nil {
		t.Fatal("LaunchSession 失败应返回错误")
	}
	if sess != nil {
		t.Errorf("启动失败不应返回会话, got %v", sess)
	}
	// LaunchSession 失败非自检拒启，不应被判定为 RejectReason。
	if _, ok := core.RejectReasonOf(err); ok {
		t.Error("LaunchSession 失败不应被识别为自检拒启原因")
	}
	if fake.LiveCount() != 0 {
		t.Errorf("LiveCount=%d, want 0（未起进程无泄漏）", fake.LiveCount())
	}
	if fake.SelfCheckCount != 0 {
		t.Errorf("SelfCheckCount=%d, want 0（无句柄不应自检）", fake.SelfCheckCount)
	}
}

// --- 2.4 崩溃恢复：从检查点续跑 / 重试超限 / 恢复后复检 ---

func recoverableSession(t *testing.T, fake *core.FakeNode, cfg core.RuntimeConfig) *session {
	t.Helper()
	mgr := New(fake, cfg, discardLogger())
	s, err := mgr.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err != nil {
		t.Fatalf("前置 Launch 失败: %v", err)
	}
	if err := s.MarkBusy(context.Background()); err != nil {
		t.Fatalf("前置 MarkBusy 失败: %v", err)
	}
	return s.(*session)
}

func TestRecoverResumesFromCheckpoint(t *testing.T) {
	fake := core.NewFakeNode()
	sess := recoverableSession(t, fake, core.DefaultRuntimeConfig())

	launchesBefore, checksBefore := fake.LaunchCount, fake.SelfCheckCount
	cp := core.Checkpoint{
		URL:      "https://example.com/checkout/step-3",
		State:    core.StateRef{Path: "state://identity-A/snapshot-1"},
		Progress: "replay-node-42",
	}
	if err := sess.Recover(context.Background(), cp); err != nil {
		t.Fatalf("从检查点恢复不应报错: %v", err)
	}
	if got := sess.State(); got != core.StateReady {
		t.Fatalf("恢复成功后状态 = %s, want Ready", got)
	}
	// 续跑落点必须来自 cp，而非从技能起点重跑。
	if sess.ResumedURL() != cp.URL {
		t.Errorf("ResumedURL = %q, want %q（须从检查点续跑）", sess.ResumedURL(), cp.URL)
	}
	if sess.ResumedProgress() != cp.Progress {
		t.Errorf("ResumedProgress = %q, want %q", sess.ResumedProgress(), cp.Progress)
	}
	// 恢复路径须重建进程并再次自检（I-3）。
	if fake.LaunchCount != launchesBefore+1 {
		t.Errorf("LaunchCount 增量 = %d, want 1（恢复须重建进程）", fake.LaunchCount-launchesBefore)
	}
	if fake.SelfCheckCount != checksBefore+1 {
		t.Errorf("SelfCheckCount 增量 = %d, want 1（恢复须重新自检）", fake.SelfCheckCount-checksBefore)
	}
	if fake.LiveCount() != 1 {
		t.Errorf("LiveCount=%d, want 1（恢复后持有唯一新句柄，旧句柄已关）", fake.LiveCount())
	}
}

func TestRecoverRetryExhaustedFails(t *testing.T) {
	fake := core.NewFakeNode()
	var launchN int
	fake.LaunchFunc = func(core.IdentitySpec, core.Tier, *core.ProxySpec) (core.SessionHandle, error) {
		launchN++
		if launchN == 1 {
			return core.SessionHandle{ID: "sess-initial"}, nil // 首启成功
		}
		return core.SessionHandle{}, errors.New("relaunch boom") // 恢复期重建始终失败
	}
	cfg := core.DefaultRuntimeConfig()
	cfg.Recovery.MaxRetries = 2
	sess := recoverableSession(t, fake, cfg)

	err := sess.Recover(context.Background(), core.Checkpoint{URL: "https://x/y"})
	if err == nil {
		t.Fatal("重建始终失败应在超限后返回错误")
	}
	if got := sess.State(); got != core.StateFailed {
		t.Fatalf("重试超限后状态 = %s, want Failed", got)
	}
	// 首启 1 次 + 恢复重试 MaxRetries 次。
	if launchN != 1+cfg.Recovery.MaxRetries {
		t.Errorf("LaunchSession 调用 %d 次, want %d", launchN, 1+cfg.Recovery.MaxRetries)
	}
	if fake.LiveCount() != 0 {
		t.Errorf("LiveCount=%d, want 0（失败会话不留存活句柄）", fake.LiveCount())
	}
}

func TestRecoverRechecksSelfCheckAndBlocksReady(t *testing.T) {
	fake := core.NewFakeNode()
	var checkN int
	fake.SelfCheckFunc = func(core.SessionHandle) (core.CoherenceReport, error) {
		checkN++
		if checkN == 1 {
			return core.CoherenceReport{Coherent: true, GeoConsistent: true}, nil // 首启通过
		}
		return core.CoherenceFailReport(), nil // 恢复期自检始终不自洽
	}
	cfg := core.DefaultRuntimeConfig()
	cfg.Recovery.MaxRetries = 3
	sess := recoverableSession(t, fake, cfg)

	err := sess.Recover(context.Background(), core.Checkpoint{URL: "https://x/y"})
	if err == nil {
		t.Fatal("恢复自检始终不过应返回错误，且不得进入 Ready")
	}
	// 恢复后复检：每次重试都调用一次 SelfCheck（首启 1 + 恢复 MaxRetries）。
	if checkN != 1+cfg.Recovery.MaxRetries {
		t.Errorf("SelfCheck 调用 %d 次, want %d（恢复须逐次复检）", checkN, 1+cfg.Recovery.MaxRetries)
	}
	if got := sess.State(); got == core.StateReady {
		t.Fatal("恢复自检不过绝不能进入 Ready（守 I-3）")
	}
	if got := sess.State(); got != core.StateFailed {
		t.Errorf("状态 = %s, want Failed", got)
	}
	// 失败原因应保留自检拒启语义。
	if reason, ok := core.RejectReasonOf(err); !ok || reason != core.RejectCoherenceFail {
		t.Errorf("恢复失败原因 = (%q,%v), want (CoherenceFail,true)", reason, ok)
	}
}

// --- 2.5 空闲回收：启动→Drain→Close 后无泄漏 ---

func TestDrainCloseNoLeak(t *testing.T) {
	fake := core.NewFakeNode()
	mgr := newManager(fake)

	sess, err := mgr.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err != nil {
		t.Fatalf("Launch 失败: %v", err)
	}
	if fake.LiveCount() != 1 {
		t.Fatalf("Launch 后 LiveCount=%d, want 1", fake.LiveCount())
	}

	if err := sess.Drain(context.Background()); err != nil {
		t.Fatalf("Drain 失败: %v", err)
	}
	if got := sess.State(); got != core.StateParked {
		t.Fatalf("Drain 后状态 = %s, want Parked", got)
	}
	if fake.SaveStateCount != 1 {
		t.Errorf("SaveStateCount=%d, want 1（Draining 须持久化）", fake.SaveStateCount)
	}

	if err := sess.Close(context.Background()); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
	if got := sess.State(); got != core.StateIdle {
		t.Fatalf("Close 后状态 = %s, want Idle", got)
	}
	// 一轮"启动→Drain→Close"周期后进程/句柄计数须归零（无泄漏）。
	if fake.LiveCount() != 0 {
		t.Errorf("回收后 LiveCount=%d, want 0（无泄漏）", fake.LiveCount())
	}
}

func TestReuseRechecksAndReadies(t *testing.T) {
	fake := core.NewFakeNode()
	mgr := newManager(fake)

	sess, err := mgr.Launch(context.Background(), testIdentity(), core.TierT2, nil)
	if err != nil {
		t.Fatalf("Launch 失败: %v", err)
	}
	if err := sess.Drain(context.Background()); err != nil {
		t.Fatalf("Drain 失败: %v", err)
	}
	checksBefore := fake.SelfCheckCount
	if err := sess.Reuse(context.Background()); err != nil {
		t.Fatalf("暖复用应成功: %v", err)
	}
	if got := sess.State(); got != core.StateReady {
		t.Fatalf("Reuse 后状态 = %s, want Ready", got)
	}
	// 复用须经自检门复检（I-3）。
	if fake.SelfCheckCount != checksBefore+1 {
		t.Errorf("Reuse 未触发复检: SelfCheckCount 增量 = %d, want 1", fake.SelfCheckCount-checksBefore)
	}
}

// --- 2.6 无机密明文（I-5）：持久化引用与日志不泄漏明文 ---

func TestNoPlaintextSecrets(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// 明文"密码样"字符串：无论出现在检查点 URL/进度还是代理凭据里，都不得进入日志或状态引用。
	const secret = "PASSWORD-hunter2-should-never-appear"

	fake := core.NewFakeNode()
	// SaveState 必须返回不透明引用而非承载明文（本用例断言其不含 secret）。
	fake.SaveStateFunc = func(s core.SessionHandle) (core.StateRef, error) {
		return core.StateRef{Path: "state://" + s.ID + "/snapshot"}, nil
	}
	mgr := New(fake, core.DefaultRuntimeConfig(), logger)

	// 代理凭据只经 %vault:...% 占位引用，绝不写明文（I-5）。
	proxy := &core.ProxySpec{
		URL:                 "http://proxy.example:8080",
		CredentialSecretRef: "%vault:proxy/identity-A%",
		Geo:                 core.Geo{Country: "US", Timezone: "America/Los_Angeles", Language: "en-US"},
	}

	sess, err := mgr.Launch(context.Background(), testIdentity(), core.TierT2, proxy)
	if err != nil {
		t.Fatalf("Launch 失败: %v", err)
	}
	if err := sess.MarkBusy(context.Background()); err != nil {
		t.Fatalf("MarkBusy 失败: %v", err)
	}
	// 检查点里塞入含明文的 URL/进度，模拟上游误传；本切片不得把它写进日志。
	cp := core.Checkpoint{
		URL:      "https://example.com/account?token=" + secret,
		State:    core.StateRef{Path: "state://identity-A/opaque"},
		Progress: "resume-after=" + secret,
	}
	if err := sess.Recover(context.Background(), cp); err != nil {
		t.Fatalf("Recover 失败: %v", err)
	}
	if err := sess.Drain(context.Background()); err != nil {
		t.Fatalf("Drain 失败: %v", err)
	}
	if err := sess.Close(context.Background()); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}

	// 断言：全程结构化日志中不出现任何明文机密。
	if logs := logBuf.String(); strings.Contains(logs, secret) {
		t.Errorf("日志泄漏明文机密：%s", logs)
	}
	// 断言：持久化状态引用是不透明引用，不含明文。
	ref := sess.(*session).Checkpoint().State
	if ref.Path == "" || !strings.HasPrefix(ref.Path, "state://") {
		t.Errorf("StateRef.Path = %q, want 不透明引用（state:// 前缀）", ref.Path)
	}
	if strings.Contains(ref.Path, secret) {
		t.Errorf("StateRef.Path 泄漏明文机密: %q", ref.Path)
	}
}
