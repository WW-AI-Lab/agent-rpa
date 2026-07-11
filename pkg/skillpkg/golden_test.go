package skillpkg

// 任务 2.7：校验器单测——golden 用例全覆盖。
// 表驱动消费 testdata/valid + testdata/invalid（约定见 testdata/README.md），
// 并以内联变体补齐 testdata 未覆盖的 spec 场景
// （loop 缺 body_entry、branch 无 else、缺失 explored_by、多错误聚合）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// goldenExpect 对应 invalid 用例的同名 .expect.json（testdata/README.md）。
type goldenExpect struct {
	Want []goldenWant `json:"want"`
}

type goldenWant struct {
	Category     string `json:"category"`
	PathContains string `json:"path_contains"`
	Rule         string `json:"rule"`
}

// matchesWant 按 README 消费语义：category 相等、Path 含 path_contains 子串、
// rule 相等（如声明）。want 是最小断言集，报告允许额外 Issue。
func matchesWant(issue Issue, w goldenWant) bool {
	if issue.Category != Category(w.Category) {
		return false
	}
	if w.PathContains != "" && !strings.Contains(issue.Path, w.PathContains) {
		return false
	}
	if w.Rule != "" && issue.Rule != w.Rule {
		return false
	}
	return true
}

// listGoldenCases 枚举一个 testdata 子目录下的全部用例（排除 .expect.json）。
func listGoldenCases(t *testing.T, dir string) []string {
	t.Helper()
	pattern := filepath.Join("testdata", dir, "*.json")
	files, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatalf("glob %s: %v", pattern, err)
	}
	var out []string
	for _, f := range files {
		if !strings.HasSuffix(f, ".expect.json") {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no golden cases found under %s", pattern)
	}
	return out
}

// mutateGoldenDoc 读取任一 testdata 文档并原地修改后重编码（内联变体构造）。
func mutateGoldenDoc(t *testing.T, relPath string, mutate func(root map[string]any)) []byte {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(readTestdata(t, relPath), &root); err != nil {
		t.Fatalf("unmarshal %s: %v", relPath, err)
	}
	mutate(root)
	out, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("marshal mutated %s: %v", relPath, err)
	}
	return out
}

// asMap 带检查地取出嵌套对象，路径断裂即测试失败（用例结构由 testdata 保证）。
func asMap(t *testing.T, v any, what string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s: want JSON object, got %T", what, v)
	}
	return m
}

// spec 场景：完整分层通过结构校验 / 合法 manifest / 合法 io / 合法动作图 /
// 合法 loop / 双定位器交互节点 / 合法变量绑定 / 步间数据流 / 合法 provenance /
// 语义化 behavior_hint 通过——全部 valid 用例 + 蓝图示例必须 0 issue。
func TestGoldenValidPackagesPass(t *testing.T) {
	cases := listGoldenCases(t, "valid")
	cases = append(cases, filepath.Join("testdata", "blueprint-example.json"))

	for _, file := range cases {
		t.Run(filepath.Base(file), func(t *testing.T) {
			doc, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			pkg, report := Validate(doc)
			if !report.Valid() {
				t.Fatalf("valid package rejected:\n%s", report.Error())
			}
			if pkg == nil {
				t.Fatal("Validate returned nil package for valid document")
			}
		})
	}
}

// spec 场景：缺省 on_fail 解释为 heal——在每个 valid 用例中找出原文未声明
// on_fail 的断言，验证 Validate（内部 Normalize）后规范化为 heal；
// 并直接验证 EffectiveOnFail 的缺省与显式语义。
func TestGoldenDefaultOnFailNormalizedToHeal(t *testing.T) {
	cases := listGoldenCases(t, "valid")
	cases = append(cases, filepath.Join("testdata", "blueprint-example.json"))

	totalFound := 0
	for _, file := range cases {
		doc, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		var root map[string]any
		if err := json.Unmarshal(doc, &root); err != nil {
			t.Fatalf("unmarshal %s: %v", file, err)
		}
		nodes := asMap(t, asMap(t, root["action_graph"], "action_graph")["nodes"], "nodes")

		// 原文中未声明 on_fail 的断言位置：nodeID → 断言下标列表。
		missing := map[string][]int{}
		for id, nv := range nodes {
			n := asMap(t, nv, "node "+id)
			asserts, ok := n["assertions"].([]any)
			if !ok {
				continue
			}
			for i, av := range asserts {
				a := asMap(t, av, "assertion")
				if _, declared := a["on_fail"]; !declared {
					missing[id] = append(missing[id], i)
				}
			}
		}

		pkg, report := Validate(doc)
		if !report.Valid() || pkg == nil {
			t.Fatalf("%s: valid package rejected:\n%s", file, report.Error())
		}
		for id, idxs := range missing {
			for _, i := range idxs {
				totalFound++
				got := pkg.ActionGraph.Nodes[id].Assertions[i].OnFail
				if got != OnFailHeal {
					t.Errorf("%s: node %s assertion %d: normalized on_fail = %q, want %q",
						file, id, i, got, OnFailHeal)
				}
			}
		}
	}
	if totalFound == 0 {
		t.Fatal("no assertion without declared on_fail found in valid cases; scenario not exercised")
	}

	if got := (Assertion{Kind: AssertElementAppears, Expr: "role=list"}).EffectiveOnFail(); got != OnFailHeal {
		t.Errorf("EffectiveOnFail default = %q, want %q", got, OnFailHeal)
	}
	if got := (Assertion{OnFail: OnFailSkip}).EffectiveOnFail(); got != OnFailSkip {
		t.Errorf("EffectiveOnFail explicit skip = %q, want %q", got, OnFailSkip)
	}
}

// invalid 用例全覆盖：每条 want 至少有一条匹配 Issue（README 最小断言集语义）。
// 覆盖 spec 场景：缺失分层 / 未知顶层字段 / 非法 status / 非法 semver /
// secrets 格式 / 必填输入携带 default / 未知节点类型 / 悬空引用 / 不可达节点 /
// 单一定位器 / rank 越界 / 缺断言 / 非法 on_fail / 未声明输入 / 未声明 vault /
// I-2 与 I-5 各违规形态。
func TestGoldenInvalidPackagesMatchExpectations(t *testing.T) {
	for _, file := range listGoldenCases(t, "invalid") {
		t.Run(filepath.Base(file), func(t *testing.T) {
			doc, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			expectDoc, err := os.ReadFile(strings.TrimSuffix(file, ".json") + ".expect.json")
			if err != nil {
				t.Fatalf("read expect file: %v", err)
			}
			var expect goldenExpect
			if err := json.Unmarshal(expectDoc, &expect); err != nil {
				t.Fatalf("unmarshal expect file: %v", err)
			}
			if len(expect.Want) == 0 {
				t.Fatal("expect file declares no want entries")
			}

			_, report := Validate(doc)
			if report.Valid() {
				t.Fatal("invalid package passed validation")
			}

			for _, w := range expect.Want {
				found := false
				for _, issue := range report.Issues {
					if matchesWant(issue, w) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("no issue matches want {category=%s path_contains=%q rule=%q}; got:\n%s",
						w.Category, w.PathContains, w.Rule, report.Error())
				}
			}
		})
	}
}

// spec 场景：多错误一次性聚合报告——同一个包同时缺 io 分层 + 悬空 next 引用，
// 单次 Validate 返回 ≥2 条错误且同时含 structural 与 semantic 类别。
func TestGoldenAggregatedMultiErrorReport(t *testing.T) {
	doc := mutateExample(t, func(root map[string]any) {
		delete(root, "io")
		nodeMap(t, root, "n3")["next"] = "n99"
	})
	_, report := Validate(doc)
	if len(report.Issues) < 2 {
		t.Fatalf("want >= 2 aggregated issues, got %d:\n%s", len(report.Issues), report.Error())
	}
	if len(report.ByCategory(CategoryStructural)) == 0 {
		t.Errorf("want at least one structural issue (missing io layer), got:\n%s", report.Error())
	}
	if len(report.ByCategory(CategorySemantic)) == 0 {
		t.Errorf("want at least one semantic issue (dangling next ref), got:\n%s", report.Error())
	}
}

// spec 场景：校验器错误报告——每条 Issue 的 Path 非空时必须是 JSON Pointer
// 风格（以 / 开头）。跑全部 invalid 用例聚合断言。
func TestGoldenIssuePathsAreJSONPointers(t *testing.T) {
	for _, file := range listGoldenCases(t, "invalid") {
		doc, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		_, report := Validate(doc)
		for _, issue := range report.Issues {
			if issue.Path != "" && !strings.HasPrefix(issue.Path, "/") {
				t.Errorf("%s: issue path %q is not a JSON Pointer (must start with /): %s",
					file, issue.Path, issue.String())
			}
		}
	}
}

// spec 场景：loop 缺失 body_entry 被拒绝（testdata 无此用例，内联变体补齐）。
func TestGoldenLoopMissingBodyEntryRejected(t *testing.T) {
	doc := mutateExample(t, func(root map[string]any) {
		delete(nodeMap(t, root, "n4"), "body_entry") // n4 是蓝图示例的 loop 节点
	})
	_, report := Validate(doc)
	if report.Valid() {
		t.Fatal("loop without body_entry passed validation")
	}
	found := false
	for _, issue := range report.Issues {
		if strings.Contains(issue.Path, "body_entry") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("want an issue whose path mentions body_entry, got:\n%s", report.Error())
	}
}

// spec 场景：合法 branch 节点通过校验（cond+then、未声明 else）。
// full-featured 的 n7 带 else；删掉 else 及只经 else 可达的 n10/n11 构造变体。
func TestGoldenBranchWithoutElseValid(t *testing.T) {
	doc := mutateGoldenDoc(t, filepath.Join("valid", "full-featured.json"), func(root map[string]any) {
		nodes := asMap(t, asMap(t, root["action_graph"], "action_graph")["nodes"], "nodes")
		delete(asMap(t, nodes["n7"], "n7"), "else")
		delete(nodes, "n10")
		delete(nodes, "n11")
	})
	pkg, report := Validate(doc)
	if !report.Valid() {
		t.Fatalf("branch without else should be valid, got:\n%s", report.Error())
	}
	if pkg == nil {
		t.Fatal("Validate returned nil package")
	}
}

// spec 场景：缺失 explored_by 被拒绝（testdata 无此用例，内联变体补齐）。
func TestGoldenProvenanceMissingExploredByRejected(t *testing.T) {
	doc := mutateExample(t, func(root map[string]any) {
		delete(asMap(t, root["provenance"], "provenance"), "explored_by")
	})
	_, report := Validate(doc)
	if report.Valid() {
		t.Fatal("provenance without explored_by passed validation")
	}
	found := false
	for _, issue := range report.ByCategory(CategoryStructural) {
		if strings.Contains(issue.Path, "provenance") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("want a structural issue at /provenance, got:\n%s", report.Error())
	}
}
