// codec_render.go 是共享 envelope codec 的渲染侧（tasks 1.2，R10 单源）：
// 统一信封 → 认知提问文本。全部厂商适配器 MUST 复用本渲染，不得私写第二套。
// 渲染保证信封全部调用方字段进入提问（对照 contracttest.CheckEnvelopePreserved
// 字段清单）：request_type / run_id / skill_ref / step / multimodal_ctx /
// constraints（含 budget_tokens 与 allow_write_actions 显式约束）/ return_schema。
package adapters

import (
	"fmt"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// requestSemantics 是六种 request_type 的语义说明（蓝图 10 §4 七操作中的
// 六个请求型操作），进入提问帮助 Agent 理解"要什么答案"。
var requestSemantics = map[cognition.RequestType]string{
	cognition.RequestPlan:              "break the automation goal into an ordered list of sub-tasks",
	cognition.RequestDecideStep:        "decide the single next browser action for the current sub-task",
	cognition.RequestRelocate:          "re-locate the target element for a failed skill step and propose fresh locators",
	cognition.RequestRepairSubflow:     "repair a failed sub-flow by patching its action graph",
	cognition.RequestValidate:          "judge whether the given goal or step outcome is satisfied on the current page",
	cognition.RequestAssistCrystallize: "suggest a skill name, parameter names and assertions for the recorded trace",
}

// RenderPrompt 把统一信封渲染为对外部 Agent 的结构化提问。
// 信封形状非法（未知 request_type / return_schema 不匹配）时报错——
// 该失败属调用方编程错误，不应出站。
func RenderPrompt(env *cognition.Envelope) (string, error) {
	if env == nil {
		return "", fmt.Errorf("%w: nil envelope", ErrConfig)
	}
	semantic, ok := requestSemantics[env.RequestType]
	if !ok {
		return "", fmt.Errorf("%w: 未知 request_type %q", ErrConfig, env.RequestType)
	}
	shape, ok := schemaSpecs[env.ReturnSchema]
	if !ok {
		return "", fmt.Errorf("%w: 未知 return_schema %q", ErrConfig, env.ReturnSchema)
	}

	var b strings.Builder
	b.WriteString("You are the cognition backend of a browser automation runtime. ")
	b.WriteString("Answer the request below. Respond with a single JSON object only — no prose, no markdown fence.\n")

	b.WriteString("\n## Request\n")
	fmt.Fprintf(&b, "- request_type: %s — %s\n", env.RequestType, semantic)
	fmt.Fprintf(&b, "- run_id: %s\n", env.RunID)
	fmt.Fprintf(&b, "- skill_ref: %s\n", env.SkillRef)
	if env.Step != nil {
		fmt.Fprintf(&b, "- step: idx=%d intent=%q\n", env.Step.Idx, env.Step.Intent)
	}
	renderPayload(&b, env)

	renderMultimodal(&b, env.MultimodalCtx)

	b.WriteString("\n## Constraints\n")
	fmt.Fprintf(&b, "- budget_tokens: %d (hard upper bound for answering this request; 0 means unspecified)\n",
		env.Constraints.BudgetTokens)
	if env.Constraints.AllowWriteActions {
		b.WriteString("- write actions: allowed (allow_write_actions=true)\n")
	} else {
		b.WriteString("- write actions: FORBIDDEN (allow_write_actions=false) — you must not suggest any write/submit/purchase/destructive action\n")
	}

	fmt.Fprintf(&b, "\n## Return schema: %s\n", env.ReturnSchema)
	b.WriteString("Your entire response must be one JSON object with exactly this shape:\n")
	for _, f := range shape.fields {
		b.WriteString("- " + f + "\n")
	}
	b.WriteString("Example:\n")
	b.WriteString(shape.example)
	b.WriteString("\n")
	return b.String(), nil
}

// renderPayload 把六种请求型操作的特定输入文本化（proto oneof 镜像）。
func renderPayload(b *strings.Builder, env *cognition.Envelope) {
	switch {
	case env.Plan != nil:
		fmt.Fprintf(b, "- goal: %s\n", env.Plan.Goal)
	case env.DecideStep != nil:
		fmt.Fprintf(b, "- subtask: %s\n", env.DecideStep.Subtask)
	case env.Relocate != nil:
		fmt.Fprintf(b, "- step_intent: %s\n", env.Relocate.StepIntent)
		for _, loc := range env.Relocate.FailedLocators {
			fmt.Fprintf(b, "- failed_locator: strategy=%s value=%q confidence=%.2f\n",
				loc.Strategy, loc.Value, loc.Confidence)
		}
	case env.RepairSubflow != nil:
		fmt.Fprintf(b, "- subflow_ref: %s\n", env.RepairSubflow.SubflowRef)
		fmt.Fprintf(b, "- error: %s\n", env.RepairSubflow.Error)
	case env.Validate != nil:
		fmt.Fprintf(b, "- goal_or_step: %s\n", env.Validate.GoalOrStep)
	case env.AssistCrystallize != nil:
		fmt.Fprintf(b, "- raw_trace_artifact: %s\n", env.AssistCrystallize.RawTraceArtifact)
	}
}

// renderMultimodal 把多模态上下文文本化。上下文在进入适配器前已经
// Router Sanitizer 脱敏，本层原样呈现、不做二次处理。
func renderMultimodal(b *strings.Builder, mc *cognition.MultimodalContext) {
	if mc == nil {
		return
	}
	b.WriteString("\n## Page context\n")
	if mc.ScreenshotArtifact != "" {
		fmt.Fprintf(b, "- screenshot: %s\n", mc.ScreenshotArtifact)
	}
	if mc.AXTree != "" {
		fmt.Fprintf(b, "- ax_tree: %s\n", mc.AXTree)
	}
	if mc.DOMExcerpt != "" {
		fmt.Fprintf(b, "- dom_excerpt: %s\n", mc.DOMExcerpt)
	}
	for _, span := range mc.OCR {
		fmt.Fprintf(b, "- ocr: %q bbox=%v\n", span.Text, span.BBox)
	}
	for _, c := range mc.Candidates {
		fmt.Fprintf(b, "- candidate: ref=%d role=%s name=%q", c.Ref, c.Role, c.Name)
		if len(c.BBox) > 0 {
			fmt.Fprintf(b, " bbox=%v", c.BBox)
		}
		b.WriteString("\n")
	}
}

// schemaSpec 是一种 return_schema 的 JSON 形状声明：逐字段说明 + 示例。
// 与 codec_decode.go 的 wire 结构体同源维护——两处 key 必须一致。
type schemaSpec struct {
	fields  []string
	example string
}

var schemaSpecs = map[cognition.ReturnSchema]schemaSpec{
	cognition.SchemaSubTasks: {
		fields: []string{
			`"items": array of objects, required, non-empty`,
			`"items[].id": string, identifier of the sub-task`,
			`"items[].goal": string, required, non-empty — what the sub-task achieves`,
		},
		example: `{"items":[{"id":"t1","goal":"open the product page"}]}`,
	},
	cognition.SchemaActionDecision: {
		fields: []string{
			`"action": object, required`,
			`"action.kind": string, required, non-empty — e.g. click|type|scroll|wait`,
			`"action.target_ref": string — locator or candidate ref of the target`,
			`"action.value": string — input value when kind needs one`,
			`"action.is_write_action": boolean — true only for business writes (submit/purchase/...)`,
			`"rationale": string — why this action`,
		},
		example: `{"action":{"kind":"click","target_ref":"#submit","value":"","is_write_action":false},"rationale":"submit is the only actionable candidate"}`,
	},
	cognition.SchemaLocatorBundle: {
		fields: []string{
			`"locators": array of objects, required, non-empty`,
			`"locators[].strategy": string, required, non-empty — one of css|xpath|aria|text`,
			`"locators[].value": string, required, non-empty — the locator expression`,
			`"locators[].confidence": number between 0 and 1`,
		},
		example: `{"locators":[{"strategy":"css","value":"#submit","confidence":0.9}]}`,
	},
	cognition.SchemaActionGraphPatch: {
		fields: []string{
			`"ops": array of objects, required, non-empty`,
			`"ops[].op": string, required — one of replace|insert|delete`,
			`"ops[].step_idx": integer — index of the affected step`,
			`"ops[].action": object with the same shape as ActionDecision "action"`,
		},
		example: `{"ops":[{"op":"replace","step_idx":1,"action":{"kind":"click","target_ref":"#next","value":"","is_write_action":false}}]}`,
	},
	cognition.SchemaVerdictWithReason: {
		fields: []string{
			`"pass": boolean, required — whether the goal/step outcome is satisfied`,
			`"reason": string — evidence for the verdict`,
		},
		example: `{"pass":true,"reason":"order confirmation visible"}`,
	},
	cognition.SchemaNamingAndAssertions: {
		fields: []string{
			`"skill_name": string, required, non-empty — kebab-case skill name`,
			`"parameter_names": array of strings — names for parameterizable inputs`,
			`"assertions": array of objects`,
			`"assertions[].kind": string — e.g. url|text|element`,
			`"assertions[].target": string — what to check`,
			`"assertions[].expect": string — expected value`,
		},
		example: `{"skill_name":"search-and-compare","parameter_names":["keyword"],"assertions":[{"kind":"url","target":"location","expect":"/results"}]}`,
	},
}
