// servicemode_isolation_test.go 守护 service-mode-multinode 的 I-1/I-4/I-6
// 静态边界（tasks 1.1/7.7，design「Boundaries and Ownership」无调用边清单）：
//   - internal/service/** 不 import 任何 Agent 适配器/认知包（internal/cognition
//     及其子包、internal/agenttools、internal/mcpserver）——服务化承载/存储/
//     调度演进不得把认知依赖引入回放路径（I-4/I-6）；
//   - internal/service/** 不 import 任何具体驱动包（drivers/**）与 LLM SDK——
//     对执行节点只经 BrowserNode 契约的承载抽象交互（I-1）；
//     LLM SDK 的 go.mod 层兜底由 dependency_denylist_test.go 承担，此处
//     再加包级 import 断言，双层守护。
package invariants

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// serviceForbiddenImports 是 internal/service 的禁止依赖清单（前缀匹配）。
// testExempt 的条目只约束非测试文件：drivers/fake 是契约测试基建（in-memory
// 契约 fake，drivers/fake/contract_test.go 同款用法），测试经它把 mTLS 承载
// 挂上真实 gRPC server 恰是 I-1 跨承载契约验证的手段，不属于"依赖具体驱动"。
var serviceForbiddenImports = []struct {
	prefix     string
	reason     string
	testExempt bool
}{
	{prefix: "github.com/WW-AI-Lab/Agent-RPA/internal/cognition", reason: "认知端口/Agent 适配器（I-4/I-6：服务化不引入认知依赖）"},
	{prefix: "github.com/WW-AI-Lab/Agent-RPA/internal/agenttools", reason: "Agent 工具语义层（I-4/I-6）"},
	{prefix: "github.com/WW-AI-Lab/Agent-RPA/internal/mcpserver", reason: "inbound MCP 适配器（I-6：service 不反向依赖 inbound 面）"},
	{prefix: "github.com/WW-AI-Lab/Agent-RPA/drivers/", reason: "具体驱动包（I-1：只经 BrowserNode 契约承载抽象）", testExempt: true},
	{prefix: "github.com/openai/", reason: "OpenAI SDK（I-4）"},
	{prefix: "github.com/anthropics/", reason: "Anthropic SDK（I-4）"},
	{prefix: "github.com/sashabaranov/go-openai", reason: "OpenAI 社区 SDK（I-4）"},
}

// TestServicePackageImportIsolation 静态扫描 internal/service 全部 Go 文件
// （含测试，测试同样不得依赖认知面；驱动前缀只约束非测试文件，见清单注释），
// 断言禁止清单零命中。
func TestServicePackageImportIsolation(t *testing.T) {
	scanRoot := filepath.Join(moduleRoot(t), "internal", "service")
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
		isTest := strings.HasSuffix(path, "_test.go")
		for _, imp := range f.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			for _, forbidden := range serviceForbiddenImports {
				if forbidden.testExempt && isTest {
					continue
				}
				if strings.HasPrefix(importPath, forbidden.prefix) {
					t.Errorf("%s import 了 %q：%s", path, importPath, forbidden.reason)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 %s 失败: %v", scanRoot, err)
	}
	if scanned == 0 {
		t.Fatal("internal/service 未扫描到任何 Go 文件，包结构异常")
	}
}
