// l1_test.go 覆盖 L1 编排 scenario（tasks 3.1/3.3，spec「L1 本地重定位
// （0 Token 束外恢复）」）：束外/束内恢复分流、置信不足/模态冲突/依赖
// 缺席升级、尝试上限与时间预算耗尽、全程零 Cognition（I-4/I-6）。
// 全部依赖为 fake（离线、零网络零 LLM）；fake 与夹具统一 l1 前缀，
// 避免与同包其他切片的测试助手冲突。
package selfheal

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ---------------------------------------------------------------------------
// fake 依赖
// ---------------------------------------------------------------------------

type l1FakeFuser struct {
	res *sensing.FusionResult
	err error

	calls     int
	gotTarget *sensing.TargetFeatures
	gotSnap   *browsernode.MultimodalSnapshot
}

func (f *l1FakeFuser) Fuse(target *sensing.TargetFeatures, snap *browsernode.MultimodalSnapshot) (*sensing.FusionResult, error) {
	f.calls++
	f.gotTarget, f.gotSnap = target, snap
	if f.err != nil {
		return nil, f.err
	}
	return f.res, nil
}

type l1FakeSnapshots struct {
	snap *browsernode.MultimodalSnapshot
	err  error
}

func (s *l1FakeSnapshots) AlignedSnapshot(context.Context) (*browsernode.MultimodalSnapshot, error) {
	return s.snap, s.err
}

// l1FakeVerifier 按 value 编排命中；block=true 时阻塞到 ctx 取消（时间
// 预算耗尽用例，确定性：永不自行返回）。
type l1FakeVerifier struct {
	hitValues map[string]bool
	block     bool
	calls     []skillpkg.Locator
}

func (v *l1FakeVerifier) VerifyLocator(ctx context.Context, _ *StepFailure, loc skillpkg.Locator) (bool, error) {
	v.calls = append(v.calls, loc)
	if v.block {
		<-ctx.Done()
		return false, ctx.Err()
	}
	return v.hitValues[loc.Value], nil
}

type l1FakePlan struct{ desc string }

func (p *l1FakePlan) Apply(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
	return src, nil
}
func (p *l1FakePlan) Description() string { return p.desc }

type l1FakePlans struct {
	err          error
	promotions   []skillpkg.Locator
	replacements [][]skillpkg.Locator
}

func (p *l1FakePlans) BuildPromotion(_ context.Context, _ *StepFailure, promoted skillpkg.Locator) (WritePlan, error) {
	p.promotions = append(p.promotions, promoted)
	if p.err != nil {
		return nil, p.err
	}
	return &l1FakePlan{desc: "promotion"}, nil
}

func (p *l1FakePlans) BuildReplacement(_ context.Context, _ *StepFailure, add []skillpkg.Locator) (WritePlan, error) {
	p.replacements = append(p.replacements, add)
	if p.err != nil {
		return nil, p.err
	}
	return &l1FakePlan{desc: "replacement"}, nil
}

// ---------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------

func l1Cand(id int64, role, name string, conf float64) sensing.ScoredCandidate {
	return sensing.ScoredCandidate{
		Ref:        &browsernode.ElementRef{Id: id},
		Role:       role,
		Name:       name,
		Confidence: conf,
	}
}

func l1Fusion(cands ...sensing.ScoredCandidate) *sensing.FusionResult {
	return &sensing.FusionResult{Candidates: cands}
}

// l1Failure 的束：css 高 rank + ax 低 rank（束内命中分流用例依赖 ax 成员）。
// Snapshot 缓存快照非 nil：无 SnapshotSource 时回落它（此时新旧同源，
// diff 路径按实现约定跳过，编排用例不受 diff 干扰）。
func l1Failure() *StepFailure {
	return &StepFailure{
		RunID:    "run-l1",
		SkillRef: "skill/demo",
		Version:  "1.0.0",
		NodeID:   "n1",
		NodeType: skillpkg.NodeClick,
		Intent:   "点击确认",
		Locators: []skillpkg.Locator{
			{Kind: skillpkg.LocatorCSS, Value: "#confirm", Rank: 0.9},
			{Kind: skillpkg.LocatorAX, Value: "role=button name=确认", Rank: 0.8},
		},
		Snapshot: &browsernode.MultimodalSnapshot{},
	}
}

func l1Coordinator(deps Deps, opts ...Option) *Coordinator {
	// Router 有意留 nil：L1 不得以任何 Agent 在场为前提（I-6）。
	return New("run-l1", deps, opts...)
}

// ---------------------------------------------------------------------------
// 恢复成功：束外 / 束内分流（tasks 3.1 + 3.3）
// ---------------------------------------------------------------------------

func TestRunL1OutOfBundleSuccess(t *testing.T) {
	fuser := &l1FakeFuser{res: l1Fusion(l1Cand(7, "button", "提交订单", 0.92))}
	verifier := &l1FakeVerifier{hitValues: map[string]bool{"role=button name=提交订单": true}}
	plans := &l1FakePlans{}
	c := l1Coordinator(Deps{Fuser: fuser, Verifier: verifier, Plans: plans})
	f := l1Failure()

	out, err := c.runL1(context.Background(), f)
	if err != nil {
		t.Fatalf("runL1 err = %v", err)
	}

	// 束外新表达 → BuildReplacement（rank 置 0，由 locator 侧按梯度先验赋值）。
	if len(plans.replacements) != 1 || len(plans.promotions) != 0 {
		t.Fatalf("计划调用 = (repl %d, promo %d)，want 仅 1 次 BuildReplacement", len(plans.replacements), len(plans.promotions))
	}
	added := plans.replacements[0]
	if len(added) != 1 || added[0].Kind != skillpkg.LocatorAX || added[0].Value != "role=button name=提交订单" || added[0].Rank != 0 {
		t.Fatalf("BuildReplacement 入参 = %+v", added)
	}

	if out.HitLocator == nil || out.HitLocator.Value != "role=button name=提交订单" || out.HitLocator.Kind != skillpkg.LocatorAX {
		t.Fatalf("HitLocator = %+v", out.HitLocator)
	}
	// 命中定位器排首，原束其余成员保留其后（供解释器重试）。
	if len(out.Locators) != 3 || out.Locators[0].Value != "role=button name=提交订单" ||
		out.Locators[1].Value != "#confirm" || out.Locators[2].Value != "role=button name=确认" {
		t.Fatalf("out.Locators = %+v", out.Locators)
	}
	if out.Plan == nil || !strings.Contains(out.Change, "L1 束外恢复") || !strings.Contains(out.Change, "role=button name=提交订单") {
		t.Fatalf("Plan/Change = %v / %q", out.Plan, out.Change)
	}
	// I-4：L1-only 修复 heal token 恒为 0。
	if c.HealTokens() != 0 {
		t.Fatalf("HealTokens = %d，want 0", c.HealTokens())
	}
}

func TestRunL1InBundleHitBuildsPromotion(t *testing.T) {
	// 候选生成的 ax 表达与束内 ax 成员同 (kind,value) → 束内命中 →
	// BuildPromotion（design D3 按来源分流）。
	fuser := &l1FakeFuser{res: l1Fusion(l1Cand(7, "button", "确认", 0.92))}
	verifier := &l1FakeVerifier{hitValues: map[string]bool{"role=button name=确认": true}}
	plans := &l1FakePlans{}
	c := l1Coordinator(Deps{Fuser: fuser, Verifier: verifier, Plans: plans})

	out, err := c.runL1(context.Background(), l1Failure())
	if err != nil {
		t.Fatalf("runL1 err = %v", err)
	}
	if len(plans.promotions) != 1 || len(plans.replacements) != 0 {
		t.Fatalf("计划调用 = (promo %d, repl %d)，want 仅 1 次 BuildPromotion", len(plans.promotions), len(plans.replacements))
	}
	// 提升对象沿用束内成员（rank 保留原值）。
	if plans.promotions[0].Value != "role=button name=确认" || plans.promotions[0].Rank != 0.8 {
		t.Fatalf("BuildPromotion 入参 = %+v", plans.promotions[0])
	}
	if len(out.Locators) != 2 || out.Locators[0].Value != "role=button name=确认" || out.Locators[1].Value != "#confirm" {
		t.Fatalf("out.Locators = %+v", out.Locators)
	}
	if !strings.Contains(out.Change, "L1 束内恢复") {
		t.Fatalf("Change = %q", out.Change)
	}
}

func TestRunL1PlanFailureStillSucceeds(t *testing.T) {
	// 回写降级（design Risks：修复执行结果不依赖回写）：计划构造失败
	// 不影响修复成功，Plan 留 nil、Change 注明原因。
	fuser := &l1FakeFuser{res: l1Fusion(l1Cand(7, "button", "提交订单", 0.92))}
	verifier := &l1FakeVerifier{hitValues: map[string]bool{"role=button name=提交订单": true}}
	plans := &l1FakePlans{err: errors.New("baseline gone")}
	c := l1Coordinator(Deps{Fuser: fuser, Verifier: verifier, Plans: plans})

	out, err := c.runL1(context.Background(), l1Failure())
	if err != nil {
		t.Fatalf("计划构造失败不得让修复失败: %v", err)
	}
	if out.Plan != nil || !strings.Contains(out.Change, "回写计划构造失败") {
		t.Fatalf("Plan/Change = %v / %q", out.Plan, out.Change)
	}

	// Plans 未注入同理（依赖缺席只降级回写，不降级修复）。
	c2 := l1Coordinator(Deps{
		Fuser:    &l1FakeFuser{res: l1Fusion(l1Cand(7, "button", "提交订单", 0.92))},
		Verifier: &l1FakeVerifier{hitValues: map[string]bool{"role=button name=提交订单": true}},
	})
	out2, err := c2.runL1(context.Background(), l1Failure())
	if err != nil {
		t.Fatalf("Plans 未注入不得让修复失败: %v", err)
	}
	if out2.Plan != nil || !strings.Contains(out2.Change, "回写计划构造失败") {
		t.Fatalf("Plan/Change = %v / %q", out2.Plan, out2.Change)
	}
}

// ---------------------------------------------------------------------------
// 判 L1 失败升级：置信不足 / 模态冲突 / 无候选 / 依赖缺席
// ---------------------------------------------------------------------------

func TestRunL1LowConfidenceEscalates(t *testing.T) {
	fuser := &l1FakeFuser{res: l1Fusion(l1Cand(7, "button", "提交", 0.4))}
	verifier := &l1FakeVerifier{}
	c := l1Coordinator(Deps{Fuser: fuser, Verifier: verifier})

	_, err := c.runL1(context.Background(), l1Failure())
	if !errors.Is(err, ErrLowConfidence) {
		t.Fatalf("err = %v，want ErrLowConfidence", err)
	}
	// 不以低置信候选强行重试（spec「置信不足升级 L2」）。
	if len(verifier.calls) != 0 {
		t.Fatalf("verifier 被调 %d 次，want 0", len(verifier.calls))
	}
}

func TestRunL1ModalityConflictEscalates(t *testing.T) {
	// 冲突标注优先于置信判定：即使最高置信达标也不强行重试。
	fuser := &l1FakeFuser{res: &sensing.FusionResult{
		Candidates: []sensing.ScoredCandidate{l1Cand(7, "button", "提交", 0.95)},
		Conflicts: []sensing.Conflict{{
			ModalityA: sensing.ModalityAX, CandidateA: &browsernode.ElementRef{Id: 7},
			ModalityB: sensing.ModalityOCR, CandidateB: &browsernode.ElementRef{Id: 9},
		}},
	}}
	verifier := &l1FakeVerifier{}
	c := l1Coordinator(Deps{Fuser: fuser, Verifier: verifier})

	_, err := c.runL1(context.Background(), l1Failure())
	if !errors.Is(err, ErrModalityConflict) {
		t.Fatalf("err = %v，want ErrModalityConflict", err)
	}
	if len(verifier.calls) != 0 {
		t.Fatalf("verifier 被调 %d 次，want 0", len(verifier.calls))
	}
}

func TestRunL1NoCandidates(t *testing.T) {
	c := l1Coordinator(Deps{Fuser: &l1FakeFuser{res: l1Fusion()}, Verifier: &l1FakeVerifier{}})
	if _, err := c.runL1(context.Background(), l1Failure()); !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("err = %v，want ErrNoCandidates", err)
	}

	// 全部候选验证不通过同样归 ErrNoCandidates（区别于上限耗尽）。
	c2 := l1Coordinator(Deps{
		Fuser:    &l1FakeFuser{res: l1Fusion(l1Cand(7, "button", "提交", 0.9))},
		Verifier: &l1FakeVerifier{}, // 全 miss
	})
	if _, err := c2.runL1(context.Background(), l1Failure()); !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("err = %v，want ErrNoCandidates", err)
	}
}

func TestRunL1DependencyMissing(t *testing.T) {
	// 依赖缺席判 L1 失败升 L2、不 panic（I-6 降级语义）。
	for name, deps := range map[string]Deps{
		"无 Fuser":    {Verifier: &l1FakeVerifier{}},
		"无 Verifier": {Fuser: &l1FakeFuser{res: l1Fusion()}},
	} {
		if _, err := l1Coordinator(deps).runL1(context.Background(), l1Failure()); !errors.Is(err, ErrDependencyMissing) {
			t.Fatalf("%s: err = %v，want ErrDependencyMissing", name, err)
		}
	}
}

func TestRunL1NoSnapshotSourceNoCachedSnapshot(t *testing.T) {
	f := l1Failure()
	f.Snapshot = nil
	c := l1Coordinator(Deps{Fuser: &l1FakeFuser{}, Verifier: &l1FakeVerifier{}})
	if _, err := c.runL1(context.Background(), f); !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("err = %v，want ErrNoCandidates（无候选来源）", err)
	}
}

// ---------------------------------------------------------------------------
// 快照来源：优先新对齐快照，采集失败回落缓存
// ---------------------------------------------------------------------------

func TestRunL1PrefersFreshAlignedSnapshot(t *testing.T) {
	fresh := &browsernode.MultimodalSnapshot{}
	fuser := &l1FakeFuser{res: l1Fusion()}
	c := l1Coordinator(Deps{
		Fuser:     fuser,
		Verifier:  &l1FakeVerifier{},
		Snapshots: &l1FakeSnapshots{snap: fresh},
	})
	f := l1Failure()
	_, _ = c.runL1(context.Background(), f)
	if fuser.gotSnap != fresh {
		t.Fatal("融合应消费新对齐快照（自愈期间页面可能继续漂移，design Risks）")
	}

	// 采集失败回落失败时刻缓存快照。
	fuser2 := &l1FakeFuser{res: l1Fusion()}
	c2 := l1Coordinator(Deps{
		Fuser:     fuser2,
		Verifier:  &l1FakeVerifier{},
		Snapshots: &l1FakeSnapshots{err: errors.New("session gone")},
	})
	f2 := l1Failure()
	_, _ = c2.runL1(context.Background(), f2)
	if fuser2.gotSnap != f2.Snapshot {
		t.Fatal("采集失败应回落 f.Snapshot")
	}
}

// ---------------------------------------------------------------------------
// 预算护栏：尝试上限 / 时间预算
// ---------------------------------------------------------------------------

func TestRunL1MaxAttemptsExhausted(t *testing.T) {
	// 3 个高置信候选、上限 2：前两个 miss 后不再验证第三个。
	fuser := &l1FakeFuser{res: l1Fusion(
		l1Cand(1, "button", "甲", 0.9),
		l1Cand(2, "button", "乙", 0.8),
		l1Cand(3, "button", "丙", 0.7),
	)}
	verifier := &l1FakeVerifier{} // 全 miss
	c := l1Coordinator(
		Deps{Fuser: fuser, Verifier: verifier},
		WithL1Config(L1Config{MaxAttempts: 2}),
	)

	_, err := c.runL1(context.Background(), l1Failure())
	if !errors.Is(err, ErrL1Exhausted) {
		t.Fatalf("err = %v，want ErrL1Exhausted", err)
	}
	if len(verifier.calls) != 2 {
		t.Fatalf("verifier 被调 %d 次，want 2（上限拦截第三次）", len(verifier.calls))
	}
}

func TestRunL1TimeBudgetExhausted(t *testing.T) {
	// 极小时间预算 + 阻塞验证器：验证器阻塞到 ctx deadline 到期后返回
	// ctx 错误，编排判 ErrL1Exhausted（明确断言该哨兵，不依赖时序竞争）。
	fuser := &l1FakeFuser{res: l1Fusion(
		l1Cand(1, "button", "甲", 0.9),
		l1Cand(2, "button", "乙", 0.8),
	)}
	verifier := &l1FakeVerifier{block: true}
	c := l1Coordinator(
		Deps{Fuser: fuser, Verifier: verifier},
		WithL1Config(L1Config{TimeBudget: time.Millisecond}),
	)

	_, err := c.runL1(context.Background(), l1Failure())
	if !errors.Is(err, ErrL1Exhausted) {
		t.Fatalf("err = %v，want ErrL1Exhausted", err)
	}
}

// ---------------------------------------------------------------------------
// I-4 / I-6：全程零 Cognition、无 Agent 在场照常可用
// ---------------------------------------------------------------------------

func TestRunL1ZeroCognitionWithoutRouter(t *testing.T) {
	// Deps.Router / Registry / Packer 等全部缺席（等价 cognition.adapters
	// 为空且无任何 LLM 密钥的环境），L1 完整执行不 panic、不产生外部
	// 依赖错误，heal token 恒 0（spec「无 Agent 驱动时 L1 照常可用」）。
	fuser := &l1FakeFuser{res: l1Fusion(l1Cand(7, "button", "提交订单", 0.92))}
	verifier := &l1FakeVerifier{hitValues: map[string]bool{"role=button name=提交订单": true}}
	c := l1Coordinator(Deps{Fuser: fuser, Verifier: verifier})

	out, err := c.runL1(context.Background(), l1Failure())
	if err != nil || out == nil {
		t.Fatalf("runL1 = (%v, %v)", out, err)
	}
	if c.HealTokens() != 0 {
		t.Fatalf("HealTokens = %d，want 0（I-4）", c.HealTokens())
	}
}

// ---------------------------------------------------------------------------
// 候选筛选细节
// ---------------------------------------------------------------------------

func TestRunL1SkipsRolelessCandidateWithoutConsumingAttempts(t *testing.T) {
	// 无 role 生成不出 ax 惯例表达：跳过且不消耗尝试次数（上限只约束
	// 真实验证成本）。
	fuser := &l1FakeFuser{res: l1Fusion(
		l1Cand(1, "", "裸文本节点", 0.95),
		l1Cand(2, "button", "提交", 0.9),
	)}
	verifier := &l1FakeVerifier{hitValues: map[string]bool{"role=button name=提交": true}}
	c := l1Coordinator(
		Deps{Fuser: fuser, Verifier: verifier},
		WithL1Config(L1Config{MaxAttempts: 1}),
	)

	out, err := c.runL1(context.Background(), l1Failure())
	if err != nil {
		t.Fatalf("runL1 err = %v", err)
	}
	if len(verifier.calls) != 1 || verifier.calls[0].Value != "role=button name=提交" || verifier.calls[0].Kind != skillpkg.LocatorAX {
		t.Fatalf("verifier.calls = %+v", verifier.calls)
	}
	if out.HitLocator.Value != "role=button name=提交" {
		t.Fatalf("HitLocator = %+v", out.HitLocator)
	}
}

// ---------------------------------------------------------------------------
// TargetFeatures 解析（纯函数，表驱动）
// ---------------------------------------------------------------------------

func TestTargetFeaturesFromLocators(t *testing.T) {
	cases := []struct {
		name string
		locs []skillpkg.Locator
		want sensing.TargetFeatures
	}{
		{
			name: "ax 带空格 name",
			locs: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=button name=搜 索"}},
			want: sensing.TargetFeatures{Role: "button", Name: "搜 索"},
		},
		{
			name: "ax 只有 role",
			locs: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "role=searchbox"}},
			want: sensing.TargetFeatures{Role: "searchbox"},
		},
		{
			name: "attr k=v",
			locs: []skillpkg.Locator{{Kind: skillpkg.LocatorAttr, Value: "data-testid=submit"}},
			want: sensing.TargetFeatures{DOMAttributes: map[string]string{"data-testid": "submit"}},
		},
		{
			name: "text 邻近文本",
			locs: []skillpkg.Locator{{Kind: skillpkg.LocatorText, Value: "确认订单"}},
			want: sensing.TargetFeatures{NearbyText: "确认订单"},
		},
		{
			name: "非惯例 ax 值留零值（模态缺省语义交融合原语）",
			locs: []skillpkg.Locator{{Kind: skillpkg.LocatorAX, Value: "button"}},
			want: sensing.TargetFeatures{},
		},
		{
			name: "非 k=v 的 attr 值留零值",
			locs: []skillpkg.Locator{{Kind: skillpkg.LocatorAttr, Value: "disabled"}},
			want: sensing.TargetFeatures{},
		},
		{
			name: "css/xpath 不产特征",
			locs: []skillpkg.Locator{
				{Kind: skillpkg.LocatorCSS, Value: "#submit"},
				{Kind: skillpkg.LocatorXPath, Value: "//button"},
			},
			want: sensing.TargetFeatures{},
		},
		{
			name: "混合束：首个可解析 ax 生效 + 各模态并收",
			locs: []skillpkg.Locator{
				{Kind: skillpkg.LocatorAX, Value: "garbage"},
				{Kind: skillpkg.LocatorAX, Value: "role=link name=下一页"},
				{Kind: skillpkg.LocatorAX, Value: "role=button name=不应覆盖"},
				{Kind: skillpkg.LocatorText, Value: "第 2 页"},
				{Kind: skillpkg.LocatorAttr, Value: "rel=next"},
			},
			want: sensing.TargetFeatures{
				Role: "link", Name: "下一页",
				NearbyText:    "第 2 页",
				DOMAttributes: map[string]string{"rel": "next"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := targetFeaturesFromLocators(tc.locs)
			if got.Role != tc.want.Role || got.Name != tc.want.Name || got.NearbyText != tc.want.NearbyText {
				t.Fatalf("got %+v，want %+v", got, tc.want)
			}
			if len(got.DOMAttributes) != len(tc.want.DOMAttributes) {
				t.Fatalf("DOMAttributes = %v，want %v", got.DOMAttributes, tc.want.DOMAttributes)
			}
			for k, v := range tc.want.DOMAttributes {
				if got.DOMAttributes[k] != v {
					t.Fatalf("DOMAttributes[%s] = %q，want %q", k, got.DOMAttributes[k], v)
				}
			}
		})
	}
}
