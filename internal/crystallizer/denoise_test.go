// denoise_test.go 覆盖任务 5.1 与 spec「① 去噪回溯最短成功路径」两个 scenario，
// 以及 EmptyTraceError 边界。
package crystallizer

import (
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// scenario「剔除试错与回退」：误点→标 dead_end→回退→重做 只留成功路径；
// 相邻等价重试步只保留首条。
func TestDenoise_RemovesDeadEndAndMergesRetries(t *testing.T) {
	entries := []recorder.Entry{
		{StepID: "n1", Action: recorder.ActionNavigate, Intent: "打开列表页"},
		{StepID: "n2", Action: recorder.ActionClick, Intent: "误点广告位", Verdict: recorder.VerdictDeadEnd},
		{StepID: "n3", Action: recorder.ActionNavigate, Intent: "回退到列表页", Verdict: recorder.VerdictDeadEnd},
		{StepID: "n4", Action: recorder.ActionClick, Intent: "点击目标条目", Verdict: recorder.VerdictOK},
		// n5/n6 是同一动作的重复重试（action/intent/输入全等价）。
		{StepID: "n5", Action: recorder.ActionTypeText, Intent: "输入备注",
			Input: &recorder.InputBinding{Source: recorder.SourceConstant, Value: "hello"}},
		{StepID: "n6", Action: recorder.ActionTypeText, Intent: "输入备注",
			Input: &recorder.InputBinding{Source: recorder.SourceConstant, Value: "hello"}},
	}
	kept, err := denoise(entries)
	if err != nil {
		t.Fatalf("denoise 失败: %v", err)
	}
	want := []string{"n1", "n4", "n5"}
	if len(kept) != len(want) {
		t.Fatalf("留存步数 = %d, want %d (%v)", len(kept), len(want), stepIDs(kept))
	}
	for i, id := range want {
		if kept[i].StepID != id {
			t.Errorf("kept[%d] = %q, want %q", i, kept[i].StepID, id)
		}
	}
}

// scenario「保留抽取依赖链」：被 step_output 引用的前置步即使标 dead_end
// 也必须保留，且闭包是传递的。
func TestDenoise_KeepsExtractDependencyChain(t *testing.T) {
	entries := []recorder.Entry{
		// d1 被 d2 引用、d2 被 d3 引用；d1/d2 均被 Agent 标为 dead_end。
		{StepID: "d1", Action: recorder.ActionExtract, Intent: "抽取中间值",
			ExtractSchema: map[string]skillpkg.ExtractField{
				"mid": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".mid"}, Type: "string"},
			},
			OutputFields: []string{"mid"},
			Verdict:      recorder.VerdictDeadEnd},
		{StepID: "d2", Action: recorder.ActionExtract, Intent: "抽取昵称",
			Input: &recorder.InputBinding{Source: recorder.SourceStepOutput, FromStepID: "d1", FromField: "mid"},
			ExtractSchema: map[string]skillpkg.ExtractField{
				"nickname": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".nick"}, Type: "string"},
			},
			OutputFields: []string{"nickname"},
			Verdict:      recorder.VerdictDeadEnd},
		{StepID: "d3", Action: recorder.ActionTypeText, Intent: "填入昵称",
			Input: &recorder.InputBinding{Source: recorder.SourceStepOutput, FromStepID: "d2", FromField: "nickname"}},
	}
	kept, err := denoise(entries)
	if err != nil {
		t.Fatalf("denoise 失败: %v", err)
	}
	got := stepIDs(kept)
	want := []string{"d1", "d2", "d3"}
	if len(got) != len(want) {
		t.Fatalf("留存步 = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("kept[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// 全部条目被剔除 / 轨迹为空 → *EmptyTraceError。
func TestDenoise_EmptyTraceError(t *testing.T) {
	cases := map[string][]recorder.Entry{
		"轨迹为空": nil,
		"全部 dead_end": {
			{StepID: "x1", Action: recorder.ActionClick, Intent: "误点", Verdict: recorder.VerdictDeadEnd},
			{StepID: "x2", Action: recorder.ActionNavigate, Intent: "回退", Verdict: recorder.VerdictDeadEnd},
		},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			p := New(Options{})
			_, err := p.Crystallize(t.Context(), searchMeta(), entries)
			var empty *EmptyTraceError
			if !errors.As(err, &empty) {
				t.Fatalf("err = %v, want *EmptyTraceError", err)
			}
		})
	}
}

func stepIDs(entries []recorder.Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.StepID)
	}
	return out
}
