package cognition

import (
	"errors"
	"testing"
)

// TestSchemaValidLegalSamples：六种类型各自的合法样例必须通过校验。
func TestSchemaValidLegalSamples(t *testing.T) {
	v := NewReturnValidator()
	cases := []struct {
		schema ReturnSchema
		value  any
	}{
		{SchemaSubTasks, &SubTasks{Items: []SubTask{{ID: "t1", Goal: "登录站点"}}}},
		{SchemaActionDecision, &ActionDecision{Action: Action{Kind: "click", TargetRef: "ref-3"}}},
		{SchemaLocatorBundle, &LocatorBundle{Locators: []Locator{{Strategy: "css", Value: "#submit", Confidence: 0.9}}}},
		{SchemaActionGraphPatch, &ActionGraphPatch{Ops: []PatchOp{
			{Op: "replace", StepIdx: 2, Action: Action{Kind: "click"}},
			{Op: "insert", StepIdx: 3, Action: Action{Kind: "type"}},
			{Op: "delete", StepIdx: 4},
		}}},
		{SchemaVerdictWithReason, &VerdictWithReason{}}, // 零值即合法：无必填约束
		{SchemaNamingAndAssertions, &NamingAndAssertions{SkillName: "login-and-export"}},
	}
	for _, c := range cases {
		if err := v.Validate(c.schema, c.value); err != nil {
			t.Errorf("schema %s: 合法样例被拒绝: %v", c.schema, err)
		}
	}
}

// TestSchemaRejectsNil：nil 与 typed-nil 指针均判失败且包装 ErrSchemaViolation。
func TestSchemaRejectsNil(t *testing.T) {
	v := NewReturnValidator()
	schemas := []ReturnSchema{
		SchemaSubTasks, SchemaActionDecision, SchemaLocatorBundle,
		SchemaActionGraphPatch, SchemaVerdictWithReason, SchemaNamingAndAssertions,
	}
	for _, schema := range schemas {
		if err := v.Validate(schema, nil); !errors.Is(err, ErrSchemaViolation) {
			t.Errorf("schema %s: nil 未被判为 ErrSchemaViolation，got %v", schema, err)
		}
	}
	var typedNil *LocatorBundle
	if err := v.Validate(SchemaLocatorBundle, typedNil); !errors.Is(err, ErrSchemaViolation) {
		t.Errorf("typed-nil 指针未被判为 ErrSchemaViolation，got %v", err)
	}
}

// TestSchemaRejectsTypeMismatch：字符串、map、错误的结构体指针均判失败。
func TestSchemaRejectsTypeMismatch(t *testing.T) {
	v := NewReturnValidator()
	cases := []struct {
		name   string
		schema ReturnSchema
		value  any
	}{
		{"自由文本字符串", SchemaLocatorBundle, "found the button at #submit"},
		{"map 伪装", SchemaSubTasks, map[string]any{"items": []any{}}},
		{"非指针值类型", SchemaVerdictWithReason, VerdictWithReason{Pass: true}},
		{"错误的结构体指针", SchemaActionDecision, &LocatorBundle{Locators: []Locator{{Strategy: "css", Value: "x"}}}},
	}
	for _, c := range cases {
		if err := v.Validate(c.schema, c.value); !errors.Is(err, ErrSchemaViolation) {
			t.Errorf("%s: 未被判为 ErrSchemaViolation，got %v", c.name, err)
		}
	}
}

// TestSchemaRejectsMissingRequired：必填缺失的最小结构校验逐类覆盖。
func TestSchemaRejectsMissingRequired(t *testing.T) {
	v := NewReturnValidator()
	cases := []struct {
		name   string
		schema ReturnSchema
		value  any
	}{
		{"SubTasks.Items 为空", SchemaSubTasks, &SubTasks{}},
		{"SubTask.Goal 为空", SchemaSubTasks, &SubTasks{Items: []SubTask{{ID: "t1"}}}},
		{"ActionDecision.Action.Kind 为空", SchemaActionDecision, &ActionDecision{Rationale: "why"}},
		{"LocatorBundle.Locators 为空", SchemaLocatorBundle, &LocatorBundle{}},
		{"Locator.Strategy 为空", SchemaLocatorBundle, &LocatorBundle{Locators: []Locator{{Value: "#x"}}}},
		{"Locator.Value 为空", SchemaLocatorBundle, &LocatorBundle{Locators: []Locator{{Strategy: "css"}}}},
		{"ActionGraphPatch.Ops 为空", SchemaActionGraphPatch, &ActionGraphPatch{}},
		{"PatchOp.Op 取值非法", SchemaActionGraphPatch, &ActionGraphPatch{Ops: []PatchOp{{Op: "upsert"}}}},
		{"NamingAndAssertions.SkillName 为空", SchemaNamingAndAssertions, &NamingAndAssertions{ParameterNames: []string{"user"}}},
	}
	for _, c := range cases {
		if err := v.Validate(c.schema, c.value); !errors.Is(err, ErrSchemaViolation) {
			t.Errorf("%s: 未被判为 ErrSchemaViolation，got %v", c.name, err)
		}
	}
}

// TestSchemaUnknownSchema：未知 schema 名不得静默通过。
func TestSchemaUnknownSchema(t *testing.T) {
	v := NewReturnValidator()
	if err := v.Validate(ReturnSchema("FreeText"), &SubTasks{Items: []SubTask{{Goal: "g"}}}); !errors.Is(err, ErrSchemaViolation) {
		t.Errorf("未知 schema 未被判为 ErrSchemaViolation，got %v", err)
	}
}
