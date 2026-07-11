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
