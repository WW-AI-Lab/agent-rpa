// normalize_test.go 覆盖 spec「cognition strategy 规范取值集合与别名归一」
// 「非法与未知取值处理」全部 cognition 方向 scenario（任务 1.3）。
package locator

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// normMustSingle 归一化单候选束并断言恰好产出一个定位器。
func normMustSingle(t *testing.T, c StrategyCandidate) skillpkg.Locator {
	t.Helper()
	out, report, err := NormalizeCandidates([]StrategyCandidate{c})
	if err != nil {
		t.Fatalf("NormalizeCandidates(%+v) 意外失败: %v", c, err)
	}
	if len(report.Rejected) != 0 {
		t.Fatalf("意外剔除: %+v", report.Rejected)
	}
	if len(out) != 1 {
		t.Fatalf("产出数 = %d, want 1", len(out))
	}
	return out[0]
}

// TestNormAriaAliasToAX 覆盖 spec「aria 别名归一为 ax」scenario。
func TestNormAriaAliasToAX(t *testing.T) {
	got := normMustSingle(t, StrategyCandidate{Strategy: "ARIA", Value: "role=button,name~=提交", Confidence: 0.8})
	want := skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: "role=button,name~=提交", Rank: 0.8}
	if got != want {
		t.Errorf("归一化 = %+v, want %+v", got, want)
	}
}

// TestNormCanonicalRoundTripAllKinds 覆盖 spec「规范值往返无损」scenario：
// 六 kind（rank ∈ (0,1]）经 ToStrategyCandidate → NormalizeCandidates 逐字段还原。
func TestNormCanonicalRoundTripAllKinds(t *testing.T) {
	for i, kind := range AllKinds {
		in := skillpkg.Locator{Kind: kind, Value: "expr-" + string(kind), Rank: 0.1 + 0.15*float64(i)}
		sc, err := ToStrategyCandidate(in)
		if err != nil {
			t.Fatalf("ToStrategyCandidate(%+v) 失败: %v", in, err)
		}
		if sc.Strategy != string(kind) {
			t.Errorf("strategy = %q, want 规范值 %q", sc.Strategy, string(kind))
		}
		if sc.Confidence != in.Rank {
			t.Errorf("confidence = %v, want rank %v", sc.Confidence, in.Rank)
		}
		got := normMustSingle(t, sc)
		if got != in {
			t.Errorf("kind %s 往返失真: got %+v, want %+v", kind, got, in)
		}
	}
}

// TestNormConfidenceDefaultTakesPrior 覆盖 spec「confidence 缺省时 rank 取梯度先验」scenario。
func TestNormConfidenceDefaultTakesPrior(t *testing.T) {
	got := normMustSingle(t, StrategyCandidate{Strategy: "attr", Value: "[data-testid=submit]"})
	want := mustPrior(t, skillpkg.LocatorAttr)
	if got.Rank != want {
		t.Errorf("rank = %v, want attr 先验 %v", got.Rank, want)
	}
	if got.Kind != skillpkg.LocatorAttr || got.Value != "[data-testid=submit]" {
		t.Errorf("kind/value 失真: %+v", got)
	}
}

// TestNormUnknownStrategyRejectedWithReport 覆盖 spec「未知 strategy 剔除并结构化报告」scenario。
func TestNormUnknownStrategyRejectedWithReport(t *testing.T) {
	out, report, err := NormalizeCandidates([]StrategyCandidate{
		{Strategy: "vision-llm", Value: "screenshot-region", Confidence: 0.6},
		{Strategy: "css", Value: "button[type=submit]", Confidence: 0.7},
	})
	if err != nil {
		t.Fatalf("存在合法候选时不应整束失败: %v", err)
	}
	if len(out) != 1 || out[0].Kind != skillpkg.LocatorCSS || out[0].Rank != 0.7 {
		t.Errorf("css 候选未正常归一: %+v", out)
	}
	if len(report.Rejected) != 1 {
		t.Fatalf("剔除数 = %d, want 1", len(report.Rejected))
	}
	rej := report.Rejected[0]
	if rej.Index != 0 || rej.Strategy != "vision-llm" || rej.Value != "screenshot-region" {
		t.Errorf("报告缺失原始值或位置: %+v", rej)
	}
	if !strings.HasPrefix(rej.Reason, RejectReasonUnknownStrategy) {
		t.Errorf("Reason = %q, want 前缀 %q", rej.Reason, RejectReasonUnknownStrategy)
	}
}

// TestNormAllInvalidReturnsEmptyBundleError 覆盖 spec「全部候选非法时返回错误」scenario，
// 含空输入的同语义处理。
func TestNormAllInvalidReturnsEmptyBundleError(t *testing.T) {
	out, report, err := NormalizeCandidates([]StrategyCandidate{
		{Strategy: "vision-llm", Value: "a"},
		{Strategy: "quantum", Value: "b"},
	})
	var ee *EmptyBundleError
	if !errors.As(err, &ee) {
		t.Fatalf("err = %v, want *EmptyBundleError", err)
	}
	if out != nil {
		t.Errorf("全部剔除时产出应为 nil, got %+v", out)
	}
	if len(report.Rejected) != 2 || len(ee.Report.Rejected) != 2 {
		t.Errorf("报告应含全部 2 条剔除: report=%d, err.Report=%d", len(report.Rejected), len(ee.Report.Rejected))
	}

	_, report, err = NormalizeCandidates(nil)
	if !errors.As(err, &ee) {
		t.Fatalf("空输入: err = %v, want *EmptyBundleError", err)
	}
	if report == nil {
		t.Error("空输入也必须返回报告")
	}
}

// TestNormCaseAndWhitespaceInsensitive 守护 spec：归一化忽略大小写与首尾空白。
func TestNormCaseAndWhitespaceInsensitive(t *testing.T) {
	cases := map[string]skillpkg.LocatorKind{
		" Text ":      skillpkg.LocatorText,
		"XPATH":       skillpkg.LocatorXPath,
		"  ARIA":      skillpkg.LocatorAX,
		"Semantic ":   skillpkg.LocatorAX,
		"Data-TestId": skillpkg.LocatorAttr,
		"\ttestid\n":  skillpkg.LocatorAttr,
	}
	for strategy, wantKind := range cases {
		got := normMustSingle(t, StrategyCandidate{Strategy: strategy, Value: "v", Confidence: 0.5})
		if got.Kind != wantKind {
			t.Errorf("strategy %q 归一为 %s, want %s", strategy, got.Kind, wantKind)
		}
	}
}

// TestNormRejectInvalidConfidence 守护 NaN/负 confidence 剔除并报告的语义。
func TestNormRejectInvalidConfidence(t *testing.T) {
	out, report, err := NormalizeCandidates([]StrategyCandidate{
		{Strategy: "css", Value: "nan", Confidence: math.NaN()},
		{Strategy: "css", Value: "neg", Confidence: -0.2},
		{Strategy: "css", Value: "ok", Confidence: 0.5},
	})
	if err != nil {
		t.Fatalf("存在合法候选时不应整束失败: %v", err)
	}
	if len(out) != 1 || out[0].Value != "ok" {
		t.Errorf("仅 ok 候选应存活: %+v", out)
	}
	if len(report.Rejected) != 2 {
		t.Fatalf("剔除数 = %d, want 2", len(report.Rejected))
	}
	for i, wantValue := range []string{"nan", "neg"} {
		rej := report.Rejected[i]
		if rej.Index != i || rej.Value != wantValue {
			t.Errorf("剔除 %d 位置/值失真: %+v", i, rej)
		}
		if !strings.HasPrefix(rej.Reason, RejectReasonInvalidConfidence) {
			t.Errorf("Reason = %q, want 前缀 %q", rej.Reason, RejectReasonInvalidConfidence)
		}
	}
}

// TestNormTruncateConfidenceAboveOne 守护 >1 截断为 1（不剔除、不报错）。
func TestNormTruncateConfidenceAboveOne(t *testing.T) {
	got := normMustSingle(t, StrategyCandidate{Strategy: "css", Value: "v", Confidence: 1.5})
	if got.Rank != 1 {
		t.Errorf("rank = %v, want 1", got.Rank)
	}
}

// TestNormPreservesOrderValueAndScope 守护输出保持输入顺序、value 原样、Scope 恒空。
func TestNormPreservesOrderValueAndScope(t *testing.T) {
	out, _, err := NormalizeCandidates([]StrategyCandidate{
		{Strategy: "text", Value: "  搜索按钮  ", Confidence: 0.3},
		{Strategy: "aria", Value: "role=button", Confidence: 0.9},
	})
	if err != nil {
		t.Fatalf("NormalizeCandidates 失败: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("产出数 = %d, want 2", len(out))
	}
	// 顺序保持输入位置（即便第二个 rank 更高），value 首尾空白原样不动。
	if out[0].Kind != skillpkg.LocatorText || out[0].Value != "  搜索按钮  " {
		t.Errorf("位置 0 失真: %+v", out[0])
	}
	if out[1].Kind != skillpkg.LocatorAX {
		t.Errorf("位置 1 失真: %+v", out[1])
	}
	for i, l := range out {
		if l.Scope != "" {
			t.Errorf("位置 %d Scope = %q, want 恒空", i, l.Scope)
		}
	}
}

// TestNormToStrategyCandidateErrors 守护 skillpkg → cognition 方向的结构化拒绝：
// 未知 kind 与未消解 scope。
func TestNormToStrategyCandidateErrors(t *testing.T) {
	_, err := ToStrategyCandidate(skillpkg.Locator{Kind: skillpkg.LocatorKind("magic"), Value: "v", Rank: 0.5})
	var ke *UnknownKindError
	if !errors.As(err, &ke) {
		t.Fatalf("未知 kind: err = %v, want *UnknownKindError", err)
	}

	_, err = ToStrategyCandidate(skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "v", Rank: 0.5, Scope: "n1"})
	var se *ScopeNotResolvedError
	if !errors.As(err, &se) {
		t.Fatalf("未消解 scope: err = %v, want *ScopeNotResolvedError", err)
	}
	if se.Scope != "n1" {
		t.Errorf("Scope = %q, want %q", se.Scope, "n1")
	}
}
