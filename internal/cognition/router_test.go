// router_test.go 覆盖任务 2.1/2.2/2.4 的路由、能力裁剪与写动作护栏。
// 全部依赖用测试内 stub（零网络、零 LLM），不依赖并行 Wave 2 sub-agent
// 正在实现的 schema 校验器 / human adapter / sanitizer 具体实现。
package cognition

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// ---- 测试 stub ----

type stubAdapter struct {
	caps    AgentCaps
	result  *Result
	err     error
	invoked int
	lastEnv *Envelope
}

func (a *stubAdapter) Configure(cfg AdapterConfig) error { return nil }
func (a *stubAdapter) Probe(ctx context.Context) error   { return nil }
func (a *stubAdapter) Capabilities() AgentCaps           { return a.caps }
func (a *stubAdapter) Close() error                      { return nil }
func (a *stubAdapter) Invoke(ctx context.Context, env *Envelope) (*Result, error) {
	a.invoked++
	a.lastEnv = env
	if a.err != nil {
		return nil, a.err
	}
	if a.result != nil {
		cp := *a.result
		return &cp, nil
	}
	return &Result{}, nil
}

// fullCaps 让非能力用例不被 structured_output 拒选干扰。
func fullCaps() AgentCaps {
	return AgentCaps{Vision: true, ToolUse: true, LongContext: true, StructuredOutput: true}
}

type stubRegistry struct{ adapters map[string]Adapter }

func newStubRegistry() *stubRegistry { return &stubRegistry{adapters: map[string]Adapter{}} }
func (r *stubRegistry) Register(name string, a Adapter) error {
	r.adapters[name] = a
	return nil
}
func (r *stubRegistry) Resolve(name string) (Adapter, bool) {
	a, ok := r.adapters[name]
	return a, ok
}
func (r *stubRegistry) Names() []string {
	names := make([]string, 0, len(r.adapters))
	for n := range r.adapters {
		names = append(names, n)
	}
	return names
}

type stubSessions struct{ sessions map[string]CallerSession }

func (s *stubSessions) SessionForRun(runID string) (CallerSession, bool) {
	sess, ok := s.sessions[runID]
	return sess, ok
}

type stubAudit struct{ entries []AuditEntry }

func (a *stubAudit) Record(e AuditEntry) { a.entries = append(a.entries, e) }
func (a *stubAudit) last() AuditEntry    { return a.entries[len(a.entries)-1] }

type stubValidator struct {
	err    error
	called int
}

func (v *stubValidator) Validate(schema ReturnSchema, value any) error {
	v.called++
	return v.err
}

type stubSanitizer struct{ called int }

func (s *stubSanitizer) Sanitize(mc *MultimodalContext) *MultimodalContext {
	s.called++
	cp := *mc
	cp.DOMExcerpt = "sanitized"
	return &cp
}

// ---- 测试装配辅助 ----

type routerFixture struct {
	registry  *stubRegistry
	sessions  *stubSessions
	audit     *stubAudit
	validator *stubValidator
	human     *stubAdapter
}

func newFixture() *routerFixture {
	f := &routerFixture{
		registry:  newStubRegistry(),
		sessions:  &stubSessions{sessions: map[string]CallerSession{}},
		audit:     &stubAudit{},
		validator: &stubValidator{},
		human:     &stubAdapter{caps: AgentCaps{}},
	}
	_ = f.registry.Register(HumanAdapterName, f.human)
	return f
}

func (f *routerFixture) build(healer, explorer DriverRef) Router {
	return NewRouter(f.registry, f.sessions, nil, f.validator, f.audit, true, healer, explorer)
}

func relocateEnv(runID string) *Envelope {
	return &Envelope{
		RequestType:  RequestRelocate,
		RunID:        runID,
		ReturnSchema: SchemaLocatorBundle,
		Relocate:     &RelocateInput{StepIntent: "click submit"},
	}
}

func planEnv(runID string) *Envelope {
	return &Envelope{
		RequestType:  RequestPlan,
		RunID:        runID,
		ReturnSchema: SchemaSubTasks,
		Plan:         &PlanInput{Goal: "buy a book"},
	}
}

func decideStepEnv(runID string) *Envelope {
	return &Envelope{
		RequestType:  RequestDecideStep,
		RunID:        runID,
		ReturnSchema: SchemaActionDecision,
		DecideStep:   &DecideStepInput{Subtask: "fill form"},
	}
}

// ---- 任务 2.1：三分支路由 ----

func TestRouterAttachedRoutesBackToCaller(t *testing.T) {
	f := newFixture()
	caller := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}, Model: "caller-model"}}
	healer := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}}}
	_ = f.registry.Register("caller-agent", caller)
	_ = f.registry.Register("healer-agent", healer)
	f.sessions.sessions["run-1"] = CallerSession{CallerID: "c1", AdapterName: "caller-agent", Present: true}

	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})
	res, err := r.Dispatch(context.Background(), relocateEnv("run-1"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if caller.invoked != 1 || healer.invoked != 0 {
		t.Fatalf("expected caller adapter invoked, got caller=%d healer=%d", caller.invoked, healer.invoked)
	}
	if res.NeedsHuman {
		t.Fatal("attached success should not be needs-human")
	}
}

func TestRouterAttachedSessionEndedFallsBackToDetached(t *testing.T) {
	f := newFixture()
	caller := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}}}
	healer := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}}}
	_ = f.registry.Register("caller-agent", caller)
	_ = f.registry.Register("healer-agent", healer)
	// Present=false：会话已结束。
	f.sessions.sessions["run-1"] = CallerSession{CallerID: "c1", AdapterName: "caller-agent", Present: false}

	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})
	if _, err := r.Dispatch(context.Background(), relocateEnv("run-1")); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if caller.invoked != 0 || healer.invoked != 1 {
		t.Fatalf("expected detached healer invoked, got caller=%d healer=%d", caller.invoked, healer.invoked)
	}
}

func TestRouterAttachedSessionMissingFallsBackToDetached(t *testing.T) {
	f := newFixture()
	healer := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}}}
	_ = f.registry.Register("healer-agent", healer)

	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})
	if _, err := r.Dispatch(context.Background(), relocateEnv("run-without-session")); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if healer.invoked != 1 {
		t.Fatalf("expected healer invoked once, got %d", healer.invoked)
	}
}

func TestRouterDetachedCategorySplit(t *testing.T) {
	healerTypes := []struct {
		env *Envelope
	}{
		{&Envelope{RequestType: RequestRelocate, RunID: "r", ReturnSchema: SchemaLocatorBundle}},
		{&Envelope{RequestType: RequestRepairSubflow, RunID: "r", ReturnSchema: SchemaActionGraphPatch}},
		{&Envelope{RequestType: RequestValidate, RunID: "r", ReturnSchema: SchemaVerdictWithReason}},
	}
	explorerTypes := []struct {
		env *Envelope
	}{
		{&Envelope{RequestType: RequestPlan, RunID: "r", ReturnSchema: SchemaSubTasks}},
		{&Envelope{RequestType: RequestDecideStep, RunID: "r", ReturnSchema: SchemaActionDecision}},
		{&Envelope{RequestType: RequestAssistCrystallize, RunID: "r", ReturnSchema: SchemaNamingAndAssertions}},
	}

	f := newFixture()
	healer := &stubAdapter{caps: fullCaps(), result: &Result{}}
	explorer := &stubAdapter{caps: fullCaps(), result: &Result{}}
	_ = f.registry.Register("healer-agent", healer)
	_ = f.registry.Register("explorer-agent", explorer)
	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{Adapter: "explorer-agent"})

	for _, tc := range healerTypes {
		if _, err := r.Dispatch(context.Background(), tc.env); err != nil {
			t.Fatalf("Dispatch(%s): %v", tc.env.RequestType, err)
		}
	}
	if healer.invoked != 3 || explorer.invoked != 0 {
		t.Fatalf("healer types misrouted: healer=%d explorer=%d", healer.invoked, explorer.invoked)
	}
	for _, tc := range explorerTypes {
		if _, err := r.Dispatch(context.Background(), tc.env); err != nil {
			t.Fatalf("Dispatch(%s): %v", tc.env.RequestType, err)
		}
	}
	if explorer.invoked != 3 {
		t.Fatalf("explorer types misrouted: explorer=%d", explorer.invoked)
	}
}

func TestRouterDetachedModelDefaultsToFable5(t *testing.T) {
	f := newFixture()
	healer := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}}}
	_ = f.registry.Register("healer-agent", healer)

	// DriverRef.Model 为空 → 生效模型 DefaultModel。
	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})
	res, err := r.Dispatch(context.Background(), relocateEnv("run-1"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if res.Model != DefaultModel {
		t.Fatalf("expected default model %q, got %q", DefaultModel, res.Model)
	}
	if f.audit.last().Model != DefaultModel {
		t.Fatalf("audit model = %q, want %q", f.audit.last().Model, DefaultModel)
	}

	// 显式配置模型时以配置为准。
	f2 := newFixture()
	healer2 := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}}}
	_ = f2.registry.Register("healer-agent", healer2)
	r2 := f2.build(DriverRef{Adapter: "healer-agent", Model: "custom-model"}, DriverRef{})
	res2, err := r2.Dispatch(context.Background(), relocateEnv("run-1"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if res2.Model != "custom-model" {
		t.Fatalf("expected configured model, got %q", res2.Model)
	}
}

func TestRouterNoDriverFallsToHuman(t *testing.T) {
	f := newFixture()
	// default_healer 未配置（Adapter 为空）。
	r := f.build(DriverRef{}, DriverRef{})
	res, err := r.Dispatch(context.Background(), relocateEnv("run-1"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !res.NeedsHuman {
		t.Fatal("expected needs-human result")
	}
	if res.Escalation == nil {
		t.Fatal("expected escalation event")
	}
	if res.Escalation.RunID != "run-1" || res.Escalation.RequestType != RequestRelocate {
		t.Fatalf("escalation fields wrong: %+v", res.Escalation)
	}
	if res.Escalation.At.IsZero() {
		t.Fatal("escalation At must be set")
	}
	if f.human.invoked != 1 {
		t.Fatalf("human adapter invoked %d times, want 1", f.human.invoked)
	}
}

func TestRouterUnresolvableAdapterFallsToHuman(t *testing.T) {
	f := newFixture()
	// default_healer 指向注册表中不存在的名字。
	r := f.build(DriverRef{Adapter: "ghost"}, DriverRef{})
	res, err := r.Dispatch(context.Background(), relocateEnv("run-1"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !res.NeedsHuman || f.human.invoked != 1 {
		t.Fatalf("expected human fallback, needsHuman=%v humanInvoked=%d", res.NeedsHuman, f.human.invoked)
	}
}

func TestRouterNoHumanRegisteredReturnsErrNoAdapter(t *testing.T) {
	registry := newStubRegistry() // 连 human 都未注册
	audit := &stubAudit{}
	r := NewRouter(registry, nil, nil, &stubValidator{}, audit, true, DriverRef{}, DriverRef{})
	res, err := r.Dispatch(context.Background(), relocateEnv("run-1"))
	if res != nil {
		t.Fatalf("expected nil result, got %+v", res)
	}
	if !errors.Is(err, ErrNoAdapter) {
		t.Fatalf("expected ErrNoAdapter, got %v", err)
	}
	// 即便最终失败也须留审计条目。
	if len(audit.entries) == 0 {
		t.Fatal("expected audit entry for total failure")
	}
}

func TestRouterAdapterFailureDegradesToHumanWithoutRetry(t *testing.T) {
	f := newFixture()
	failing := &stubAdapter{caps: fullCaps(), err: fmt.Errorf("boom")}
	_ = f.registry.Register("healer-agent", failing)
	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})

	res, err := r.Dispatch(context.Background(), relocateEnv("run-1"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if failing.invoked != 1 {
		t.Fatalf("router must not retry failing adapter, invoked=%d", failing.invoked)
	}
	if !res.NeedsHuman || f.human.invoked != 1 {
		t.Fatalf("expected degrade to human, needsHuman=%v humanInvoked=%d", res.NeedsHuman, f.human.invoked)
	}
}

func TestRouterBudgetInjectedOnlyWhenCallerUnset(t *testing.T) {
	f := newFixture()
	healer := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}}}
	_ = f.registry.Register("healer-agent", healer)
	r := f.build(DriverRef{Adapter: "healer-agent", BudgetTokens: 500}, DriverRef{})

	// 调用方未设置（0）→ 注入驱动预算。
	env := relocateEnv("run-1")
	if _, err := r.Dispatch(context.Background(), env); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if healer.lastEnv.Constraints.BudgetTokens != 500 {
		t.Fatalf("expected injected budget 500, got %d", healer.lastEnv.Constraints.BudgetTokens)
	}
	// 原信封不得被改写。
	if env.Constraints.BudgetTokens != 0 {
		t.Fatalf("caller envelope mutated: budget=%d", env.Constraints.BudgetTokens)
	}

	// 调用方显式设置 → 以调用方为准。
	env2 := relocateEnv("run-2")
	env2.Constraints.BudgetTokens = 42
	if _, err := r.Dispatch(context.Background(), env2); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if healer.lastEnv.Constraints.BudgetTokens != 42 {
		t.Fatalf("caller budget overridden: got %d", healer.lastEnv.Constraints.BudgetTokens)
	}
}

func TestRouterSanitizerAppliedToCopy(t *testing.T) {
	f := newFixture()
	healer := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}}}
	_ = f.registry.Register("healer-agent", healer)
	san := &stubSanitizer{}
	r := NewRouter(f.registry, f.sessions, san, f.validator, f.audit, true,
		DriverRef{Adapter: "healer-agent"}, DriverRef{})

	env := relocateEnv("run-1")
	env.MultimodalCtx = &MultimodalContext{DOMExcerpt: "raw-secret"}
	if _, err := r.Dispatch(context.Background(), env); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if san.called != 1 {
		t.Fatalf("sanitizer called %d times, want 1", san.called)
	}
	if healer.lastEnv.MultimodalCtx.DOMExcerpt != "sanitized" {
		t.Fatalf("adapter saw unsanitized ctx: %q", healer.lastEnv.MultimodalCtx.DOMExcerpt)
	}
	if env.MultimodalCtx.DOMExcerpt != "raw-secret" {
		t.Fatal("caller envelope ctx mutated by sanitizer path")
	}
}

// ---- 任务 2.2：能力协商裁剪 ----

func TestRouterCapsVisionFalseTrimsScreenshotKeepsTextChannels(t *testing.T) {
	f := newFixture()
	noVision := &stubAdapter{
		caps:   AgentCaps{Vision: false, StructuredOutput: true},
		result: &Result{Value: &LocatorBundle{}},
	}
	_ = f.registry.Register("healer-agent", noVision)
	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})

	env := relocateEnv("run-1")
	env.MultimodalCtx = &MultimodalContext{
		ScreenshotArtifact: "artifact://run-1/step3.png",
		AXTree:             "ax",
		DOMExcerpt:         "dom",
		OCR:                []OcrSpan{{Text: "submit", BBox: [4]int{1, 2, 3, 4}}},
		Candidates:         []Candidate{{Ref: 7, Role: "button", Name: "Submit"}},
	}
	if _, err := r.Dispatch(context.Background(), env); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	got := noVision.lastEnv.MultimodalCtx
	if got.ScreenshotArtifact != "" {
		t.Fatalf("screenshot not trimmed: %q", got.ScreenshotArtifact)
	}
	if got.AXTree != "ax" || got.DOMExcerpt != "dom" || len(got.OCR) != 1 || len(got.Candidates) != 1 {
		t.Fatalf("text channels lost after trim: %+v", got)
	}
	// 裁剪必须在副本上：调用方信封的截图引用保留。
	if env.MultimodalCtx.ScreenshotArtifact != "artifact://run-1/step3.png" {
		t.Fatal("caller envelope screenshot mutated by trim")
	}
}

func TestRouterCapsVisionTrueKeepsScreenshot(t *testing.T) {
	f := newFixture()
	withVision := &stubAdapter{caps: fullCaps(), result: &Result{Value: &LocatorBundle{}}}
	_ = f.registry.Register("healer-agent", withVision)
	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})

	env := relocateEnv("run-1")
	env.MultimodalCtx = &MultimodalContext{ScreenshotArtifact: "artifact://x.png"}
	if _, err := r.Dispatch(context.Background(), env); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if withVision.lastEnv.MultimodalCtx.ScreenshotArtifact != "artifact://x.png" {
		t.Fatal("screenshot should be kept for vision-capable adapter")
	}
}

func TestRouterCapsStructuredOutputFalseRejectedAndDegraded(t *testing.T) {
	f := newFixture()
	incapable := &stubAdapter{
		caps:   AgentCaps{Vision: true, StructuredOutput: false},
		result: &Result{Value: &LocatorBundle{}},
	}
	_ = f.registry.Register("healer-agent", incapable)
	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})

	res, err := r.Dispatch(context.Background(), relocateEnv("run-1"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if incapable.invoked != 0 {
		t.Fatal("incapable adapter must be rejected before Invoke")
	}
	if !res.NeedsHuman || f.human.invoked != 1 {
		t.Fatalf("expected degrade to human, needsHuman=%v humanInvoked=%d", res.NeedsHuman, f.human.invoked)
	}
	// 拒选原因（ErrAdapterIncapable 语义）须进入审计与升级事件。
	found := false
	for _, e := range f.audit.entries {
		if e.AdapterName == "healer-agent" && e.Err != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected audit entry recording incapable rejection")
	}
}

// 能力位组合矩阵：只有 StructuredOutput 决定拒选，只有 Vision 决定截图裁剪；
// ToolUse / LongContext 不影响路由与信封形状。
func TestRouterCapsCombinationMatrix(t *testing.T) {
	for _, tc := range []struct {
		caps         AgentCaps
		wantRejected bool
		wantTrimmed  bool
	}{
		{AgentCaps{Vision: true, StructuredOutput: true}, false, false},
		{AgentCaps{Vision: false, StructuredOutput: true}, false, true},
		{AgentCaps{Vision: true, StructuredOutput: false}, true, false},
		{AgentCaps{Vision: false, StructuredOutput: false}, true, false},
		{AgentCaps{Vision: false, ToolUse: true, LongContext: true, StructuredOutput: true}, false, true},
	} {
		name := fmt.Sprintf("v=%v,t=%v,l=%v,s=%v", tc.caps.Vision, tc.caps.ToolUse, tc.caps.LongContext, tc.caps.StructuredOutput)
		t.Run(name, func(t *testing.T) {
			f := newFixture()
			adapter := &stubAdapter{caps: tc.caps, result: &Result{Value: &LocatorBundle{}}}
			_ = f.registry.Register("healer-agent", adapter)
			r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})

			env := relocateEnv("run-1")
			env.MultimodalCtx = &MultimodalContext{ScreenshotArtifact: "artifact://x.png", AXTree: "ax"}
			res, err := r.Dispatch(context.Background(), env)
			if err != nil {
				t.Fatalf("Dispatch: %v", err)
			}
			if tc.wantRejected {
				if adapter.invoked != 0 || !res.NeedsHuman {
					t.Fatalf("expected rejection, invoked=%d needsHuman=%v", adapter.invoked, res.NeedsHuman)
				}
				return
			}
			if adapter.invoked != 1 {
				t.Fatalf("expected invoke, invoked=%d", adapter.invoked)
			}
			trimmed := adapter.lastEnv.MultimodalCtx.ScreenshotArtifact == ""
			if trimmed != tc.wantTrimmed {
				t.Fatalf("trimmed=%v want %v", trimmed, tc.wantTrimmed)
			}
		})
	}
}

// ---- 任务 2.4：写动作护栏 ----

func TestRouterWriteActionBlockedActionDecision(t *testing.T) {
	f := newFixture()
	explorer := &stubAdapter{
		caps: fullCaps(),
		result: &Result{Value: &ActionDecision{
			Action: Action{Kind: "click", TargetRef: "#pay", IsWriteAction: true},
		}},
	}
	_ = f.registry.Register("explorer-agent", explorer)
	r := f.build(DriverRef{}, DriverRef{Adapter: "explorer-agent"})

	env := decideStepEnv("run-1") // AllowWriteActions 零值 false
	res, err := r.Dispatch(context.Background(), env)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !res.NeedsHuman {
		t.Fatal("blocked write action must set NeedsHuman")
	}
	if res.Value != nil {
		t.Fatal("blocked value must not be handed to caller")
	}
	if res.Escalation == nil {
		t.Fatal("expected escalation event")
	}
	if res.Escalation.RunID != "run-1" || res.Escalation.RequestType != RequestDecideStep {
		t.Fatalf("escalation fields wrong: %+v", res.Escalation)
	}
	if !strings.Contains(res.Escalation.Reason, ErrWriteActionBlocked.Error()) {
		t.Fatalf("escalation reason must carry ErrWriteActionBlocked semantics: %q", res.Escalation.Reason)
	}
	if res.Escalation.At.IsZero() {
		t.Fatal("escalation At must be set")
	}
	last := f.audit.last()
	if !last.NeedsHuman || last.Err == "" {
		t.Fatalf("audit must reflect block: %+v", last)
	}
}

func TestRouterWriteActionBlockedActionGraphPatch(t *testing.T) {
	f := newFixture()
	healer := &stubAdapter{
		caps: fullCaps(),
		result: &Result{Value: &ActionGraphPatch{Ops: []PatchOp{
			{Op: "replace", StepIdx: 1, Action: Action{Kind: "click"}},
			{Op: "insert", StepIdx: 2, Action: Action{Kind: "submit_order", IsWriteAction: true}},
		}}},
	}
	_ = f.registry.Register("healer-agent", healer)
	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})

	env := &Envelope{
		RequestType:   RequestRepairSubflow,
		RunID:         "run-1",
		ReturnSchema:  SchemaActionGraphPatch,
		RepairSubflow: &RepairSubflowInput{SubflowRef: "sf1", Error: "step failed"},
	}
	res, err := r.Dispatch(context.Background(), env)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !res.NeedsHuman || res.Value != nil {
		t.Fatalf("patch with write op must be blocked: needsHuman=%v value=%v", res.NeedsHuman, res.Value)
	}
	if res.Escalation == nil || res.Escalation.Reason == "" {
		t.Fatal("expected escalation with reason")
	}
}

func TestRouterWriteActionAllowedWhenAuthorized(t *testing.T) {
	f := newFixture()
	explorer := &stubAdapter{
		caps: fullCaps(),
		result: &Result{Value: &ActionDecision{
			Action: Action{Kind: "click", IsWriteAction: true},
		}},
	}
	_ = f.registry.Register("explorer-agent", explorer)
	r := f.build(DriverRef{}, DriverRef{Adapter: "explorer-agent"})

	env := decideStepEnv("run-1")
	env.Constraints.AllowWriteActions = true
	res, err := r.Dispatch(context.Background(), env)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if res.NeedsHuman || res.Value == nil {
		t.Fatalf("authorized write action must pass through: %+v", res)
	}
}

func TestRouterReadOnlyReturnsNotBlocked(t *testing.T) {
	f := newFixture()
	explorer := &stubAdapter{
		caps: fullCaps(),
		result: &Result{Value: &ActionDecision{
			Action: Action{Kind: "click", IsWriteAction: false},
		}},
	}
	_ = f.registry.Register("explorer-agent", explorer)
	r := f.build(DriverRef{}, DriverRef{Adapter: "explorer-agent"})

	res, err := r.Dispatch(context.Background(), decideStepEnv("run-1"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if res.NeedsHuman || res.Value == nil {
		t.Fatalf("read-only decision must pass: %+v", res)
	}
}

// ---- schema 校验失败降级 ----

func TestRouterSchemaViolationDegradesToHuman(t *testing.T) {
	f := newFixture()
	f.validator.err = fmt.Errorf("field missing: %w", ErrSchemaViolation)
	bad := &stubAdapter{caps: fullCaps(), result: &Result{Value: "free text"}}
	_ = f.registry.Register("healer-agent", bad)
	r := f.build(DriverRef{Adapter: "healer-agent"}, DriverRef{})

	res, err := r.Dispatch(context.Background(), relocateEnv("run-1"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if bad.invoked != 1 {
		t.Fatalf("no retry on schema violation, invoked=%d", bad.invoked)
	}
	if !res.NeedsHuman || f.human.invoked != 1 {
		t.Fatalf("expected degrade to human, needsHuman=%v humanInvoked=%d", res.NeedsHuman, f.human.invoked)
	}
	// 校验失败的那次调用须留 SchemaValid=false 的审计条目。
	found := false
	for _, e := range f.audit.entries {
		if e.AdapterName == "healer-agent" && !e.SchemaValid {
			found = true
		}
	}
	if !found {
		t.Fatal("expected audit entry with SchemaValid=false")
	}
}

// ---- 审计完整性 ----

func TestRouterAuditEntryOnEveryOutcome(t *testing.T) {
	f := newFixture()
	ok := &stubAdapter{caps: fullCaps(), result: &Result{
		Value: &LocatorBundle{Locators: []Locator{{Strategy: "css", Value: "#a"}}},
		Usage: TokenUsage{InputTokens: 10, OutputTokens: 5},
	}}
	failing := &stubAdapter{caps: fullCaps(), err: fmt.Errorf("boom")}
	_ = f.registry.Register("healer-agent", ok)
	_ = f.registry.Register("explorer-agent", failing)
	r := f.build(
		DriverRef{Adapter: "healer-agent", Model: "m-healer"},
		DriverRef{Adapter: "explorer-agent", Model: "m-explorer"},
	)

	// 成功路径：恰好一条完整条目。
	if _, err := r.Dispatch(context.Background(), relocateEnv("run-ok")); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if len(f.audit.entries) != 1 {
		t.Fatalf("success path entries = %d, want 1", len(f.audit.entries))
	}
	e := f.audit.entries[0]
	if e.AdapterName != "healer-agent" || e.Model != "m-healer" ||
		e.Usage.Total() != 15 || e.RequestType != RequestRelocate ||
		e.RunID != "run-ok" || !e.SchemaValid || e.NeedsHuman || e.Err != "" {
		t.Fatalf("success entry incomplete: %+v", e)
	}

	// 失败降级路径：适配器失败条目 + human fallback 条目。
	before := len(f.audit.entries)
	if _, err := r.Dispatch(context.Background(), planEnv("run-fail")); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	tail := f.audit.entries[before:]
	if len(tail) < 2 {
		t.Fatalf("failure path entries = %d, want >= 2 (adapter failure + human)", len(tail))
	}
	if tail[0].AdapterName != "explorer-agent" || tail[0].Err == "" {
		t.Fatalf("failure entry incomplete: %+v", tail[0])
	}
	humanEntry := tail[len(tail)-1]
	if humanEntry.AdapterName != HumanAdapterName || !humanEntry.NeedsHuman || humanEntry.RunID != "run-fail" {
		t.Fatalf("human entry incomplete: %+v", humanEntry)
	}
}

// ---- 信封形状校验 ----

func TestRouterInvalidEnvelopeSchemaMismatch(t *testing.T) {
	f := newFixture()
	r := f.build(DriverRef{}, DriverRef{})

	env := &Envelope{
		RequestType:  RequestRelocate,
		RunID:        "run-1",
		ReturnSchema: SchemaSubTasks, // 与 relocate 期望的 LocatorBundle 不一致
	}
	if _, err := r.Dispatch(context.Background(), env); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("expected ErrInvalidEnvelope, got %v", err)
	}

	env2 := &Envelope{RequestType: "made_up", RunID: "run-1", ReturnSchema: SchemaSubTasks}
	if _, err := r.Dispatch(context.Background(), env2); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("expected ErrInvalidEnvelope for unknown request_type, got %v", err)
	}

	if _, err := r.Dispatch(context.Background(), nil); !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("expected ErrInvalidEnvelope for nil envelope, got %v", err)
	}
}
