// writeback_fakes_test.go 是 patch/writeback 切片的共享测试装置（tasks 2.x）：
// 最小合法技能包夹具 + 内存 SkillStore/WritePlan/ShadowGate/StatsSink fake。
// fake store 的 RegisterVersion 真调 skillpkg.Validate + CheckVersionIncrement，
// 贴近 registry 参考实现的拒收行为（守 D4"校验失败拒收零残留"语义）。
package selfheal

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const (
	wbSkillRef    = "demo@site"
	wbBaseVersion = "1.2.3"
)

// wbBasePackage 构造最小合法技能包：n1 navigate → n2 click → done。
// io.secrets 预声明 %vault:site.password%（Change 脱敏留痕 scenario 复用；
// 声明未引用不违反校验）。
func wbBasePackage(t *testing.T) *skillpkg.SkillPackage {
	t.Helper()
	pkg := &skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef:    wbSkillRef,
			Version:     wbBaseVersion,
			Site:        "site.example",
			Name:        "演示技能",
			Description: "自愈回写测试夹具",
			WhenToUse:   "单测",
			Status:      skillpkg.StatusPublished,
		},
		IO: skillpkg.IO{
			Inputs:       map[string]skillpkg.InputSpec{},
			Secrets:      []string{"%vault:site.password%"},
			OutputSchema: map[string]any{},
		},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type:       skillpkg.NodeNavigate,
					Intent:     "打开首页",
					Args:       &skillpkg.NodeArgs{URL: "https://site.example/"},
					Assertions: []skillpkg.Assertion{{Kind: skillpkg.AssertURLMatches, Expr: "^https://site\\.example/"}},
					Next:       "n2",
				},
				"n2": {
					Type:   skillpkg.NodeClick,
					Intent: "提交表单",
					TargetLocators: []skillpkg.Locator{
						{Kind: skillpkg.LocatorAX, Value: "role=button,name~=提交", Rank: 0.9},
						{Kind: skillpkg.LocatorCSS, Value: "#submit", Rank: 0.5},
					},
					Assertions: []skillpkg.Assertion{{Kind: skillpkg.AssertElementAppears, Expr: "role=status,name~=完成"}},
					Next:       skillpkg.NextDone,
				},
			},
		},
		Provenance: skillpkg.Provenance{
			ExploredBy: skillpkg.ExploredBy{Model: "fable-5", At: "2026-07-10T00:00:00Z"},
		},
	}

	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal 夹具: %v", err)
	}
	if _, report := skillpkg.Validate(doc); !report.Valid() {
		t.Fatalf("夹具必须是合法技能包:\n%s", report.Error())
	}
	return pkg
}

func mustMarshal(t *testing.T, pkg *skillpkg.SkillPackage) []byte {
	t.Helper()
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return doc
}

// wbFailure 构造与夹具对齐的失败步（n2 定位器束全 miss 触发）。
func wbFailure(pkg *skillpkg.SkillPackage) *StepFailure {
	node := pkg.ActionGraph.Nodes["n2"]
	return &StepFailure{
		RunID:    "run-wb",
		SkillRef: pkg.Manifest.SkillRef,
		Version:  pkg.Manifest.Version,
		NodeID:   "n2",
		NodeType: node.Type,
		Intent:   node.Intent,
		Locators: append([]skillpkg.Locator(nil), node.TargetLocators...),
	}
}

// ---------------------------------------------------------------------------
// fake SkillStore
// ---------------------------------------------------------------------------

type storedVersion struct {
	ver      *registry.SkillVersion
	evidence *registry.ShadowReplayEvidence
}

type fakeStore struct {
	mu       sync.Mutex
	versions map[string][]*storedVersion
}

var _ SkillStore = (*fakeStore)(nil)

func newFakeStore() *fakeStore {
	return &fakeStore{versions: map[string][]*storedVersion{}}
}

// seed 直接注入一个已存在版本（绕过写路径校验，模拟历史存量）。
func (s *fakeStore) seed(t *testing.T, doc []byte, status skillpkg.Status) {
	t.Helper()
	pkg, err := skillpkg.Parse(doc)
	if err != nil {
		t.Fatalf("seed parse: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versions[pkg.Manifest.SkillRef] = append(s.versions[pkg.Manifest.SkillRef], &storedVersion{
		ver: &registry.SkillVersion{
			SkillRef: pkg.Manifest.SkillRef,
			Version:  pkg.Manifest.Version,
			Status:   status,
			Document: append([]byte(nil), doc...),
		},
	})
}

func (s *fakeStore) find(skillRef, version string) *storedVersion {
	for _, sv := range s.versions[skillRef] {
		if sv.ver.Version == version {
			return sv
		}
	}
	return nil
}

func (s *fakeStore) GetVersion(_ context.Context, skillRef, version string) (*registry.SkillVersion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sv := s.find(skillRef, version); sv != nil {
		v := *sv.ver
		return &v, nil
	}
	return nil, fmt.Errorf("%w: %s@%s", registry.ErrVersionNotFound, skillRef, version)
}

// RegisterVersion 复刻参考实现的拒收链：Validate → 查重/严格递增 →
// ComputeDiff + CheckVersionIncrement → 入库强制 draft。
func (s *fakeStore) RegisterVersion(_ context.Context, doc []byte) (*registry.SkillVersion, error) {
	pkg, report := skillpkg.Validate(doc)
	if !report.Valid() {
		return nil, fmt.Errorf("%w: %s", registry.ErrValidationFailed, report.Error())
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	skillRef, newVersion := pkg.Manifest.SkillRef, pkg.Manifest.Version

	var prev *storedVersion
	for _, sv := range s.versions[skillRef] {
		if sv.ver.Version == newVersion {
			return nil, fmt.Errorf("%w: %s@%s", registry.ErrVersionConflict, skillRef, newVersion)
		}
		if prev == nil || skillpkg.CompareVersions(sv.ver.Version, prev.ver.Version) > 0 {
			prev = sv
		}
	}

	diff := skillpkg.Diff{}
	if prev != nil {
		if skillpkg.CompareVersions(newVersion, prev.ver.Version) <= 0 {
			return nil, fmt.Errorf("%w: new %s <= current max %s", registry.ErrVersionNotGreater, newVersion, prev.ver.Version)
		}
		prevPkg, err := skillpkg.Parse(prev.ver.Document)
		if err != nil {
			return nil, err
		}
		diff = skillpkg.ComputeDiff(prevPkg, pkg)
		if err := skillpkg.CheckVersionIncrement(prevPkg, pkg, diff); err != nil {
			return nil, fmt.Errorf("%w: %v", registry.ErrSemverViolation, err)
		}
	}

	sv := &storedVersion{ver: &registry.SkillVersion{
		SkillRef:     skillRef,
		Version:      newVersion,
		Status:       skillpkg.StatusDraft,
		DiffFromPrev: diff,
		Document:     append([]byte(nil), doc...),
	}}
	s.versions[skillRef] = append(s.versions[skillRef], sv)
	out := *sv.ver
	return &out, nil
}

// TransitionStatus 复刻状态机门禁语义（registry/statemachine.go）。
func (s *fakeStore) TransitionStatus(_ context.Context, skillRef, version string, to skillpkg.Status, evidence *registry.ShadowReplayEvidence) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sv := s.find(skillRef, version)
	if sv == nil {
		return fmt.Errorf("%w: %s@%s", registry.ErrVersionNotFound, skillRef, version)
	}
	from := sv.ver.Status
	legal := map[skillpkg.Status][]skillpkg.Status{
		skillpkg.StatusDraft:     {skillpkg.StatusTrialing},
		skillpkg.StatusTrialing:  {skillpkg.StatusPublished, skillpkg.StatusDraft},
		skillpkg.StatusPublished: {skillpkg.StatusDeprecated},
	}
	allowed := false
	for _, next := range legal[from] {
		if next == to {
			allowed = true
		}
	}
	if !allowed {
		return fmt.Errorf("%w: %s -> %s", registry.ErrIllegalTransition, from, to)
	}
	if from == skillpkg.StatusTrialing && to == skillpkg.StatusPublished {
		if evidence == nil {
			return fmt.Errorf("%w: trialing -> published", registry.ErrEvidenceRequired)
		}
		if !evidence.AllAssertions {
			return fmt.Errorf("%w: run %s", registry.ErrEvidenceFailed, evidence.RunRef)
		}
		sv.evidence = evidence
	}
	sv.ver.Status = to
	return nil
}

func (s *fakeStore) versionCount(skillRef string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.versions[skillRef])
}

// mustGet 取存量版本（不存在即失败），供状态/文档断言。
func (s *fakeStore) mustGet(t *testing.T, skillRef, version string) *storedVersion {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	sv := s.find(skillRef, version)
	if sv == nil {
		t.Fatalf("store 中不存在 %s@%s", skillRef, version)
	}
	return sv
}

// ---------------------------------------------------------------------------
// fake WritePlan / ShadowGate / StatsSink
// ---------------------------------------------------------------------------

type fakePlan struct {
	desc  string
	apply func(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error)
}

var _ WritePlan = (*fakePlan)(nil)

func (p *fakePlan) Apply(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
	return p.apply(src)
}
func (p *fakePlan) Description() string { return p.desc }

// rankPromotionPlan 模拟 PromotionPlan：把 n2 的 css 定位器 rank 提到 0.95
// （仅 rank_changed → RequiredBump = patch）。
func rankPromotionPlan() *fakePlan {
	return &fakePlan{
		desc: "promote css locator #submit",
		apply: func(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
			next, err := deepCopySkill(src)
			if err != nil {
				return nil, err
			}
			node := next.ActionGraph.Nodes["n2"]
			for i := range node.TargetLocators {
				if node.TargetLocators[i].Kind == skillpkg.LocatorCSS {
					node.TargetLocators[i].Rank = 0.95
				}
			}
			next.ActionGraph.Nodes["n2"] = node
			return next, nil
		},
	}
}

type gateCall struct{ skillRef, version string }

type fakeGate struct {
	mu        sync.Mutex
	published bool
	err       error
	calls     []gateCall
}

var _ ShadowGate = (*fakeGate)(nil)

// Publish 只记录判定，不做状态迁移：门禁失败后版本停留 draft 的断言
// 正是借"fake 不迁移"体现（真实 Gate 契约自管迁移与回退）。
func (g *fakeGate) Publish(_ context.Context, skillRef, version string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, gateCall{skillRef, version})
	return g.published, g.err
}

type recStats struct {
	mu     sync.Mutex
	hits   []locator.LocatorIdentity
	misses []locator.LocatorIdentity
	err    error
}

var _ StatsSink = (*recStats)(nil)

func (r *recStats) RecordHit(_ context.Context, id locator.LocatorIdentity) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hits = append(r.hits, id)
	return r.err
}

func (r *recStats) RecordMiss(_ context.Context, id locator.LocatorIdentity) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.misses = append(r.misses, id)
	return r.err
}

// wbClock 是确定性时钟（HealRecord.at 可断言）。
var wbClock = func() time.Time { return time.Date(2026, 7, 11, 8, 30, 0, 0, time.UTC) }

// newWBCoordinator 构造回写测试用协调器。
func newWBCoordinator(deps Deps) *Coordinator {
	return New("run-wb", deps, WithClock(wbClock))
}
