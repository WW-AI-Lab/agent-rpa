// codec_render_test.go 验证渲染侧（tasks 1.2）：六种请求类型渲染成功、
// 预算与写权限约束显式进入提问、信封字段无丢失（对照
// contracttest.CheckEnvelopePreserved 的字段清单逐项断言）。
package adapters

import (
	"fmt"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

var allRequestTypes = []cognition.RequestType{
	cognition.RequestPlan,
	cognition.RequestDecideStep,
	cognition.RequestRelocate,
	cognition.RequestRepairSubflow,
	cognition.RequestValidate,
	cognition.RequestAssistCrystallize,
}

// scenario「预算与写权限约束进入提问」+ 信封字段无丢失。
func TestRenderPrompt_AllRequestTypesPreserveEnvelope(t *testing.T) {
	for _, rt := range allRequestTypes {
		t.Run(string(rt), func(t *testing.T) {
			env := contracttest.NewEnvelope(rt, "run-render")
			env.MultimodalCtx.ScreenshotArtifact = "artifact://run-render/step3.png"
			env.MultimodalCtx.OCR = []cognition.OcrSpan{{Text: "搜索", BBox: [4]int{1, 2, 3, 4}}}

			prompt, err := RenderPrompt(env)
			if err != nil {
				t.Fatalf("RenderPrompt(%s): %v", rt, err)
			}

			// CheckEnvelopePreserved 字段清单：request_type / run_id /
			// skill_ref / return_schema / constraints / step / multimodal_ctx。
			for name, want := range map[string]string{
				"request_type":  string(rt),
				"run_id":        env.RunID,
				"skill_ref":     env.SkillRef,
				"return_schema": string(env.ReturnSchema),
				"step intent":   env.Step.Intent,
				"ax_tree":       env.MultimodalCtx.AXTree,
				"screenshot":    env.MultimodalCtx.ScreenshotArtifact,
				"ocr":           "搜索",
				"candidate":     env.MultimodalCtx.Candidates[0].Name,
			} {
				if !strings.Contains(prompt, want) {
					t.Errorf("渲染产物缺 %s（期望包含 %q）", name, want)
				}
			}
			if !strings.Contains(prompt, fmt.Sprintf("budget_tokens: %d", env.Constraints.BudgetTokens)) {
				t.Errorf("渲染产物缺 constraints.budget_tokens=%d", env.Constraints.BudgetTokens)
			}
			if !strings.Contains(prompt, "FORBIDDEN (allow_write_actions=false)") {
				t.Errorf("allow_write_actions=false 未渲染为显式禁止约束")
			}
			// return_schema 的 JSON 形状声明与示例必须在场。
			spec := schemaSpecs[env.ReturnSchema]
			if !strings.Contains(prompt, spec.example) {
				t.Errorf("渲染产物缺 %s 的 JSON 示例", env.ReturnSchema)
			}
		})
	}
}

// 六种 request_type 的 payload 特定输入必须进入提问。
func TestRenderPrompt_PayloadTextualized(t *testing.T) {
	cases := map[cognition.RequestType]string{
		cognition.RequestPlan:              "buy a book",
		cognition.RequestDecideStep:        "fill checkout form",
		cognition.RequestRelocate:          "#old-submit",
		cognition.RequestRepairSubflow:     "element not found",
		cognition.RequestValidate:          "order placed",
		cognition.RequestAssistCrystallize: "artifact://run-x/trace.json",
	}
	for rt, marker := range cases {
		env := contracttest.NewEnvelope(rt, "run-payload")
		prompt, err := RenderPrompt(env)
		if err != nil {
			t.Fatalf("RenderPrompt(%s): %v", rt, err)
		}
		if !strings.Contains(prompt, marker) {
			t.Errorf("%s: payload 输入 %q 未进入渲染产物", rt, marker)
		}
	}
}

func TestRenderPrompt_WriteActionsAllowed(t *testing.T) {
	env := contracttest.NewEnvelope(cognition.RequestDecideStep, "run-w")
	env.Constraints.AllowWriteActions = true
	prompt, err := RenderPrompt(env)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "allow_write_actions=true") {
		t.Error("allow_write_actions=true 未显式进入提问")
	}
}

func TestRenderPrompt_RejectsInvalidEnvelope(t *testing.T) {
	if _, err := RenderPrompt(nil); err == nil {
		t.Error("nil 信封必须报错")
	}
	env := contracttest.NewEnvelope(cognition.RequestPlan, "run-bad")
	env.RequestType = "unknown-type"
	if _, err := RenderPrompt(env); err == nil {
		t.Error("未知 request_type 必须报错")
	}
	env2 := contracttest.NewEnvelope(cognition.RequestPlan, "run-bad2")
	env2.ReturnSchema = "UnknownSchema"
	if _, err := RenderPrompt(env2); err == nil {
		t.Error("未知 return_schema 必须报错")
	}
}
