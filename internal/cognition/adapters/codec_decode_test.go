// codec_decode_test.go 验证解码与归一化侧（tasks 1.3）：六 schema 合法/非法
// 解码矩阵 + usage 归一化（缺失零值、负值不透传）。
package adapters

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition/contracttest"
)

// validRawFor 是六 schema 的合法 JSON 样例（与 contracttest.ValidReturnFor
// 语义对齐的 wire 形态）。
var validRawFor = map[cognition.ReturnSchema]string{
	cognition.SchemaSubTasks:          `{"items":[{"id":"t1","goal":"open target page"}]}`,
	cognition.SchemaActionDecision:    `{"action":{"kind":"click","target_ref":"#submit","value":"","is_write_action":false},"rationale":"only candidate"}`,
	cognition.SchemaLocatorBundle:     `{"locators":[{"strategy":"css","value":"#submit","confidence":0.9}]}`,
	cognition.SchemaActionGraphPatch:  `{"ops":[{"op":"replace","step_idx":1,"action":{"kind":"click","target_ref":"#next","value":"","is_write_action":false}}]}`,
	cognition.SchemaVerdictWithReason: `{"pass":true,"reason":"goal reached"}`,
	cognition.SchemaNamingAndAssertions: `{"skill_name":"demo-checkout","parameter_names":["quantity"],` +
		`"assertions":[{"kind":"url","target":"location","expect":"/done"}]}`,
}

// 合法矩阵：解码成功且必过生产同款 ReturnValidator。
func TestDecodeReturn_ValidMatrix(t *testing.T) {
	for schema, raw := range validRawFor {
		t.Run(string(schema), func(t *testing.T) {
			value, err := DecodeReturn(schema, raw)
			if err != nil {
				t.Fatalf("DecodeReturn(%s): %v", schema, err)
			}
			if err := cognition.NewReturnValidator().Validate(schema, value); err != nil {
				t.Errorf("解码产物未过 ReturnValidator: %v", err)
			}
		})
	}
}

// scenario「各适配器共用同一解码器」：相同输入产出相同值。
func TestDecodeReturn_Deterministic(t *testing.T) {
	raw := validRawFor[cognition.SchemaLocatorBundle]
	a, err := DecodeReturn(cognition.SchemaLocatorBundle, raw)
	if err != nil {
		t.Fatal(err)
	}
	b, err := DecodeReturn(cognition.SchemaLocatorBundle, raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("同一输入两次解码产物不同: %+v vs %+v", a, b)
	}
	bundle := a.(*cognition.LocatorBundle)
	if bundle.Locators[0].Value != "#submit" || bundle.Locators[0].Confidence != 0.9 {
		t.Errorf("解码字段错位: %+v", bundle.Locators[0])
	}
}

// scenario「非法输出严格拒绝不做修补」：自由文本 / 字段缺失 / 未知字段 /
// 尾随内容 / 错位形状全部结构化失败。
func TestDecodeReturn_InvalidMatrix(t *testing.T) {
	cases := map[string]struct {
		schema cognition.ReturnSchema
		raw    string
	}{
		"自由文本":                   {cognition.SchemaLocatorBundle, "I think the button moved to #new-submit"},
		"markdown 围栏包裹":          {cognition.SchemaLocatorBundle, "```json\n{\"locators\":[]}\n```"},
		"字段缺失-locators 空":        {cognition.SchemaLocatorBundle, `{"locators":[]}`},
		"字段缺失-strategy 空":        {cognition.SchemaLocatorBundle, `{"locators":[{"value":"#x","confidence":0.5}]}`},
		"未知字段":                   {cognition.SchemaLocatorBundle, `{"locators":[{"strategy":"css","value":"#x","confidence":0.5}],"extra":"?"}`},
		"尾随内容":                   {cognition.SchemaLocatorBundle, `{"locators":[{"strategy":"css","value":"#x","confidence":0.5}]} trailing`},
		"SubTasks 空 items":       {cognition.SchemaSubTasks, `{"items":[]}`},
		"SubTasks goal 缺失":       {cognition.SchemaSubTasks, `{"items":[{"id":"t1"}]}`},
		"ActionDecision kind 缺失": {cognition.SchemaActionDecision, `{"action":{"target_ref":"#x"},"rationale":"?"}`},
		"Patch 非法 op":            {cognition.SchemaActionGraphPatch, `{"ops":[{"op":"swap","step_idx":1,"action":{"kind":"click"}}]}`},
		"Patch 空 ops":            {cognition.SchemaActionGraphPatch, `{"ops":[]}`},
		"Naming skill_name 缺失":   {cognition.SchemaNamingAndAssertions, `{"parameter_names":["q"]}`},
		"Verdict 类型错位":           {cognition.SchemaVerdictWithReason, `{"pass":"yes","reason":"?"}`},
		"未知 schema":              {"UnknownSchema", `{}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			value, err := DecodeReturn(tc.schema, tc.raw)
			if err == nil {
				t.Fatalf("非法输入必须解码失败，实际产出 %+v", value)
			}
			if !errors.Is(err, ErrDecode) {
				t.Errorf("解码失败必须包装 ErrDecode, got %v", err)
			}
			if value != nil {
				t.Errorf("失败路径不得产出修补值: %+v", value)
			}
		})
	}
}

// 合法样例往返：contracttest.ValidReturnFor 的领域值序列化为 wire 形态后
// 必须能被共享解码器还原（渲染声明的 key 与解码 key 同源一致性）。
func TestDecodeReturn_RoundTripWithContractSamples(t *testing.T) {
	for schema := range validRawFor {
		want := contracttest.ValidReturnFor(schema)
		raw := marshalDomainAsWire(t, schema, want)
		got, err := DecodeReturn(schema, raw)
		if err != nil {
			t.Errorf("%s: 往返解码失败: %v", schema, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: 往返不一致\n got %+v\nwant %+v", schema, got, want)
		}
	}
}

// marshalDomainAsWire 把领域值转为 wire JSON（借助 wire 结构体的字段映射）。
func marshalDomainAsWire(t *testing.T, schema cognition.ReturnSchema, v any) string {
	t.Helper()
	var wire any
	switch d := v.(type) {
	case *cognition.SubTasks:
		w := subTasksWire{}
		for _, it := range d.Items {
			w.Items = append(w.Items, subTaskWire{ID: it.ID, Goal: it.Goal})
		}
		wire = w
	case *cognition.ActionDecision:
		wire = actionDecisionWire{Action: actionToWire(d.Action), Rationale: d.Rationale}
	case *cognition.LocatorBundle:
		w := locatorBundleWire{}
		for _, l := range d.Locators {
			w.Locators = append(w.Locators, locatorWire{Strategy: l.Strategy, Value: l.Value, Confidence: l.Confidence})
		}
		wire = w
	case *cognition.ActionGraphPatch:
		w := actionGraphPatchWire{}
		for _, op := range d.Ops {
			w.Ops = append(w.Ops, patchOpWire{Op: op.Op, StepIdx: op.StepIdx, Action: actionToWire(op.Action)})
		}
		wire = w
	case *cognition.VerdictWithReason:
		wire = verdictWire{Pass: d.Pass, Reason: d.Reason}
	case *cognition.NamingAndAssertions:
		w := namingWire{SkillName: d.SkillName, ParameterNames: d.ParameterNames}
		for _, a := range d.Assertions {
			w.Assertions = append(w.Assertions, assertionWire{Kind: a.Kind, Target: a.Target, Expect: a.Expect})
		}
		wire = w
	default:
		t.Fatalf("未知领域类型 %T（schema=%s）", v, schema)
	}
	b, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func actionToWire(a cognition.Action) actionWire {
	return actionWire{Kind: a.Kind, TargetRef: a.TargetRef, Value: a.Value, IsWriteAction: a.IsWriteAction}
}

// usage 归一化（I-4）：实报透传、缺失零值、负值不透传、绝不估算。
func TestNormalizeUsage(t *testing.T) {
	cases := []struct {
		name    string
		in, out int64
		wantIn  int64
		wantOut int64
	}{
		{"实报透传", 1200, 340, 1200, 340},
		{"缺失零值", 0, 0, 0, 0},
		{"负值归零", -5, -1, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := NormalizeUsage(tc.in, tc.out)
			if u.InputTokens != tc.wantIn || u.OutputTokens != tc.wantOut {
				t.Errorf("NormalizeUsage(%d,%d) = %+v, want in=%d out=%d",
					tc.in, tc.out, u, tc.wantIn, tc.wantOut)
			}
			if err := contracttest.CheckTokenUsage(u); err != nil {
				t.Errorf("归一化产物违反契约: %v", err)
			}
		})
	}
}
