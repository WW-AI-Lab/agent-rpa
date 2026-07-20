package skillpkg

// 契约测试（设计 D1）：JSON Schema 是规范源，Go 类型与其一致性由本文件守护。
// 蓝图 07 §2 示例包必须同时通过 schema 校验与 Go 反序列化往返。

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

func compileSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	schemaDoc, err := jsonschema.UnmarshalJSON(bytes.NewReader(SchemaJSON))
	if err != nil {
		t.Fatalf("embedded schema is not valid JSON: %v", err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(SchemaURL, schemaDoc); err != nil {
		t.Fatalf("add schema resource: %v", err)
	}
	schema, err := c.Compile(SchemaURL)
	if err != nil {
		t.Fatalf("embedded schema does not compile (draft 2020-12): %v", err)
	}
	return schema
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	doc, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read testdata %s: %v", name, err)
	}
	return doc
}

// 任务 1.2 完成标准：蓝图 07 §2 示例包通过 schema 校验。
func TestBlueprintExamplePassesSchema(t *testing.T) {
	schema := compileSchema(t)
	doc := readTestdata(t, "blueprint-example.json")
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(doc))
	if err != nil {
		t.Fatalf("example is not valid JSON: %v", err)
	}
	if err := schema.Validate(inst); err != nil {
		t.Fatalf("blueprint example rejected by schema:\n%v", err)
	}
}

// 任务 1.3 完成标准：示例包可无损反序列化/序列化往返。
// 往返判据：Go 类型 marshal 后与原文档在 JSON 语义上等价（键序无关）。
func TestBlueprintExampleRoundTrip(t *testing.T) {
	doc := readTestdata(t, "blueprint-example.json")

	pkg, err := Parse(doc)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	out, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var want, got any
	if err := json.Unmarshal(doc, &want); err != nil {
		t.Fatalf("unmarshal original: %v", err)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal round-tripped: %v", err)
	}
	assertJSONEqual(t, "", want, got)
}

func TestSemanticSelectAndScrollArgsPassSchemaAndRoundTrip(t *testing.T) {
	doc := []byte(`{
		"manifest":{"skill_ref":"safe-actions@example.com","version":"1.0.0","site":"example.com","name":"safe-actions","description":"semantic actions","when_to_use":"test","status":"draft"},
		"io":{"inputs":{"choice":{"type":"string","required":true}},"secrets":[],"output_schema":{}},
		"action_graph":{"entry":"select","nodes":{
			"select":{"type":"select","intent":"select by value","next":"scroll","target_locators":[{"kind":"ax","value":"role=combobox","rank":1},{"kind":"css","value":"#sort","rank":0.9}],"args":{"select":{"value":"${inputs.choice}"},"wait_policy":"networkidle","timeout_ms":1500,"require_focus":true},"assertions":[{"kind":"value_equals","expr":"${inputs.choice}"}]},
			"scroll":{"type":"scroll","intent":"read results","next":"done","target_locators":[{"kind":"ax","value":"role=list","rank":1},{"kind":"css","value":"#results","rank":0.9}],"args":{"scroll":{"direction":"down","distance":1200,"unit":"css_pixel","container":"#results","scroll_into_view_target":"#last","reading_intent":true}},"assertions":[{"kind":"element_visible","expr":"#last"}]}
		}},
		"provenance":{"explored_by":{"model":"test","at":"2026-07-20T00:00:00Z"}}
	}`)
	schema := compileSchema(t)
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(inst); err != nil {
		t.Fatalf("semantic action args rejected by schema: %v", err)
	}
	p, err := Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	selectNode := p.ActionGraph.Nodes["select"]
	if selectNode.Args == nil || selectNode.Args.Select == nil || selectNode.Args.Select.Value == nil || *selectNode.Args.Select.Value != "${inputs.choice}" {
		t.Fatalf("select value 语义丢失: %+v", selectNode.Args)
	}
	scrollNode := p.ActionGraph.Nodes["scroll"]
	if scrollNode.Args == nil || scrollNode.Args.Scroll == nil || scrollNode.Args.Scroll.Distance == nil || *scrollNode.Args.Scroll.Distance != 1200 || !scrollNode.Args.Scroll.ReadingIntent {
		t.Fatalf("scroll 语义丢失: %+v", scrollNode.Args)
	}
}

func TestSemanticSelectRejectsAmbiguousSelector(t *testing.T) {
	doc := readTestdata(t, "blueprint-example.json")
	var raw map[string]any
	if err := json.Unmarshal(doc, &raw); err != nil {
		t.Fatal(err)
	}
	graph := raw["action_graph"].(map[string]any)
	nodes := graph["nodes"].(map[string]any)
	node := nodes["n2"].(map[string]any)
	node["type"] = "select"
	node["args"] = map[string]any{"select": map[string]any{"value": "x", "label": "X"}}
	mutated, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(mutated))
	if err != nil {
		t.Fatal(err)
	}
	if err := compileSchema(t).Validate(inst); err == nil {
		t.Fatal("value/label 歧义 select 未被 schema 拒绝")
	}
}

// assertJSONEqual 逐路径比较，数值按 float64 语义比较（json.Number 与 float 等价）。
func assertJSONEqual(t *testing.T, path string, want, got any) {
	t.Helper()
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			t.Errorf("%s: want object, got %T", path, got)
			return
		}
		for k, wv := range w {
			gv, ok := g[k]
			if !ok {
				t.Errorf("%s/%s: missing in round-trip output", path, k)
				continue
			}
			assertJSONEqual(t, path+"/"+k, wv, gv)
		}
		for k := range g {
			if _, ok := w[k]; !ok {
				t.Errorf("%s/%s: extra field in round-trip output", path, k)
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok {
			t.Errorf("%s: want array, got %T", path, got)
			return
		}
		if len(w) != len(g) {
			t.Errorf("%s: array length %d != %d", path, len(w), len(g))
			return
		}
		for i := range w {
			assertJSONEqual(t, path+"/"+itoa(i), w[i], g[i])
		}
	case float64:
		g, ok := got.(float64)
		if !ok || g != w {
			t.Errorf("%s: want %v, got %v", path, want, got)
		}
	default:
		if want != got {
			t.Errorf("%s: want %v (%T), got %v (%T)", path, want, want, got, got)
		}
	}
}

func itoa(i int) string {
	return string(rune('0' + i%10))
}
