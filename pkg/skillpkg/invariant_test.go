package skillpkg

// 任务 6.1 / 6.2：架构不变量守护测试。
// I-2：技能包不含时序/轨迹字段——golden i2-* 用例 + 内联嵌套变体全部被拒，
// 类别 invariant-i2；封闭 schema（未知字段即拒）作为主防线单独验证。
// I-5：机密只以 %vault:...% 占位出现——golden i5-* 用例被拒（invariant-i5），
// 合法 vault 引用通过，误报边界（高熵商品文本）不被误拒。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// listGoldenByPrefix 枚举 testdata/invalid 下指定前缀的用例（排除 .expect.json）。
func listGoldenByPrefix(t *testing.T, prefix string) []string {
	t.Helper()
	var out []string
	for _, f := range listGoldenCases(t, "invalid") {
		if strings.HasPrefix(filepath.Base(f), prefix) {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no golden cases with prefix %q under testdata/invalid", prefix)
	}
	return out
}

func requireRejectedWithCategory(t *testing.T, doc []byte, cat Category) *Report {
	t.Helper()
	_, report := Validate(doc)
	if report.Valid() {
		t.Fatalf("package must be rejected with a %s issue, got valid report", cat)
	}
	if len(report.ByCategory(cat)) == 0 {
		t.Fatalf("want at least one %s issue, got:\n%s", cat, report.Error())
	}
	return report
}

// 任务 6.1：全部 golden i2-* 用例被拒且存在 invariant-i2 类别错误
// （spec 场景：含鼠标轨迹/逐步延时的包被拒绝、错误类别标注不变量）。
func TestInvariantI2GoldenCasesRejected(t *testing.T) {
	for _, file := range listGoldenByPrefix(t, "i2-") {
		t.Run(filepath.Base(file), func(t *testing.T) {
			doc, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			requireRejectedWithCategory(t, doc, CategoryInvariantI2)
		})
	}
}

// 任务 6.1：时序字段藏进嵌套结构的内联变体同样被拒。
// 黑名单扫描以原始 JSON 为准、覆盖任意层级，封闭 schema 拦不住的开放结构
// （page_fingerprint、inputs default）也必须命中 invariant-i2。
func TestInvariantI2NestedStructureVariantsRejected(t *testing.T) {
	base := filepath.Join("valid", "full-featured.json")

	t.Run("page_fingerprint藏mouse_path", func(t *testing.T) {
		// 值是字符串，结构上合法（page_fingerprint 是开放 string map）——
		// 只有黑名单扫描能拒，纯 invariant-i2 命中。
		doc := mutateGoldenDoc(t, base, func(root map[string]any) {
			fp := asMap(t, asMap(t, root["provenance"], "provenance")["page_fingerprint"], "page_fingerprint")
			fp["mouse_path"] = "cafe1234"
		})
		report := requireRejectedWithCategory(t, doc, CategoryInvariantI2)
		found := false
		for _, issue := range report.ByCategory(CategoryInvariantI2) {
			if strings.Contains(issue.Path, "page_fingerprint") && strings.Contains(issue.Path, "mouse_path") {
				found = true
			}
		}
		if !found {
			t.Errorf("want invariant-i2 issue at page_fingerprint/mouse_path, got:\n%s", report.Error())
		}
	})

	t.Run("extract-schema藏delay_ms", func(t *testing.T) {
		doc := mutateGoldenDoc(t, base, func(root map[string]any) {
			nodes := asMap(t, asMap(t, root["action_graph"], "action_graph")["nodes"], "nodes")
			price := asMap(t, asMap(t, asMap(t, nodes["n9"], "n9")["schema"], "n9.schema")["price"], "price")
			price["delay_ms"] = 120
		})
		requireRejectedWithCategory(t, doc, CategoryInvariantI2)
	})

	t.Run("inputs-default藏timing", func(t *testing.T) {
		// inputSpec.default 是任意值（开放），时序对象藏在 default 内多层嵌套。
		doc := mutateGoldenDoc(t, base, func(root map[string]any) {
			topN := asMap(t, asMap(t, asMap(t, root["io"], "io")["inputs"], "inputs")["topN"], "topN")
			topN["default"] = map[string]any{"profile": map[string]any{"timing": []any{10, 20, 30}}}
		})
		requireRejectedWithCategory(t, doc, CategoryInvariantI2)
	})

	t.Run("behavior_hint数值时序参数", func(t *testing.T) {
		doc := mutateGoldenDoc(t, base, func(root map[string]any) {
			nodes := asMap(t, asMap(t, root["action_graph"], "action_graph")["nodes"], "nodes")
			asMap(t, nodes["n4"], "n4")["behavior_hint"] = map[string]any{"tempo_ms": 250}
		})
		requireRejectedWithCategory(t, doc, CategoryInvariantI2)
	})
}

// 任务 6.1：封闭 schema 主防线——节点层任意未知字段（黑名单外的 foo_bar 也一样）
// 被拒且类别 structural（设计 D2：additionalProperties:false 是 I-2 第一道防线）。
func TestInvariantI2ClosedSchemaPrimaryDefense(t *testing.T) {
	doc := mutateExample(t, func(root map[string]any) {
		nodeMap(t, root, "n3")["foo_bar"] = "anything"
	})
	_, report := Validate(doc)
	if report.Valid() {
		t.Fatal("node with unknown field foo_bar passed validation")
	}
	found := false
	for _, issue := range report.ByCategory(CategoryStructural) {
		if strings.Contains(issue.Path, "n3") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("want structural issue at node n3 (closed schema), got:\n%s", report.Error())
	}
}

// 任务 6.2：全部 golden i5-* 用例被拒且存在 invariant-i5 类别错误
// （spec 场景：明文密码字段被拒绝、疑似 token 特征串被拒绝）。
func TestInvariantI5GoldenCasesRejected(t *testing.T) {
	for _, file := range listGoldenByPrefix(t, "i5-") {
		t.Run(filepath.Base(file), func(t *testing.T) {
			doc, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			requireRejectedWithCategory(t, doc, CategoryInvariantI5)
		})
	}
}

// 任务 6.2 / spec 场景：vault 占位符通过校验——full-featured 含已在 io.secrets
// 声明的 %vault:ecom-x.login.password% 引用（type 节点 args.text），必须 0 错误。
func TestInvariantI5DeclaredVaultRefPasses(t *testing.T) {
	doc := readTestdata(t, "valid/full-featured.json")
	pkg, report := Validate(doc)
	if !report.Valid() {
		t.Fatalf("declared %%vault:...%% reference must pass, got:\n%s", report.Error())
	}
	if pkg == nil {
		t.Fatal("Validate returned nil package")
	}
	// 用例前提自检：包内确实存在 vault 声明与引用。
	if len(pkg.IO.Secrets) == 0 {
		t.Fatal("full-featured.json should declare at least one secret (test asset drifted)")
	}
	n3 := pkg.ActionGraph.Nodes["n3"]
	if n3.Args == nil || n3.Args.Text == nil || !strings.Contains(*n3.Args.Text, "%vault:") {
		t.Fatalf("full-featured.json n3 should reference a %%vault:...%% placeholder (test asset drifted)")
	}
}

// 任务 6.2 / design Risks：I-5 误报边界——无凭据上下文的高熵商品文本
// （大写混合串、长跟踪参数 URL、SKU 编码）必须 0 错误。
// 若本测试失败即校验器误报 bug，应上报主 agent 修复实现而非改用例。
func TestInvariantI5FalsePositiveBoundary(t *testing.T) {
	doc := readTestdata(t, "valid/false-positive-boundary.json")
	_, report := Validate(doc)
	if !report.Valid() {
		t.Fatalf("high-entropy non-credential text must NOT be rejected (validator false positive):\n%s",
			report.Error())
	}
}
