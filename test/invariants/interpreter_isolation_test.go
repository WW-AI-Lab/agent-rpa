// interpreter_isolation_test.go 守护 replay-interpreter-zero-token 的 I-4
// 编译期隔离（change 任务 6.1，design D5）：`internal/interpreter/**`（含
// 子目录与测试文件）的 import 不得出现——
//   - `github.com/WW-AI-Lab/Agent-RPA/internal/cognition`（含其子包）——回放器构造期不接受任何
//     Cognition 依赖，回放路径与 CognitionPort 无调用边；
//   - LLM SDK——即便绕过 cognition 包直连厂商 SDK 也违反 I-4。
//
// 运行时半边（token_cost == 0 断言）gate 在 tasks 4.1/6.2；本静态校验与
// 运行时计量构成 design D5 的双保险。
package invariants

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// interpreterForbiddenCognitionPrefix 是回放器的禁止依赖边（design D5）。
// 子包经 "前缀 + /" 匹配一并覆盖。
const interpreterForbiddenCognitionPrefix = "github.com/WW-AI-Lab/Agent-RPA/internal/cognition"

// llmImportPrefixes 拷贝自 internal/cognition/invariant_i4_test.go 的同名清单
// （亦即本包 dependency_denylist_test.go 的 forbiddenPrefixes LLM 子集）。
// 刻意冗余：dependency_denylist 守 go.mod 依赖清单，cognition 侧守 internal/
// 全树 import，这边守 internal/interpreter/** 的 import 语句——vendor 目录
// 或 go.mod replace 可绕过依赖清单断言，却绕不过 import 扫描，多重保险
// 共同守 I-4（回放/批量期底座零 LLM 调用）。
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

// TestI4InterpreterHasNoCognitionImports 遍历 internal/interpreter/** 全部
// .go 文件（含测试），用 go/parser 只解析 import 块并断言禁止边不存在。
// 用 AST 而非正则：字符串字面量里的路径（比如本文件的清单本身）不会误报。
func TestI4InterpreterHasNoCognitionImports(t *testing.T) {
	scanRoot := filepath.Join(moduleRoot(t), "internal", "interpreter")
	fset := token.NewFileSet()
	scanned := 0
	err := filepath.WalkDir(scanRoot, func(path string, d fs.DirEntry, err error) error {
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
			if importPath == interpreterForbiddenCognitionPrefix ||
				strings.HasPrefix(importPath, interpreterForbiddenCognitionPrefix+"/") {
				t.Errorf("%s import 了 %q，违反 I-4（design D5）：回放解释器不得有任何 Cognition Port 依赖",
					path, importPath)
			}
			for _, forbidden := range llmImportPrefixes {
				if strings.HasPrefix(importPath, forbidden.prefix) {
					t.Errorf("%s import 了 %q（%s），违反 I-4：回放路径不得有 LLM 调用路径",
						path, importPath, forbidden.reason)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 %s 失败: %v", scanRoot, err)
	}
	if scanned == 0 {
		t.Fatal("未扫描到任何 .go 文件，扫描逻辑异常")
	}
}
