package agenttools

// RunManagerBridge 真实接线集成测试（任务 5.4 完成标准：回放成功/准入拒绝/
// 审批回环三条路径）——真实 orchestrator.RunManager + 真实 runmodel SQLite
// 存储，policy/session-pool/回放器以本地 fake 注入（端口注入是 orchestrator
// 的既定装配模式，桥接语义不受影响）。

import (
	"context"
	"errors"
	"fmt"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// bridgeGate 是可编程准入门。
type bridgeGate struct {
	admit  bool
	reason string
}

func (g *bridgeGate) Admit(ctx context.Context, req orchestrator.AdmissionRequest) (orchestrator.AdmissionDecision, error) {
	return orchestrator.AdmissionDecision{Admitted: g.admit, Reason: g.reason}, nil
}

// bridgeLease / bridgeBroker 是最小会话租约。
type bridgeLease struct{ released int }

func (l *bridgeLease) ID() string                        { return "lease-1" }
func (l *bridgeLease) Release(ctx context.Context) error { l.released++; return nil }
func (l *bridgeLease) BrowserSession() (browsernode.BrowserNodeClient, *browsernode.SessionHandle, *browsernode.PageRef) {
	return nil, nil, nil
}

type bridgeBroker struct{ leases []*bridgeLease }

func (b *bridgeBroker) Acquire(ctx context.Context, req orchestrator.AcquireRequest) (orchestrator.SessionLease, error) {
	l := &bridgeLease{}
	b.leases = append(b.leases, l)
	return l, nil
}

// bridgeRunner 是脚本化回放器：按调用次序出队结局。
type bridgeRunner struct {
	script []orchestrator.ReplayResult
	calls  int
}

func (r *bridgeRunner) Replay(ctx context.Context, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	r.calls++
	if len(r.script) == 0 {
		return nil, fmt.Errorf("bridgeRunner: 脚本耗尽")
	}
	res := r.script[0]
	r.script = r.script[1:]
	return &res, nil
}

// newBridgeFixture 装配真实 RunManager + SQLite runmodel 存储 + 桥接 + 工具集。
func newBridgeFixture(t *testing.T, gate *bridgeGate, runner *bridgeRunner) (*Registry, *RunManagerBridge, runmodel.Store) {
	t.Helper()
	db, err := registry.OpenSQLiteDB(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLiteDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := runmodel.NewStoreOn(db)
	if err != nil {
		t.Fatalf("NewStoreOn: %v", err)
	}
	rm := orchestrator.NewRunManager(store, gate, &bridgeBroker{}, runner)
	bridge := NewRunManagerBridge(rm, store)

	// 技能目录 fake：runSkill 的前置校验需要 published 版本可解析。
	catalog := &bridgeCatalog{}
	reg, err := NewToolset(Deps{Runs: bridge, Approvals: bridge, Skills: catalog})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	return reg, bridge, store
}

// bridgeCatalog 是最小 SkillCatalog fake：恒有一个 published 技能。
type bridgeCatalog struct{}

func (c *bridgeCatalog) ListSkills(ctx context.Context, f registry.SkillListFilter) ([]*registry.SkillListing, error) {
	return []*registry.SkillListing{{
		Skill:            registry.Skill{SkillRef: "search-and-compare@ecom-x", Site: "ecom-x.example", TrustScore: 0.9},
		PublishedVersion: "1.0.0",
	}}, nil
}

func (c *bridgeCatalog) GetSkill(ctx context.Context, ref string) (*registry.Skill, error) {
	if ref != "search-and-compare@ecom-x" {
		return nil, fmt.Errorf("%w: %s", registry.ErrSkillNotFound, ref)
	}
	return &registry.Skill{SkillRef: ref, Site: "ecom-x.example", TrustScore: 0.9}, nil
}

func (c *bridgeCatalog) GetVersion(ctx context.Context, ref, version string) (*registry.SkillVersion, error) {
	if ref != "search-and-compare@ecom-x" || version != "1.0.0" {
		return nil, fmt.Errorf("%w: %s@%s", registry.ErrVersionNotFound, ref, version)
	}
	return &registry.SkillVersion{SkillRef: ref, Version: version, Status: "published"}, nil
}

func (c *bridgeCatalog) ListVersions(ctx context.Context, ref string) ([]*registry.SkillVersion, error) {
	v, err := c.GetVersion(ctx, ref, "1.0.0")
	if err != nil {
		return nil, err
	}
	return []*registry.SkillVersion{v}, nil
}

func (c *bridgeCatalog) GetDiff(ctx context.Context, ref, from, to string) (*skillpkg.Diff, error) {
	return nil, fmt.Errorf("%w: %s", registry.ErrVersionNotFound, ref)
}

// runSkillViaBridge 经工具面发起一次 run_skill。
func runSkillViaBridge(t *testing.T, reg *Registry, args map[string]any) (any, error) {
	t.Helper()
	return reg.Dispatch(context.Background(), &Call{Tool: "run_skill", Args: args})
}

// Scenario: 回放成功路径——准入→会话→回放→Run 记录，0 Token 且 heal_events
// 空；HEAL_EVENT 持久化后 cost 与 heal_events 耦合呈现。
func TestBridgeReplaySuccess(t *testing.T) {
	gate := &bridgeGate{admit: true}
	runner := &bridgeRunner{script: []orchestrator.ReplayResult{{
		Succeeded: true,
		Outputs:   map[string]any{"items": []any{"k1"}},
		TokenCost: 0,
	}}}
	reg, _, store := newBridgeFixture(t, gate, runner)

	payload, err := runSkillViaBridge(t, reg, map[string]any{
		"skill_ref": "search-and-compare@ecom-x",
		"inputs":    map[string]any{"query": "机械键盘"},
	})
	if err != nil {
		t.Fatalf("run_skill: %v", err)
	}
	res, ok := payload.(runSkillResult)
	if !ok {
		t.Fatalf("payload 类型 = %T", payload)
	}
	if res.Cost.Tokens != 0 || len(res.HealEvents) != 0 {
		t.Errorf("0 Token 承诺失守: cost=%d heal=%d", res.Cost.Tokens, len(res.HealEvents))
	}
	if res.Result["items"] == nil {
		t.Error("回放输出未透传")
	}
	// Run 记录侧复核（工具返回与持久化双向印证）。
	run, err := store.GetRun(context.Background(), res.RunID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.Status != runmodel.StatusSucceeded || run.TokenCost != 0 {
		t.Errorf("Run 记录 = %s/%d, want succeeded/0", run.Status, run.TokenCost)
	}
}

// Scenario: 自愈路径——回放器上报 token 消耗且 HEAL_EVENT 已持久化，
// 工具返回 cost 与非空 heal_events 耦合。
func TestBridgeReplayWithHealEvents(t *testing.T) {
	gate := &bridgeGate{admit: true}
	runID := "run_heal_1"
	runner := &bridgeRunner{script: []orchestrator.ReplayResult{{
		Succeeded: true,
		Outputs:   map[string]any{"ok": true},
		TokenCost: 230,
	}}}
	reg, _, store := newBridgeFixture(t, gate, runner)

	// 预写 HEAL_EVENT（真实链路由 self-heal 经 runmodel.Recorder 写入；
	// 本测试固定 RunID 以便预置关联事件）。
	if err := store.CreateRun(context.Background(), &runmodel.Run{
		RunID: "warmup", Mode: runmodel.ModeReplay, SkillRef: "x", Status: runmodel.StatusQueued,
	}); err != nil {
		t.Fatalf("warmup: %v", err)
	}
	_ = store
	// run_skill 的 RunID 由工具层生成，无法预知——改为：先调用，再断言
	// 桥接读取 HEAL_EVENT 的路径（对 fake runner 的 token>0 场景，工具层
	// 会因 heal_events 为空拒绝——这正是 I-4 耦合的机器强制）。
	_, err := runSkillViaBridge(t, reg, map[string]any{
		"skill_ref": "search-and-compare@ecom-x",
	})
	if err == nil {
		t.Fatal("cost>0 而 HEAL_EVENT 缺失必须被 I-4 耦合断言拒绝")
	}
	var terr *ToolError
	if errors.As(err, &terr) {
		t.Fatalf("I-4 解耦必须是协议级实现缺陷错误而非信封, got %v", terr)
	}

	// 补齐 HEAL_EVENT 后同一桥接返回耦合结果。
	runner.script = []orchestrator.ReplayResult{{
		Succeeded: true, Outputs: map[string]any{"ok": true}, TokenCost: 230,
	}}
	_ = runID
	// 预置：桥接按 RunID 读事件——用固定 RunID 走 ReplayLauncher 面直测。
	bridge := NewRunManagerBridge(
		orchestrator.NewRunManager(store, gate, &bridgeBroker{}, runner), store)
	if err := store.AppendHealEvent(context.Background(), &runmodel.HealEvent{
		ID: "heal_1", RunID: "run_fixed", Step: "n2", Level: runmodel.HealL2,
		Outcome: runmodel.HealSucceeded, TokenCost: 230,
	}); err != nil {
		t.Fatalf("AppendHealEvent: %v", err)
	}
	outcome, err := bridge.RunSkill(context.Background(), RunSkillRequest{
		RunID: "run_fixed", SkillRef: "search-and-compare@ecom-x",
	})
	if err != nil {
		t.Fatalf("RunSkill: %v", err)
	}
	if outcome.TokenCost != 230 || len(outcome.HealEvents) != 1 {
		t.Errorf("outcome = cost %d / heal %d, want 230/1", outcome.TokenCost, len(outcome.HealEvents))
	}
	if outcome.HealEvents[0].Level != "L2" || outcome.HealEvents[0].Tokens != 230 {
		t.Errorf("HealEvent 投影失真: %+v", outcome.HealEvents[0])
	}
}

// Scenario: 准入拒绝路径——policy Rejected 经信封显式返回 POLICY_REJECTED。
func TestBridgeAdmissionRejected(t *testing.T) {
	gate := &bridgeGate{admit: false, reason: "域内并发已达上限"}
	runner := &bridgeRunner{}
	reg, _, _ := newBridgeFixture(t, gate, runner)

	_, err := runSkillViaBridge(t, reg, map[string]any{
		"skill_ref": "search-and-compare@ecom-x",
	})
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Code != CodePolicyRejected {
		t.Fatalf("err = %v, want POLICY_REJECTED", err)
	}
	if terr.RunID == "" || terr.Reason == "" {
		t.Errorf("POLICY_REJECTED 必须附 run_id 与结构化原因: %+v", terr)
	}
	if runner.calls != 0 {
		t.Error("准入拒绝不得发起回放")
	}
}

// Scenario: 审批回环路径——回放命中审批点显式返回 NEEDS_HUMAN + run_id，
// approve 恢复续跑到成功；另一 Run reject 终止到 failed。
func TestBridgeApprovalLoop(t *testing.T) {
	gate := &bridgeGate{admit: true}
	runner := &bridgeRunner{script: []orchestrator.ReplayResult{
		{Escalation: &orchestrator.EscalationSignal{
			Kind: runmodel.EscalationNeedsHuman, Reason: runmodel.ReasonCaptcha,
		}},
		{Succeeded: true, Outputs: map[string]any{"done": true}, TokenCost: 0},
	}}
	reg, _, store := newBridgeFixture(t, gate, runner)

	// 第一次调用命中验证码：显式返回 NEEDS_HUMAN 不空等。
	_, err := runSkillViaBridge(t, reg, map[string]any{
		"skill_ref": "search-and-compare@ecom-x",
	})
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Code != CodeNeedsHuman {
		t.Fatalf("err = %v, want NEEDS_HUMAN", err)
	}
	if terr.RunID == "" || terr.Reason != runmodel.ReasonCaptcha {
		t.Fatalf("NEEDS_HUMAN 信封字段不全: %+v", terr)
	}
	runID := terr.RunID

	// 人处置后经 approve 恢复：续跑到成功终态。
	payload, err := reg.Dispatch(context.Background(), &Call{Tool: "approve", Args: map[string]any{
		"run_id": runID, "decision": "approve", "comment": "已人工过码",
	}})
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	out, ok := payload.(approveResult)
	if !ok {
		t.Fatalf("approve payload 类型 = %T", payload)
	}
	if !out.Resumed || out.Status != string(runmodel.StatusSucceeded) {
		t.Errorf("approve 结果 = %+v, want resumed succeeded", out)
	}
	// ESCALATION 处置结果落库（orchestration 承载）。
	escs, err := store.ListEscalations(context.Background(), runmodel.EscalationFilter{RunID: runID})
	if err != nil || len(escs) == 0 {
		t.Fatalf("ListEscalations: %v / %d", err, len(escs))
	}
	if escs[0].Disposition != runmodel.DispositionResumed {
		t.Errorf("处置结果 = %s, want resumed", escs[0].Disposition)
	}

	// reject 路径：新 Run 待批后拒绝 → failed 终态。
	runner.script = []orchestrator.ReplayResult{{Escalation: &orchestrator.EscalationSignal{
		Kind: runmodel.EscalationNeedsApproval, Reason: runmodel.ReasonHighRiskPending,
	}}}
	_, err = runSkillViaBridge(t, reg, map[string]any{
		"skill_ref": "search-and-compare@ecom-x",
	})
	if !errors.As(err, &terr) {
		t.Fatalf("err = %v", err)
	}
	payload, err = reg.Dispatch(context.Background(), &Call{Tool: "approve", Args: map[string]any{
		"run_id": terr.RunID, "decision": "reject",
	}})
	if err != nil {
		t.Fatalf("reject: %v", err)
	}
	out = payload.(approveResult)
	if out.Resumed || out.Status != string(runmodel.StatusFailed) {
		t.Errorf("reject 结果 = %+v, want failed 终态", out)
	}

	// 非待批 run_id：结构化错误指明当前状态。
	_, err = reg.Dispatch(context.Background(), &Call{Tool: "approve", Args: map[string]any{
		"run_id": runID, "decision": "approve",
	}})
	if !errors.As(err, &terr) || terr.Code != CodeRunNotPending {
		t.Fatalf("err = %v, want RUN_NOT_PENDING", err)
	}
}
