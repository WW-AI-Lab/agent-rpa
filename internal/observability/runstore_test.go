package observability

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

var t0 = time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)

func openTestRunStore(t *testing.T, redact func(string) string) *RunStore {
	t.Helper()
	store, err := OpenRunStore(":memory:", redact)
	if err != nil {
		t.Fatalf("OpenRunStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// TestTraceRoundTrip 覆盖 spec「动作级 Trace 可回看」：每步定位器命中/
// 耗时/断言结果写入后按 run_id 完整回查，顺序与内容一致。
func TestTraceRoundTrip(t *testing.T) {
	store := openTestRunStore(t, nil)
	ctx := context.Background()

	// 数据形状对齐 interpreter.NodeRecord：经 StepFromNodeRecord 转换。
	rec := interpreter.NodeRecord{
		NodeID: "n1",
		Type:   skillpkg.NodeType("click"),
		Intent: "点击登录按钮",
		LocatorAttempts: []interpreter.LocatorAttempt{
			{Kind: skillpkg.LocatorKind("css"), Value: "#login", Rank: 0.9, Hit: false},
			{Kind: skillpkg.LocatorKind("ax"), Value: "button 登录", Rank: 0.8, Hit: true},
		},
		Assertions: []interpreter.AssertionOutcome{
			{Kind: skillpkg.AssertionKind("url_matches"), Expr: "https://example.com/home", Passed: true, OnFail: skillpkg.OnFail("heal")},
		},
		Status: interpreter.NodeStatusOK,
	}
	step1 := StepFromNodeRecord(rec)
	step1.Duration = 350 * time.Millisecond
	step1.ArtifactURI = "artifact://run_r1/step0.png"

	step2 := StepTrace{
		NodeID: "n2", Type: "extract", Intent: "抽取订单号",
		Status: string(interpreter.NodeStatusFailed), Duration: 120 * time.Millisecond,
	}

	if err := store.SaveTrace(ctx, "r1", []StepTrace{step1, step2}); err != nil {
		t.Fatalf("SaveTrace: %v", err)
	}

	got, err := store.Trace(ctx, "r1")
	if err != nil {
		t.Fatalf("Trace: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("步数 = %d, 期望 2", len(got))
	}
	if got[0].NodeID != "n1" || got[0].Duration != 350*time.Millisecond ||
		got[0].ArtifactURI != "artifact://run_r1/step0.png" {
		t.Fatalf("step1 基本字段不一致: %+v", got[0])
	}
	if len(got[0].LocatorAttempts) != 2 {
		t.Fatalf("定位尝试数 = %d, 期望 2", len(got[0].LocatorAttempts))
	}
	if !got[0].LocatorAttempts[1].Hit || got[0].LocatorAttempts[1].Kind != "ax" {
		t.Fatalf("定位命中记录不一致: %+v", got[0].LocatorAttempts[1])
	}
	if len(got[0].Assertions) != 1 || !got[0].Assertions[0].Passed ||
		got[0].Assertions[0].Kind != "url_matches" {
		t.Fatalf("断言结果不一致: %+v", got[0].Assertions)
	}
	if got[1].NodeID != "n2" || got[1].Status != "failed" {
		t.Fatalf("step2 不一致: %+v", got[1])
	}

	// 其它 run_id 查不到本 Run 的留痕（按 run_id 关联）。
	other, err := store.Trace(ctx, "r2")
	if err != nil {
		t.Fatalf("Trace(r2): %v", err)
	}
	if len(other) != 0 {
		t.Fatalf("r2 不应有留痕: %+v", other)
	}
}

// TestNetworkSummarySanitized 覆盖 spec「网络摘要默认脱敏」：输入含敏感
// header、body 与带 token 查询串的 URL，落库只见域/状态码等元数据。
func TestNetworkSummarySanitized(t *testing.T) {
	store := openTestRunStore(t, nil)
	ctx := context.Background()

	err := store.RecordNetwork(ctx, "r1", NetworkEvent{
		URL:        "https://api.example.com/v1/login?session_token=hunter2-secret",
		Method:     "post",
		StatusCode: 201,
		Duration:   80 * time.Millisecond,
		At:         t0,
		RequestHeaders: map[string]string{
			"Authorization": "Bearer hunter2-secret",
			"Cookie":        "sid=hunter2-secret",
		},
		RequestBody:  []byte(`{"password":"hunter2-secret"}`),
		ResponseBody: []byte(`{"token":"hunter2-secret"}`),
	})
	if err != nil {
		t.Fatalf("RecordNetwork: %v", err)
	}

	sums, err := store.NetworkSummaries(ctx, "r1")
	if err != nil {
		t.Fatalf("NetworkSummaries: %v", err)
	}
	if len(sums) != 1 {
		t.Fatalf("摘要数 = %d, 期望 1", len(sums))
	}
	if sums[0].Domain != "api.example.com" || sums[0].Method != "POST" || sums[0].StatusCode != 201 {
		t.Fatalf("元数据不一致: %+v", sums[0])
	}

	// 否定用例：整库任何表任何列都不得出现敏感载荷（I-5）。
	assertDBFreeOf(t, store, "hunter2-secret")
	assertDBFreeOf(t, store, "Bearer")
	assertDBFreeOf(t, store, "password")
}

// TestTraceRedactGate 覆盖「全部出口过脱敏闸」：注入 Redact 后，intent/
// 定位器值/断言表达中的机密明文落库前被替换为占位。
func TestTraceRedactGate(t *testing.T) {
	redact := func(s string) string {
		return strings.ReplaceAll(s, "hunter2-secret", "%vault:ecom.login%")
	}
	store := openTestRunStore(t, redact)
	ctx := context.Background()

	step := StepTrace{
		NodeID: "n1", Type: "type", Status: "ok",
		Intent: "输入密码 hunter2-secret",
		LocatorAttempts: []StepLocatorAttempt{
			{Kind: "css", Value: "input[value='hunter2-secret']", Hit: true},
		},
		Assertions: []StepAssertion{
			{Kind: "text_contains", Expr: "欢迎 hunter2-secret", Passed: true},
		},
	}
	if err := store.SaveTrace(ctx, "r1", []StepTrace{step}); err != nil {
		t.Fatalf("SaveTrace: %v", err)
	}

	got, err := store.Trace(ctx, "r1")
	if err != nil {
		t.Fatalf("Trace: %v", err)
	}
	if !strings.Contains(got[0].Intent, "%vault:ecom.login%") {
		t.Fatalf("intent 未过脱敏闸: %q", got[0].Intent)
	}
	if !strings.Contains(got[0].LocatorAttempts[0].Value, "%vault:ecom.login%") {
		t.Fatalf("定位器值未过脱敏闸: %q", got[0].LocatorAttempts[0].Value)
	}
	if !strings.Contains(got[0].Assertions[0].Expr, "%vault:ecom.login%") {
		t.Fatalf("断言表达未过脱敏闸: %q", got[0].Assertions[0].Expr)
	}
	assertDBFreeOf(t, store, "hunter2-secret")
}

// assertDBFreeOf 全库扫描否定断言：任何 observability 自有表的文本列不含
// 给定明文（脱敏否定用例的机器强制形态）。
func assertDBFreeOf(t *testing.T, store *RunStore, plaintext string) {
	t.Helper()
	tables := map[string][]string{
		"obs_step_trace":      {"node_id", "node_type", "intent", "status", "locator_attempts", "assertions", "artifact_uri"},
		"obs_network_summary": {"domain", "method", "at"},
		"obs_run_metric":      {"run_id", "skill_ref", "mode", "status", "at"},
	}
	for table, cols := range tables {
		for _, col := range cols {
			rows, err := store.db.Query(`SELECT ` + col + ` FROM ` + table)
			if err != nil {
				t.Fatalf("扫描 %s.%s: %v", table, col, err)
			}
			for rows.Next() {
				var v string
				if err := rows.Scan(&v); err != nil {
					rows.Close()
					t.Fatalf("scan %s.%s: %v", table, col, err)
				}
				if strings.Contains(v, plaintext) {
					rows.Close()
					t.Fatalf("%s.%s 泄漏明文 %q: %q", table, col, plaintext, v)
				}
			}
			rows.Close()
		}
	}
}
