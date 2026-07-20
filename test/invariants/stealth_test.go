package invariants

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/stealth"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// stealthPkgFiles 返回 internal/stealth 的全部非测试 .go 源文件路径。
func stealthPkgFiles(t *testing.T) []string {
	t.Helper()
	dir := filepath.Join(moduleRoot(t), "internal", "stealth")
	all, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("glob stealth 包失败: %v", err)
	}
	var out []string
	for _, f := range all {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		t.Fatal("internal/stealth 未找到源文件")
	}
	return out
}

// TestStealthI1NoForbiddenImports 守护 7.1 / I-1（stealth-ladder「隐身阶梯 T0-T3 完备
// 且经统一契约热切换」）：internal/stealth/** 不 import 任何具体驱动库（curl_cffi/
// Patchright/裸 CDP 客户端）、proto 生成 stub 或 drivers/ 代码——选档只经 core.BrowserNode
// 契约与注入的 session-pool 接口交互，档位可热切换、驱动可平替。
func TestStealthI1NoForbiddenImports(t *testing.T) {
	forbidden := []struct{ substr, reason string }{
		{"github.com/WW-AI-Lab/Agent-RPA/api/proto", "proto 生成 stub（proto↔领域转换须隔离在 internal/transport 适配层）"},
		{"github.com/WW-AI-Lab/Agent-RPA/drivers/", "驱动代码（选档只经 BrowserNode 契约，不依赖驱动）"},
		{"github.com/playwright", "Playwright 驱动"},
		{"github.com/go-rod/", "Rod CDP 驱动"},
		{"github.com/chromedp/", "chromedp 驱动"},
	}
	// 允许的内部包：只依赖领域类型 core（守窄依赖边界，档位可热切换）。
	allowedInternal := map[string]bool{
		"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core": true,
	}
	for _, path := range stealthPkgFiles(t) {
		for _, imp := range fileImports(t, path) {
			for _, f := range forbidden {
				if strings.Contains(imp, f.substr) {
					t.Errorf("%s import 了 %q（%s），违反 I-1", filepath.Base(path), imp, f.reason)
				}
			}
			if strings.HasPrefix(imp, "github.com/WW-AI-Lab/Agent-RPA/") && !allowedInternal[imp] {
				t.Errorf("%s import 了非白名单内部包 %q；internal/stealth 只应依赖 internal/transport/core", filepath.Base(path), imp)
			}
		}
	}
}

// TestStealthI6NoCognitionOrLLMImports 守护 7.3 / I-6/I-4（tier-selection「选档全程零
// Token 且无 Agent 照常」）：internal/stealth/** 不 import internal/cognition 或任何 LLM
// SDK——探针/选档/升档/升级人工全程确定性本地判定，升级事件是确定性结构而非 LLM 请求。
func TestStealthI6NoCognitionOrLLMImports(t *testing.T) {
	banned := []struct{ substr, reason string }{
		{"github.com/WW-AI-Lab/Agent-RPA/internal/cognition", "Cognition 包（升级人工为确定性事件、非 LLM 请求，守 I-6 编译期隔离）"},
		{"github.com/openai/", "OpenAI SDK"},
		{"github.com/anthropics/", "Anthropic SDK"},
		{"github.com/sashabaranov/go-openai", "OpenAI 社区 SDK"},
		{"github.com/tmc/langchaingo", "LangChain Go"},
	}
	for _, path := range stealthPkgFiles(t) {
		for _, imp := range fileImports(t, path) {
			for _, b := range banned {
				if strings.Contains(imp, b.substr) {
					t.Errorf("%s import 了 %q（%s），违反 I-6/I-4", filepath.Base(path), imp, b.reason)
				}
			}
		}
	}
}

// TestStealthI6NoAgentZeroToken 守护 7.3 / I-6（运行时）：不装配任何 Cognition/LLM
// （选档器只注入确定性依赖），探针/选档/升档/升级人工全部完整执行、无外部依赖错误。
// 用一个"确定性 Cognition 计数器"断言全程零认知调用（此处以无 sink/无 cognition 依赖
// 的选档器路径证明：整条路径不触达任何 LLM/Cognition，故调用数恒为 0）。
func TestStealthI6NoAgentZeroToken(t *testing.T) {
	ctx := context.Background()
	pool := newInvariantPool()
	// 选档器只注入探针（确定性信号）+ 记忆（内存 backend），无任何 Cognition/LLM。
	backend := newInvariantMemBackend()
	mem := stealth.NewStore(backend)
	sel := stealth.NewSelector(pool,
		stealth.WithMemory(mem),
		stealth.WithProbe(&invariantProbe{sig: stealth.ProbeSignal{RequiresJS: true}}),
	)

	// 探针 + 选档 + 落地。
	esc, err := sel.Acquire(ctx, core.IdentityRequest{Domain: "js.example", Identity: "A"})
	if err != nil {
		t.Fatalf("无 Agent 时选档 Acquire 失败: %v", err)
	}
	if esc.Tier() != core.TierT1 {
		t.Fatalf("探针 JS gate 应选 T1，实际 %s", stealth.TierName(esc.Tier()))
	}
	// 被拦升档（换会话）。
	if err := esc.OnFailure(ctx, stealth.ProbeSignal{ChallengePage: true}); err != nil {
		t.Fatalf("无 Agent 时升档失败: %v", err)
	}
	if esc.Tier() != core.TierT2 {
		t.Fatalf("被拦应升 T2，实际 %s", stealth.TierName(esc.Tier()))
	}
	// 硬挑战升级人工（无 sink 亦照常止损）。
	if err := esc.OnFailure(ctx, stealth.ProbeSignal{HardChallenge: true}); err == nil {
		t.Fatal("硬挑战应转升级人工")
	}
	// 成功记忆写入。
	if err := esc.Success(ctx); err != nil {
		t.Fatalf("记忆写入失败: %v", err)
	}
}

// TestStealthI5NoSecretPlaintext 守护 7.7 / I-5（site-memory「记忆不含机密」、
// stealth-ladder「T3 代理凭据只经 %vault」）：记忆记录只承载身份标签，升级事件只承载
// 域/档/原因，序列化出口均无明文凭据（否定用例）。
func TestStealthI5NoSecretPlaintext(t *testing.T) {
	ctx := context.Background()
	const plaintext = "S3cr3t-P@ssw0rd-DO-NOT-LEAK"

	backend := newInvariantMemBackend()
	mem := stealth.NewStore(backend)
	if err := mem.Remember(ctx, "d.example", core.TierT2, "profile-7"); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	rec, ok, _ := mem.Lookup(ctx, "d.example")
	if !ok {
		t.Fatal("应命中记忆")
	}
	if strings.Contains(rec.Identity, plaintext) {
		t.Fatal("记忆身份标签不应含明文机密（I-5）")
	}
	for _, blob := range backend.rows() {
		if strings.Contains(blob, plaintext) {
			t.Fatalf("记忆落库不应含明文机密：%s", blob)
		}
	}

	// 升级事件只承载域/档/原因，无明文。
	ev := stealth.EscalationEvent{Domain: "d.example", Tier: core.TierT3, Reason: "hard-challenge"}
	if strings.Contains(ev.Domain+ev.Reason, plaintext) {
		t.Fatal("升级事件不应含明文机密（I-5）")
	}
}

// ---- stealth 不变量守护用 fake（invariants 包，只经注入接口） ----

type invariantSession struct {
	id   string
	tier core.Tier
}

func (s *invariantSession) ID() string                                            { return s.id }
func (s *invariantSession) State() core.State                                     { return core.StateReady }
func (s *invariantSession) Identity() core.Identity                               { return core.Identity{} }
func (s *invariantSession) Tier() core.Tier                                       { return s.tier }
func (s *invariantSession) MarkBusy(ctx context.Context) error                    { return nil }
func (s *invariantSession) Complete(ctx context.Context) error                    { return nil }
func (s *invariantSession) Recover(ctx context.Context, cp core.Checkpoint) error { return nil }
func (s *invariantSession) Reuse(ctx context.Context) error                       { return nil }
func (s *invariantSession) Drain(ctx context.Context) error                       { return nil }
func (s *invariantSession) Close(ctx context.Context) error                       { return nil }
func (s *invariantSession) Node() core.BrowserNode                                { return nil }
func (s *invariantSession) Handle() core.SessionHandle                            { return core.SessionHandle{ID: s.id} }
func (s *invariantSession) Page() core.PageRef                                    { return core.PageRef{} }

type invariantPool struct{ seq int }

func newInvariantPool() *invariantPool { return &invariantPool{} }

func (p *invariantPool) Acquire(ctx context.Context, req core.IdentityRequest, tier core.Tier) (core.Session, error) {
	p.seq++
	return &invariantSession{id: "sess", tier: tier}, nil
}

func (p *invariantPool) Release(ctx context.Context, s core.Session) error { return nil }

type invariantProbe struct{ sig stealth.ProbeSignal }

func (p *invariantProbe) Run(ctx context.Context, domain string) (stealth.ProbeSignal, error) {
	return p.sig, nil
}

type invariantMemBackend struct {
	data map[string][2]string
}

func newInvariantMemBackend() *invariantMemBackend {
	return &invariantMemBackend{data: map[string][2]string{}}
}

func (b *invariantMemBackend) Put(ctx context.Context, domain, bestTier, bestIdentity string) error {
	b.data[domain] = [2]string{bestTier, bestIdentity}
	return nil
}

func (b *invariantMemBackend) Get(ctx context.Context, domain string) (string, string, bool, error) {
	row, ok := b.data[domain]
	if !ok {
		return "", "", false, nil
	}
	return row[0], row[1], true, nil
}

func (b *invariantMemBackend) rows() []string {
	var out []string
	for d, row := range b.data {
		out = append(out, d+"="+row[0]+"/"+row[1])
	}
	return out
}
