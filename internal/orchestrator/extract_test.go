// extract_test.go 覆盖 explore spec《extract 原语》两个 scenario（0 LLM 的
// 静态守护见 boundary_test.go）。
package orchestrator

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Scenario《按 schema 抽取结构化数据》：返回符合 schema 的结构化数据，
// 字段定位与 schema 进录制上下文，非空字段产 nonempty 断言候选。
func TestExtractReturnsDataAndRecordsSchema(t *testing.T) {
	node := newFakeNode()
	node.extractJSON = `{"title":"机械键盘 87 键","price":"¥399","coupon":""}`
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	schema := map[string]skillpkg.ExtractField{
		"title":  {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".item-title"}, Type: "string"},
		"price":  {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".item-price"}, Type: "string", Regex: `¥[\d.]+`},
		"coupon": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".coupon"}, Type: "string"},
	}
	res, err := svc.Extract(context.Background(), runID, ExtractCallRequest{
		Intent: "抽取首个商品的标题与价格",
		Schema: schema,
		Scope:  "#results > li:first-child",
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}

	objectData, ok := res.Data.(map[string]any)
	if !ok || objectData["title"] != "机械键盘 87 键" || objectData["price"] != "¥399" {
		t.Errorf("结构化数据异常: %+v", res.Data)
	}

	// schema（含 scope 与字段定位）确定性下发给驱动。
	if len(node.extractReqs) != 1 {
		t.Fatalf("Extract 调用次数 = %d, want 1", len(node.extractReqs))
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
		} `json:"fields"`
	}
	if err := json.Unmarshal([]byte(node.extractReqs[0].GetSchema()), &wire); err != nil {
		t.Fatalf("下发的 schema 不是合法 JSON: %v", err)
	}
	if wire.Version != "1" || wire.Type != "object" || wire.Scope != "#results > li:first-child" ||
		wire.Fields["title"].Scope != ".item-title" || !wire.Fields["title"].Text ||
		wire.Fields["price"].Regex != `¥[\d.]+` {
		t.Errorf("下发 schema 与调用方 schema 不一致: %+v", wire)
	}

	// 录制条目：语义 extract + schema + 排序后的字段名 + 非空断言候选。
	trace, _ := store.Get(runID)
	entries := trace.Entries()
	if len(entries) != 1 {
		t.Fatalf("录制条目数 = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Action != recorder.ActionExtract || e.Intent != "抽取首个商品的标题与价格" {
		t.Errorf("语义类型/意图异常: %+v", e)
	}
	if !reflect.DeepEqual(e.ExtractSchema, schema) {
		t.Errorf("录制的 schema 与调用方不一致: %+v", e.ExtractSchema)
	}
	if want := []string{"coupon", "price", "title"}; !reflect.DeepEqual(e.OutputFields, want) {
		t.Errorf("OutputFields = %v, want 排序后的 %v", e.OutputFields, want)
	}
	// coupon 为空串，不产 nonempty 断言；title/price 非空各产一条。
	var nonemptyFields []string
	for _, a := range e.Assertions {
		if a.Kind != skillpkg.AssertNonempty {
			t.Errorf("extract 断言候选 kind 异常: %+v", a)
		}
		nonemptyFields = append(nonemptyFields, a.Expr)
	}
	if want := []string{"price", "title"}; !reflect.DeepEqual(nonemptyFields, want) {
		t.Errorf("nonempty 断言字段 = %v, want %v", nonemptyFields, want)
	}
	if e.ExtractResultType != "object" || e.ExtractScope != "#results > li:first-child" ||
		e.ExtractSnapshotID == "" || e.ExtractEpoch == 0 || len(e.ExtractProvenance) != 3 {
		t.Errorf("抽取 snapshot/provenance 录制不完整: %+v", e)
	}
}

func TestExtractListDSLAndProvenance(t *testing.T) {
	node := newFakeNode()
	node.extractJSON = `[{"title":"Widget","price":12.5,"href":"/p/1"}]`
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	res, err := svc.Extract(context.Background(), runID, ExtractCallRequest{
		Intent: "抽取商品列表", ResultType: "list", Scope: ".card",
		Schema: map[string]skillpkg.ExtractField{
			"title": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".title"}, Type: "string", Required: true},
			"price": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".price"}, Type: "number", Regex: `([0-9.]+)`, Required: true},
			"href":  {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: "a"}, Type: "string", Attr: "href", Required: true},
		},
	})
	if err != nil {
		t.Fatalf("Extract(list): %v", err)
	}
	items, ok := res.Data.([]any)
	if !ok || len(items) != 1 || len(res.Provenance) != 3 || res.TokenCost != 0 {
		t.Fatalf("列表抽取结果不完整: %+v", res)
	}

	var wire struct {
		Version string `json:"version"`
		Type    string `json:"type"`
		Scope   string `json:"scope"`
		Items   struct {
			Type   string `json:"type"`
			Fields map[string]struct {
				Type      string `json:"type"`
				Scope     string `json:"scope"`
				Text      bool   `json:"text"`
				Attribute string `json:"attribute"`
				Required  bool   `json:"required"`
			} `json:"fields"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(node.extractReqs[0].GetSchema()), &wire); err != nil {
		t.Fatalf("解析 list DSL: %v", err)
	}
	if wire.Version != "1" || wire.Type != "list" || wire.Scope != ".card" || wire.Items.Type != "object" ||
		wire.Items.Fields["href"].Attribute != "href" || !wire.Items.Fields["price"].Text ||
		!wire.Items.Fields["title"].Required {
		t.Fatalf("list DSL 投影失真: %+v", wire)
	}
	entry := storeMustEntry(t, store, runID)
	if entry.ExtractResultType != "list" || entry.ExtractSnapshotID == "" || len(entry.ExtractProvenance) != 3 {
		t.Fatalf("list provenance 未进录制: %+v", entry)
	}
}

func storeMustEntry(t *testing.T, store *recorder.Store, runID string) recorder.Entry {
	t.Helper()
	trace, ok := store.Get(runID)
	if !ok || len(trace.Entries()) != 1 {
		t.Fatalf("run %s 缺录制条目", runID)
	}
	return trace.Entries()[0]
}

// 空 schema 拒绝且不触碰浏览器；step_id 可由调用方显式指定。
func TestExtractValidatesSchemaAndHonorsStepID(t *testing.T) {
	node := newFakeNode()
	node.extractJSON = `{"total":"42"}`
	svc, store := newTestService(t, node, &stubCrystallizer{})
	runID := mustCreateRun(t, svc)

	if _, err := svc.Extract(context.Background(), runID, ExtractCallRequest{Intent: "无 schema"}); err == nil {
		t.Error("空 schema 应被拒绝")
	}
	if len(node.extractReqs) != 0 {
		t.Error("被拒的 extract 不应触达驱动")
	}

	res, err := svc.Extract(context.Background(), runID, ExtractCallRequest{
		StepID: "extract-total",
		Intent: "抽取结果总数",
		Schema: map[string]skillpkg.ExtractField{
			"total": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".total"}, Type: "number"},
		},
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.StepID != "extract-total" {
		t.Errorf("step_id = %q, want extract-total", res.StepID)
	}
	trace, _ := store.Get(runID)
	if entries := trace.Entries(); len(entries) != 1 || entries[0].StepID != "extract-total" {
		t.Errorf("录制条目 step_id 异常: %+v", entries)
	}
}
