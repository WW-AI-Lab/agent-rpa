// agentadapters_isolation_test.go 守护 agent-driver-adapters 的依赖边界与
// 导出面约束（tasks 8.6，design「Boundaries and Ownership」）：
//   - internal/cognition/adapters/** 不得 import internal/interpreter /
//     internal/selfheal / internal/transport / 浏览器驱动库 / LLM 厂商 SDK
//     ——适配器只做认知翻译，不触浏览器、不绕过 Router 直连模型（I-1/I-4）；
//   - adapters 包导出面（导出函数签名/导出类型的导出字段）不得出现任何
//     第三方类型——MCP SDK 是协议实现细节，泄漏到导出面会让上层被
//     具体 SDK 锁死（design D2）；
//   - 裁剪逻辑只在 Router：adapters 包不得出现第二套按 caps 裁剪信封的
//     实现（对 trimEnvelopeForCaps 的调用只允许出现在 internal/cognition
//     根包，通过"adapters 不 import router 裁剪符号 + 不自写 Screenshot
//     置空"的源码扫描近似守护）。
package invariants

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// adaptersForbiddenImportPrefixes 是 adapters 包的禁止依赖边。
var adaptersForbiddenImportPrefixes = []struct {
	prefix string
	reason string
}{
	{"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter", "适配器不做回放（无调用边，design Boundaries）"},
	{"github.com/WW-AI-Lab/Agent-RPA/internal/selfheal", "适配器不做自愈编排（self-heal 是消费方）"},
	{"github.com/WW-AI-Lab/Agent-RPA/internal/transport", "适配器不触浏览器传输（I-1）"},
	// 浏览器驱动库（I-1）
	{"github.com/playwright-community/", "Playwright Go 绑定"},
	{"github.com/go-rod/", "Rod CDP 驱动"},
	{"github.com/chromedp/", "chromedp CDP 驱动"},
	// LLM 厂商 SDK（I-4/I-6：适配器只经 HTTP/MCP 协议出站，不引厂商 SDK）
	{"github.com/openai/", "OpenAI SDK"},
	{"github.com/sashabaranov/go-openai", "OpenAI 社区 SDK"},
	{"github.com/anthropics/", "Anthropic SDK"},
	{"github.com/liushuangls/go-anthropic", "Anthropic 社区 SDK"},
	{"github.com/ollama/", "Ollama 客户端"},
	{"github.com/tmc/langchaingo", "LangChain Go"},
}

func adaptersDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(moduleRoot(t), "internal", "cognition", "adapters")
}

// TestAdaptersImportBoundary 扫描 adapters 包全部 .go 文件（含测试）的
// import 语句，断言禁止边不存在。
func TestAdaptersImportBoundary(t *testing.T) {
	fset := token.NewFileSet()
	scanned := 0
	err := filepath.WalkDir(adaptersDir(t), func(path string, d fs.DirEntry, err error) error {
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
			for _, forbidden := range adaptersForbiddenImportPrefixes {
				if importPath == strings.TrimSuffix(forbidden.prefix, "/") ||
					strings.HasPrefix(importPath, forbidden.prefix) {
					t.Errorf("%s import 了 %q（%s），违反 agent-adapters 依赖边界",
						path, importPath, forbidden.reason)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历失败: %v", err)
	}
	if scanned == 0 {
		t.Fatal("未扫描到任何 .go 文件")
	}
}

// thirdPartyTypePrefixes 是"第三方类型出现在导出面"的判定：导出声明里出现
// 这些 selector 前缀的类型即违规（MCP SDK 及任何 vendor SDK 的包别名）。
// 标准库与本仓库类型不在此列。
var thirdPartyTypePrefixes = []string{"mcp.", "jsonrpc."}

// TestAdaptersExportedSurfaceHasNoThirdPartyTypes 用 AST 检查 adapters 包
// 非测试文件的导出声明：导出函数/方法的参数与返回值、导出类型的导出字段、
// 导出变量的类型，均不得引用第三方 SDK 类型。
func TestAdaptersExportedSurfaceHasNoThirdPartyTypes(t *testing.T) {
	fset := token.NewFileSet()
	scanned := 0
	err := filepath.WalkDir(adaptersDir(t), func(path string, d fs.DirEntry, err error) error {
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
		ast.Inspect(f, func(n ast.Node) bool {
			switch decl := n.(type) {
			case *ast.FuncDecl:
				if !decl.Name.IsExported() {
					return true
				}
				// 非导出接收者的方法不属于导出面（如 (a *adapter) 私有类型）。
				if decl.Recv != nil && !exportedRecv(decl.Recv) {
					return true
				}
				checkFieldList(t, fset, path, decl.Name.Name, decl.Type.Params)
				checkFieldList(t, fset, path, decl.Name.Name, decl.Type.Results)
			case *ast.TypeSpec:
				if !decl.Name.IsExported() {
					return true
				}
				if st, ok := decl.Type.(*ast.StructType); ok {
					for _, field := range st.Fields.List {
						if len(field.Names) > 0 && !field.Names[0].IsExported() {
							continue
						}
						checkTypeExpr(t, fset, path, decl.Name.Name, field.Type)
					}
				}
				if it, ok := decl.Type.(*ast.InterfaceType); ok {
					for _, m := range it.Methods.List {
						checkTypeExpr(t, fset, path, decl.Name.Name, m.Type)
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("遍历失败: %v", err)
	}
	if scanned == 0 {
		t.Fatal("未扫描到任何非测试 .go 文件")
	}
}

func exportedRecv(recv *ast.FieldList) bool {
	for _, f := range recv.List {
		name := typeExprString(f.Type)
		name = strings.TrimPrefix(name, "*")
		if ast.IsExported(name) {
			return true
		}
	}
	return false
}

func checkFieldList(t *testing.T, fset *token.FileSet, path, declName string, fl *ast.FieldList) {
	if fl == nil {
		return
	}
	for _, field := range fl.List {
		checkTypeExpr(t, fset, path, declName, field.Type)
	}
}

func checkTypeExpr(t *testing.T, fset *token.FileSet, path, declName string, expr ast.Expr) {
	repr := typeExprString(expr)
	for _, prefix := range thirdPartyTypePrefixes {
		if strings.Contains(repr, prefix) {
			pos := fset.Position(expr.Pos())
			t.Errorf("%s:%d 导出声明 %s 的签名含第三方类型 %q（SDK 类型不得出导出面，design D2）",
				path, pos.Line, declName, repr)
		}
	}
}

// typeExprString 粗粒度还原类型表达式文本，足够做 selector 前缀匹配。
func typeExprString(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return typeExprString(e.X) + "." + e.Sel.Name
	case *ast.StarExpr:
		return "*" + typeExprString(e.X)
	case *ast.ArrayType:
		return "[]" + typeExprString(e.Elt)
	case *ast.MapType:
		return "map[" + typeExprString(e.Key) + "]" + typeExprString(e.Value)
	case *ast.FuncType:
		var parts []string
		if e.Params != nil {
			for _, f := range e.Params.List {
				parts = append(parts, typeExprString(f.Type))
			}
		}
		if e.Results != nil {
			for _, f := range e.Results.List {
				parts = append(parts, typeExprString(f.Type))
			}
		}
		return "func(" + strings.Join(parts, ",") + ")"
	case *ast.ChanType:
		return "chan " + typeExprString(e.Value)
	case *ast.Ellipsis:
		return "..." + typeExprString(e.Elt)
	default:
		return ""
	}
}

// TestCognitionParentDoesNotImportAdapters 守护回滚路径（tasks 8.7，design
// Migration Plan）：父包 internal/cognition（不含子目录）不得 import
// adapters 子包——依赖方向必须单向（子包依赖父包冻结类型、装配经
// cmd/praxisd 注入），否则"移除子包 + 装配接线即回 M0"的代码级回滚不成立。
func TestCognitionParentDoesNotImportAdapters(t *testing.T) {
	parentDir := filepath.Join(moduleRoot(t), "internal", "cognition")
	const forbidden = "github.com/WW-AI-Lab/Agent-RPA/internal/cognition/adapters"
	fset := token.NewFileSet()
	entries, err := os.ReadDir(parentDir)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", parentDir, err)
	}
	scanned := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		path := filepath.Join(parentDir, entry.Name())
		f, perr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if perr != nil {
			t.Errorf("解析 %s 失败: %v", path, perr)
			continue
		}
		scanned++
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) == forbidden {
				t.Errorf("%s import 了 adapters 子包，破坏父包→子包单向依赖（回滚不可行，design D1）", path)
			}
		}
	}
	if scanned == 0 {
		t.Fatal("未扫描到父包任何 .go 文件")
	}
}

// TestAdaptersNoSecondTrimImplementation 近似守护"裁剪只在 Router"：
// adapters 包非测试文件不得出现对 ScreenshotArtifact 的置空赋值——
// vision=false 的截图裁剪由 Router trimEnvelopeForCaps 单点完成，
// 适配器内出现同款操作即第二套裁剪实现。
func TestAdaptersNoSecondTrimImplementation(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(adaptersDir(t), func(path string, d fs.DirEntry, err error) error {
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
		ast.Inspect(f, func(n ast.Node) bool {
			assign, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for _, lhs := range assign.Lhs {
				sel, ok := lhs.(*ast.SelectorExpr)
				if !ok {
					continue
				}
				if sel.Sel.Name == "ScreenshotArtifact" {
					pos := fset.Position(sel.Pos())
					t.Errorf("%s:%d 对 ScreenshotArtifact 赋值——按 caps 裁剪信封只允许发生在 Router（trimEnvelopeForCaps 单点）",
						path, pos.Line)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("遍历失败: %v", err)
	}
}
