// invariant_i4_test.go 守护 I-4（任务 4.3）：Token 只发生在外部 Agent 侧
// 且被计量——(a) 每次经 Router 的认知调用产生字段齐备的审计条目（成功与
// 失败皆然）；(b) 底座自身无 LLM 调用路径（internal/ 源码 import 静态扫描）。
// 内存 stub（memRegistry/memAudit）定义在同包的 invariant_i6_test.go。
package cognition_test

import (
	"context"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

// TestI4AuditEntryCompleteOnSuccess 覆盖 (a) 成功侧：一次成功的 Dispatch
// 产生恰好一条条目，且计量与审计字段全部齐备、与信封一致。
func TestI4AuditEntryCompleteOnSuccess(t *testing.T) {
	fake := contracttest.NewFakeAdapter()
	fake.Usage = cognition.TokenUsage{InputTokens: 11, OutputTokens: 7}

	reg := newMemRegistry()
	_ = reg.Register("fake-healer", fake)
	_ = reg.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter())
	audit := &memAudit{}
	// DriverRef.Model 留空：同时验证审计条目的模型缺省落到 fable-5。
	r := cognition.NewRouter(reg, nil, cognition.NewSanitizer(nil),
		cognition.NewReturnValidator(), audit, true,
		cognition.DriverRef{Adapter: "fake-healer"}, cognition.DriverRef{})

	env := contracttest.NewEnvelope(cognition.RequestRelocate, "run-i4-ok")
	res, err := r.Dispatch(context.Background(), env)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if res.NeedsHuman {
		t.Fatalf("合规 fake 调用不应降级人工: %+v", res)
	}

	if len(audit.entries) != 1 {
		t.Fatalf("成功调用应产生恰好 1 条审计条目, got %d", len(audit.entries))
	}
	e := audit.entries[0]
	if e.AdapterName == "" || e.AdapterName != "fake-healer" {
		t.Errorf("AdapterName = %q, want %q", e.AdapterName, "fake-healer")
	}
	if e.Model == "" || e.Model != cognition.DefaultModel {
		t.Errorf("Model = %q, want 缺省 %q", e.Model, cognition.DefaultModel)
	}
	if e.Usage.InputTokens != 11 || e.Usage.OutputTokens != 7 {
		t.Errorf("Usage = %+v, want {11 7}", e.Usage)
	}
	if e.Usage.InputTokens < 0 || e.Usage.OutputTokens < 0 {
		t.Errorf("Usage 必须非负: %+v", e.Usage)
	}
	if e.Elapsed < 0 {
		t.Errorf("Elapsed = %v, 必须 >= 0", e.Elapsed)
	}
	if e.RequestType != cognition.RequestRelocate || e.RunID != "run-i4-ok" {
		t.Errorf("RequestType/RunID 与信封不一致: %+v", e)
	}
	if !e.SchemaValid {
		t.Error("合法返回的条目 SchemaValid 必须为 true")
	}
	if e.NeedsHuman || e.Err != "" {
		t.Errorf("成功条目不应带降级/错误标记: %+v", e)
	}
}

// TestI4AuditEntryOnSchemaViolation 覆盖 (a) 失败侧：schema 违规的调用
// 同样必须留痕（SchemaValid=false + 失败原因），且降级 human 的后续
// 调用也有条目——审计链不允许出现"无痕失败"。
func TestI4AuditEntryOnSchemaViolation(t *testing.T) {
	bad := contracttest.NewFakeAdapter()
	// relocate 期望 LocatorBundle，强制返回 SubTasks 触发校验失败。
	bad.ValueOverride = &cognition.SubTasks{Items: []cognition.SubTask{{ID: "t1", Goal: "g"}}}

	reg := newMemRegistry()
	_ = reg.Register("fake-healer", bad)
	_ = reg.Register(cognition.HumanAdapterName, cognition.NewHumanEscalationAdapter())
	audit := &memAudit{}
	r := cognition.NewRouter(reg, nil, cognition.NewSanitizer(nil),
		cognition.NewReturnValidator(), audit, true,
		cognition.DriverRef{Adapter: "fake-healer"}, cognition.DriverRef{})

	res, err := r.Dispatch(context.Background(), contracttest.NewEnvelope(cognition.RequestRelocate, "run-i4-bad"))
	if err != nil {
		t.Fatalf("schema 违规应降级而非报错: %v", err)
	}
	if !res.NeedsHuman {
		t.Fatal("schema 违规必须降级人工")
	}

	var violation *cognition.AuditEntry
	var humanSeen bool
	for i := range audit.entries {
		e := &audit.entries[i]
		if e.AdapterName == "fake-healer" && !e.SchemaValid {
			violation = e
		}
		if e.AdapterName == cognition.HumanAdapterName {
			humanSeen = true
		}
	}
	if violation == nil {
		t.Fatalf("必须存在 SchemaValid=false 的失败条目, entries=%+v", audit.entries)
	}
	if violation.Err == "" {
		t.Error("失败条目必须记录失败原因")
	}
	if violation.RunID != "run-i4-bad" || violation.RequestType != cognition.RequestRelocate {
		t.Errorf("失败条目 RunID/RequestType 与信封不一致: %+v", violation)
	}
	if !humanSeen {
		t.Error("降级 human 的后续调用也必须留审计条目")
	}
}

// llmImportPrefixes 拷贝自 test/invariants/dependency_denylist_test.go 的
// forbiddenPrefixes LLM 子集（浏览器驱动前缀属 I-1，不在本测试范围）。
// 刻意冗余：那边守 go.mod 依赖清单，这边守源码 import 语句——vendor 目录
// 或 go.mod replace 可绕过依赖清单断言，却绕不过 import 扫描，双保险
// 共同守 I-4/I-6（底座自身无 LLM 调用路径）。
var llmImportPrefixes = []struct {
	prefix string
	reason string
}{
	{"github.com/openai/", "OpenAI SDK"},
	{"github.com/sashabaranov/go-openai", "OpenAI 社区 SDK"},
	{"github.com/anthropics/", "Anthropic SDK"},
	{"github.com/liushuangls/go-anthropic", "Anthropic 社区 SDK"},
	{"github.com/google/generative-ai-go", "Gemini SDK"},
	{"cloud.google.com/go/vertexai", "Vertex AI SDK"},
	{"cloud.google.com/go/aiplatform", "Google AI Platform SDK"},
	{"github.com/aws/aws-sdk-go", "AWS SDK（含 Bedrock，前缀同时覆盖 v2）"},
	{"github.com/cohere-ai/", "Cohere SDK"},
	{"github.com/mistralai/", "Mistral SDK"},
	{"github.com/ollama/", "Ollama 客户端"},
	{"github.com/tmc/langchaingo", "LangChain Go"},
}

// TestI4InternalTreeHasNoLLMSDKImports 覆盖 (b)：遍历 internal/ 全部 .go
// 文件（含测试），用 go/parser 只解析 import 块并断言无 LLM SDK 前缀命中。
// 用 AST 而非正则：字符串字面量里的前缀（比如本文件的清单本身）不会误报。
func TestI4InternalTreeHasNoLLMSDKImports(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位当前测试文件路径")
	}
	// 本文件位于 internal/cognition/，上一级即 internal/。
	internalRoot := filepath.Dir(filepath.Dir(thisFile))
	if filepath.Base(internalRoot) != "internal" {
		t.Fatalf("推导的扫描根目录不是 internal/: %s", internalRoot)
	}

	fset := token.NewFileSet()
	scanned := 0
	err := filepath.WalkDir(internalRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if perr != nil {
			t.Errorf("解析 %s 失败: %v", path, perr)
			return nil
		}
		scanned++
		for _, imp := range f.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			for _, forbidden := range llmImportPrefixes {
				if strings.HasPrefix(importPath, forbidden.prefix) {
					t.Errorf("%s import 了 %q（%s），违反 I-4/I-6：底座不得有 LLM 调用路径",
						path, importPath, forbidden.reason)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 internal/ 失败: %v", err)
	}
	if scanned == 0 {
		t.Fatal("未扫描到任何 .go 文件，扫描逻辑异常")
	}
}
