package orchestrator

import (
	"context"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

func TestActSemanticRejectsStaleLeaseWithoutInputOrRecording(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	observed, err := svc.Observe(context.Background(), runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	result, err := svc.Act(context.Background(), runID, ActRequest{
		ActionID:           "attempt-stale-1",
		Action:             recorder.ActionClick,
		TargetRef:          1,
		ExpectedSnapshotID: "snapshot-before-rerender",
		ExpectedEpoch:      observed.PageState.GetEpoch(),
	})
	if err != nil {
		t.Fatalf("Act: %v", err)
	}
	if result.Outcome.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_STALE_REF ||
		result.Outcome.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE ||
		result.Outcome.GetInputEventCount() != 0 {
		t.Fatalf("stale outcome = %+v", result.Outcome)
	}
	if result.PageState.GetSnapshotId() != observed.PageState.GetSnapshotId() {
		t.Fatalf("拒绝结果未返回当前 PageState: %+v", result.PageState)
	}
	if len(node.clickReqs) != 0 {
		t.Fatalf("stale action 触达 HumanClick: %+v", node.clickReqs)
	}
	trace, _ := store.Get(runID)
	if len(trace.Entries()) != 0 {
		t.Fatalf("stale action 被录入可结晶轨迹: %+v", trace.Entries())
	}
}

func TestActSemanticRejectsBlockedPageWithoutInput(t *testing.T) {
	node := newFakeNode()
	node.blockerKind = browsernode.BlockerKind_BLOCKER_KIND_LOGIN_REQUIRED
	svc, _ := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	observed, err := svc.Observe(context.Background(), runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	result, err := svc.Act(context.Background(), runID, ActRequest{
		ActionID:           "attempt-blocked-1",
		Action:             recorder.ActionClick,
		TargetRef:          1,
		ExpectedSnapshotID: observed.PageState.GetSnapshotId(),
		ExpectedEpoch:      observed.PageState.GetEpoch(),
	})
	if err != nil {
		t.Fatalf("Act: %v", err)
	}
	if result.Outcome.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_BLOCKED ||
		result.Outcome.GetInputEventCount() != 0 || len(node.clickReqs) != 0 {
		t.Fatalf("blocked action 未零事件拒绝: outcome=%+v calls=%+v", result.Outcome, node.clickReqs)
	}
}

func TestActSemanticSelectPreservesIntentOutcomeAndSafeRecording(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	observed, err := svc.Observe(context.Background(), runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	approved := true

	result, err := svc.Act(context.Background(), runID, ActRequest{
		StepID:             "choose-sort",
		Action:             recorder.ActionSelect,
		TargetRef:          1,
		ExpectedSnapshotID: observed.PageState.GetSnapshotId(),
		ExpectedEpoch:      observed.PageState.GetEpoch(),
		Select: &browsernode.SelectOption{
			Selector: &browsernode.SelectOption_Label{Label: "价格从低到高"},
		},
		WaitPolicy:     &browsernode.WaitPolicy{Until: browsernode.WaitPolicy_UNTIL_NETWORKIDLE, TimeoutMs: 900},
		Postcondition:  &browsernode.Assertion{Expression: "value_equals:price_asc"},
		Importance:     "form_commit",
		PolicyApproved: &approved,
	})
	if err != nil {
		t.Fatalf("Act: %v", err)
	}
	if result.Outcome.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED ||
		result.Outcome.GetPostconditionState() != browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_ASSERTED ||
		result.PageState == nil || result.Outcome.GetPageState() == nil {
		t.Fatalf("select completion = %+v page=%+v", result.Outcome, result.PageState)
	}
	assertPhases(t, result.Outcome,
		browsernode.ActionPhase_ACTION_PHASE_ACCEPTED,
		browsernode.ActionPhase_ACTION_PHASE_PRECONDITION_VALIDATED,
		browsernode.ActionPhase_ACTION_PHASE_INPUT_STARTED,
		browsernode.ActionPhase_ACTION_PHASE_INPUT_COMPLETED,
		browsernode.ActionPhase_ACTION_PHASE_STABLE,
		browsernode.ActionPhase_ACTION_PHASE_ASSERTED,
	)
	if len(node.clickReqs) != 1 {
		t.Fatalf("HumanClick calls = %d, want 1", len(node.clickReqs))
	}
	gotIntent := node.clickReqs[0].GetIntent()
	if gotIntent.GetSelect().GetLabel() != "价格从低到高" || gotIntent.GetActionId() != runID+"/choose-sort" {
		t.Fatalf("select intent 丢失: %+v", gotIntent)
	}

	trace, _ := store.Get(runID)
	entries := trace.Entries()
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	semantic := entries[0].Semantic
	if semantic == nil || semantic.Select == nil || semantic.Select.Label == nil ||
		*semantic.Select.Label != "价格从低到高" || semantic.WaitPolicy != "networkidle" ||
		semantic.TimeoutMS == nil || *semantic.TimeoutMS != 900 || semantic.Postcondition == nil ||
		semantic.Postcondition.Expr != "value_equals:price_asc" || semantic.Importance != "form_commit" {
		t.Fatalf("安全语义录制不完整: %+v", semantic)
	}
}

func TestActSemanticScrollPreservesContainerDistanceAndReadingIntent(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	observed, err := svc.Observe(context.Background(), runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	result, err := svc.Act(context.Background(), runID, ActRequest{
		Action:             recorder.ActionScroll,
		ExpectedSnapshotID: observed.PageState.GetSnapshotId(),
		ExpectedEpoch:      observed.PageState.GetEpoch(),
		Scroll: &browsernode.ScrollIntent{
			Direction:     browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN,
			Distance:      1200,
			Unit:          browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL,
			Container:     &browsernode.ElementRef{Id: 1},
			ReadingIntent: true,
		},
	})
	if err != nil {
		t.Fatalf("Act: %v", err)
	}
	if result.Outcome.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE ||
		result.Outcome.GetActualScrollDeltaY() != 1200 {
		t.Fatalf("scroll outcome = %+v", result.Outcome)
	}
	got := node.scrollReqs[0].GetIntent().GetScroll()
	if got.GetDirection() != browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN || got.GetDistance() != 1200 ||
		got.GetUnit() != browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL || !got.GetReadingIntent() ||
		got.GetContainer().GetSnapshotId() != observed.PageState.GetSnapshotId() {
		t.Fatalf("scroll intent 丢失或未绑定 lease: %+v", got)
	}
	trace, _ := store.Get(runID)
	semantic := trace.Entries()[0].Semantic.Scroll
	if semantic.Direction != "down" || semantic.Distance == nil || *semantic.Distance != 1200 ||
		semantic.Unit != "css_pixel" || semantic.Container == "" || !semantic.ReadingIntent {
		t.Fatalf("scroll 语义录制不完整: %+v", semantic)
	}
}

func TestActSemanticDuplicateActionIDDoesNotInjectOrRecordTwice(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}
	req := ActRequest{ActionID: "same-attempt", Action: recorder.ActionClick, TargetRef: 1}
	first, err := svc.Act(context.Background(), runID, req)
	if err != nil || !actionOutcomeStable(first.Outcome) {
		t.Fatalf("first Act: result=%+v err=%v", first, err)
	}
	second, err := svc.Act(context.Background(), runID, req)
	if err != nil {
		t.Fatalf("duplicate Act: %v", err)
	}
	if !second.Outcome.GetDuplicate() || second.Outcome.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_DUPLICATE {
		t.Fatalf("duplicate outcome = %+v", second.Outcome)
	}
	if len(node.clickReqs) != 1 {
		t.Fatalf("duplicate action 注入 %d 次, want 1", len(node.clickReqs))
	}
	trace, _ := store.Get(runID)
	if len(trace.Entries()) != 1 {
		t.Fatalf("duplicate action 录制 %d 次, want 1", len(trace.Entries()))
	}
}

func TestActSemanticNavigateCreatesInitialPageThroughSharedExecutor(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	created, err := svc.CreateRun(context.Background(), CreateRunRequest{
		Intent: "打开起始页", Site: "example.test", Profile: "profile", Seed: "seed", Tier: browsernode.Tier_TIER_T2,
	})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	result, err := svc.Act(context.Background(), created.RunID, ActRequest{
		StepID: "open-start", ActionID: "navigate-once", Action: recorder.ActionNavigate, URL: "https://example.test/start",
		WaitPolicy: &browsernode.WaitPolicy{Until: browsernode.WaitPolicy_UNTIL_LOAD, TimeoutMs: 500},
	})
	if err != nil {
		t.Fatalf("Act navigate: %v", err)
	}
	if result.Outcome.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE ||
		result.Outcome.GetNavigationState() != browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_COMPLETED ||
		result.Outcome.GetPage().GetId() != "page-1" || result.PageState == nil {
		t.Fatalf("navigate outcome=%+v page_state=%+v", result.Outcome, result.PageState)
	}
	if len(node.navigateReqs) != 1 || node.navigateReqs[0].GetPage() != nil ||
		node.navigateReqs[0].GetUrl() != "https://example.test/start" ||
		node.navigateReqs[0].GetWaitPolicy().GetUntil() != browsernode.WaitPolicy_UNTIL_LOAD {
		t.Fatalf("navigate request = %+v", node.navigateReqs)
	}
	if len(node.snapshotReqs) != 1 || node.snapshotReqs[0].GetPage().GetId() != "page-1" {
		t.Fatalf("navigate 后未在新 page 快照: %+v", node.snapshotReqs)
	}
	trace, _ := store.Get(created.RunID)
	if entries := trace.Entries(); len(entries) != 1 || entries[0].Action != recorder.ActionNavigate {
		t.Fatalf("navigate 成功录制 = %+v", entries)
	}

	duplicate, err := svc.Act(context.Background(), created.RunID, ActRequest{
		StepID: "open-start-retry", ActionID: "navigate-once", Action: recorder.ActionNavigate, URL: "https://example.test/start",
	})
	if err != nil {
		t.Fatalf("duplicate navigate: %v", err)
	}
	if !duplicate.Outcome.GetDuplicate() || len(node.navigateReqs) != 1 || len(trace.Entries()) != 1 {
		t.Fatalf("page 变化后 navigate 去重失败: outcome=%+v calls=%d entries=%d", duplicate.Outcome, len(node.navigateReqs), len(trace.Entries()))
	}
}

func TestActSemanticWaitBindsLatestLeaseAndRecordsOnlyAfterAssertion(t *testing.T) {
	node := newFakeNode()
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	observed, err := svc.Observe(context.Background(), runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	result, err := svc.Act(context.Background(), runID, ActRequest{
		StepID: "wait-ready", Action: recorder.ActionWait, Condition: "element_visible:#ready", TimeoutMS: 250,
	})
	if err != nil {
		t.Fatalf("Act wait: %v", err)
	}
	if result.Outcome.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_ASSERTED ||
		result.Outcome.GetExpectedEpoch() != observed.PageState.GetEpoch() ||
		result.Outcome.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE {
		t.Fatalf("wait outcome = %+v", result.Outcome)
	}
	if len(node.assertReqs) != 1 || node.assertReqs[0].GetPage().GetId() != "page-1" ||
		node.assertReqs[0].GetAssertion().GetExpression() != "element_visible:#ready" {
		t.Fatalf("wait assert request = %+v", node.assertReqs)
	}
	trace, _ := store.Get(runID)
	entries := trace.Entries()
	if len(entries) != 1 || entries[0].Action != recorder.ActionWait || entries[0].Semantic == nil ||
		entries[0].Semantic.Postcondition == nil || entries[0].Semantic.Postcondition.Expr != "element_visible:#ready" {
		t.Fatalf("wait 成功录制 = %+v", entries)
	}
}

func TestActSemanticWaitTimeoutReturnsOutcomeWithoutRecording(t *testing.T) {
	node := newFakeNode()
	node.assertOK = false
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)
	if _, err := svc.Observe(context.Background(), runID); err != nil {
		t.Fatalf("Observe: %v", err)
	}

	result, err := svc.Act(context.Background(), runID, ActRequest{
		Action: recorder.ActionWait, Condition: "never", TimeoutMS: 5,
	})
	if err == nil {
		t.Fatal("wait timeout 应保留失败 error 信号")
	}
	if result.Outcome.GetTerminalState() != browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_TIMEOUT ||
		result.Outcome.GetErrorCode() != browsernode.ActionErrorCode_ACTION_ERROR_CODE_TIMEOUT ||
		result.Outcome.GetSideEffectState() != browsernode.SideEffectState_SIDE_EFFECT_STATE_NONE {
		t.Fatalf("wait timeout outcome = %+v", result.Outcome)
	}
	trace, _ := store.Get(runID)
	if len(trace.Entries()) != 0 {
		t.Fatalf("超时 wait 不得录制: %+v", trace.Entries())
	}
}

func actionOutcomeStable(outcome *browsernode.ActionOutcome) bool {
	return outcome != nil && outcome.GetTerminalState() == browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE
}

func assertPhases(t *testing.T, outcome *browsernode.ActionOutcome, want ...browsernode.ActionPhase) {
	t.Helper()
	got := make(map[browsernode.ActionPhase]bool, len(outcome.GetStages()))
	for _, stage := range outcome.GetStages() {
		got[stage.GetPhase()] = true
	}
	for _, phase := range want {
		if !got[phase] {
			t.Errorf("outcome 缺少阶段 %s: %+v", phase, outcome.GetStages())
		}
	}
}
