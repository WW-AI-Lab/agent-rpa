//go:build integration

// selfheal_sc7_test.go 是 M2 里程碑验收（tasks 5.5/7.8，spec「M2 里程碑
// 验收（SC7 三级自愈闭环）」）：对同一形态的 published 技能在本地构造页
// 人为制造三类 DOM 漂移——改 class/id（L1 真实融合）、控件换形态/文案改
// （L2 stub healer）、流程多一步（L3 stub healer + 真实影子回放门禁）——
// 各自触发对应级修复、回写升版、状态处置；随后对新版本再次回放断言
// 0 Token 直接命中（不再触发自愈）。
package integration

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter/shadow"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/selfheal"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// publishBase 注册并发布基线版本（SC7 前提：对 published 技能制造漂移）。
func publishBase(t *testing.T, store registry.Registry, doc []byte, skillRef, version string) {
	t.Helper()
	ctx := context.Background()
	if _, err := store.RegisterVersion(ctx, doc); err != nil {
		t.Fatalf("注册基线: %v", err)
	}
	if err := store.TransitionStatus(ctx, skillRef, version, skillpkg.StatusTrialing, nil); err != nil {
		t.Fatalf("draft→trialing: %v", err)
	}
	if err := store.TransitionStatus(ctx, skillRef, version, skillpkg.StatusPublished,
		&registry.ShadowReplayEvidence{RunRef: "explore-run", AllAssertions: true}); err != nil {
		t.Fatalf("trialing→published: %v", err)
	}
}

// assertSecondReplayZeroToken 对回写版本做第二次回放：0 Token 直接命中、
// 不触发自愈（SC7 终局判据）。
func assertSecondReplayZeroToken(t *testing.T, store registry.Registry, client browsernode.BrowserNodeClient, session *browsernode.SessionHandle, skillRef, version string) {
	t.Helper()
	ctx := context.Background()
	ver, err := store.GetVersion(ctx, skillRef, version)
	if err != nil {
		t.Fatalf("查询回写版本: %v", err)
	}
	if ver.Status != skillpkg.StatusPublished {
		t.Fatalf("回写版本状态 = %s，want published（下次回放可解析）", ver.Status)
	}
	c2 := selfheal.New("sc7-second-run", selfheal.Deps{})
	ip := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c2, skillRef, version)))
	res, err := ip.Run(ctx, interpreter.RunRequest{Doc: ver.Document, Client: client, Session: session})
	if err != nil {
		t.Fatalf("第二次回放应直接成功: %v", err)
	}
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}
	for _, rec := range res.Journal {
		if rec.Status != interpreter.NodeStatusOK {
			t.Fatalf("第二次回放节点 %s 状态 = %s，want ok（不触发自愈）", rec.NodeID, rec.Status)
		}
	}
	if len(c2.Records()) != 0 || c2.HealTokens() != 0 {
		t.Fatalf("第二次回放不得触发自愈: records=%v tokens=%d", c2.Records(), c2.HealTokens())
	}
}

// TestSC7ClassIDDriftL1 场景 1：改 class/id → L1 修复 → 下次回放 0 Token 命中。
func TestSC7ClassIDDriftL1(t *testing.T) {
	ctx := context.Background()
	site := &sensingSite{
		Server: fake.NewServer(),
		axNodes: []*browsernode.AxNode{{
			Ref: &browsernode.ElementRef{Id: 7}, Role: "button", Name: "SUBMIT  ORDER",
			Box: &browsernode.BoundingBox{X: 100, Y: 200, Width: 120, Height: 44},
		}},
		domSummary:  `[ref=7] button "SUBMIT  ORDER" data-testid="confirm" @(100,200 120x44)`,
		hitSemantic: map[string]int64{"role=button name=SUBMIT  ORDER": 7},
	}
	client := dialSensingSite(t, site)
	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	doc := submitSkillDoc(t)
	publishBase(t, store, doc, "submit-order@demo", "1.0.0")

	session := &browsernode.SessionHandle{Id: "sess-sc7-1"}
	c := selfheal.New("sc7-l1", selfheal.Deps{
		Fuser:     sensing.NewDeterministicFuser(),
		Snapshots: selfheal.NewSensingSnapshots(sensing.NewOrchestrator(client), session, nil),
		Verifier:  selfheal.NewBrowserVerifier(client, session, nil),
		Plans:     selfheal.NewLocatorPlans(store),
		Registry:  store,
	})
	ip := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c, "submit-order@demo", "1.0.0")))
	res, err := ip.Run(ctx, interpreter.RunRequest{Doc: doc, Client: client, Session: session})
	if err != nil {
		t.Fatalf("L1 修复回放失败: %v", err)
	}
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}
	if c.HealTokens() != 0 {
		t.Fatalf("L1 heal token = %d，want 0", c.HealTokens())
	}
	recs := c.Records()
	if len(recs) != 1 || recs[0].FixedBy != selfheal.LevelL1 {
		t.Fatalf("records = %+v，want L1 修复", recs)
	}
	assertSecondReplayZeroToken(t, store, client, session, "submit-order@demo", recs[0].NewVersion)
}

// TestSC7ControlMorphDriftL2 场景 2：控件换形态/文案改 → L1 失败、L2 stub
// healer 修复 → patch 版回写 → 下次回放 0 Token 命中。
func TestSC7ControlMorphDriftL2(t *testing.T) {
	ctx := context.Background()
	c, client, _, _, store, doc, session := newL2SensingFixture(
		t, cognition.NewSanitizer(nil), cognition.NewSanitizer(nil))
	publishBaseStatus(t, store, "submit-order@demo", "1.0.0")

	ip := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c, "submit-order@demo", "1.0.0")))
	res, err := ip.Run(ctx, interpreter.RunRequest{Doc: doc, Client: client, Session: session})
	if err != nil {
		t.Fatalf("L2 修复回放失败: %v", err)
	}
	// I-4：解释器 token_cost 恒为 0（Token 只在 Agent 侧、经审计与 heal 计量）。
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}
	if c.HealTokens() == 0 {
		t.Fatal("L2 修复应产生非零 heal token 计量")
	}
	recs := c.Records()
	if len(recs) != 1 || recs[0].FixedBy != selfheal.LevelL2 {
		t.Fatalf("records = %+v，want L2 修复", recs)
	}
	assertSecondReplayZeroToken(t, store, client, session, "submit-order@demo", recs[0].NewVersion)
}

// publishBaseStatus 把既有 draft 基线推到 published（fixture 已注册 draft）。
func publishBaseStatus(t *testing.T, store registry.Registry, skillRef, version string) {
	t.Helper()
	ctx := context.Background()
	if err := store.TransitionStatus(ctx, skillRef, version, skillpkg.StatusTrialing, nil); err != nil {
		t.Fatalf("draft→trialing: %v", err)
	}
	if err := store.TransitionStatus(ctx, skillRef, version, skillpkg.StatusPublished,
		&registry.ShadowReplayEvidence{RunRef: "explore-run", AllAssertions: true}); err != nil {
		t.Fatalf("trialing→published: %v", err)
	}
}

// flowSite 模拟"流程多一步"漂移：站点新增确认步骤——确认按钮点击前，
// 原提交按钮不可定位；点击确认后恢复。
type flowSite struct {
	*fake.Server
	mu        sync.Mutex
	confirmed bool
}

const (
	flowConfirmRef = int64(100)
	flowSubmitRef  = int64(7)
)

func (s *flowSite) Resolve(ctx context.Context, req *browsernode.ResolveRequest) (*browsernode.ResolveResponse, error) {
	s.mu.Lock()
	confirmed := s.confirmed
	s.mu.Unlock()
	for _, cand := range req.GetLocator().GetCandidates() {
		v := cand.GetValue()
		if cand.GetModality() == browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC && v == "role=button name=Confirm" {
			return &browsernode.ResolveResponse{Element: &browsernode.ElementRef{Id: flowConfirmRef}}, nil
		}
		if cand.GetModality() == browsernode.LocatorModality_LOCATOR_MODALITY_CSS && v == "#confirm-old" && confirmed {
			return &browsernode.ResolveResponse{Element: &browsernode.ElementRef{Id: flowSubmitRef}}, nil
		}
	}
	return &browsernode.ResolveResponse{}, nil
}

func (s *flowSite) HumanClick(ctx context.Context, req *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
	if req.GetElement().GetId() == flowConfirmRef {
		s.mu.Lock()
		s.confirmed = true
		s.mu.Unlock()
	}
	return &browsernode.HumanClickResponse{}, nil
}

func (s *flowSite) Snapshot(ctx context.Context, req *browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{{
			Ref: &browsernode.ElementRef{Id: flowConfirmRef}, Role: "button", Name: "Confirm",
			Box: &browsernode.BoundingBox{X: 50, Y: 50, Width: 100, Height: 40},
		}},
	}
	for _, ch := range req.GetChannels() {
		if ch == browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT {
			snap.Screenshot = &browsernode.Screenshot{
				Data: []byte{0x89, 0x50, 0x4E, 0x47}, MimeType: "image/png", DevicePixelRatio: 2.0,
			}
		}
	}
	return &browsernode.SnapshotResponse{Snapshot: snap}, nil
}

// flowHealerAdapter 是按请求类型分流的 stub healer：Relocate 返回不可
// 命中的候选（单步重定位救不了流程变化），RepairSubflow 返回"插入确认
// 步骤"的合法 patch。
type flowHealerAdapter struct {
	mu          sync.Mutex
	invocations []cognition.RequestType
}

func (a *flowHealerAdapter) Configure(cognition.AdapterConfig) error { return nil }
func (a *flowHealerAdapter) Probe(context.Context) error             { return nil }
func (a *flowHealerAdapter) Capabilities() cognition.AgentCaps {
	return cognition.AgentCaps{StructuredOutput: true}
}
func (a *flowHealerAdapter) Close() error { return nil }

func (a *flowHealerAdapter) Invoke(_ context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	a.mu.Lock()
	a.invocations = append(a.invocations, env.RequestType)
	a.mu.Unlock()
	usage := cognition.TokenUsage{InputTokens: 30, OutputTokens: 12}
	switch env.RequestType {
	case cognition.RequestRelocate:
		return &cognition.Result{Value: &cognition.LocatorBundle{Locators: []cognition.Locator{
			{Strategy: "css", Value: "#nowhere", Confidence: 0.4},
		}}, Usage: usage}, nil
	case cognition.RequestRepairSubflow:
		node := skillpkg.Node{
			Type:   skillpkg.NodeClick,
			Intent: "点击新增的确认对话框按钮",
			TargetLocators: []skillpkg.Locator{
				{Kind: skillpkg.LocatorAX, Value: "role=button name=Confirm", Rank: 0.9},
				{Kind: skillpkg.LocatorCSS, Value: "#confirm-dialog-btn", Rank: 0.5},
			},
			Assertions: []skillpkg.Assertion{{Kind: skillpkg.AssertElementAppears, Expr: "role=status"}},
		}
		nodeJSON, _ := json.Marshal(node)
		return &cognition.Result{Value: &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{{
			Op: "insert", StepIdx: 0,
			Action: cognition.Action{Kind: "click", TargetRef: "n0b", Value: string(nodeJSON)},
		}}}, Usage: usage}, nil
	default:
		return &cognition.Result{}, nil
	}
}

// TestSC7ExtraStepDriftL3 场景 3：流程多一步 → L1/L2 失败、L3 patch 修复
// → minor 版过影子回放真门禁 → 下次回放按新动作图 0 Token 完成。
func TestSC7ExtraStepDriftL3(t *testing.T) {
	ctx := context.Background()
	site := &flowSite{Server: fake.NewServer()}
	client := dialSensingSite(t, site)

	store, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	doc := submitSkillDoc(t)
	publishBase(t, store, doc, "submit-order@demo", "1.0.0")

	healer := &flowHealerAdapter{}
	audit := &recordingAudit{}
	adapters := newMemAdapterRegistry()
	_ = adapters.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter())
	_ = adapters.Register("flow-healer", healer)
	router := cognition.NewRouter(adapters, nil, cognition.NewSanitizer(nil), cognition.NewReturnValidator(), audit, false,
		cognition.DriverRef{Adapter: "flow-healer"}, cognition.DriverRef{})

	session := &browsernode.SessionHandle{Id: "sess-sc7-3"}
	// 影子回放门禁：真实 shadow.Gate（0 Token 确定性回放，全断言过才 published）。
	gate := selfheal.NewShadowGate(shadow.NewGate(interpreter.NewInterpreter(nil), store), nil, client, session, nil)
	c := selfheal.New("sc7-l3", selfheal.Deps{
		Fuser:     sensing.NewDeterministicFuser(),
		Snapshots: selfheal.NewSensingSnapshots(sensing.NewOrchestrator(client), session, nil),
		Packer:    selfheal.NewSensingPacker(sensing.NewPacker(sensing.NewArtifactStore(t.TempDir()), cognition.NewSanitizer(nil)), cognition.AgentCaps{Vision: true, StructuredOutput: true}),
		Mapper:    selfheal.NewLocatorMapper(),
		Verifier:  selfheal.NewBrowserVerifier(client, session, nil),
		Retrier:   selfheal.NewContractRetrier(client, nil, session, nil),
		Plans:     selfheal.NewLocatorPlans(store),
		Registry:  store,
		Router:    router,
		Gate:      gate,
	})
	ip := interpreter.NewInterpreter(nil,
		interpreter.WithSelfHealHook(selfheal.NewHook(c, "submit-order@demo", "1.0.0")))

	res, err := ip.Run(ctx, interpreter.RunRequest{Doc: doc, Client: client, Session: session})
	if err != nil {
		t.Fatalf("L3 修复回放失败: %v", err)
	}
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatal(err)
	}

	recs := c.Records()
	if len(recs) != 1 || recs[0].FixedBy != selfheal.LevelL3 {
		t.Fatalf("records = %+v，want L3 修复", recs)
	}
	// 三级严格推进：L1 → L2（relocate）→ L3（repair_subflow）。
	if len(recs[0].Attempts) != 3 {
		t.Fatalf("attempts = %+v，want L1/L2/L3 三次", recs[0].Attempts)
	}
	if got := healer.invocations; len(got) != 2 ||
		got[0] != cognition.RequestRelocate || got[1] != cognition.RequestRepairSubflow {
		t.Fatalf("healer 请求序 = %v，want [relocate repair_subflow]", got)
	}

	// L3 minor 版：diff 含新增节点、过真门禁后 published。
	newVersion := recs[0].NewVersion
	if newVersion != "1.1.0" {
		t.Fatalf("新版本 = %s，want 1.1.0（节点增删 minor 档）", newVersion)
	}
	ver, err := store.GetVersion(ctx, "submit-order@demo", newVersion)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	foundAdded := false
	for _, id := range ver.DiffFromPrev.Added {
		if id == "n0b" {
			foundAdded = true
		}
	}
	if !foundAdded {
		t.Fatalf("diff.Added = %v，want 含 n0b", ver.DiffFromPrev.Added)
	}
	hist, _ := skillpkg.Parse(ver.Document)
	if h := hist.Provenance.HealHistory; len(h) != 1 || h[0].Level != "L3" {
		t.Fatalf("heal_history = %+v，want level L3", hist.Provenance.HealHistory)
	}

	// 下次回放按新动作图（含确认步骤）0 Token 完成全部节点。
	assertSecondReplayZeroToken(t, store, client, session, "submit-order@demo", newVersion)
}
