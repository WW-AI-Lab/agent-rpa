// boundary_test.go 覆盖 explore spec《思考留在外部 Agent 侧（I-6 边界）》两个
// scenario，同时承担任务 7.4 的"探索原语 0 Token"静态守护：orchestrator 包
// 不 import cognition 与任何 LLM 相关包，探索链路在源码层面不可能发起 LLM 调用
// （observe/extract 的"0 LLM"scenario 由此一并覆盖）。
package orchestrator

import (
	"context"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Scenario《底座不内嵌决策循环》的静态面：探索链路（本包非测试源文件）不得
// import cognition 或任何 LLM SDK——没有认知依赖，就不存在底座发起的
// "观察→决策→再动作"循环；每步 act/extract 只能由外部调用方显式发起。
func TestExploreImportBoundaryNoCognitionNoLLM(t *testing.T) {
	const cognitionPkg = "github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	// LLM 相关包名特征：命中即视为越界（大小写不敏感）。
	llmMarkers := []string{"openai", "anthropic", "langchain", "genai", "llm", "bedrock", "vertexai"}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("解析 %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == cognitionPkg || strings.HasPrefix(path, cognitionPkg+"/") {
				t.Errorf("%s import 了 %s：探索链路禁止依赖认知（I-6）", name, path)
			}
			lower := strings.ToLower(path)
			for _, marker := range llmMarkers {
				if strings.Contains(lower, marker) {
					t.Errorf("%s import 了疑似 LLM 相关包 %s（0 Token 边界，I-4）", name, path)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("守护测试没扫到任何源文件，检查工作目录")
	}
}

// Scenario《无 Agent 驱动时原语仍可用》：完全不配置 Cognition Port，直接用
// Go 调三原语走完整链路（创建→observe→act→extract→标记→完成），全部正常。
func TestPrimitivesWorkWithoutAgentDriver(t *testing.T) {
	node := newFakeNode()
	node.extractJSON = `{"first_title":"机械键盘 87 键"}`
	cryst := &stubCrystallizer{outcome: &CrystallizeOutcome{SkillRef: "skill://example/search", Version: "0.1.0"}}
	svc, _ := newTestService(t, node, cryst)

	ctx := context.Background()
	runID := mustCreateRun(t, svc)

	obs, err := svc.Observe(ctx, runID)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if len(obs.Candidates) == 0 {
		t.Fatal("候选动作为空")
	}

	if _, err := svc.Act(ctx, runID, ActRequest{
		Action: recorder.ActionTypeText, Intent: "输入搜索关键词", TargetRef: 2, Text: "机械键盘",
	}); err != nil {
		t.Fatalf("Act type: %v", err)
	}
	clickRes, err := svc.Act(ctx, runID, ActRequest{
		Action: recorder.ActionClick, Intent: "提交搜索", TargetRef: 1,
	})
	if err != nil {
		t.Fatalf("Act click: %v", err)
	}
	if _, err := svc.Extract(ctx, runID, ExtractCallRequest{
		Intent: "抽取首个结果标题",
		Schema: map[string]skillpkg.ExtractField{
			"first_title": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".result .title"}, Type: "string"},
		},
	}); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if err := svc.MarkStep(runID, clickRes.StepID, recorder.VerdictOK); err != nil {
		t.Fatalf("MarkStep: %v", err)
	}

	outcome, err := svc.Complete(ctx, runID)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if outcome.SkillRef == "" {
		t.Error("结晶引用为空")
	}
	if len(cryst.entries) != 3 {
		t.Errorf("移交结晶的条目数 = %d, want 3", len(cryst.entries))
	}
}
