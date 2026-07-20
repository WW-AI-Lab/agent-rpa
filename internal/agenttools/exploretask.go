// exploretask.go 实现 explore_task 零决策认知泵（mcp-agent-interface 任务 3.3，
// design D4，spec「高层工具 explore_task（零决策认知泵）」）。
//
// 本文件是 internal/agenttools 中唯一允许调用 cognition.Router.Dispatch 的
// 实现单元（I-4/I-6 Token 边界，test/invariants 静态校验守护）：泵把每步
// "做什么"经 Router 交给 Agent（attached 回发起会话 / detached default_explorer），
// 拿到结构化决策才发起 act/extract——底座零目标拆解、零元素选择、零达成判定。
// 泵内出现的任何分支都只是"机械传送带"的搬运规则：决策种类 → 原语的 1:1
// 映射、预算/步数护栏、结构化失败——不含任何启发式。
package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// vaultRefFull 与 orchestrator/recorder/skillpkg 的 vaultRef 定义一致
// （各自未导出，本地镜像）：决策值整体是占位时走 secretRef 通道。
var vaultRefFull = regexp.MustCompile(`^%vault:[^%\s]+%$`)

func registerExploreTask(reg *Registry, deps Deps) error {
	return reg.Register(Tool{
		Name: "explore_task",
		Description: "以自然语言意图驱动一次探索（底座机械泵送 observe → Agent 决策 → act/extract 循环，" +
			"全部决策经 Cognition Port 发生在 Agent 侧）。save_as 提供时目标达成后结晶为技能。" +
			"消耗 Agent 侧 Token（cost 如实计量）；无认知驱动时返回结构化错误，请改用低层工具姿势。",
		InputSchema: objectSchema(map[string]any{
			"intent":        map[string]any{"type": "string", "description": "自然语言任务意图"},
			"target":        map[string]any{"type": "string", "description": "可选：目标站点域"},
			"output_schema": map[string]any{"type": "object", "description": "可选：期望产出的字段 schema（extract 决策消费）"},
			"intent_params": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"},
				"description": "可选：意图可变参数（变量名 → 本次取值）——键入命中参数值时自动标注输入来源，结晶期据此把该输入提升为技能变量（run_skill 换参复用的前提）"},
			"constraints": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"budget_tokens": map[string]any{"type": "integer", "description": "认知 Token 预算上限"},
					"site_policy":   map[string]any{"type": "string"},
				},
			},
			"save_as": map[string]any{"type": "string", "description": "可选：结晶技能名（name@site）"},
		}, "intent"),
		Handler: func(ctx context.Context, call *Call) (any, error) {
			return exploreTask(ctx, deps, call)
		},
	})
}

// maxPumpSteps 是单次 explore_task 的总步数护栏（design Open Questions 的
// 实施期冻结值）：防 stub/失控适配器把泵拖进死循环，撞上限按放弃收尾。
const maxPumpSteps = 64

// decisionKindDone 是"子任务已达成"的决策约定值：Agent 以该 Kind 声明
// 当前子任务完成，泵推进到关键点 validate——达成判定本身仍在 Agent 侧。
const decisionKindDone = "done"

// exploreStepTrace 是泵的 1:1 审计条目：每次 act/extract 均可回溯到一条
// 经 Router.Dispatch 取得的结构化决策（spec「泵的每步动作源自结构化决策」）。
type exploreStepTrace struct {
	Subtask   string `json:"subtask"`
	Kind      string `json:"kind"`
	TargetRef string `json:"target_ref,omitempty"`
	StepID    string `json:"step_id,omitempty"`
	Rationale string `json:"rationale,omitempty"`
	Err       string `json:"error,omitempty"`
}

// exploreTaskResult 是 explore_task 的返回 payload。
type exploreTaskResult struct {
	Result   map[string]any     `json:"result"`
	SkillRef string             `json:"skill_ref,omitempty"`
	Version  string             `json:"version,omitempty"`
	RunID    string             `json:"run_id"`
	Cost     Cost               `json:"cost"`
	Steps    []exploreStepTrace `json:"steps"`
}

// exploreTask 是 explore_task 的 handler（任务 3.3，主 agent 实现）。
func exploreTask(ctx context.Context, deps Deps, call *Call) (any, error) {
	intent, err := requireString(call.Args, "intent")
	if err != nil {
		return nil, err
	}
	target, err := argString(call.Args, "target")
	if err != nil {
		return nil, err
	}
	saveAs, err := argString(call.Args, "save_as")
	if err != nil {
		return nil, err
	}
	outputSchema, err := argMap(call.Args, "output_schema")
	if err != nil {
		return nil, err
	}
	constraints, err := argMap(call.Args, "constraints")
	if err != nil {
		return nil, err
	}
	budget, err := argInt64(constraints, "budget_tokens")
	if err != nil {
		return nil, err
	}
	intentParams, err := argStringMap(call.Args, "intent_params")
	if err != nil {
		return nil, err
	}
	if deps.Explore == nil || deps.Router == nil {
		return nil, Errf(CodeUnavailable, "explore_task 依赖 explore 服务与 cognition 路由，当前未装配")
	}

	extractSchema, err := toExtractSchema(outputSchema)
	if err != nil {
		return nil, badArg("output_schema", "不是合法的抽取字段 schema: %v", err)
	}

	created, err := deps.Explore.CreateRun(ctx, orchestrator.CreateRunRequest{
		Intent: intent,
		Site:   target,
		// IntentParams 供 act 缺省输入来源标注，结晶期据此参数化
		//（run_skill 换参复用的链路起点）。
		IntentParams: intentParams,
	})
	if err != nil {
		return nil, fmt.Errorf("explore_task: 创建探索 Run 失败: %w", err)
	}
	runID := created.RunID
	// 归属登记先于一切认知请求：attached 路由自 Run 起点生效（design D5）。
	call.registerRun(runID)
	defer call.releaseRun(runID)

	pump := &explorePump{
		deps:          deps,
		runID:         runID,
		intent:        intent,
		budget:        budget,
		extractSchema: extractSchema,
	}
	payload, terr := pump.run(ctx, saveAs)
	if terr != nil {
		// 结构化失败一律按放弃语义收尾：轨迹保留供审计，浏览器资源释放。
		_ = deps.Explore.Abandon(ctx, runID)
		return nil, terr
	}
	return payload, nil
}

// explorePump 是零决策认知泵的运行态。
type explorePump struct {
	deps          Deps
	runID         string
	intent        string
	budget        int64
	extractSchema map[string]skillpkg.ExtractField

	spent  int64
	steps  int
	trace  []exploreStepTrace
	result map[string]any
}

// run 驱动【plan → 循环（observe → decide_step → act/extract）→ validate】
// 直至全部子任务达成，然后按 saveAs 走结晶或放弃收尾。
func (p *explorePump) run(ctx context.Context, saveAs string) (*exploreTaskResult, error) {
	p.result = map[string]any{}

	planRes, terr := p.dispatch(ctx, &cognition.Envelope{
		RequestType:  cognition.RequestPlan,
		RunID:        p.runID,
		ReturnSchema: cognition.SchemaSubTasks,
		Constraints:  cognition.Constraints{BudgetTokens: p.budget},
		Plan:         &cognition.PlanInput{Goal: p.intent},
	})
	if terr != nil {
		return nil, terr
	}
	subtasks, ok := planRes.Value.(*cognition.SubTasks)
	if !ok || subtasks == nil || len(subtasks.Items) == 0 {
		return nil, p.invalidDecision("plan 未返回可执行的子任务拆解")
	}

	for _, st := range subtasks.Items {
		if terr := p.runSubtask(ctx, st); terr != nil {
			return nil, terr
		}
	}

	out := &exploreTaskResult{
		Result: p.result,
		RunID:  p.runID,
		Cost:   Cost{Tokens: p.spent},
		Steps:  p.trace,
	}
	if saveAs == "" {
		// 不结晶：轨迹保留供审计，会话释放（Abandon 语义）。
		if err := p.deps.Explore.Abandon(ctx, p.runID); err != nil {
			return nil, fmt.Errorf("explore_task: 探索收尾失败: %w", err)
		}
		return out, nil
	}
	outcome, err := p.deps.Explore.Complete(ctx, p.runID)
	if err != nil {
		return nil, &ToolError{
			Code:    CodeCrystallizeFailed,
			RunID:   p.runID,
			Message: "探索完成但结晶失败，轨迹保留供审计",
			Reason:  err.Error(),
			Cost:    &Cost{Tokens: p.spent},
		}
	}
	out.SkillRef = outcome.SkillRef
	out.Version = outcome.Version
	return out, nil
}

// runSubtask 泵送单个子任务：observe → decide_step → 1:1 执行，直到 Agent
// 声明 done，随后在关键点 validate。
func (p *explorePump) runSubtask(ctx context.Context, st cognition.SubTask) error {
	for {
		if p.steps >= maxPumpSteps {
			return &ToolError{
				Code:    CodeRunFailed,
				RunID:   p.runID,
				Message: fmt.Sprintf("探索超过步数护栏（%d 步）仍未达成，按放弃收尾", maxPumpSteps),
				Cost:    &Cost{Tokens: p.spent},
			}
		}
		p.steps++

		obs, err := p.deps.Explore.Observe(ctx, p.runID)
		if err != nil {
			return fmt.Errorf("explore_task: observe 失败: %w", err)
		}

		decideRes, terr := p.dispatch(ctx, &cognition.Envelope{
			RequestType:   cognition.RequestDecideStep,
			RunID:         p.runID,
			ReturnSchema:  cognition.SchemaActionDecision,
			Constraints:   cognition.Constraints{BudgetTokens: p.budget},
			MultimodalCtx: multimodalFromObserve(obs),
			DecideStep:    &cognition.DecideStepInput{Subtask: st.Goal},
		})
		if terr != nil {
			return terr
		}
		decision, ok := decideRes.Value.(*cognition.ActionDecision)
		if !ok || decision == nil {
			return p.invalidDecision("decide_step 未返回结构化 ActionDecision")
		}

		switch decision.Action.Kind {
		case decisionKindDone:
			return p.validate(ctx, st)
		case "extract":
			if terr := p.execExtract(ctx, st, decision); terr != nil {
				return terr
			}
		case "navigate", "click", "type", "select", "scroll", "wait":
			p.execAct(ctx, st, decision)
		case "":
			return p.invalidDecision("decide_step 返回空决策（Kind 为空）")
		default:
			return p.invalidDecision(fmt.Sprintf("决策动作 %q 不在原语白名单内，泵不做兜底", decision.Action.Kind))
		}
	}
}

// validate 在子任务关键点请求 Agent 判定达成（达成判定在 Agent 侧，I-6）。
func (p *explorePump) validate(ctx context.Context, st cognition.SubTask) error {
	res, terr := p.dispatch(ctx, &cognition.Envelope{
		RequestType:  cognition.RequestValidate,
		RunID:        p.runID,
		ReturnSchema: cognition.SchemaVerdictWithReason,
		Constraints:  cognition.Constraints{BudgetTokens: p.budget},
		Validate:     &cognition.ValidateInput{GoalOrStep: st.Goal},
	})
	if terr != nil {
		return terr
	}
	verdict, ok := res.Value.(*cognition.VerdictWithReason)
	if !ok || verdict == nil {
		return p.invalidDecision("validate 未返回结构化 VerdictWithReason")
	}
	if !verdict.Pass {
		return &ToolError{
			Code:    CodeRunFailed,
			RunID:   p.runID,
			Message: "子任务 " + st.Goal + " 未通过 Agent 达成判定",
			Reason:  verdict.Reason,
			Cost:    &Cost{Tokens: p.spent},
		}
	}
	return nil
}

// execAct 把一条 ActionDecision 1:1 映射为 act 原语调用并记录审计。
// act 失败不由泵兜底重试/换目标——失败进入轨迹，下一轮 observe 后交回
// Agent 重新决策（决策归属不变）。
func (p *explorePump) execAct(ctx context.Context, st cognition.SubTask, d *cognition.ActionDecision) {
	req := orchestrator.ActRequest{
		Action: recorder.ActionType(d.Action.Kind),
		Intent: d.Rationale,
	}
	if ref, err := strconv.ParseInt(d.Action.TargetRef, 10, 64); err == nil {
		req.TargetRef = ref
	}
	switch d.Action.Kind {
	case "navigate":
		req.URL = d.Action.Value
	case "type":
		if vaultRefFull.MatchString(d.Action.Value) {
			// I-5：机密决策值只经 secretRef 通道过边界。
			req.SecretRef = d.Action.Value
		} else {
			req.Text = d.Action.Value
		}
	case "select":
		req.Option = d.Action.Value
	case "wait":
		req.Condition = d.Action.Value
	}

	entry := exploreStepTrace{
		Subtask:   st.Goal,
		Kind:      d.Action.Kind,
		TargetRef: d.Action.TargetRef,
		Rationale: d.Rationale,
	}
	res, err := p.deps.Explore.Act(ctx, p.runID, req)
	if err != nil {
		entry.Err = err.Error()
	} else {
		entry.StepID = res.StepID
	}
	p.trace = append(p.trace, entry)
}

// execExtract 把 extract 决策映射为 extract 原语调用（schema 来自调用方的
// output_schema——期望产出结构由 Agent/调用方声明，泵不发明字段）。
func (p *explorePump) execExtract(ctx context.Context, st cognition.SubTask, d *cognition.ActionDecision) error {
	if len(p.extractSchema) == 0 {
		return p.invalidDecision("决策要求 extract 但调用未提供 output_schema")
	}
	entry := exploreStepTrace{
		Subtask:   st.Goal,
		Kind:      "extract",
		Rationale: d.Rationale,
	}
	res, err := p.deps.Explore.Extract(ctx, p.runID, orchestrator.ExtractCallRequest{
		Intent: d.Rationale,
		Schema: p.extractSchema,
	})
	if err != nil {
		entry.Err = err.Error()
		p.trace = append(p.trace, entry)
		return nil
	}
	entry.StepID = res.StepID
	p.trace = append(p.trace, entry)
	if values, ok := res.Data.(map[string]any); ok {
		for k, v := range values {
			p.result[k] = v
		}
	} else if res.Data != nil {
		p.result["items"] = res.Data
	}
	return nil
}

// dispatch 是泵的唯一认知出口：预算护栏（超限即停，不再发起认知请求）→
// Router.Dispatch → 用量累计 → 无驱动/需人工的结构化映射。
func (p *explorePump) dispatch(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	if p.budget > 0 && p.spent >= p.budget {
		return nil, &ToolError{
			Code:    CodeBudgetExceeded,
			RunID:   p.runID,
			Message: fmt.Sprintf("认知消耗已达预算上限 %d tokens，停止泵送", p.budget),
			Cost:    &Cost{Tokens: p.spent},
		}
	}
	res, err := p.deps.Router.Dispatch(ctx, env)
	if err != nil {
		if errors.Is(err, cognition.ErrNoAdapter) {
			return nil, p.noDriver(err.Error())
		}
		return nil, fmt.Errorf("explore_task: 认知请求失败: %w", err)
	}
	p.spent += res.Usage.Total()
	if res.NeedsHuman {
		reason := ""
		if res.Escalation != nil {
			reason = res.Escalation.Reason
		}
		// Router 对"无适配器"降级 human fallback 时结果同为 NeedsHuman：
		// 泵按升级原因区分"无驱动"（指引低层姿势）与真实人工升级——
		// 判据取 ErrNoAdapter 的哨兵文本（单源，不另造第二套字符串）。
		if strings.Contains(reason, cognition.ErrNoAdapter.Error()) {
			return nil, p.noDriver(reason)
		}
		terr := &ToolError{
			Code:    CodeNeedsHuman,
			RunID:   p.runID,
			Message: "探索需要人工介入，处置后经 approve 回环恢复",
			Reason:  reason,
			Cost:    &Cost{Tokens: p.spent},
		}
		return nil, terr
	}
	return res, nil
}

// noDriver 是"无认知驱动"的结构化拒绝（指引低层工具姿势，I-6）。
func (p *explorePump) noDriver(reason string) *ToolError {
	return &ToolError{
		Code:  CodeNoDriver,
		RunID: p.runID,
		Message: "无可用认知驱动（cognition.adapters 未配置且发起会话不支持反向请求）；" +
			"请改用低层工具姿势：open_session → observe → act/extract → close_session",
		Reason: reason,
	}
}

// invalidDecision 是"空/非法决策"的结构化失败（design D4：泵不自行兜底动作）。
func (p *explorePump) invalidDecision(msg string) *ToolError {
	return &ToolError{
		Code:    CodeInvalidDecision,
		RunID:   p.runID,
		Message: msg,
		Cost:    &Cost{Tokens: p.spent},
	}
}

// multimodalFromObserve 把 observe 原语产物换算为认知信封的多模态上下文
// （纯格式换算，零加工零筛选；脱敏归 Router 单点）。截图经 artifact 引用
// 间接层属 multimodal-sensing 融合路径，泵不传 raw bytes。
func multimodalFromObserve(obs *orchestrator.ObserveResult) *cognition.MultimodalContext {
	mc := &cognition.MultimodalContext{DOMExcerpt: obs.DomSummary}
	type axNode struct {
		Ref  int64  `json:"ref"`
		Role string `json:"role"`
		Name string `json:"name"`
	}
	nodes := make([]axNode, 0, len(obs.AxTree))
	for _, v := range obs.AxTree {
		nodes = append(nodes, axNode{Ref: v.Ref, Role: v.Role, Name: v.Name})
		mc.Candidates = append(mc.Candidates, cognition.Candidate{
			Ref:  int(v.Ref),
			Role: v.Role,
			Name: v.Name,
		})
	}
	if raw, err := json.Marshal(nodes); err == nil {
		mc.AXTree = string(raw)
	}
	return mc
}

// toExtractSchema 把工具入参的 output_schema（JSON 对象）换算为 extract
// 原语的字段 schema（经 JSON 往返，复用 skillpkg 类型的解码规则）。
func toExtractSchema(m map[string]any) (map[string]skillpkg.ExtractField, error) {
	if len(m) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var out map[string]skillpkg.ExtractField
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
