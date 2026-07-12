package agenttools

// explore_task 零决策认知泵单测（任务 3.3 完成标准：stub 适配器下
// 探索完成结晶 / 每 act 回溯决策 / 预算超限 / 无驱动拒绝 四组）。

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

// pumpFakeExplore 是泵测试的内存 ExploreService：记录原语调用序列。
type pumpFakeExplore struct {
	runSeq    int
	acts      []orchestrator.ActRequest
	extracts  []orchestrator.ExtractCallRequest
	completed bool
	abandoned bool
	completeE error
}

var _ ExploreService = (*pumpFakeExplore)(nil)

func (f *pumpFakeExplore) CreateRun(ctx context.Context, req orchestrator.CreateRunRequest) (*orchestrator.CreateRunResult, error) {
	f.runSeq++
	return &orchestrator.CreateRunResult{
		RunID:     fmt.Sprintf("run-%d", f.runSeq),
		SessionID: "sess-1",
	}, nil
}

func (f *pumpFakeExplore) Observe(ctx context.Context, runID string) (*orchestrator.ObserveResult, error) {
	return &orchestrator.ObserveResult{
		AxTree: []orchestrator.AxNodeView{
			{Ref: 7, Role: "searchbox", Name: "搜索"},
			{Ref: 9, Role: "button", Name: "搜索按钮"},
		},
		DomSummary: "<main>fixture</main>",
		Candidates: []orchestrator.CandidateAction{
			{Action: recorder.ActionTypeText, Ref: 7, Input: "%搜索%"},
			{Action: recorder.ActionClick, Ref: 9},
		},
	}, nil
}

func (f *pumpFakeExplore) Act(ctx context.Context, runID string, req orchestrator.ActRequest) (*orchestrator.ActResult, error) {
	f.acts = append(f.acts, req)
	return &orchestrator.ActResult{StepID: fmt.Sprintf("step-%d", len(f.acts))}, nil
}

func (f *pumpFakeExplore) Extract(ctx context.Context, runID string, req orchestrator.ExtractCallRequest) (*orchestrator.ExtractCallResult, error) {
	f.extracts = append(f.extracts, req)
	return &orchestrator.ExtractCallResult{
		StepID: "step-extract",
		Data:   map[string]any{"price": "199.00"},
	}, nil
}

func (f *pumpFakeExplore) MarkStep(runID, stepID string, v recorder.StepVerdict) error { return nil }

func (f *pumpFakeExplore) Complete(ctx context.Context, runID string) (*orchestrator.CrystallizeOutcome, error) {
	if f.completeE != nil {
		return nil, f.completeE
	}
	f.completed = true
	return &orchestrator.CrystallizeOutcome{SkillRef: "my-flow@ecom-x", Version: "1.0.0"}, nil
}

func (f *pumpFakeExplore) Abandon(ctx context.Context, runID string) error {
	f.abandoned = true
	return nil
}

func (f *pumpFakeExplore) State(runID string) (orchestrator.RunState, bool) {
	return orchestrator.RunActive, true
}

// pumpRouter 是脚本化 Router stub：按请求顺序出队预置结果并计量用量。
type pumpRouter struct {
	script    []pumpReply
	dispatchN int
	envs      []*cognition.Envelope
	audit     []cognition.TokenUsage
}

type pumpReply struct {
	value any
	usage int64
	err   error
	human bool
}

var _ cognition.Router = (*pumpRouter)(nil)

func (r *pumpRouter) Dispatch(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	r.dispatchN++
	copied := *env
	r.envs = append(r.envs, &copied)
	if len(r.script) == 0 {
		return nil, fmt.Errorf("pumpRouter: 脚本耗尽（第 %d 次请求）", r.dispatchN)
	}
	reply := r.script[0]
	r.script = r.script[1:]
	if reply.err != nil {
		return nil, reply.err
	}
	usage := cognition.TokenUsage{OutputTokens: reply.usage}
	r.audit = append(r.audit, usage)
	return &cognition.Result{
		Value:      reply.value,
		Usage:      usage,
		NeedsHuman: reply.human,
	}, nil
}

func decideAct(kind, ref, value string) pumpReply {
	return pumpReply{value: &cognition.ActionDecision{
		Action:    cognition.Action{Kind: kind, TargetRef: ref, Value: value},
		Rationale: "stub decision",
	}, usage: 10}
}

func planReply(goals ...string) pumpReply {
	st := &cognition.SubTasks{}
	for i, g := range goals {
		st.Items = append(st.Items, cognition.SubTask{ID: fmt.Sprintf("t%d", i+1), Goal: g})
	}
	return pumpReply{value: st, usage: 20}
}

func verdictReply(pass bool) pumpReply {
	return pumpReply{value: &cognition.VerdictWithReason{Pass: pass, Reason: "stub verdict"}, usage: 5}
}

func callExploreTask(t *testing.T, deps Deps, args map[string]any) (any, error) {
	t.Helper()
	return exploreTask(context.Background(), deps, &Call{Tool: "explore_task", Args: args})
}

// Scenario: 首次探索结晶技能（旅程 A 的泵路径）——plan → type → click →
// extract → done → validate 通过 → Complete 结晶，cost 与 stub 计量一致。
func TestExploreTaskCompletesAndCrystallizes(t *testing.T) {
	explore := &pumpFakeExplore{}
	router := &pumpRouter{script: []pumpReply{
		planReply("搜索商品并抽取价格"),
		decideAct("type", "7", "机械键盘"),
		decideAct("click", "9", ""),
		decideAct("extract", "", ""),
		decideAct("done", "", ""),
		verdictReply(true),
	}}
	deps := Deps{Explore: explore, Router: router}

	var registered, released []string
	payload, err := exploreTask(context.Background(), deps, &Call{
		Tool: "explore_task",
		Args: map[string]any{
			"intent": "在 ecom-x 搜索机械键盘并比价",
			"target": "ecom-x.example",
			"output_schema": map[string]any{"price": map[string]any{
				"locator": map[string]any{"kind": "css", "value": ".price"},
				"type":    "string",
			}},
			"constraints": map[string]any{"budget_tokens": float64(10000)},
			"save_as":     "search-and-compare@ecom-x",
		},
		RegisterRun: func(id string) { registered = append(registered, id) },
		ReleaseRun:  func(id string) { released = append(released, id) },
	})
	if err != nil {
		t.Fatalf("exploreTask: %v", err)
	}
	res := payload.(*exploreTaskResult)
	if res.SkillRef != "my-flow@ecom-x" || res.Version != "1.0.0" {
		t.Errorf("结晶引用 = %s@%s, want my-flow@ecom-x@1.0.0", res.SkillRef, res.Version)
	}
	if !explore.completed {
		t.Error("save_as 提供时必须走 Complete 结晶链路")
	}
	if res.Result["price"] != "199.00" {
		t.Errorf("result = %v, want extract 数据聚合", res.Result)
	}
	// cost 与 stub 适配器上报的用量逐条求和一致（I-4：计量单源）。
	var want int64
	for _, u := range router.audit {
		want += u.Total()
	}
	if res.Cost.Tokens != want || want == 0 {
		t.Errorf("cost.tokens = %d, want %d（非零且与计量一致）", res.Cost.Tokens, want)
	}
	// 归属登记先于认知、终态后释放。
	if len(registered) != 1 || registered[0] != res.RunID {
		t.Errorf("RegisterRun = %v, want [%s]", registered, res.RunID)
	}
	if len(released) != 1 {
		t.Errorf("ReleaseRun 次数 = %d, want 1", len(released))
	}
}

// Scenario: 泵的每步动作源自结构化决策——act/extract 总数与决策数 1:1，
// 泵不存在自行发起的动作。
func TestExploreTaskEveryActionTracesToDecision(t *testing.T) {
	explore := &pumpFakeExplore{}
	router := &pumpRouter{script: []pumpReply{
		planReply("单子任务"),
		decideAct("navigate", "", "https://ecom-x.example"),
		decideAct("click", "9", ""),
		decideAct("done", "", ""),
		verdictReply(true),
	}}
	payload, err := callExploreTask(t, Deps{Explore: explore, Router: router}, map[string]any{
		"intent": "导航并点击",
	})
	if err != nil {
		t.Fatalf("exploreTask: %v", err)
	}
	res := payload.(*exploreTaskResult)

	actionDecisions := 0
	for _, e := range router.envs {
		if e.RequestType == cognition.RequestDecideStep {
			actionDecisions++
		}
	}
	// decide_step 3 次，其中 done 不产生动作：act 2 次、extract 0 次。
	if got := len(explore.acts) + len(explore.extracts); got != actionDecisions-1 {
		t.Errorf("动作数 %d, 决策数 %d：act/extract 必须 1:1 回溯到非 done 决策", got, actionDecisions)
	}
	if len(res.Steps) != 2 {
		t.Fatalf("审计轨迹 %d 条, want 2", len(res.Steps))
	}
	for _, s := range res.Steps {
		if s.Kind == "" || s.Subtask == "" {
			t.Errorf("审计条目缺决策来源: %+v", s)
		}
	}
	// 无 save_as：按放弃收尾（轨迹保留语义由 orchestrator 保证）。
	if !explore.abandoned || explore.completed {
		t.Error("无 save_as 必须走 Abandon 而非 Complete")
	}
}

// Scenario: 预算超限停止泵送——返回 BUDGET_EXCEEDED + run_id + 已耗用量，
// 且不再发起新的认知请求，探索按放弃语义收尾。
func TestExploreTaskBudgetExceeded(t *testing.T) {
	explore := &pumpFakeExplore{}
	router := &pumpRouter{script: []pumpReply{
		planReply("烧预算子任务"),
		decideAct("click", "9", ""), // usage 10 → 累计 30 ≥ 30
		decideAct("click", "9", ""), // 不应被消费
	}}
	router.script[0].usage = 20

	_, err := callExploreTask(t, Deps{Explore: explore, Router: router}, map[string]any{
		"intent":      "预算护栏",
		"constraints": map[string]any{"budget_tokens": float64(30)},
	})
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Code != CodeBudgetExceeded {
		t.Fatalf("err = %v, want BUDGET_EXCEEDED 信封", err)
	}
	if terr.RunID == "" {
		t.Error("BUDGET_EXCEEDED 必须附 run_id")
	}
	if terr.Cost == nil || terr.Cost.Tokens < 30 {
		t.Errorf("BUDGET_EXCEEDED 必须附已耗用量, got %+v", terr.Cost)
	}
	// 超限后 dispatch 不再出站：脚本第三条未被消费。
	if router.dispatchN != 2 {
		t.Errorf("认知请求数 = %d, want 2（超限即停）", router.dispatchN)
	}
	if !explore.abandoned {
		t.Error("超限后探索 Run 必须按放弃语义收尾（轨迹保留）")
	}
}

// Scenario: 无驱动时结构化拒绝而非阻塞——ErrNoAdapter → NO_DRIVER 信封
// 指引低层姿势，零 LLM 调用。
func TestExploreTaskNoDriverStructuredRejection(t *testing.T) {
	explore := &pumpFakeExplore{}
	router := &pumpRouter{script: []pumpReply{
		{err: fmt.Errorf("no driver configured for plan request: %w", cognition.ErrNoAdapter)},
	}}
	_, err := callExploreTask(t, Deps{Explore: explore, Router: router}, map[string]any{
		"intent": "无驱动探索",
	})
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Code != CodeNoDriver {
		t.Fatalf("err = %v, want NO_DRIVER 信封", err)
	}
	if terr.RunID == "" {
		t.Error("NO_DRIVER 应附 run_id（探索 Run 已创建，轨迹可审计）")
	}
	// 指引低层工具姿势。
	for _, want := range []string{"open_session", "observe"} {
		if !containsStr(terr.Message, want) {
			t.Errorf("拒绝信息应指引低层姿势（缺 %q）: %s", want, terr.Message)
		}
	}
	if len(router.audit) != 0 {
		t.Error("无驱动路径不得产生任何计量（零 LLM）")
	}
	if !explore.abandoned {
		t.Error("无驱动拒绝后 Run 按放弃收尾")
	}
}

// Scenario: 空/非法决策不兜底——泵返回 INVALID_DECISION 结构化失败，
// 不自行发起任何动作（design D4 契约测试的单元版）。
func TestExploreTaskInvalidDecisionNoFallback(t *testing.T) {
	cases := map[string]pumpReply{
		"空 Kind":   decideAct("", "", ""),
		"白名单外动作":   decideAct("hover", "9", ""),
		"错误返回类型":   {value: &cognition.SubTasks{}, usage: 3},
		"缺 schema": decideAct("extract", "", ""), // 未提供 output_schema
	}
	for name, reply := range cases {
		t.Run(name, func(t *testing.T) {
			explore := &pumpFakeExplore{}
			router := &pumpRouter{script: []pumpReply{planReply("子任务"), reply}}
			_, err := callExploreTask(t, Deps{Explore: explore, Router: router}, map[string]any{
				"intent": "非法决策",
			})
			var terr *ToolError
			if !errors.As(err, &terr) || terr.Code != CodeInvalidDecision {
				t.Fatalf("err = %v, want INVALID_DECISION", err)
			}
			if len(explore.acts)+len(explore.extracts) != 0 {
				t.Error("非法决策不得触发任何浏览器动作（泵零兜底）")
			}
		})
	}
}

// Scenario: 泵送中 NeedsHuman（写动作护栏/降级）显式返回 NEEDS_HUMAN + run_id。
func TestExploreTaskNeedsHumanExplicitReturn(t *testing.T) {
	explore := &pumpFakeExplore{}
	router := &pumpRouter{script: []pumpReply{
		planReply("触发人工"),
		{human: true, usage: 8},
	}}
	_, err := callExploreTask(t, Deps{Explore: explore, Router: router}, map[string]any{
		"intent": "需要人工",
	})
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Code != CodeNeedsHuman {
		t.Fatalf("err = %v, want NEEDS_HUMAN 信封", err)
	}
	if terr.RunID == "" {
		t.Error("NEEDS_HUMAN 必须附 run_id")
	}
}

func containsStr(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
