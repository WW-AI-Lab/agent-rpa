// behavior_isolation_test.go 守护 behavior-synthesis 的 I-1/I-4 编译期隔离
// （change 任务 7.1）：`internal/behavior/**`（含子目录与测试文件）的 import 不得
// 出现——
//   - 任何具体浏览器驱动库（守 I-1：控制面合成器只经 BrowserNode 契约表达，
//     不依赖具体驱动库）与仓库内 `github.com/WW-AI-Lab/Agent-RPA/drivers/**` 驱动实现包；
//   - `github.com/WW-AI-Lab/Agent-RPA/internal/cognition`（含子包）与 LLM SDK（守 I-4：合成零 LLM/
//     零 Cognition，运行在 0 Token 回放路径内）。
//
// "只经 HumanClick/HumanType/HumanScroll 调用契约、BehaviorParams 只含采样约束"
// 的行为半边由 internal/behavior 的单测（fake BrowserNodeClient 记录调用序列与
// 参数）覆盖；本文件是静态 import 半边，两者共同守 I-1（design「可测试性」）。
package invariants

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// behaviorForbiddenExactOrPrefix 是控制面行为合成器的禁止依赖边。
var behaviorForbiddenExactOrPrefix = []struct {
	prefix string
	reason string
}{
	{"github.com/WW-AI-Lab/Agent-RPA/internal/cognition", "Cognition Port（I-4：合成零 Cognition/零 LLM）"},
	{"github.com/WW-AI-Lab/Agent-RPA/drivers/", "仓库内具体驱动实现包（I-1：只经 BrowserNode 契约）"},
}

// TestBehaviorSynthesisIsolation 遍历 internal/behavior/** 全部 .go 文件（含测试），
// 用 go/parser 只解析 import 块并断言禁止边不存在。
func TestBehaviorSynthesisIsolation(t *testing.T) {
	scanRoot := filepath.Join(moduleRoot(t), "internal", "behavior")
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

			// 仓库内禁止边（cognition / drivers 实现包）。
			for _, forbidden := range behaviorForbiddenExactOrPrefix {
				if importPath == strings.TrimSuffix(forbidden.prefix, "/") ||
					strings.HasPrefix(importPath, forbidden.prefix) ||
					importPath == forbidden.prefix {
					t.Errorf("%s import 了 %q（%s），违反架构不变量",
						path, importPath, forbidden.reason)
				}
			}
			if importPath == "github.com/WW-AI-Lab/Agent-RPA/internal/cognition" ||
				strings.HasPrefix(importPath, "github.com/WW-AI-Lab/Agent-RPA/internal/cognition/") {
				t.Errorf("%s import 了 %q，违反 I-4：合成器不得有任何 Cognition Port 依赖", path, importPath)
			}

			// LLM SDK（复用 interpreter_isolation_test.go 的清单，守 I-4）。
			for _, forbidden := range llmImportPrefixes {
				if strings.HasPrefix(importPath, forbidden.prefix) {
					t.Errorf("%s import 了 %q（%s），违反 I-4：合成路径不得有 LLM 调用路径",
						path, importPath, forbidden.reason)
				}
			}

			// 第三方浏览器驱动库（复用 dependency_denylist_test.go 的黑名单，守 I-1）。
			for _, forbidden := range forbiddenPrefixes {
				if strings.HasPrefix(importPath, forbidden.prefix) {
					t.Errorf("%s import 了 %q（%s），违反 I-1：控制面合成器不得依赖具体驱动库",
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
