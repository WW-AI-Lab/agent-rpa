// governance_isolation_test.go 守护 orchestration-governance 的 I-4 静态半边
// （change 任务 8.1，design D10）：治理面四包——
//   - internal/runmodel（Run 数据面）
//   - internal/policy（准入门）
//   - internal/observability（守门员/审计）
//   - internal/orchestrator（编排路径；含 Run Manager/Scheduler/Work Queue）
//   - internal/vault（机密治理，I-5 所有者顺带覆盖）
//
// 一律不得 import github.com/WW-AI-Lab/Agent-RPA/internal/cognition（含子包）与任何 LLM SDK：
// 回放/批量编排路径零 Cognition 调用是 I-4 的编译期保证；认知升级/审批
// 若未来需要 Agent 参与，只能经装配层注入的回调抵达 cognition.Router，
// 治理包自身不得出现该依赖边。运行时半边（token_cost==0 断言与守门告警）
// 由 internal/observability 的 gate 测试与 8.2 用例覆盖，双保险同守 I-4。
package invariants

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// governanceScanRoots 是治理面扫描根（相对 module root）。
var governanceScanRoots = []string{
	filepath.Join("internal", "runmodel"),
	filepath.Join("internal", "policy"),
	filepath.Join("internal", "observability"),
	filepath.Join("internal", "orchestrator"),
	filepath.Join("internal", "vault"),
}

const governanceForbiddenCognition = "github.com/WW-AI-Lab/Agent-RPA/internal/cognition"

// TestI4GovernanceHasNoCognitionOrLLMImports 遍历治理面全部 .go 文件（含
// 测试），用 AST 只解析 import 块断言禁止边不存在。复用 interpreter_isolation
// 的 llmImportPrefixes 清单（同包共享），避免两份清单漂移。
func TestI4GovernanceHasNoCognitionOrLLMImports(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()

	for _, rel := range governanceScanRoots {
		scanRoot := filepath.Join(root, rel)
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
				if importPath == governanceForbiddenCognition ||
					strings.HasPrefix(importPath, governanceForbiddenCognition+"/") {
					t.Errorf("%s import 了 %q，违反 I-4（design D10）：治理面回放/编排路径零 Cognition 依赖",
						path, importPath)
				}
				for _, forbidden := range llmImportPrefixes {
					if strings.HasPrefix(importPath, forbidden.prefix) {
						t.Errorf("%s import 了 %q（%s），违反 I-4：治理面不得有 LLM 调用路径",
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
			t.Fatalf("%s 未扫描到任何 .go 文件，扫描逻辑异常", rel)
		}
	}
}
