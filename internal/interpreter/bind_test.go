// bind_test.go 单测 spec「入口变量绑定与 Vault 解引用」的 ${...} 三类引用
// 语法（tasks 2.2）。绑定是纯逻辑，直接在包内构造 engine{rc} 调 bind 族函数，
// 不依赖切片 B/C 的节点执行。
package interpreter

import (
	"encoding/json"
	"errors"
	"testing"
)

// newBindEngine 构造只含 RunContext 的最小 engine（bind 族函数不触碰
// pkg/client/synth，最小构造让失败定位聚焦在绑定逻辑本身）。
func newBindEngine(inputs map[string]any) *engine {
	return &engine{rc: newRunContext(inputs)}
}

func TestBindResolvesThreeRefFamilies(t *testing.T) {
	e := newBindEngine(map[string]any{
		"query": "无线耳机",
		"topN":  json.Number("10"),
	})
	e.rc.SetStepOutput("n5", "url", "https://example.com/item/42")
	restore := e.rc.PushLoopVar("card", LoopItem{
		Scope:  "css=.result-card:nth-of-type(3)",
		Fields: map[string]any{"title": "降噪耳机", "price": json.Number("299")},
	})
	defer restore()

	cases := []struct {
		name string
		in   string
		want any
	}{
		{"inputs引用替换进参数", "${inputs.query}", "无线耳机"},
		{"steps步间引用上一步输出", "${steps.n5.out.url}", "https://example.com/item/42"},
		{"loop变量裸引用渲染Scope", "${card}", "css=.result-card:nth-of-type(3)"},
		{"loop变量字段引用取Fields", "${card.title}", "降噪耳机"},
		{"混合插值渲染为字符串", "搜索 ${inputs.query} 完成", "搜索 无线耳机 完成"},
		{"多引用插值", "${inputs.query} @ ${steps.n5.out.url}", "无线耳机 @ https://example.com/item/42"},
		{"插值中数值渲染为十进制文本", "top ${inputs.topN}", "top 10"},
		{"无引用字符串原样返回", "纯文本", "纯文本"},
		{"整串单引用保留原生类型", "${inputs.topN}", json.Number("10")},
		{"整串单引用保留字段原生类型", "${card.price}", json.Number("299")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.bind("n1", tc.in)
			if err != nil {
				t.Fatalf("bind(%q) 不应报错：%v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("bind(%q) = %#v，期望 %#v", tc.in, got, tc.want)
			}
		})
	}

	t.Run("bindString渲染原生值为字符串", func(t *testing.T) {
		got, err := e.bindString("n1", "${inputs.topN}")
		if err != nil {
			t.Fatalf("bindString 不应报错：%v", err)
		}
		if got != "10" {
			t.Fatalf("bindString = %q，期望 %q", got, "10")
		}
	})
}

func TestBindUnresolvableRefsFailLoudly(t *testing.T) {
	e := newBindEngine(map[string]any{"query": "x"})
	e.rc.SetStepOutput("n5", "url", "https://example.com")
	// scalar loop 变量：裸引用合法，字段引用非法。
	restore := e.rc.PushLoopVar("idx", 3)
	defer restore()

	cases := []struct {
		name string
		in   string
	}{
		{"未声明输入", "${inputs.nope}"},
		{"inputs缺变量名", "${inputs}"},
		{"inputs空变量名", "${inputs.}"},
		{"未执行步骤", "${steps.n9.out.url}"},
		{"已执行步骤但无该字段", "${steps.n5.out.title}"},
		{"steps格式非法缺out段", "${steps.n5.url}"},
		{"steps格式非法缺字段", "${steps.n5.out}"},
		{"未定义迭代变量", "${card}"},
		{"未定义迭代变量的字段", "${card.title}"},
		{"scalar迭代变量取字段", "${idx.field}"},
		{"空引用", "${}"},
		{"插值中的坏引用同样中止", "结果：${inputs.nope}！"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.bind("n1", tc.in)
			var be *BindError
			if !errors.As(err, &be) {
				t.Fatalf("bind(%q) 期望 *BindError，实际 err=%v got=%#v", tc.in, err, got)
			}
			// spec：报错而非静默置空——值必须为零值且错误可定位到节点与引用。
			if got != nil {
				t.Fatalf("绑定失败不得返回值，实际：%#v", got)
			}
			if be.NodeID != "n1" {
				t.Fatalf("BindError.NodeID = %q，期望 %q", be.NodeID, "n1")
			}
			if be.Ref == "" || be.Reason == "" {
				t.Fatalf("BindError 应携带原始引用与原因，实际：%+v", be)
			}
		})
	}

	t.Run("loop变量迭代项无该字段", func(t *testing.T) {
		restore := e.rc.PushLoopVar("card", LoopItem{Scope: "css=.card", Fields: map[string]any{"title": "x"}})
		defer restore()
		_, err := e.bind("n1", "${card.missing}")
		var be *BindError
		if !errors.As(err, &be) {
			t.Fatalf("期望 *BindError，实际：%v", err)
		}
	})

	t.Run("嵌套loop还原后外层变量失效即报错", func(t *testing.T) {
		restore := e.rc.PushLoopVar("card", LoopItem{Scope: "css=.card"})
		if _, err := e.bind("n1", "${card}"); err != nil {
			t.Fatalf("活跃迭代变量应可解析：%v", err)
		}
		restore()
		var be *BindError
		if _, err := e.bind("n1", "${card}"); !errors.As(err, &be) {
			t.Fatalf("restore 后迭代变量应不可解析，实际：%v", err)
		}
	})
}

func TestBindLimitConsumesNativeValues(t *testing.T) {
	e := newBindEngine(map[string]any{
		"topN":    json.Number("10"),
		"topNf":   float64(7),
		"badN":    json.Number("3.5"),
		"wordN":   "abc",
		"boolCap": true,
	})

	t.Run("nil表示无上限", func(t *testing.T) {
		n, has, err := e.bindLimit("n1", nil)
		if err != nil || has || n != 0 {
			t.Fatalf("bindLimit(nil) = (%d,%v,%v)，期望 (0,false,nil)", n, has, err)
		}
	})

	valid := []struct {
		name  string
		limit any
		want  int
	}{
		{"inputs引用消费jsonNumber原生数值", "${inputs.topN}", 10},
		{"inputs引用消费float64整值", "${inputs.topNf}", 7},
		{"常量int", 10, 10},
		{"常量float64", float64(5), 5},
		{"常量jsonNumber", json.Number("8"), 8},
		{"数字字符串", "12", 12},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			n, has, err := e.bindLimit("n1", tc.limit)
			if err != nil {
				t.Fatalf("bindLimit(%#v) 不应报错：%v", tc.limit, err)
			}
			if !has || n != tc.want {
				t.Fatalf("bindLimit(%#v) = (%d,%v)，期望 (%d,true)", tc.limit, n, has, tc.want)
			}
		})
	}

	invalid := []struct {
		name  string
		limit any
	}{
		{"引用绑定到小数", "${inputs.badN}"},
		{"引用绑定到非数字字符串", "${inputs.wordN}"},
		{"引用绑定到bool", "${inputs.boolCap}"},
		{"引用无法解析", "${inputs.nope}"},
		{"常量类型非法", []any{1}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := e.bindLimit("n1", tc.limit)
			var be *BindError
			if !errors.As(err, &be) {
				t.Fatalf("bindLimit(%#v) 期望 *BindError，实际：%v", tc.limit, err)
			}
		})
	}
}
