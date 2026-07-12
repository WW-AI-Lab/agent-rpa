// locator_isolation_test.go 守护 locator-repository 的 I-4/I-6 静态隔离
// （change 任务 6.1，design D7）：
//   - internal/interpreter/** 不 import internal/locator——回放正常路径按
//     技能包内静态 rank 执行，MUST NOT 依赖定位器仓库（仓库故障不伤害
//     0 Token 回放）；
//   - internal/locator/** 不 import internal/cognition——本包 0 Token，
//     只处理 cognition 的数据类型（自有镜像 StrategyCandidate），不发认知请求。
//
// 运行时半边（无仓库回放照常完成且 token_cost == 0）gate 在 M1
// replay-interpreter 实现落地之后（tasks 5.4/6.2），落地前由本静态校验守护。
package invariants

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// forbiddenImportEdges 声明"扫描根 → 禁止的 import 前缀"边集。
// 用 AST ImportsOnly 解析而非正则：字符串字面量里的路径不会误报。
var forbiddenImportEdges = []struct {
	scanDir   string // 相对仓库根
	forbidden string // 禁止出现的 import 路径前缀
	invariant string
}{
	{
		scanDir:   filepath.Join("internal", "interpreter"),
		forbidden: "github.com/WW-AI-Lab/Agent-RPA/internal/locator",
		invariant: "I-4/I-6：回放解释器不得依赖定位器仓库",
	},
	{
		scanDir:   filepath.Join("internal", "locator"),
		forbidden: "github.com/WW-AI-Lab/Agent-RPA/internal/cognition",
		invariant: "I-4/I-6：定位器仓库 0 Token，不得触达认知端口",
	},
}

// TestLocatorRepositoryStaticIsolation 遍历两个方向的源码树（含测试文件），
// 断言禁止的 import 边不存在。
func TestLocatorRepositoryStaticIsolation(t *testing.T) {
	root := moduleRoot(t)
	for _, edge := range forbiddenImportEdges {
		scanRoot := filepath.Join(root, edge.scanDir)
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
				if importPath == edge.forbidden || strings.HasPrefix(importPath, edge.forbidden+"/") {
					t.Errorf("%s import 了 %q，违反 %s", path, importPath, edge.invariant)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("遍历 %s 失败: %v", scanRoot, err)
		}
		if scanned == 0 {
			t.Fatalf("%s 未扫描到任何 .go 文件，扫描逻辑异常", scanRoot)
		}
	}
}
