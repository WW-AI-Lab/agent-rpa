package skillpkg

// Wave 2 冒烟测试：只验证四条主干路径可用。
// 完整 golden 用例库与逐 spec 场景覆盖属 Wave 3（任务 2.6/2.7）。

import (
	"encoding/json"
	"testing"
)

// (1) 蓝图示例包经 Validate 返回 0 issues。
func TestValidateBlueprintExampleClean(t *testing.T) {
	doc := readTestdata(t, "blueprint-example.json")
	pkg, report := Validate(doc)
	if !report.Valid() {
		t.Fatalf("blueprint example should be valid, got %d issues:\n%s", len(report.Issues), report.Error())
	}
	if pkg == nil {
		t.Fatal("expected parsed package, got nil")
	}
	// Normalize 生效：缺省 on_fail 解释为 heal。
	for id, n := range pkg.ActionGraph.Nodes {
		for i, a := range n.Assertions {
			if a.OnFail != OnFailHeal {
				t.Errorf("node %s assertion %d: on_fail = %q, want %q", id, i, a.OnFail, OnFailHeal)
			}
		}
	}
}

// mutateExample 在蓝图示例包基础上做原地修改，返回重编码后的文档。
func mutateExample(t *testing.T, mutate func(root map[string]any)) []byte {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(readTestdata(t, "blueprint-example.json"), &root); err != nil {
		t.Fatalf("unmarshal example: %v", err)
	}
	mutate(root)
	out, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("marshal mutated example: %v", err)
	}
	return out
}

func nodeMap(t *testing.T, root map[string]any, id string) map[string]any {
	t.Helper()
	n, ok := root["action_graph"].(map[string]any)["nodes"].(map[string]any)[id].(map[string]any)
	if !ok {
		t.Fatalf("node %s not found in example", id)
	}
	return n
}

func requireCategory(t *testing.T, report *Report, cat Category) {
	t.Helper()
	if report.Valid() {
		t.Fatalf("expected rejection with category %s, got valid report", cat)
	}
	if len(report.ByCategory(cat)) == 0 {
		t.Fatalf("expected at least one %s issue, got:\n%s", cat, report.Error())
	}
}

// (2) 内联 mouse_path 被拒且类别 invariant-i2。
func TestValidateRejectsMousePath(t *testing.T) {
	doc := mutateExample(t, func(root map[string]any) {
		nodeMap(t, root, "n3")["mouse_path"] = []any{[]any{10, 20}, []any{30, 40}}
	})
	_, report := Validate(doc)
	requireCategory(t, report, CategoryInvariantI2)
}

// (3) 内联明文 Bearer token 被拒且类别 invariant-i5。
func TestValidateRejectsBearerToken(t *testing.T) {
	doc := mutateExample(t, func(root map[string]any) {
		nodeMap(t, root, "n1")["intent"] = "打开首页并附带 Bearer dGhpc2lzYXNlY3JldHRva2VuMTIz"
	})
	_, report := Validate(doc)
	requireCategory(t, report, CategoryInvariantI5)
}

// (4) 悬空 next 引用被拒且类别 semantic。
func TestValidateRejectsDanglingNext(t *testing.T) {
	doc := mutateExample(t, func(root map[string]any) {
		nodeMap(t, root, "n3")["next"] = "n99"
	})
	_, report := Validate(doc)
	requireCategory(t, report, CategorySemantic)
}
