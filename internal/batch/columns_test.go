// columns_test.go 覆盖列模型派生（tasks 1.2 完成标准）：派生列/拒绝生成/
// 无输入列/指纹确定性 + _identity 判定。
package batch

import (
	"context"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const testSkill = "search-and-compare@ecom-x"

// TestDeriveColumnsFromInputs 覆盖 spec「从 io.inputs 派生列定义」：列名与
// 变量名逐字一致、规则从 InputSpec 派生、desc 约定式标注转为枚举/范围约束。
func TestDeriveColumnsFromInputs(t *testing.T) {
	reader := newFakeSkillReader()
	reader.add(testSkill, "1.0.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil, nil))

	cs, err := DeriveColumns(context.Background(), reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}
	if cs.Version != "1.0.0" {
		t.Errorf("Version = %q, want 1.0.0", cs.Version)
	}
	if len(cs.Columns) != 3 {
		t.Fatalf("列数 = %d, want 3（无机密不出 _identity）", len(cs.Columns))
	}

	q := cs.Column("query")
	if q == nil || q.Type != "string" || !q.Required {
		t.Errorf("query 列 = %+v, want string(required)", q)
	}
	n := cs.Column("topN")
	if n == nil || n.Type != "int" || n.Required || n.Default == nil {
		t.Fatalf("topN 列 = %+v, want int(default=10)", n)
	}
	if n.Min == nil || n.Max == nil || *n.Min != 1 || *n.Max != 50 {
		t.Errorf("topN 范围 = [%v, %v], want [1, 50]", n.Min, n.Max)
	}
	c := cs.Column("category")
	if c == nil || len(c.Enum) != 3 || c.Enum[0] != "digital" {
		t.Errorf("category 枚举 = %+v, want [digital home office]", c)
	}
	if got := n.Rule(); got != "int(optional,default=10,range=1..50)" {
		t.Errorf("topN.Rule() = %q", got)
	}
}

// TestDeriveColumnsRejectsNotPublished 覆盖 spec「无 published 版本拒绝生成」。
func TestDeriveColumnsRejectsNotPublished(t *testing.T) {
	reader := newFakeSkillReader()
	reader.add("draft-only@x", "0.1.0", skillpkg.StatusDraft,
		testSkillDoc(t, "draft-only@x", "0.1.0", searchInputs(), nil, nil))
	reader.add("deprecated-only@x", "1.0.0", skillpkg.StatusDeprecated,
		testSkillDoc(t, "deprecated-only@x", "1.0.0", searchInputs(), nil, nil))

	for _, ref := range []string{"draft-only@x", "deprecated-only@x", "missing@x"} {
		_, err := DeriveColumns(context.Background(), reader, ref)
		var npe *NotPublishedError
		if !errors.As(err, &npe) {
			t.Errorf("%s: err = %v, want *NotPublishedError", ref, err)
			continue
		}
		if npe.SkillRef != ref {
			t.Errorf("NotPublishedError.SkillRef = %q, want %q", npe.SkillRef, ref)
		}
	}
}

// TestDeriveColumnsResolvesLatestPublished 覆盖 published 版本解析：取
// semver 最大的 published（deprecated 的更高版本不入选）。
func TestDeriveColumnsResolvesLatestPublished(t *testing.T) {
	reader := newFakeSkillReader()
	reader.add(testSkill, "1.0.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil, nil))
	reader.add(testSkill, "1.0.1", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.0.1", searchInputs(), nil, nil))
	reader.add(testSkill, "2.0.0", skillpkg.StatusDraft,
		testSkillDoc(t, testSkill, "2.0.0", searchInputs(), nil, nil))

	cs, err := DeriveColumns(context.Background(), reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}
	if cs.Version != "1.0.1" {
		t.Errorf("解析版本 = %q, want 1.0.1（最新 published，draft 不入选）", cs.Version)
	}
}

// TestOutputSchemaProducesNoInputColumns 覆盖 spec「output_schema 不产生
// 输入列」。
func TestOutputSchemaProducesNoInputColumns(t *testing.T) {
	reader := newFakeSkillReader()
	reader.add(testSkill, "1.0.0", skillpkg.StatusPublished,
		testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil,
			map[string]any{"items": map[string]any{"type": "array"}}))

	cs, err := DeriveColumns(context.Background(), reader, testSkill)
	if err != nil {
		t.Fatalf("DeriveColumns: %v", err)
	}
	if cs.Column("items") != nil {
		t.Error("output_schema 的 items 出现在输入列中")
	}
	if len(cs.Columns) != 3 {
		t.Errorf("列数 = %d, want 3", len(cs.Columns))
	}
}

// TestFingerprintDeterminism 覆盖指纹确定性：同 schema 恒同指纹；desc 纯
// 文档变化不改指纹；类型/约束变化必改指纹。
func TestFingerprintDeterminism(t *testing.T) {
	base := func() map[string]skillpkg.InputSpec { return searchInputs() }

	pkg1, _ := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0", base(), nil, nil))
	pkg2, _ := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0", base(), nil, nil))
	cs1 := DeriveColumnsFromPackage(pkg1, "1.0.0")
	cs2 := DeriveColumnsFromPackage(pkg2, "1.0.0")
	if cs1.Fingerprint == "" || cs1.Fingerprint != cs2.Fingerprint {
		t.Errorf("同 schema 指纹不一致: %q vs %q", cs1.Fingerprint, cs2.Fingerprint)
	}

	descChanged := base()
	descChanged["query"] = skillpkg.InputSpec{Type: "string", Required: true, Desc: "改了文案"}
	pkg3, _ := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0", descChanged, nil, nil))
	if got := DeriveColumnsFromPackage(pkg3, "1.0.0").Fingerprint; got != cs1.Fingerprint {
		t.Error("desc 纯文档变化不应改变指纹")
	}

	typeChanged := base()
	typeChanged["topN"] = skillpkg.InputSpec{Type: "number", Desc: "取前 N 条 range=1..50"}
	pkg4, _ := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0", typeChanged, nil, nil))
	if got := DeriveColumnsFromPackage(pkg4, "1.0.0").Fingerprint; got == cs1.Fingerprint {
		t.Error("列类型变化必须改变指纹")
	}
}

// TestIdentityColumnDerivation 覆盖 spec「机密不进模板」的列模型半边：
// io.secrets 非空 → 恰一列 _identity（居末）；为空 → 不出现。
func TestIdentityColumnDerivation(t *testing.T) {
	pkgSecret, _ := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0",
		searchInputs(), []string{"%vault:ecom-x.login%"}, nil))
	cs := DeriveColumnsFromPackage(pkgSecret, "1.0.0")
	if !cs.HasIdentity() {
		t.Fatal("io.secrets 非空必须派生 _identity 列")
	}
	last := cs.Columns[len(cs.Columns)-1]
	if last.Name != ColIdentity || !last.Identity {
		t.Errorf("_identity 列必须居末，got %+v", last)
	}
	if len(cs.InputColumns()) != 3 {
		t.Errorf("InputColumns 数 = %d, want 3（不含 _identity）", len(cs.InputColumns()))
	}

	pkgPlain, _ := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil, nil))
	if DeriveColumnsFromPackage(pkgPlain, "1.0.0").HasIdentity() {
		t.Error("io.secrets 为空不得派生 _identity 列")
	}
}

// TestColumnSetDiff 覆盖漂移判定核（design D6）：缺必填/类型变化/未知列
// 三类差异结构化呈现；兼容集合返回 nil。
func TestColumnSetDiff(t *testing.T) {
	pkg, _ := skillpkg.Parse(testSkillDoc(t, testSkill, "1.0.0", searchInputs(), nil, nil))
	cs := DeriveColumnsFromPackage(pkg, "1.0.0")

	if d := cs.Diff(cs.Columns); d != nil {
		t.Errorf("同列集合 Diff 应为 nil, got %v", d)
	}

	drift := cs.Diff([]Column{
		{Name: "topN", Type: "string"}, // 类型漂移
		{Name: "category", Type: "string", Enum: []string{"digital", "home", "office"}},
		{Name: "legacy", Type: "string"}, // 当前 io 未声明
		// query（必填）缺失
	})
	if drift == nil {
		t.Fatal("不兼容集合必须报 DriftError")
	}
	if len(drift.MissingRequired) != 1 || drift.MissingRequired[0] != "query" {
		t.Errorf("MissingRequired = %v, want [query]", drift.MissingRequired)
	}
	if len(drift.TypeChanged) != 1 {
		t.Errorf("TypeChanged = %v, want 1 项", drift.TypeChanged)
	}
	if len(drift.Removed) != 1 || drift.Removed[0] != "legacy" {
		t.Errorf("Removed = %v, want [legacy]", drift.Removed)
	}
}
