// mcpserver_isolation_test.go 守护 mcp-agent-interface 的调用边与冻结面
// （tasks 7.1，design D1「Boundaries and Ownership」）：
//   - internal/mcpserver/** 零业务调用边：不 import orchestrator/interpreter/
//     registry/batch——工具调用只经 agenttools 语义单源转发；
//   - internal/mcpserver 对 internal/cognition 的依赖只允许出现在会话表
//     实现（session.go，实现 CallerSessionSource）；任何文件不得出现
//     Router.Dispatch 调用边；
//   - internal/agenttools/** 不 import MCP SDK 与任何浏览器驱动库（I-1）、
//     不 import LLM 厂商 SDK（I-4/I-6）；
//   - agenttools 中经 cognition.Router.Dispatch 的调用点仅存在于
//     explore_task 泵实现单元（exploretask.go）；
//   - 两包零 Vault 解引用调用边（I-5：解引用只发生在执行链路内部）；
//   - M0 冻结契约面（cognition.CallerSession/CallerSessionSource）形状
//     零漂移（语义冻结断言，diff 级守护由 git review 承担）。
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

const modulePrefix = "github.com/WW-AI-Lab/Agent-RPA"

// mcpserverForbiddenImports 是 mcpserver 包的禁止依赖边（零业务调用边）。
var mcpserverForbiddenImports = []struct {
	prefix string
	reason string
}{
	{modulePrefix + "/internal/orchestrator", "mcp-server 不得直连编排（只经 agenttools）"},
	{modulePrefix + "/internal/interpreter", "mcp-server 不得直连回放器"},
	{modulePrefix + "/internal/registry", "mcp-server 不得直连注册表"},
	{modulePrefix + "/internal/batch", "mcp-server 不得直连批量能力"},
	{modulePrefix + "/internal/selfheal", "mcp-server 不得直连自愈"},
	{modulePrefix + "/internal/vault", "mcp-server 零 Vault 解引用调用边（I-5）"},
	{modulePrefix + "/internal/transport", "mcp-server 不触浏览器传输（I-1）"},
}

// agenttoolsForbiddenImports 是 agenttools 包的禁止依赖边。
var agenttoolsForbiddenImports = []struct {
	prefix string
	reason string
}{
	{"github.com/modelcontextprotocol/", "agenttools 零协议依赖（MCP SDK 只在 mcpserver，design D1）"},
	{modulePrefix + "/internal/vault", "agenttools 零 Vault 解引用调用边（I-5）"},
	{modulePrefix + "/internal/transport", "agenttools 不触浏览器传输（I-1，经 explore 原语间接触达）"},
	// 浏览器驱动库（I-1）
	{"github.com/playwright-community/", "Playwright Go 绑定"},
	{"github.com/go-rod/", "Rod CDP 驱动"},
	{"github.com/chromedp/", "chromedp CDP 驱动"},
	// LLM 厂商 SDK（I-4/I-6）
	{"github.com/openai/", "OpenAI SDK"},
	{"github.com/anthropics/", "Anthropic SDK"},
	{"github.com/sashabaranov/go-openai", "OpenAI 社区 SDK"},
	{"github.com/ollama/", "Ollama 客户端"},
	{"github.com/tmc/langchaingo", "LangChain Go"},
}

// scanImports 遍历包目录全部 .go 文件（含测试）对每个 import 调用 visit。
func scanImports(t *testing.T, dir string, visit func(path, importPath string)) {
	t.Helper()
	fset := token.NewFileSet()
	scanned := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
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
			visit(path, strings.Trim(imp.Path.Value, `"`))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 %s 失败: %v", dir, err)
	}
	if scanned == 0 {
		t.Fatalf("%s 未扫描到任何 .go 文件，扫描逻辑异常", dir)
	}
}

// TestMCPServerHasNoBusinessImports：mcpserver 零业务调用边（spec
// 「mcp-server 不内嵌业务逻辑」scenario 的编译期半边）。
func TestMCPServerHasNoBusinessImports(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), "internal", "mcpserver")
	scanImports(t, dir, func(path, importPath string) {
		for _, f := range mcpserverForbiddenImports {
			if importPath == f.prefix || strings.HasPrefix(importPath, f.prefix+"/") {
				t.Errorf("%s import 了 %q（%s）", path, importPath, f.reason)
			}
		}
	})
}

// TestMCPServerCognitionImportConfinedToSessionTable：mcpserver 对
// internal/cognition 的依赖只允许在会话表实现与其测试（session*.go、
// server*.go 的类型引用限 CallerSession 语义）——本测试从严：只允许
// 文件名以 session 开头的实现文件与 _test.go import cognition。
func TestMCPServerCognitionImportConfinedToSessionTable(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), "internal", "mcpserver")
	cognitionPkg := modulePrefix + "/internal/cognition"
	scanImports(t, dir, func(path, importPath string) {
		if importPath != cognitionPkg && !strings.HasPrefix(importPath, cognitionPkg+"/") {
			return
		}
		base := filepath.Base(path)
		if strings.HasSuffix(base, "_test.go") || strings.HasPrefix(base, "session") {
			return
		}
		t.Errorf("%s import 了 %q：mcpserver 对 cognition 的依赖只允许在会话表实现（session*.go）",
			path, importPath)
	})
}

// TestAgenttoolsImportBoundary：agenttools 零协议依赖、零驱动库、零 LLM SDK、
// 零 Vault 解引用调用边。
func TestAgenttoolsImportBoundary(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), "internal", "agenttools")
	scanImports(t, dir, func(path, importPath string) {
		for _, f := range agenttoolsForbiddenImports {
			if importPath == strings.TrimSuffix(f.prefix, "/") || strings.HasPrefix(importPath, f.prefix) {
				t.Errorf("%s import 了 %q（%s）", path, importPath, f.reason)
			}
		}
	})
}

// TestRouterDispatchConfinedToExplorePump：工具面唯一认知调用点约束（spec
// 「工具面 Token 边界（I-4）」）——对 internal/agenttools 与 internal/mcpserver
// 全部非测试源文件做 AST 扫描，`.Dispatch(` 调用只允许出现在
// internal/agenttools/exploretask.go（泵实现单元）。
func TestRouterDispatchConfinedToExplorePump(t *testing.T) {
	root := moduleRoot(t)
	allowed := filepath.Join(root, "internal", "agenttools", "exploretask.go")
	fset := token.NewFileSet()

	for _, rel := range []string{
		filepath.Join("internal", "agenttools"),
		filepath.Join("internal", "mcpserver"),
	} {
		err := filepath.WalkDir(filepath.Join(root, rel), func(path string, d fs.DirEntry, err error) error {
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
			importsCognition := false
			for _, imp := range f.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				if p == modulePrefix+"/internal/cognition" {
					importsCognition = true
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Dispatch" {
					return true
				}
				// 认知调用点判定：文件 import 了 cognition，或调用链上出现
				// Router 标识（CognitionRouter 别名经 deps.Router 消费的形态）。
				// agenttools.Registry.Dispatch 是工具分发，不在此列。
				if !importsCognition && !selectorChainContains(sel.X, "Router") {
					return true
				}
				if path != allowed {
					t.Errorf("%s 存在认知 Dispatch 调用点：只允许在 explore_task 泵单元（%s）",
						path, allowed)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("遍历 %s 失败: %v", rel, err)
		}
	}
}

// selectorChainContains 检查选择器链（a.b.c）中是否出现指定标识。
func selectorChainContains(expr ast.Expr, name string) bool {
	for {
		switch e := expr.(type) {
		case *ast.SelectorExpr:
			if e.Sel.Name == name {
				return true
			}
			expr = e.X
		case *ast.Ident:
			return e.Name == name
		default:
			return false
		}
	}
}

// TestCallerSessionContractShapeFrozen：M0 冻结契约面形状零漂移的语义断言
// （internal/cognition/session.go 的 diff 级守护由 git review 承担，本测试
// 兜底字段/方法集合不被本 change 变形）。
func TestCallerSessionContractShapeFrozen(t *testing.T) {
	path := filepath.Join(moduleRoot(t), "internal", "cognition", "session.go")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}

	wantFields := map[string]bool{"CallerID": false, "AdapterName": false, "Present": false}
	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		switch ts.Name.Name {
		case "CallerSession":
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				t.Error("CallerSession 不再是 struct，冻结面被变形")
				return true
			}
			count := 0
			for _, field := range st.Fields.List {
				for _, name := range field.Names {
					count++
					if _, want := wantFields[name.Name]; want {
						wantFields[name.Name] = true
					} else {
						t.Errorf("CallerSession 出现冻结外字段 %s", name.Name)
					}
				}
			}
			if count != len(wantFields) {
				t.Errorf("CallerSession 字段数 = %d, want %d（冻结形状）", count, len(wantFields))
			}
		case "CallerSessionSource":
			iface, ok := ts.Type.(*ast.InterfaceType)
			if !ok || len(iface.Methods.List) != 1 {
				t.Error("CallerSessionSource 方法集被变形（冻结形状：仅 SessionForRun）")
				return true
			}
			if name := iface.Methods.List[0].Names[0].Name; name != "SessionForRun" {
				t.Errorf("CallerSessionSource 方法 = %s, want SessionForRun", name)
			}
		}
		return true
	})
	for name, seen := range wantFields {
		if !seen {
			t.Errorf("CallerSession 缺少冻结字段 %s", name)
		}
	}
}
