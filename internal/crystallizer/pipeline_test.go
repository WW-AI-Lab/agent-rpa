// pipeline_test.go 覆盖任务 5.5（确定性）、spec「确定性四步结晶流水线」
// 两个 scenario、7.3 无 Agent 结晶（I-6）与 7.1 产物无时序字段（I-2）。
package crystallizer

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// scenario「相同输入产出等价技能包」：同一轨迹两次结晶（无辅助）→ Doc 字节级相等。
func TestPipeline_Deterministic(t *testing.T) {
	for name, tc := range map[string]struct {
		meta    recorder.TraceMeta
		entries []recorder.Entry
	}{
		"search": {searchMeta(), searchTrace()},
		"login":  {loginMeta(), loginTrace()},
	} {
		t.Run(name, func(t *testing.T) {
			p := New(Options{})
			r1, err := p.Crystallize(t.Context(), tc.meta, tc.entries)
			if err != nil {
				t.Fatalf("第一次结晶失败: %v", err)
			}
			r2, err := p.Crystallize(t.Context(), tc.meta, tc.entries)
			if err != nil {
				t.Fatalf("第二次结晶失败: %v", err)
			}
			if !bytes.Equal(r1.Doc, r2.Doc) {
				t.Errorf("两次结晶 Doc 不相等:\n%s\n---\n%s", r1.Doc, r2.Doc)
			}
		})
	}
}

// scenario「四步按序执行」：定位器生成只作用于去噪后保留的节点——
// 只在 dead_end 步出现的 insufficient 标记不触发错误，且该步不出现在产物。
func TestPipeline_LocatorsOnlyProcessDenoisedNodes(t *testing.T) {
	entries := searchTrace()
	entries = append(entries[:1], append([]recorder.Entry{{
		StepID: "bad", Action: recorder.ActionClick, Intent: "误点弹窗",
		Locators:             []recorder.LocatorCandidate{{Kind: skillpkg.LocatorCSS, Value: "#popup"}},
		InsufficientLocators: true,
		Verdict:              recorder.VerdictDeadEnd,
	}}, entries[1:]...)...)

	res, err := New(Options{}).Crystallize(t.Context(), searchMeta(), entries)
	if err != nil {
		t.Fatalf("dead_end 步的 insufficient 标记不应触发错误（定位器生成在去噪之后）: %v", err)
	}
	if _, exists := res.Package.ActionGraph.Nodes["bad"]; exists {
		t.Errorf("被去噪剔除的步出现在产物动作图中")
	}
	if strings.Contains(string(res.Doc), "#popup") {
		t.Errorf("被剔除步的定位器泄漏进产物")
	}
}

// 7.3 / scenario「无 Agent 驱动完成结晶」：Options 零值 → 四步完整完成，
// 产出通过 validator 的 draft 包，参数用确定性默认命名。
func TestPipeline_NoAgentCrystallize(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), loginMeta(), loginTrace())
	if err != nil {
		t.Fatalf("无 Agent 结晶失败（违反 I-6）: %v", err)
	}
	if res.Package == nil {
		t.Fatal("Result.Package 为 nil")
	}
	if res.Package.Manifest.Status != skillpkg.StatusDraft {
		t.Errorf("status = %q, want draft", res.Package.Manifest.Status)
	}
	if res.AssistUsed {
		t.Error("无辅助路径 AssistUsed 应为 false")
	}
	// 产物必须能独立再过一遍 validator（不绕过、不自造格式，design D5）。
	if _, report := skillpkg.Validate(res.Doc); !report.Valid() {
		t.Errorf("产物未通过 skill-package validator: %v", report.Error())
	}
	// 确定性默认命名：无 hint 意图参数 → param_1。
	if _, ok := res.Package.IO.Inputs["param_1"]; !ok {
		t.Errorf("默认命名 param_1 缺失: %v", res.Package.IO.Inputs)
	}
}

// timingFieldBlacklist 是 7.1 守护测试的时序字段小黑名单（归一化比对：
// 小写去 _/-），独立于 skillpkg 的黑名单实现，避免两边共用同一份名单
// 导致"名单本身错了测试也绿"。
var timingFieldBlacklist = map[string]bool{
	"trajectory": true, "mousepath": true, "timing": true, "timings": true,
	"delay": true, "delays": true, "delayms": true, "interval": true,
	"intervals": true, "pausems": true, "sleepms": true, "keystrokedelay": true,
	"duration": true, "timestamp": true, "timestamps": true,
}

// 7.1 / scenario「动作图无时序字段」：递归走查产物全部 key。
func TestPipeline_NoTimingFieldsInDoc(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), loginMeta(), loginTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	var doc any
	if err := json.Unmarshal(res.Doc, &doc); err != nil {
		t.Fatalf("产物不是合法 JSON: %v", err)
	}
	walkKeys(doc, "", func(path, key string) {
		norm := strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(key), "_", ""), "-", "")
		if timingFieldBlacklist[norm] {
			t.Errorf("产物含时序/轨迹字段 %q（路径 %s），违反 I-2", key, path)
		}
	})
}

// 7.1 / scenario「非法包被拒绝」：手工注入 "timing" 字段的 doc 被 validator
// 拒绝——证明第二重防线（skillpkg 否定式校验）独立存在。
func TestPipeline_ValidatorRejectsInjectedTiming(t *testing.T) {
	res, err := New(Options{}).Crystallize(t.Context(), searchMeta(), searchTrace())
	if err != nil {
		t.Fatalf("Crystallize 失败: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(res.Doc, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	nodes := doc["action_graph"].(map[string]any)["nodes"].(map[string]any)
	node := nodes["s3"].(map[string]any)
	node["timing"] = []int{120, 80, 95}
	tampered, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, report := skillpkg.Validate(tampered); report.Valid() {
		t.Fatal("validator 接受了含 timing 字段的包，I-2 第二重防线失效")
	}
}

// 校验错误路径返回 *ValidationError 且不产出 Result（间接构造：
// meta.Site 为空 → manifest.site/skill_ref 违反 schema）。
func TestPipeline_ValidationErrorStructured(t *testing.T) {
	meta := searchMeta()
	meta.Site = ""
	res, err := New(Options{}).Crystallize(t.Context(), meta, searchTrace())
	var verr *ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("err = %v, want *ValidationError", err)
	}
	if verr.Report == nil || verr.Report.Valid() {
		t.Error("ValidationError 必须携带非空失败报告")
	}
	if res != nil {
		t.Error("校验失败不得产出 Result")
	}
}

// walkKeys 递归遍历 JSON 对象 key（数组元素继续下钻）。
func walkKeys(v any, path string, fn func(path, key string)) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			fn(path+"/"+k, k)
			walkKeys(child, path+"/"+k, fn)
		}
	case []any:
		for _, child := range t {
			walkKeys(child, path, fn)
		}
	}
}
