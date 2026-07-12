package profile

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// newTestStore 构造一个带固定 StateBaseDir 的 Store，避免临时目录影响路径断言，
// 并统一注入 opts（如宿主 OS），使各测试相互独立、确定性。
func newTestStore(t *testing.T, cfg core.ProfileConfig, opts ...Option) *Store {
	t.Helper()
	if cfg.StateBaseDir == "" {
		cfg.StateBaseDir = t.TempDir()
	}
	return New(core.RuntimeConfig{Profile: cfg}, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), opts...)
}

// --- 4.1 Identity Profile 库：稳定性 + 宿主 OS 匹配 ---

// TestSelectStableIdentitySpec 断言同一逻辑身份两次 Select 返回字节级一致的
// IdentitySpec 与 StateDir（tasks.md 4.1「同身份返回字节级稳定画像」）。
func TestSelectStableIdentitySpec(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{}, WithHostOS("darwin", "arm64"))
	req := core.IdentityRequest{Domain: "example.com", Identity: "identity-A"}

	first, err := s.Select(req)
	if err != nil {
		t.Fatalf("首次 Select: %v", err)
	}
	second, err := s.Select(req)
	if err != nil {
		t.Fatalf("再次 Select: %v", err)
	}

	if first.Spec != second.Spec {
		t.Errorf("同身份两次 IdentitySpec 不一致: %+v vs %+v", first.Spec, second.Spec)
	}
	if first.StateDir != second.StateDir {
		t.Errorf("同身份两次 StateDir 不一致: %q vs %q", first.StateDir, second.StateDir)
	}
	if first.Spec.Seed != "identity-A" {
		t.Errorf("显式身份未被采用: Seed=%q", first.Spec.Seed)
	}
}

// TestSelectHostOSMatchDarwin 断言 darwin/arm64 宿主上、未指定 profile 的请求默认选取
// Mac 家族画像，且绝不选与宿主矛盾的画像（tasks.md 4.1「宿主 OS 匹配优先」）。
func TestSelectHostOSMatchDarwin(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{}, WithHostOS("darwin", "arm64"))

	id, err := s.Select(core.IdentityRequest{Domain: "example.com"})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if !strings.HasPrefix(id.Spec.Profile, "mac-") {
		t.Errorf("darwin/arm64 宿主应选 Mac 家族画像, got %q", id.Spec.Profile)
	}
	if id.Spec.Profile != "mac-m4-chrome-stable" {
		t.Errorf("darwin/arm64 宿主默认应为 mac-m4-chrome-stable, got %q", id.Spec.Profile)
	}
	// 宿主默认画像地理须与该画像登记地理一致（US），可长期累积正常声誉。
	if id.Geo.Country != "US" {
		t.Errorf("Mac 默认画像 Geo.Country 应为 US, got %q", id.Geo.Country)
	}
}

// TestSelectHostOSMatchWindows 反向断言：非 darwin 宿主不会误选 Mac 画像，
// 证明 OS 匹配确实依据注入的宿主而非硬编码。
func TestSelectHostOSMatchWindows(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{}, WithHostOS("windows", "amd64"))

	id, err := s.Select(core.IdentityRequest{Domain: "example.com"})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if strings.HasPrefix(id.Spec.Profile, "mac-") {
		t.Errorf("windows 宿主不应选 Mac 画像, got %q", id.Spec.Profile)
	}
	if id.Spec.Profile != "win11-x64-chrome-stable" {
		t.Errorf("windows/amd64 宿主默认应为 win11-x64-chrome-stable, got %q", id.Spec.Profile)
	}
}

// --- 4.2 一身份一持久化状态与隔离：隔离 + 跨会话连续 + 无明文 ---

// TestStateDirIsolation 断言不同身份得到互不相同的专属 StateDir（隔离、不串味）。
func TestStateDirIsolation(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{}, WithHostOS("darwin", "arm64"))

	a, err := s.Select(core.IdentityRequest{Domain: "example.com", Identity: "identity-A"})
	if err != nil {
		t.Fatalf("Select A: %v", err)
	}
	b, err := s.Select(core.IdentityRequest{Domain: "example.com", Identity: "identity-B"})
	if err != nil {
		t.Fatalf("Select B: %v", err)
	}
	if a.StateDir == b.StateDir {
		t.Errorf("不同身份 StateDir 不应相同: A=%q B=%q", a.StateDir, b.StateDir)
	}
	if a.StateDir == "" || b.StateDir == "" {
		t.Errorf("StateDir 不应为空: A=%q B=%q", a.StateDir, b.StateDir)
	}
}

// TestStateDirContinuity 断言同一身份跨多次 Select 返回相同 StateDir（跨会话连续、
// 身份"有历史"），即便中途穿插了对其它身份的 Select。
func TestStateDirContinuity(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{}, WithHostOS("darwin", "arm64"))

	first, _ := s.Select(core.IdentityRequest{Domain: "example.com", Identity: "identity-A"})
	_, _ = s.Select(core.IdentityRequest{Domain: "other.com", Identity: "identity-B"})
	again, _ := s.Select(core.IdentityRequest{Domain: "example.com", Identity: "identity-A"})

	if first.StateDir != again.StateDir {
		t.Errorf("同身份跨会话 StateDir 应稳定: %q vs %q", first.StateDir, again.StateDir)
	}
}

// TestNoPlaintextSecret 断言即使逻辑身份标签里嵌入了机密样式的明文，派生出的 StateDir
// 与选取日志都不会出现该明文（守 I-5）：seed 只经 sha256 派生进路径、且从不进日志。
func TestNoPlaintextSecret(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := New(core.RuntimeConfig{Profile: core.ProfileConfig{StateBaseDir: t.TempDir()}},
		logger, WithHostOS("darwin", "arm64"))

	const secret = "hunter2-super-secret"
	id, err := s.Select(core.IdentityRequest{Domain: "example.com", Identity: secret})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if strings.Contains(id.StateDir, secret) {
		t.Errorf("StateDir 泄露明文机密: %q", id.StateDir)
	}
	if strings.Contains(logBuf.String(), secret) {
		t.Errorf("日志泄露明文机密: %q", logBuf.String())
	}
}

// --- 4.3 身份轮换 + 地理一致约束 ---

// TestRotationTriggersAtThreshold 断言单身份使用次数达阈值后从候选集轮换到下一身份
// （tasks.md 4.3「达阈值从候选集轮换」）。threshold=2、候选 [A,B]：期望序列 A,A,B。
func TestRotationTriggersAtThreshold(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{
		RotationThreshold: 2,
		CandidateSeeds:    []string{"seed-A", "seed-B"},
	}, WithHostOS("darwin", "arm64"))

	var seeds []string
	for i := 0; i < 3; i++ {
		id, err := s.Select(core.IdentityRequest{Domain: "example.com"})
		if err != nil {
			t.Fatalf("Select #%d: %v", i, err)
		}
		seeds = append(seeds, id.Spec.Seed)
	}
	want := []string{"seed-A", "seed-A", "seed-B"}
	for i := range want {
		if seeds[i] != want[i] {
			t.Errorf("轮换序列[%d] = %q, want %q（完整 %v）", i, seeds[i], want[i], seeds)
		}
	}
}

// TestNoRotationWhenDisabled 断言 RotationThreshold=0 时不轮换：反复取候选集首个身份，
// 保证"未启用轮换"的默认语义（config 默认 RotationThreshold=0）。
func TestNoRotationWhenDisabled(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{
		RotationThreshold: 0,
		CandidateSeeds:    []string{"seed-A", "seed-B"},
	}, WithHostOS("darwin", "arm64"))

	for i := 0; i < 3; i++ {
		id, _ := s.Select(core.IdentityRequest{Domain: "example.com"})
		if id.Spec.Seed != "seed-A" {
			t.Errorf("未启用轮换应恒取首个候选, #%d got %q", i, id.Spec.Seed)
		}
	}
}

// TestExplicitIdentityNeverRotates 断言显式指定身份不参与轮换（可长期累积声誉）：
// 即使配置了轮换，显式 identity 始终稳定返回自身。
func TestExplicitIdentityNeverRotates(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{
		RotationThreshold: 1,
		CandidateSeeds:    []string{"seed-A", "seed-B"},
	}, WithHostOS("darwin", "arm64"))

	for i := 0; i < 3; i++ {
		id, _ := s.Select(core.IdentityRequest{Domain: "example.com", Identity: "pinned"})
		if id.Spec.Seed != "pinned" {
			t.Errorf("显式身份不应被轮换覆盖, #%d got %q", i, id.Spec.Seed)
		}
	}
}

// TestGeoConsistentSelection 断言带 ProxyGeo 时选到地理一致的身份画像（守 I-3）：
// US 出口 → 选到地理为 US 的 Mac 画像，且其 Geo 与出口 Consistent。
func TestGeoConsistentSelection(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{}, WithHostOS("darwin", "arm64"))
	exit := core.Geo{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US"}

	id, err := s.Select(core.IdentityRequest{Domain: "example.com", ProxyGeo: &exit})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if !id.Geo.Consistent(exit) {
		t.Errorf("所选身份地理应与出口一致: 身份 %+v, 出口 %+v", id.Geo, exit)
	}
	if id.Spec.Profile != "mac-m4-chrome-stable" {
		t.Errorf("US 出口 + darwin 宿主应选 mac-m4-chrome-stable, got %q", id.Spec.Profile)
	}
}

// TestGeoConsistentPrefersHostVariant 断言在多张地理一致画像中，选取会优先落到与宿主
// OS 匹配的那张：GB 出口下应选到 Mac 家族的 mac-m3（geo=GB），而非非 Mac 画像，
// 证明"地理一致"筛选后仍保留"本地形状最一致"的偏好（守 I-3 且不牺牲本地一致）。
func TestGeoConsistentPrefersHostVariant(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{}, WithHostOS("darwin", "arm64"))
	exit := core.Geo{Timezone: "Europe/London", Language: "en-GB", Country: "GB"}

	id, err := s.Select(core.IdentityRequest{Domain: "example.com", ProxyGeo: &exit})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if !id.Geo.Consistent(exit) {
		t.Errorf("所选身份地理应与 GB 出口一致: %+v", id.Geo)
	}
	if !strings.HasPrefix(id.Spec.Profile, "mac-") {
		t.Errorf("darwin 宿主在地理一致画像中应偏好 Mac 家族, got %q", id.Spec.Profile)
	}
}

// TestGeoMismatchFallsBackForSelfCheck 断言候选中无地理一致身份时，Select 仍返回一个
// 身份（宿主默认），但其 Geo 与出口不一致——供上层生命周期自检门以 GeoMismatch 拒启。
// 本切片不实现自检门，只保证此处地理确实"不一致"这一可被上层判定的前提（tasks.md 4.3）。
func TestGeoMismatchFallsBackForSelfCheck(t *testing.T) {
	s := newTestStore(t, core.ProfileConfig{}, WithHostOS("darwin", "arm64"))
	// 目录中无任何画像地理落在日本，构造必然不一致的出口。
	exit := core.Geo{Timezone: "Asia/Tokyo", Language: "ja-JP", Country: "JP"}

	id, err := s.Select(core.IdentityRequest{Domain: "example.com", ProxyGeo: &exit})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if id.Spec.Profile == "" {
		t.Fatal("无地理一致身份时仍应返回一个身份")
	}
	if id.Geo.Consistent(exit) {
		t.Errorf("构造场景下所选身份地理不应与出口一致（应交自检门拒启）: 身份 %+v, 出口 %+v", id.Geo, exit)
	}
}
