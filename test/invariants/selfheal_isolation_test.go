// selfheal_isolation_test.go 守护 self-heal-tiered 的 I-4/I-6 静态隔离
// （change 任务 7.1，design「Boundaries and Ownership」无调用边清单）：
//   - internal/interpreter/** 不 import internal/selfheal——hook 接口经
//     daemon 装配层反向注入，M1 冻结的编译期隔离不被本 change 破坏
//     （cognition 边已由 interpreter_isolation_test.go 守护）；
//   - internal/selfheal/** 不 import 任何 LLM SDK——对 Agent 的调用点仅
//     cognition.Router.Dispatch，绕过 Router 直连厂商 SDK 违反 I-4/I-6；
//   - internal/selfheal 非测试文件不引用 cognition 的路由/适配器构造符号
//     （NewRouter/NewHumanEscalationAdapter/NewMCPServerStub）——Router 只
//     注入不自建，适配器零感知（design D9）；
//   - internal/selfheal/l1*.go 不 import internal/cognition——L1 是纯本地
//     0 Token 路径，与认知端口零接触（spec「L1 本地重定位」）。
package invariants

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func TestI4InterpreterHasNoSelfhealImport(t *testing.T) {
	scanRoot := filepath.Join(moduleRoot(t), "internal", "interpreter")
	const forbidden = "github.com/WW-AI-Lab/Agent-RPA/internal/selfheal"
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
			if importPath == forbidden || strings.HasPrefix(importPath, forbidden+"/") {
				t.Errorf("%s import 了 %q，违反 I-4：自愈经 hook 接口反向注入，解释器不得依赖 selfheal", path, importPath)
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

func TestI4SelfhealHasNoLLMSDKImports(t *testing.T) {
	scanRoot := filepath.Join(moduleRoot(t), "internal", "selfheal")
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
			for _, forbidden := range llmImportPrefixes {
				if strings.HasPrefix(importPath, forbidden.prefix) {
					t.Errorf("%s import 了 %q（%s），违反 I-4/I-6：自愈对 Agent 的调用点仅 cognition.Router.Dispatch",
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

// selfhealForbiddenCognitionSymbols 是生产代码禁止触碰的 cognition 构造
// 符号：路由器与适配器由装配层持有，自愈只消费注入的 Router 接口。
var selfhealForbiddenCognitionSymbols = map[string]bool{
	"NewRouter":                 true,
	"NewHumanEscalationAdapter": true,
	"NewMCPServerStub":          true,
}

func TestSelfhealProductionCodeBuildsNoRouterOrAdapter(t *testing.T) {
	scanRoot := filepath.Join(moduleRoot(t), "internal", "selfheal")
	fset := token.NewFileSet()
	scanned := 0
	err := filepath.WalkDir(scanRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			t.Errorf("解析 %s 失败: %v", path, perr)
			return nil
		}
		scanned++
		// 生产文件不得 import contracttest（stub 适配器只属测试装配）。
		for _, imp := range f.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(importPath, "github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest") {
				t.Errorf("%s import 了 %q：stub 适配器只允许出现在 _test.go", path, importPath)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "cognition" {
				return true
			}
			if selfhealForbiddenCognitionSymbols[sel.Sel.Name] {
				t.Errorf("%s 引用了 cognition.%s，违反 design D9：Router/适配器由装配层构造，自愈只消费注入接口",
					path, sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 %s 失败: %v", scanRoot, err)
	}
	if scanned == 0 {
		t.Fatal("未扫描到任何 .go 文件，扫描逻辑异常")
	}
}

func TestL1FilesHaveNoCognitionImport(t *testing.T) {
	root := filepath.Join(moduleRoot(t), "internal", "selfheal")
	matches, err := filepath.Glob(filepath.Join(root, "l1*.go"))
	if err != nil {
		t.Fatalf("匹配 l1*.go 失败: %v", err)
	}
	if len(matches) == 0 {
		t.Fatal("未找到任何 l1*.go 文件，扫描逻辑异常")
	}
	fset := token.NewFileSet()
	const forbidden = "github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	for _, path := range matches {
		f, perr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if perr != nil {
			t.Errorf("解析 %s 失败: %v", path, perr)
			continue
		}
		for _, imp := range f.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			if importPath == forbidden || strings.HasPrefix(importPath, forbidden+"/") {
				t.Errorf("%s import 了 %q，违反 spec「L1 本地重定位」：L1 全程零 Cognition Port 调用", path, importPath)
			}
		}
	}
}
