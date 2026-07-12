// inputs_test.go 单测 spec「技能包加载与输入校验」（tasks 2.1）。拒绝路径走
// 完整 Interpreter.Run：校验必须发生在 action_graph 遍历之前，因此除断言
// *InputError 外还断言 fake 浏览器零调用（spec：不产生任何浏览器动作）。
package interpreter

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// inputTestPackage 的 action_graph 带一个真实动作节点：若校验漏放行，遍历
// 会触碰 fake 浏览器，使"零浏览器调用"断言失败——比空图更能证明拦在遍历前。
func inputTestPackage() *skillpkg.SkillPackage {
	return &skillpkg.SkillPackage{
		IO: skillpkg.IO{Inputs: map[string]skillpkg.InputSpec{
			"query": {Type: "string", Required: true},
			"topN":  {Type: "integer", Default: json.Number("10")},
			"deep":  {Type: "boolean"},
		}},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type:   skillpkg.NodeNavigate,
					Intent: "打开搜索首页",
					Args:   &skillpkg.NodeArgs{URL: "https://example.com"},
					Assertions: []skillpkg.Assertion{
						{Kind: skillpkg.AssertURLMatches, Expr: "example", OnFail: skillpkg.OnFailFail},
					},
					Next: skillpkg.NextDone,
				},
			},
		},
	}
}

// assertEntriesExactly 断言错误条目与期望的输入名一一对应。Missing/Undeclared
// 条目是纯输入名；WrongType 条目形如 "name: 期望 ...", 按前缀匹配。
func assertEntriesExactly(t *testing.T, kind string, entries, wantNames []string) {
	t.Helper()
	if len(entries) != len(wantNames) {
		t.Fatalf("%s 期望 %d 条（%v），实际 %d 条：%v", kind, len(wantNames), wantNames, len(entries), entries)
	}
	for _, name := range wantNames {
		found := false
		for _, e := range entries {
			if e == name || strings.HasPrefix(e, name+":") {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s 应包含输入 %q，实际：%v", kind, name, entries)
		}
	}
}

func TestInputValidationRejectsBeforeAnyBrowserAction(t *testing.T) {
	cases := []struct {
		name           string
		inputs         map[string]any
		wantMissing    []string
		wantWrongType  []string
		wantUndeclared []string
	}{
		{
			name:        "必填缺失_拒绝启动",
			inputs:      map[string]any{},
			wantMissing: []string{"query"},
		},
		{
			name:        "必填缺失_其余输入合法也不放行",
			inputs:      map[string]any{"deep": true, "topN": json.Number("3")},
			wantMissing: []string{"query"},
		},
		{
			name:          "string声明收到数值_拒绝",
			inputs:        map[string]any{"query": float64(42)},
			wantWrongType: []string{"query"},
		},
		{
			name:          "integer声明收到小数float64_拒绝",
			inputs:        map[string]any{"query": "x", "topN": float64(3.5)},
			wantWrongType: []string{"topN"},
		},
		{
			name:          "integer声明收到小数jsonNumber_拒绝",
			inputs:        map[string]any{"query": "x", "topN": json.Number("3.5")},
			wantWrongType: []string{"topN"},
		},
		{
			name:          "boolean声明收到字符串_拒绝",
			inputs:        map[string]any{"query": "x", "deep": "true"},
			wantWrongType: []string{"deep"},
		},
		{
			name:           "传入未声明输入_拒绝",
			inputs:         map[string]any{"query": "x", "nope": 1},
			wantUndeclared: []string{"nope"},
		},
		{
			name:           "三类错误一次聚合报告",
			inputs:         map[string]any{"deep": "yes", "nope": 1},
			wantMissing:    []string{"query"},
			wantWrongType:  []string{"deep"},
			wantUndeclared: []string{"nope"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := newFakeClient()
			ip := NewInterpreter(NewPlaceholderSynthesizer(1))
			res, err := ip.Run(context.Background(), RunRequest{
				Package: inputTestPackage(),
				Inputs:  tc.inputs,
				Client:  fc,
				Session: testSession(),
			})
			if res != nil {
				t.Fatalf("校验失败不应返回结果，实际：%+v", res)
			}
			var ie *InputError
			if !errors.As(err, &ie) {
				t.Fatalf("期望 *InputError，实际：%v", err)
			}
			assertEntriesExactly(t, "Missing", ie.Missing, tc.wantMissing)
			assertEntriesExactly(t, "WrongType", ie.WrongType, tc.wantWrongType)
			assertEntriesExactly(t, "Undeclared", ie.Undeclared, tc.wantUndeclared)

			// spec：错误必须指明涉事输入名（调用方无需翻契约即可定位）。
			for _, names := range [][]string{tc.wantMissing, tc.wantWrongType, tc.wantUndeclared} {
				for _, name := range names {
					if !strings.Contains(err.Error(), name) {
						t.Fatalf("错误信息应指明输入 %q，实际：%v", name, err)
					}
				}
			}
			if calls := fc.callNames(); len(calls) != 0 {
				t.Fatalf("校验失败不得产生任何浏览器动作，实际调用：%v", calls)
			}
		})
	}
}

func TestInputValidationBindsDefaultsAndAcceptedTypes(t *testing.T) {
	t.Run("可选输入缺省取契约default", func(t *testing.T) {
		bound, err := validateInputs(map[string]skillpkg.InputSpec{
			"query": {Type: "string", Required: true},
			"topN":  {Type: "integer", Default: json.Number("10")},
			"note":  {Type: "string"}, // 无 default 的可选输入
		}, map[string]any{"query": "耳机"})
		if err != nil {
			t.Fatalf("合法输入不应报错：%v", err)
		}
		if got := bound["topN"]; got != json.Number("10") {
			t.Fatalf("可选输入应绑定 default json.Number(10)，实际：%#v", got)
		}
		if _, ok := bound["note"]; ok {
			t.Fatalf("无 default 且未提供的可选输入不应出现在绑定表中")
		}
		if got := bound["query"]; got != "耳机" {
			t.Fatalf("必填输入应原值绑定，实际：%#v", got)
		}
	})

	t.Run("显式提供的值覆盖default", func(t *testing.T) {
		bound, err := validateInputs(map[string]skillpkg.InputSpec{
			"topN": {Type: "integer", Default: json.Number("10")},
		}, map[string]any{"topN": json.Number("3")})
		if err != nil {
			t.Fatalf("合法输入不应报错：%v", err)
		}
		if got := bound["topN"]; got != json.Number("3") {
			t.Fatalf("提供值应覆盖 default，实际：%#v", got)
		}
	})

	// 类型接受面：integer 允许整值 float64/json.Number（JSON 解码的天然形态），
	// number 额外允许小数。
	accepted := []struct {
		name     string
		declared string
		value    any
	}{
		{"string接受字符串", "string", "hello"},
		{"integer接受int", "integer", 7},
		{"integer接受整值float64", "integer", float64(3)},
		{"integer接受整值jsonNumber", "integer", json.Number("3")},
		{"number接受小数float64", "number", float64(3.5)},
		{"number接受小数jsonNumber", "number", json.Number("3.5")},
		{"boolean接受bool", "boolean", true},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			bound, err := validateInputs(
				map[string]skillpkg.InputSpec{"v": {Type: tc.declared, Required: true}},
				map[string]any{"v": tc.value})
			if err != nil {
				t.Fatalf("声明 %s 应接受 %#v，实际报错：%v", tc.declared, tc.value, err)
			}
			// 绑定必须保留原生类型（后续 ${inputs.*} 单引用依赖原生值）。
			if got := bound["v"]; got != tc.value {
				t.Fatalf("绑定值应为原生 %#v，实际：%#v", tc.value, got)
			}
		})
	}
}

func TestInputValidationTypeMismatches(t *testing.T) {
	cases := []struct {
		name     string
		declared string
		value    any
	}{
		{"string拒绝数值", "string", float64(1)},
		{"string拒绝bool", "string", true},
		{"number拒绝数字字符串", "number", "3.5"},
		{"number拒绝bool", "number", true},
		{"integer拒绝小数float64", "integer", float64(3.5)},
		{"integer拒绝小数float32", "integer", float32(3.5)},
		{"integer拒绝小数jsonNumber", "integer", json.Number("3.5")},
		{"integer拒绝数字字符串", "integer", "3"},
		{"boolean拒绝字符串true", "boolean", "true"},
		{"boolean拒绝数值", "boolean", float64(1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validateInputs(
				map[string]skillpkg.InputSpec{"v": {Type: tc.declared, Required: true}},
				map[string]any{"v": tc.value})
			var ie *InputError
			if !errors.As(err, &ie) {
				t.Fatalf("声明 %s 收到 %#v 应返回 *InputError，实际：%v", tc.declared, tc.value, err)
			}
			assertEntriesExactly(t, "WrongType", ie.WrongType, []string{"v"})
		})
	}
}
