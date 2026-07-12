// batch_isolation_test.go 守护 batch-parameter-template 的 I-4/I-1 静态半边
// （change 任务 8.1，design「Boundaries and Ownership」无调用边清单）：
// internal/batch/** 一律不得 import——
//   - Agent-RPA/internal/cognition（含子包）与任何 LLM SDK：模板生成、导入
//     校验、批量调度、汇聚导出零认知调用是 I-4/I-6 的编译期保证；
//   - Agent-RPA/internal/interpreter：回放经编排链路（队列消费→Run Manager），
//     批量本体不直连解释器；
//   - Agent-RPA/internal/orchestrator：对队列/Run 的调用点仅经 internal/batch/
//     ports.go 冻结的注入接口（消费者定义接口，真实实现由 daemon 装配层适配
//     注入），编译期不出现依赖边；
//   - Agent-RPA/internal/vault：本包零解引用调用边，机密只以 %vault:...%
//     占位或 _identity 别名透传（I-5）；
//   - Agent-RPA/drivers 与任何浏览器驱动库（I-1）。
// 运行时半边（零认知调用计数、token 账目断言）由 internal/batch 的 I-4
// 守护测试与 8.2 用例覆盖。
package invariants

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// batchForbiddenImports 是 internal/batch 的禁止依赖边前缀清单。
var batchForbiddenImports = []struct {
	prefix string
	reason string
}{
	{"github.com/WW-AI-Lab/Agent-RPA/internal/cognition", "I-4/I-6：批量本体零 Cognition 调用"},
	{"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter", "回放经编排链路，批量不直连解释器"},
	{"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator", "队列/Run 调用仅经 ports.go 注入接口，编译期无依赖边"},
	{"github.com/WW-AI-Lab/Agent-RPA/internal/vault", "I-5：批量本体零机密解引用调用边"},
	{"github.com/WW-AI-Lab/Agent-RPA/internal/transport", "I-1：批量不触碰传输/会话细节"},
	{"github.com/WW-AI-Lab/Agent-RPA/drivers", "I-1：驱动隔离在子进程，上层零驱动依赖"},
	// 浏览器驱动库（I-1），与 dependency_denylist 的模块黑名单双保险。
	{"github.com/playwright-community/", "Playwright Go 绑定"},
	{"github.com/go-rod/", "Rod CDP 驱动"},
	{"github.com/chromedp/", "chromedp CDP 驱动"},
}

// TestBatchIsolationImports 遍历 internal/batch/** 全部 .go 文件（含测试），
// 用 AST 只解析 import 块断言禁止边不存在；同时复用 llmImportPrefixes 断言
// 零 LLM SDK 依赖（清单单源共享，避免漂移）。
func TestBatchIsolationImports(t *testing.T) {
	scanRoot := filepath.Join(moduleRoot(t), "internal", "batch")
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
			for _, forbidden := range batchForbiddenImports {
				if strings.HasPrefix(importPath, forbidden.prefix) {
					t.Errorf("%s import 了 %q，违反 batch 无调用边清单（%s）",
						path, importPath, forbidden.reason)
				}
			}
			for _, forbidden := range llmImportPrefixes {
				if strings.HasPrefix(importPath, forbidden.prefix) {
					t.Errorf("%s import 了 %q（%s），违反 I-4：批量本体不得有 LLM 调用路径",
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
		t.Fatal("internal/batch 未扫描到任何 .go 文件，扫描逻辑异常")
	}
}
