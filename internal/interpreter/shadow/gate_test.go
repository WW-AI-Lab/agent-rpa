// gate_test.go 覆盖 spec shadow-replay 的门禁 scenario（tasks 4.2/4.3）：
// 全过发布 / 任一失败阻止 / 未经门禁不得 published / token_cost 断言 /
// 结构化失败报告。回放结局经 fake Replayer 确定性注入（门禁编排与解释器
// 执行分层测试，执行本体在 internal/interpreter 单测覆盖）；状态机语义用
// 真实 skill-registry（SQLite 内存库）守护，不用 fake 自证。
package shadow

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// fakeReplayer 返回注入的结果/错误，并记录收到的请求。
type fakeReplayer struct {
	result *interpreter.RunResult
	err    error
	reqs   []interpreter.RunRequest
}

func (f *fakeReplayer) Run(_ context.Context, req interpreter.RunRequest) (*interpreter.RunResult, error) {
	f.reqs = append(f.reqs, req)
	return f.result, f.err
}

// minimalDraftDoc 构造一个通过 skillpkg.Validate 的最小技能包 JSON。
func minimalDraftDoc(t *testing.T) []byte {
	t.Helper()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef:    "gate-min@example.com",
			Version:     "0.1.0",
			Site:        "example.com",
			Name:        "门禁最小样例",
			Description: "影子回放门禁单测用最小技能包",
			WhenToUse:   "仅测试",
			Status:      skillpkg.StatusDraft,
		},
		IO: skillpkg.IO{
			Inputs:       map[string]skillpkg.InputSpec{"query": {Type: "string", Required: true}},
			Secrets:      []string{},
			OutputSchema: map[string]any{},
		},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type:   skillpkg.NodeNavigate,
					Intent: "打开首页",
					Args:   &skillpkg.NodeArgs{URL: "https://example.com/"},
					Assertions: []skillpkg.Assertion{
						{Kind: skillpkg.AssertURLMatches, Expr: "^https://example\\.com/", OnFail: skillpkg.OnFailFail},
					},
					Next: skillpkg.NextDone,
				},
			},
		},
		Provenance: skillpkg.Provenance{
			ExploredBy: skillpkg.ExploredBy{Model: "fable-5", At: "2026-07-11T00:00:00Z"},
		},
	}
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal 技能包失败: %v", err)
	}
	if _, report := skillpkg.Validate(doc); !report.Valid() {
		t.Fatalf("最小技能包未通过契约校验: %s", report.Error())
	}
	return doc
}

// newDraftStore 起内存注册表并注册一个 draft 版本，返回 store 与 (ref, version)。
func newDraftStore(t *testing.T) (registry.Registry, string, string) {
	t.Helper()
	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("打开内存注册表失败: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	ver, err := store.RegisterVersion(context.Background(), minimalDraftDoc(t))
	if err != nil {
		t.Fatalf("注册 draft 版本失败: %v", err)
	}
	return store, ver.SkillRef, ver.Version
}

func mustStatus(t *testing.T, store registry.Registry, ref, version string, want skillpkg.Status) {
	t.Helper()
	ver, err := store.GetVersion(context.Background(), ref, version)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if ver.Status != want {
		t.Fatalf("status = %s, want %s", ver.Status, want)
	}
}

// TestGatePublishesWhenAllAssertionsPass 覆盖「全断言通过则发布」+
// 「门禁通过时 token_cost 为 0」：成功回放经状态机迁移到 published，
// 报告 Published=true 且 token_cost=0。
func TestGatePublishesWhenAllAssertionsPass(t *testing.T) {
	store, ref, version := newDraftStore(t)
	rep := &fakeReplayer{result: &interpreter.RunResult{TokenCost: 0}}
	gate := NewGate(rep, store)

	report, err := gate.Run(context.Background(), Request{
		SkillRef: ref, Version: version,
		ExploredInputs: map[string]any{"query": "机械键盘"},
	})
	if err != nil {
		t.Fatalf("Gate.Run: %v", err)
	}
	if !report.Published {
		t.Fatalf("全断言通过应发布, report=%+v", report)
	}
	if report.TokenCost != 0 || report.TokenViolation {
		t.Fatalf("门禁通过时 token_cost 必须为 0, report=%+v", report)
	}
	mustStatus(t, store, ref, version, skillpkg.StatusPublished)

	// 影子回放必须使用探索期输入（spec：而非要求新输入）。
	if len(rep.reqs) != 1 || rep.reqs[0].Inputs["query"] != "机械键盘" {
		t.Fatalf("回放请求未携带探索期输入: %+v", rep.reqs)
	}
	// 走 Doc 全校验路径（契约外节点/I-2 字段在遍历前被拒）。
	if len(rep.reqs[0].Doc) == 0 {
		t.Fatal("影子回放必须以 Doc 走完整契约校验路径")
	}
}

// TestGateBlocksPublishOnAssertionFailure 覆盖「任一断言失败则阻止发布」+
// 「断言失败产出可读报告」+「报告指向回退结晶」。
func TestGateBlocksPublishOnAssertionFailure(t *testing.T) {
	store, ref, version := newDraftStore(t)
	failed := skillpkg.Assertion{Kind: skillpkg.AssertElementAppears, Expr: "role=list", OnFail: skillpkg.OnFailFail}
	rep := &fakeReplayer{
		result: &interpreter.RunResult{TokenCost: 0, Journal: []interpreter.NodeRecord{{NodeID: "n1"}}},
		err: &interpreter.NodeError{
			NodeID: "n1", Type: skillpkg.NodeClick, Intent: "提交搜索",
			FailedAssertion: &failed,
			LocatorAttempts: []interpreter.LocatorAttempt{
				{Kind: skillpkg.LocatorAX, Value: "role=button", Rank: 0.9, Hit: true},
			},
			Reason: "断言失败（on_fail=fail）",
		},
	}
	gate := NewGate(rep, store)

	report, err := gate.Run(context.Background(), Request{SkillRef: ref, Version: version})
	if err != nil {
		t.Fatalf("回放失败是门禁正常判定，不应返回流程错误: %v", err)
	}
	if report.Published {
		t.Fatal("断言失败必须阻止发布")
	}
	mustStatus(t, store, ref, version, skillpkg.StatusDraft)

	// 结构化失败报告：失败节点/断言/尝试定位器/下一步建议。
	if report.FailedNodeID != "n1" || report.FailedAssertion == nil {
		t.Fatalf("报告缺失败节点/断言: %+v", report)
	}
	if len(report.AttemptedLocators) != 1 {
		t.Fatalf("报告缺尝试过的定位器: %+v", report)
	}
	if !report.RollbackToCrystallize || report.Suggestion != NextStepReassert {
		t.Fatalf("报告必须指向回退结晶（补采断言）, got suggestion=%s", report.Suggestion)
	}
}

// TestGateSuggestsRelocateOnLocatorsMiss 覆盖失败报告的定位归因：全 miss
// 建议补采定位器。
func TestGateSuggestsRelocateOnLocatorsMiss(t *testing.T) {
	store, ref, version := newDraftStore(t)
	rep := &fakeReplayer{
		result: &interpreter.RunResult{},
		err: &interpreter.NodeError{
			NodeID: "n2", Type: skillpkg.NodeClick,
			LocatorAttempts: []interpreter.LocatorAttempt{
				{Kind: skillpkg.LocatorAX, Value: "role=button", Rank: 0.9, Hit: false},
				{Kind: skillpkg.LocatorCSS, Value: "#go", Rank: 0.5, Hit: false},
			},
			Reason: "全部定位器 miss",
			Err:    interpreter.ErrLocatorsMiss,
		},
	}
	gate := NewGate(rep, store)

	report, err := gate.Run(context.Background(), Request{SkillRef: ref, Version: version})
	if err != nil {
		t.Fatalf("Gate.Run: %v", err)
	}
	if report.Suggestion != NextStepRelocate {
		t.Fatalf("全 miss 应建议补采定位器, got %s", report.Suggestion)
	}
	mustStatus(t, store, ref, version, skillpkg.StatusDraft)
}

// TestGateRejectsNonZeroTokenCost 覆盖「出现非零 token 消耗则门禁不合规」：
// 断言全过但 token_cost≠0 时拒绝发布并报告 I-4 违规。
func TestGateRejectsNonZeroTokenCost(t *testing.T) {
	store, ref, version := newDraftStore(t)
	rep := &fakeReplayer{result: &interpreter.RunResult{TokenCost: 42}}
	gate := NewGate(rep, store)

	report, err := gate.Run(context.Background(), Request{SkillRef: ref, Version: version})
	if err != nil {
		t.Fatalf("Gate.Run: %v", err)
	}
	if report.Published {
		t.Fatal("非零 token_cost 必须拒绝发布（I-4）")
	}
	if !report.TokenViolation || report.TokenCost != 42 {
		t.Fatalf("报告必须标记 I-4 违规: %+v", report)
	}
	mustStatus(t, store, ref, version, skillpkg.StatusDraft)
}

// TestPublishRequiresGateEvidence 覆盖「未经影子回放不得发布」：状态机
// 拒绝跳级 draft→published 与无凭据的 trialing→published——发布唯一路径
// 是门禁携带通过凭据。
func TestPublishRequiresGateEvidence(t *testing.T) {
	store, ref, version := newDraftStore(t)
	ctx := context.Background()

	if err := store.TransitionStatus(ctx, ref, version, skillpkg.StatusPublished, nil); !errors.Is(err, registry.ErrIllegalTransition) {
		t.Fatalf("draft→published 跳级应被拒: %v", err)
	}
	if err := store.TransitionStatus(ctx, ref, version, skillpkg.StatusTrialing, nil); err != nil {
		t.Fatalf("draft→trialing: %v", err)
	}
	if err := store.TransitionStatus(ctx, ref, version, skillpkg.StatusPublished, nil); !errors.Is(err, registry.ErrEvidenceRequired) {
		t.Fatalf("无影子回放凭据的发布应被拒: %v", err)
	}
	failedEvidence := &registry.ShadowReplayEvidence{RunRef: "shadow:x", AllAssertions: false, Summary: "断言失败"}
	if err := store.TransitionStatus(ctx, ref, version, skillpkg.StatusPublished, failedEvidence); !errors.Is(err, registry.ErrEvidenceFailed) {
		t.Fatalf("失败凭据的发布应被拒: %v", err)
	}
	mustStatus(t, store, ref, version, skillpkg.StatusTrialing)
}

// TestGateRejectsNonDraft 守护门禁入口：只接受 draft 版本。
func TestGateRejectsNonDraft(t *testing.T) {
	store, ref, version := newDraftStore(t)
	gate := NewGate(&fakeReplayer{result: &interpreter.RunResult{}}, store)

	if _, err := gate.Run(context.Background(), Request{SkillRef: ref, Version: version}); err != nil {
		t.Fatalf("首次门禁: %v", err)
	}
	_, err := gate.Run(context.Background(), Request{SkillRef: ref, Version: version})
	if !errors.Is(err, ErrNotDraft) {
		t.Fatalf("已发布版本再进门禁应拒绝: %v", err)
	}
}

// TestGateAttributesValidationFailure 覆盖非节点级失败（契约校验/绑定错误）
// 的报告归因：无单点节点，建议重探索。
func TestGateAttributesValidationFailure(t *testing.T) {
	store, ref, version := newDraftStore(t)
	rep := &fakeReplayer{err: errors.New("interpreter: 技能包未通过契约校验，拒绝回放")}
	gate := NewGate(rep, store)

	report, err := gate.Run(context.Background(), Request{SkillRef: ref, Version: version})
	if err != nil {
		t.Fatalf("Gate.Run: %v", err)
	}
	if report.Published || report.Suggestion != NextStepReexplore {
		t.Fatalf("校验级失败应建议重探索: %+v", report)
	}
	mustStatus(t, store, ref, version, skillpkg.StatusDraft)
}
