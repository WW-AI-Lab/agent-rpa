package agenttools

// I-4 运行期守护（任务 7.2，spec「工具面 Token 边界（I-4）」）：
//   - 确定性工具（search/get/diff/template/observe/act/extract/open/close/
//     approve/run_skill/run_batch）全量调用后底座认知调用计数为 0；
//   - run_batch 正常路径批次账目 heal token 为 0；
//   - explore_task 的 cost 与 cognition 审计计量一致（真实 Router + stub
//     适配器 + 审计记录器，Token 只发生在 Agent 侧）。
// （run_skill 的 0 Token/耦合断言见 runskill_test.go 与 orchestration_test.go；
// 静态半边见 test/invariants/mcpserver_isolation_test.go。）

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// countingRouter 统计一切经 Dispatch 的认知调用。
type countingRouter struct {
	calls atomic.Int64
}

func (r *countingRouter) Dispatch(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	r.calls.Add(1)
	return &cognition.Result{}, nil
}

// i4Catalog / i4Batch / i4Runs / i4Approvals 是确定性接缝 fake。
type i4Catalog struct{}

func (c *i4Catalog) ListSkills(ctx context.Context, f registry.SkillListFilter) ([]*registry.SkillListing, error) {
	return []*registry.SkillListing{{
		Skill:            registry.Skill{SkillRef: "s@x", Site: "x.example", TrustScore: 0.5},
		PublishedVersion: "1.0.0",
	}}, nil
}
func (c *i4Catalog) GetSkill(ctx context.Context, ref string) (*registry.Skill, error) {
	return &registry.Skill{SkillRef: ref, Site: "x.example"}, nil
}
func (c *i4Catalog) GetVersion(ctx context.Context, ref, version string) (*registry.SkillVersion, error) {
	return &registry.SkillVersion{SkillRef: ref, Version: version, Status: skillpkg.StatusPublished,
		Document: []byte(`{"manifest":{"skill_ref":"s@x","name":"s","description":"d","when_to_use":"w","site":"x.example","version":"1.0.0","status":"published"},"io":{"inputs":{},"secrets":[],"output_schema":{}}}`)}, nil
}
func (c *i4Catalog) ListVersions(ctx context.Context, ref string) ([]*registry.SkillVersion, error) {
	v, _ := c.GetVersion(ctx, ref, "1.0.0")
	return []*registry.SkillVersion{v}, nil
}
func (c *i4Catalog) GetDiff(ctx context.Context, ref, from, to string) (*skillpkg.Diff, error) {
	return &skillpkg.Diff{}, nil
}

type i4Batch struct{}

func (b *i4Batch) GenerateTemplate(ctx context.Context, skillRef, format string) (*TemplateRef, error) {
	return &TemplateRef{Path: "/tmp/t.csv", Format: format, Columns: []string{"query"}}, nil
}
func (b *i4Batch) RunBatch(ctx context.Context, req BatchRequest) (*BatchOutcome, error) {
	// 正常路径账目：零自愈、零 heal token（I-4）。
	return &BatchOutcome{BatchID: "batch-1",
		Summary:   BatchSummary{Succeeded: 3, Failed: 0, Skipped: 0, HealedRows: 0, HealTokens: 0},
		ExportRef: "/tmp/out.csv"}, nil
}

type i4Runs struct{}

func (r *i4Runs) RunSkill(ctx context.Context, req RunSkillRequest) (*RunOutcome, error) {
	return &RunOutcome{RunID: req.RunID, Status: "succeeded",
		Outputs: map[string]any{"ok": true}, TokenCost: 0}, nil
}

type i4Approvals struct{}

func (a *i4Approvals) Approve(ctx context.Context, runID, comment string) (*ApprovalOutcome, error) {
	return nil, &ErrNotPending{RunID: runID, CurrentStatus: "succeeded"}
}
func (a *i4Approvals) Reject(ctx context.Context, runID, comment string) (*ApprovalOutcome, error) {
	return nil, &ErrNotPending{RunID: runID, CurrentStatus: "succeeded"}
}

// TestDeterministicToolsZeroCognition：无 Agent 驱动环境下全量调用确定性
// 工具，认知调用计数保持 0（唯一 Dispatch 点在 explore_task 泵，未触发）。
func TestDeterministicToolsZeroCognition(t *testing.T) {
	router := &countingRouter{}
	node := newLowLevelFakeNode()
	svc := orchestrator.NewExploreService(dialLowLevelFake(t, node), recorder.New().Traces(),
		&lowLevelCryst{outcome: &orchestrator.CrystallizeOutcome{SkillRef: "s@x", Version: "1.0.0"}})
	reg, err := NewToolset(Deps{
		Explore:   svc,
		Skills:    &i4Catalog{},
		Batch:     &i4Batch{},
		Runs:      &i4Runs{},
		Approvals: &i4Approvals{},
		Router:    router,
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	ctx := context.Background()
	call := func(tool string, args map[string]any) {
		t.Helper()
		// 结果/信封/参数错误都合法——本测试只断言认知边界。
		_, _ = reg.Dispatch(ctx, &Call{Tool: tool, Args: args})
	}

	call("search_skills", map[string]any{"query": "s"})
	call("get_skill", map[string]any{"skill_ref": "s@x"})
	call("diff_skill", map[string]any{"skill_ref": "s@x", "from": "1.0.0", "to": "1.0.1"})
	call("generate_template", map[string]any{"skill_ref": "s@x", "format": "csv"})
	call("run_skill", map[string]any{"skill_ref": "s@x", "inputs": map[string]any{}})
	call("run_batch", map[string]any{"skill_ref": "s@x", "file": "/tmp/rows.csv"})
	call("approve", map[string]any{"run_id": "run-1", "decision": "approve"})

	// 低层姿势全流程。
	openPayload, err := reg.Dispatch(ctx, &Call{Tool: "open_session",
		Args: map[string]any{"domain": "x.example"}})
	if err != nil {
		t.Fatalf("open_session: %v", err)
	}
	session := openPayload.(openSessionResult).Session
	call("observe", map[string]any{"session": session})
	call("act", map[string]any{"session": session, "action": "navigate", "url": "https://x.example"})
	call("extract", map[string]any{"session": session, "schema": map[string]any{
		"title": map[string]any{"locator": map[string]any{"kind": "css", "value": ".t"}, "type": "string"},
	}})
	call("close_session", map[string]any{"session": session})

	if got := router.calls.Load(); got != 0 {
		t.Errorf("确定性工具路径产生了 %d 次认知调用，违反 I-4（唯一调用点应在 explore_task 泵）", got)
	}
}

// TestRunBatchNormalPathZeroHealTokens：run_batch 正常路径批次账目 heal
// token 为 0 且零认知调用。
func TestRunBatchNormalPathZeroHealTokens(t *testing.T) {
	router := &countingRouter{}
	reg, err := NewToolset(Deps{Batch: &i4Batch{}, Router: router})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	payload, err := reg.Dispatch(context.Background(), &Call{Tool: "run_batch",
		Args: map[string]any{"skill_ref": "s@x", "file": "/tmp/rows.csv"}})
	if err != nil {
		t.Fatalf("run_batch: %v", err)
	}
	raw, _ := json.Marshal(payload)
	var out struct {
		Summary BatchSummary `json:"summary"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Summary.HealTokens != 0 || out.Summary.HealedRows != 0 {
		t.Errorf("正常路径账目 = %+v, want heal 全 0", out.Summary)
	}
	if router.calls.Load() != 0 {
		t.Error("run_batch 正常路径不得有认知调用")
	}
}

// i4StubAdapter 是脚本化 cognition.Adapter：走真实 Router 编排（脱敏/校验/
// 审计单点），用量按脚本上报——审计一致性以 Router 落的 AuditEntry 为准。
type i4StubAdapter struct {
	script []*cognition.Result
}

func (a *i4StubAdapter) Configure(cfg cognition.AdapterConfig) error { return nil }
func (a *i4StubAdapter) Probe(ctx context.Context) error             { return nil }
func (a *i4StubAdapter) Capabilities() cognition.AgentCaps {
	return cognition.AgentCaps{StructuredOutput: true}
}
func (a *i4StubAdapter) Close() error { return nil }
func (a *i4StubAdapter) Invoke(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	res := a.script[0]
	a.script = a.script[1:]
	return res, nil
}

// i4Registry 是最小 AdapterRegistry。
type i4Registry struct{ adapters map[string]cognition.Adapter }

func (r *i4Registry) Register(name string, a cognition.Adapter) error {
	r.adapters[name] = a
	return nil
}
func (r *i4Registry) Resolve(name string) (cognition.Adapter, bool) {
	a, ok := r.adapters[name]
	return a, ok
}
func (r *i4Registry) Names() []string { return nil }

// i4Audit 累计审计条目（AuditRecorder）。
type i4Audit struct{ entries []cognition.AuditEntry }

func (a *i4Audit) Record(e cognition.AuditEntry) { a.entries = append(a.entries, e) }

// TestExploreTaskCostMatchesCognitionAudit：explore_task 的 cost 与真实
// Router 审计计量逐条求和一致（Token 只在 Agent 侧，计量单源）。
func TestExploreTaskCostMatchesCognitionAudit(t *testing.T) {
	stub := &i4StubAdapter{script: []*cognition.Result{
		{Value: &cognition.SubTasks{Items: []cognition.SubTask{{ID: "t1", Goal: "g"}}},
			Usage: cognition.TokenUsage{InputTokens: 40, OutputTokens: 15}},
		{Value: &cognition.ActionDecision{Action: cognition.Action{Kind: "click", TargetRef: "1"}},
			Usage: cognition.TokenUsage{InputTokens: 88, OutputTokens: 21}},
		{Value: &cognition.ActionDecision{Action: cognition.Action{Kind: "done"}},
			Usage: cognition.TokenUsage{InputTokens: 30, OutputTokens: 9}},
		{Value: &cognition.VerdictWithReason{Pass: true, Reason: "ok"},
			Usage: cognition.TokenUsage{InputTokens: 12, OutputTokens: 4}},
	}}
	adapterReg := &i4Registry{adapters: map[string]cognition.Adapter{"stub": stub}}
	audit := &i4Audit{}
	router := cognition.NewRouter(adapterReg, nil, nil, cognition.NewReturnValidator(), audit,
		false, cognition.DriverRef{Adapter: "stub"}, cognition.DriverRef{Adapter: "stub"})

	node := newLowLevelFakeNode()
	svc := orchestrator.NewExploreService(dialLowLevelFake(t, node), recorder.New().Traces(), nil)
	reg, err := NewToolset(Deps{Explore: svc, Router: router})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	payload, err := reg.Dispatch(context.Background(), &Call{Tool: "explore_task", Args: map[string]any{
		"intent": "点击搜索按钮",
	}})
	if err != nil {
		t.Fatalf("explore_task: %v", err)
	}
	res := payload.(*exploreTaskResult)

	var auditSum int64
	for _, e := range audit.entries {
		auditSum += e.Usage.Total()
	}
	if res.Cost.Tokens != auditSum || auditSum == 0 {
		t.Errorf("cost.tokens = %d, 审计计量 = %d：必须一致且非零（I-4 计量单源）",
			res.Cost.Tokens, auditSum)
	}
}
