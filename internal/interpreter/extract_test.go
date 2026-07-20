// extract_test.go 覆盖 spec「抽取与输出汇总」的 scenario（tasks 3.3，切片 C）：
// 字段级 regex 提取与类型转换、regex 不匹配的诚实空值、转换失败的结构化
// 错误（不回显原始值，I-5）、按顶层 output_schema 汇总。全部经 Interpreter.Run
// 整图执行 + fake 注入，不依赖任何驱动库（I-1）。
package interpreter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// runPkg 是切片 C 测试的统一执行入口：直构技能包经 Run 整图回放。
func runPkg(t *testing.T, fake *fakeClient, pkg *skillpkg.SkillPackage, inputs map[string]any) *RunResult {
	t.Helper()
	res, err := NewInterpreter(nil).Run(context.Background(), RunRequest{
		Package: pkg,
		Inputs:  inputs,
		Client:  fake,
		Session: testSession(),
		Page:    testPage(),
	})
	if err != nil {
		t.Fatalf("Run 失败: %v", err)
	}
	return res
}

func extractJSON(s string) *browsernode.ExtractResponse {
	return &browsernode.ExtractResponse{Data: &browsernode.StructuredData{Json: s}}
}

// extractWireView 解析 fake 收到的抽取线格式（与 orchestrator extractPayload 同形）。
type extractWireView struct {
	Version string                     `json:"version"`
	Type    string                     `json:"type"`
	Scope   string                     `json:"scope"`
	Fields  map[string]json.RawMessage `json:"fields"`
}

func parseWire(t *testing.T, schema string) extractWireView {
	t.Helper()
	var w extractWireView
	if err := json.Unmarshal([]byte(schema), &w); err != nil {
		t.Fatalf("抽取线格式不是合法 JSON: %v", err)
	}
	return w
}

// axListSnapshot 构造含 n 个 role=listitem 的 AX 快照注入（附带容器与
// 干扰节点，验证匹配器只枚举列表项）。
func axListSnapshot(n int) func(*browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
	nodes := []*browsernode.AxNode{
		{Ref: &browsernode.ElementRef{Id: 1000}, Role: "list", Name: "结果"},
	}
	for i := 1; i <= n; i++ {
		nodes = append(nodes, &browsernode.AxNode{
			Ref: &browsernode.ElementRef{Id: int64(i)}, Role: "listitem", Name: fmt.Sprintf("商品 %d", i),
		})
	}
	nodes = append(nodes, &browsernode.AxNode{Ref: &browsernode.ElementRef{Id: 2000}, Role: "button", Name: "下一页"})
	return func(*browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
		return &browsernode.SnapshotResponse{Snapshot: &browsernode.MultimodalSnapshot{AxTree: nodes}}, nil
	}
}

// titleByScope 按线格式 scope（"ref=N"）区分返回，模拟逐卡片抽取。
func titleByScope(t *testing.T) func(req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
	return func(req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
		w := parseWire(t, req.GetSchema())
		b, _ := json.Marshal(map[string]any{"title": "item-" + w.Scope})
		return extractJSON(string(b)), nil
	}
}

// Scenario:「按字段 schema 抽取并转换类型」——number+regex 提取出 129.9，
// integer/boolean/string 同步覆盖；regex 不匹配产空字符串（诚实反映没抽到）。
func TestExtractConvertsFieldTypes(t *testing.T) {
	fake := newFakeClient()
	fake.extractFunc = func(*browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
		return extractJSON(`{"price":"¥129.90 起","reviews":"2048","in_stock":"true","title":42,"sku":"暂无编号"}`), nil
	}

	pkg := &skillpkg.SkillPackage{
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {Type: skillpkg.NodeExtract, Intent: "抽取商品字段",
					Schema: map[string]skillpkg.ExtractField{
						"price":    {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".price"}, Type: "number", Regex: `([0-9]+(?:\.[0-9]+)?)`},
						"reviews":  {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".reviews"}, Type: "integer"},
						"in_stock": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".stock"}, Type: "boolean"},
						"title":    {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorAX, Value: "role=heading"}, Type: "string"},
						"sku":      {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".sku"}, Type: "string", Regex: `SKU-[0-9]+`},
					},
					Next: skillpkg.NextDone},
			},
		},
	}

	res := runPkg(t, fake, pkg, nil)

	if v, ok := res.Outputs["price"].(float64); !ok || v != 129.9 {
		t.Errorf("price 应为 float64(129.9)，实际 %#v", res.Outputs["price"])
	}
	if v, ok := res.Outputs["reviews"].(int64); !ok || v != 2048 {
		t.Errorf("reviews 应为 int64(2048)，实际 %#v", res.Outputs["reviews"])
	}
	if v, ok := res.Outputs["in_stock"].(bool); !ok || !v {
		t.Errorf("in_stock 应为 true，实际 %#v", res.Outputs["in_stock"])
	}
	if v, ok := res.Outputs["title"].(string); !ok || v != "42" {
		t.Errorf("title 应为 \"42\"，实际 %#v", res.Outputs["title"])
	}
	if v, ok := res.Outputs["sku"].(string); !ok || v != "" {
		t.Errorf("regex 不匹配的 sku 应为空字符串，实际 %#v", res.Outputs["sku"])
	}

	// 线格式与探索期 extractPayload 同形（同一驱动服务探索与回放）。
	if len(fake.extractReqs) != 1 {
		t.Fatalf("应恰有 1 次 Extract，实际 %d", len(fake.extractReqs))
	}
	w := parseWire(t, fake.extractReqs[0].GetSchema())
	if w.Version != "1" || w.Type != "object" || w.Scope != "" || len(w.Fields) != 5 {
		t.Errorf("线格式应为 extraction DSL v1 object + fields 5 项，实际 %+v", w)
	}
}

func TestExtractUsesVersionOneDriverDSL(t *testing.T) {
	fake := newFakeClient()
	fake.extractFunc = func(*browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
		return extractJSON(`{"title":"A Light in the Attic","price":51.77}`), nil
	}
	pkg := &skillpkg.SkillPackage{ActionGraph: skillpkg.ActionGraph{
		Entry: "n1",
		Nodes: map[string]skillpkg.Node{
			"n1": {
				Type: skillpkg.NodeExtract, Intent: "抽取首个商品", Scope: "main",
				Schema: map[string]skillpkg.ExtractField{
					"title": {
						Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Scope: "article.product_pod", Value: "h3 a"},
						Type:    "string", Attr: "title", Required: true,
					},
					"price": {
						Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".price_color"},
						Type:    "number", Regex: `([0-9]+(?:\.[0-9]+)?)`, Required: true,
					},
				},
				Next: skillpkg.NextDone,
			},
		},
	}}

	res := runPkg(t, fake, pkg, nil)
	if res.Outputs["title"] != "A Light in the Attic" || res.Outputs["price"] != 51.77 {
		t.Fatalf("回放抽取输出异常: %#v", res.Outputs)
	}
	if len(fake.extractReqs) != 1 {
		t.Fatalf("Extract 调用数=%d，want 1", len(fake.extractReqs))
	}
	var wire struct {
		Version string `json:"version"`
		Type    string `json:"type"`
		Scope   string `json:"scope"`
		Fields  map[string]struct {
			Type      string `json:"type"`
			Scope     string `json:"scope"`
			Text      bool   `json:"text"`
			Attribute string `json:"attribute"`
			Regex     string `json:"regex"`
			Required  bool   `json:"required"`
			Attr      string `json:"attr"`
		} `json:"fields"`
	}
	if err := json.Unmarshal([]byte(fake.extractReqs[0].GetSchema()), &wire); err != nil {
		t.Fatalf("解码 extraction DSL: %v", err)
	}
	if wire.Version != "1" || wire.Type != "object" || wire.Scope != "main" {
		t.Fatalf("DSL 根形状异常: %+v", wire)
	}
	title := wire.Fields["title"]
	if title.Type != "string" || title.Scope != "article.product_pod h3 a" || title.Attribute != "title" || title.Text || title.Attr != "" || !title.Required {
		t.Fatalf("title DSL 投影异常: %+v", title)
	}
	price := wire.Fields["price"]
	if price.Type != "number" || price.Scope != ".price_color" || !price.Text || price.Attribute != "" || price.Regex == "" || !price.Required {
		t.Fatalf("price DSL 投影异常: %+v", price)
	}
}

// 类型转换失败必须结构化报错（含节点与字段名），且不回显可能含机密的
// 原始抽取值（I-5）。
func TestExtractConversionFailureIsStructured(t *testing.T) {
	fake := newFakeClient()
	fake.extractFunc = func(*browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
		return extractJSON(`{"price":"secret-raw-value"}`), nil
	}
	pkg := &skillpkg.SkillPackage{
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {Type: skillpkg.NodeExtract, Intent: "抽取价格",
					Schema: map[string]skillpkg.ExtractField{
						"price": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".price"}, Type: "number"},
					},
					Next: skillpkg.NextDone},
			},
		},
	}

	_, err := NewInterpreter(nil).Run(context.Background(), RunRequest{
		Package: pkg, Client: fake, Session: testSession(), Page: testPage(),
	})
	if err == nil {
		t.Fatal("类型转换失败应中止回放")
	}
	msg := err.Error()
	if !strings.Contains(msg, `"n1"`) || !strings.Contains(msg, `"price"`) {
		t.Errorf("错误应含节点 id 与字段名，实际: %s", msg)
	}
	if strings.Contains(msg, "secret-raw-value") {
		t.Errorf("错误不得回显原始抽取值（I-5），实际: %s", msg)
	}
}

// Scenario:「输出按顶层 schema 汇总」——output_schema properties 声明
// {items,total}，产出只含声明键且结构与声明一致（未声明的 noise 被滤除）。
func TestOutputsSummarizedByTopLevelSchema(t *testing.T) {
	fake := newFakeClient()
	fake.snapshotFunc = axListSnapshot(2)
	fake.extractFunc = func(req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
		w := parseWire(t, req.GetSchema())
		if _, ok := w.Fields["total"]; ok {
			return extractJSON(`{"total":3,"noise":"不该出现在产出"}`), nil
		}
		b, _ := json.Marshal(map[string]any{"title": "item-" + w.Scope})
		return extractJSON(string(b)), nil
	}

	pkg := &skillpkg.SkillPackage{
		IO: skillpkg.IO{
			OutputSchema: map[string]any{"properties": map[string]any{
				"items": map[string]any{"type": "array"},
				"total": map[string]any{"type": "number"},
			}},
		},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {Type: skillpkg.NodeLoop, Intent: "遍历结果卡片",
					Over:      &skillpkg.IterSource{Kind: skillpkg.LocatorAX, Value: "role=listitem in role=list[结果]"},
					As:        "card",
					BodyEntry: "n2", CollectInto: "output.items", Next: "n3"},
				"n2": {Type: skillpkg.NodeExtract, Intent: "抽取卡片标题", Scope: "${card}",
					Schema: map[string]skillpkg.ExtractField{
						"title": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorAX, Value: "role=heading"}, Type: "string"},
					},
					Next: skillpkg.NextLoopBack},
				"n3": {Type: skillpkg.NodeExtract, Intent: "抽取汇总计数",
					Schema: map[string]skillpkg.ExtractField{
						"total": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".total"}, Type: "number"},
						"noise": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".noise"}, Type: "string"},
					},
					Next: skillpkg.NextDone},
			},
		},
	}

	res := runPkg(t, fake, pkg, nil)

	if len(res.Outputs) != 2 {
		t.Errorf("产出应只含声明键 {items,total}，实际 %#v", res.Outputs)
	}
	if _, ok := res.Outputs["noise"]; ok {
		t.Error("未声明的 noise 不得出现在汇总产出")
	}
	if v, ok := res.Outputs["total"].(float64); !ok || v != 3 {
		t.Errorf("total 应为 float64(3)，实际 %#v", res.Outputs["total"])
	}
	items, ok := res.Outputs["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("items 应为 2 项列表，实际 %#v", res.Outputs["items"])
	}
	for i, want := range []string{"item-ref=1", "item-ref=2"} {
		m, _ := items[i].(map[string]any)
		if m["title"] != want {
			t.Errorf("items[%d].title 应为 %q，实际 %#v", i, want, m["title"])
		}
	}
}
