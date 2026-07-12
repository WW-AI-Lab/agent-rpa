// mapping_proto_test.go 覆盖 spec「定位器统一模型与三方映射」「text 种类的 proto 映射」
// 「非法与未知取值处理」全部 proto 方向 scenario（任务 1.2）。
package locator

import (
	"errors"
	"math"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// mapMustToProto 是正向映射的失败即终止辅助。
func mapMustToProto(t *testing.T, l skillpkg.Locator) *browsernode.Locator {
	t.Helper()
	pl, err := ToProtoLocator(l)
	if err != nil {
		t.Fatalf("ToProtoLocator(%+v) 意外失败: %v", l, err)
	}
	return pl
}

// mapMustFromProto 是逆向映射的失败即终止辅助。
func mapMustFromProto(t *testing.T, pl *browsernode.Locator) skillpkg.Locator {
	t.Helper()
	l, err := FromProtoLocator(pl)
	if err != nil {
		t.Fatalf("FromProtoLocator(%+v) 意外失败: %v", pl, err)
	}
	return l
}

// mapSampleLocators 返回六 kind 各一条合法定位器（value 取各 kind 代表性表达式）。
func mapSampleLocators() []skillpkg.Locator {
	return []skillpkg.Locator{
		{Kind: skillpkg.LocatorAX, Value: "role=button,name~=搜索", Rank: 0.9},
		{Kind: skillpkg.LocatorAttr, Value: "[data-testid=submit]", Rank: 0.85},
		{Kind: skillpkg.LocatorCSS, Value: "button[type=submit]", Rank: 0.7},
		{Kind: skillpkg.LocatorXPath, Value: "//button[@type='submit']", Rank: 0.65},
		{Kind: skillpkg.LocatorVisual, Value: "anchor=logo,dx=12,dy=40", Rank: 0.5},
		{Kind: skillpkg.LocatorText, Value: "搜索", Rank: 0.3},
	}
}

// TestMapAxToProtoLocator 覆盖 spec「skillpkg 定位器映射为 proto Locator」scenario。
func TestMapAxToProtoLocator(t *testing.T) {
	pl := mapMustToProto(t, skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: "role=button,name~=搜索", Rank: 0.9})
	if pl.GetModality() != browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC {
		t.Errorf("modality = %v, want SEMANTIC", pl.GetModality())
	}
	if pl.GetValue() != "role=button,name~=搜索" {
		t.Errorf("value = %q, want 不变", pl.GetValue())
	}
	if pl.GetConfidence() != 0.9 {
		t.Errorf("confidence = %v, want 0.9", pl.GetConfidence())
	}
}

// TestMapRoundTripAllKinds 覆盖 spec「映射往返无损」scenario：
// 六 kind 的 (kind, value, rank) 三元组逐字段还原。
func TestMapRoundTripAllKinds(t *testing.T) {
	for _, in := range mapSampleLocators() {
		got := mapMustFromProto(t, mapMustToProto(t, in))
		if got != in {
			t.Errorf("kind %s 往返失真: got %+v, want %+v", in.Kind, got, in)
		}
	}
}

// TestMapTextForwardPrefix 覆盖 spec「text 定位器正映射带前缀」scenario。
func TestMapTextForwardPrefix(t *testing.T) {
	pl := mapMustToProto(t, skillpkg.Locator{Kind: skillpkg.LocatorText, Value: "搜索", Rank: 0.3})
	if pl.GetModality() != browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC {
		t.Errorf("modality = %v, want SEMANTIC", pl.GetModality())
	}
	if pl.GetValue() != "text=搜索" {
		t.Errorf("value = %q, want %q", pl.GetValue(), "text=搜索")
	}
	if pl.GetConfidence() != 0.3 {
		t.Errorf("confidence = %v, want 0.3", pl.GetConfidence())
	}
}

// TestMapTextReverseStripPrefix 覆盖 spec「text 定位器逆映射恢复」scenario：
// 剥离前缀且不误判为 ax。
func TestMapTextReverseStripPrefix(t *testing.T) {
	got := mapMustFromProto(t, &browsernode.Locator{
		Modality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
		Value:      "text=搜索",
		Confidence: 0.3,
	})
	want := skillpkg.Locator{Kind: skillpkg.LocatorText, Value: "搜索", Rank: 0.3}
	if got != want {
		t.Errorf("逆映射 = %+v, want %+v", got, want)
	}
}

// TestMapSemanticWithoutPrefixIsAX 覆盖 spec「ax 逆映射不受前缀规则影响」scenario。
func TestMapSemanticWithoutPrefixIsAX(t *testing.T) {
	got := mapMustFromProto(t, &browsernode.Locator{
		Modality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
		Value:      "role=button,name~=搜索",
		Confidence: 0.9,
	})
	want := skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: "role=button,name~=搜索", Rank: 0.9}
	if got != want {
		t.Errorf("逆映射 = %+v, want %+v", got, want)
	}
}

// TestMapRejectUnspecifiedModality 覆盖 spec「UNSPECIFIED 模态被拒绝」scenario。
func TestMapRejectUnspecifiedModality(t *testing.T) {
	_, err := FromProtoLocator(&browsernode.Locator{
		Modality: browsernode.LocatorModality_LOCATOR_MODALITY_UNSPECIFIED,
		Value:    "x",
	})
	var me *InvalidModalityError
	if !errors.As(err, &me) {
		t.Fatalf("err = %v, want *InvalidModalityError", err)
	}
	if me.Modality != 0 {
		t.Errorf("Modality = %d, want 0", me.Modality)
	}
}

// TestMapRejectOutOfRangeModality 守护越界枚举值的显式拒绝（穷举映射不猜测）。
func TestMapRejectOutOfRangeModality(t *testing.T) {
	_, err := FromProtoLocator(&browsernode.Locator{
		Modality: browsernode.LocatorModality(99),
		Value:    "x",
	})
	var me *InvalidModalityError
	if !errors.As(err, &me) {
		t.Fatalf("err = %v, want *InvalidModalityError", err)
	}
	if me.Modality != 99 {
		t.Errorf("Modality = %d, want 99", me.Modality)
	}
}

// TestMapRejectInvalidConfidence 守护双向统一规则：NaN 与负值均结构化拒绝。
func TestMapRejectInvalidConfidence(t *testing.T) {
	for _, bad := range []float64{math.NaN(), -0.1} {
		_, err := ToProtoLocator(skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "a", Rank: bad})
		var ce *ConfidenceError
		if !errors.As(err, &ce) {
			t.Errorf("正向 rank=%v: err = %v, want *ConfidenceError", bad, err)
		}

		_, err = FromProtoLocator(&browsernode.Locator{
			Modality:   browsernode.LocatorModality_LOCATOR_MODALITY_CSS,
			Value:      "a",
			Confidence: bad,
		})
		if !errors.As(err, &ce) {
			t.Errorf("逆向 confidence=%v: err = %v, want *ConfidenceError", bad, err)
		}
	}
}

// TestMapTruncateConfidenceAboveOne 守护 >1 截断为 1 的双向有界语义（不报错）。
func TestMapTruncateConfidenceAboveOne(t *testing.T) {
	pl := mapMustToProto(t, skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "a", Rank: 1.5})
	if pl.GetConfidence() != 1 {
		t.Errorf("正向 confidence = %v, want 1", pl.GetConfidence())
	}

	got := mapMustFromProto(t, &browsernode.Locator{
		Modality:   browsernode.LocatorModality_LOCATOR_MODALITY_CSS,
		Value:      "a",
		Confidence: 1.5,
	})
	if got.Rank != 1 {
		t.Errorf("逆向 rank = %v, want 1", got.Rank)
	}
}

// TestMapRejectAxPrefixConflict 守护 design D2 前缀冲突检测：
// ax value 以 text= 开头时拒绝入 proto 边界，杜绝逆映射误判。
func TestMapRejectAxPrefixConflict(t *testing.T) {
	_, err := ToProtoLocator(skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: "text=搜索", Rank: 0.9})
	var pe *PrefixConflictError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v, want *PrefixConflictError", err)
	}
	if pe.Value != "text=搜索" {
		t.Errorf("Value = %q, want 原始 value", pe.Value)
	}
}

// TestMapRejectUnresolvedScope 守护 spec：scope MUST 由调用方消解后才入映射。
func TestMapRejectUnresolvedScope(t *testing.T) {
	_, err := ToProtoLocator(skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "a", Rank: 0.5, Scope: "n1"})
	var se *ScopeNotResolvedError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want *ScopeNotResolvedError", err)
	}
	if se.Scope != "n1" {
		t.Errorf("Scope = %q, want %q", se.Scope, "n1")
	}
}

// TestMapRejectUnknownKind 守护映射表显式穷举语义：未知 kind 报错不猜测。
func TestMapRejectUnknownKind(t *testing.T) {
	_, err := ToProtoLocator(skillpkg.Locator{Kind: skillpkg.LocatorKind("magic"), Value: "a", Rank: 0.5})
	var ke *UnknownKindError
	if !errors.As(err, &ke) {
		t.Fatalf("err = %v, want *UnknownKindError", err)
	}
}

// TestMapBundleOrdering 覆盖 spec「定位器束映射保持韧性排序」scenario：
// 乱序输入 → candidates 按 rank 降序，并列按 kind 梯度序 → value 字典序，全序确定。
func TestMapBundleOrdering(t *testing.T) {
	in := []skillpkg.Locator{
		{Kind: skillpkg.LocatorCSS, Value: "b-css", Rank: 0.7},
		{Kind: skillpkg.LocatorText, Value: "搜索", Rank: 0.3},
		{Kind: skillpkg.LocatorAX, Value: "role=button,name~=搜索", Rank: 0.9},
		// 与 css 并列 rank：kind 梯度序 attr < css，attr 应排前。
		{Kind: skillpkg.LocatorAttr, Value: "[data-testid=x]", Rank: 0.7},
		// 与 css 同 kind 同 rank：value 字典序 a-css < b-css。
		{Kind: skillpkg.LocatorCSS, Value: "a-css", Rank: 0.7},
	}
	b, err := ToProtoBundle(in)
	if err != nil {
		t.Fatalf("ToProtoBundle 失败: %v", err)
	}
	wantValues := []string{"role=button,name~=搜索", "[data-testid=x]", "a-css", "b-css", "text=搜索"}
	cands := b.GetCandidates()
	if len(cands) != len(wantValues) {
		t.Fatalf("candidates 数 = %d, want %d", len(cands), len(wantValues))
	}
	for i, want := range wantValues {
		if cands[i].GetValue() != want {
			t.Errorf("candidates[%d].value = %q, want %q", i, cands[i].GetValue(), want)
		}
	}
	prev := math.Inf(1)
	for i, c := range cands {
		if c.GetConfidence() > prev {
			t.Errorf("candidates[%d] confidence %v 高于前驱 %v，破坏韧性降序", i, c.GetConfidence(), prev)
		}
		prev = c.GetConfidence()
	}
}

// TestMapBundleDoesNotMutateInput 守护排序作用于副本的契约。
func TestMapBundleDoesNotMutateInput(t *testing.T) {
	in := []skillpkg.Locator{
		{Kind: skillpkg.LocatorCSS, Value: "low", Rank: 0.2},
		{Kind: skillpkg.LocatorAX, Value: "role=button", Rank: 0.9},
	}
	snapshot := make([]skillpkg.Locator, len(in))
	copy(snapshot, in)
	if _, err := ToProtoBundle(in); err != nil {
		t.Fatalf("ToProtoBundle 失败: %v", err)
	}
	for i := range in {
		if in[i] != snapshot[i] {
			t.Errorf("输入切片位置 %d 被修改: got %+v, want %+v", i, in[i], snapshot[i])
		}
	}
}

// TestMapBundleEmptyInput 守护空输入拒绝：束契约是非空且 candidates[0] 韧性最高。
func TestMapBundleEmptyInput(t *testing.T) {
	_, err := ToProtoBundle(nil)
	var ee *EmptyBundleError
	if !errors.As(err, &ee) {
		t.Fatalf("ToProtoBundle(nil): err = %v, want *EmptyBundleError", err)
	}
	_, err = FromProtoBundle(&browsernode.LocatorBundle{})
	if !errors.As(err, &ee) {
		t.Fatalf("FromProtoBundle(空束): err = %v, want *EmptyBundleError", err)
	}
}

// TestMapBundleRoundTrip 守护束级往返：逆映射逐个还原，任一候选非法即整束失败。
func TestMapBundleRoundTrip(t *testing.T) {
	in := mapSampleLocators()
	b, err := ToProtoBundle(in)
	if err != nil {
		t.Fatalf("ToProtoBundle 失败: %v", err)
	}
	got, err := FromProtoBundle(b)
	if err != nil {
		t.Fatalf("FromProtoBundle 失败: %v", err)
	}
	// 正向已按 rank 降序重排，逆向应还原重排后的序列内容。
	if len(got) != len(in) {
		t.Fatalf("往返后数量 = %d, want %d", len(got), len(in))
	}
	seen := map[skillpkg.Locator]bool{}
	for _, l := range got {
		seen[l] = true
	}
	for _, l := range in {
		if !seen[l] {
			t.Errorf("往返丢失定位器 %+v", l)
		}
	}

	// 混入非法候选（UNSPECIFIED）：整束失败。
	b.Candidates = append(b.Candidates, &browsernode.Locator{Value: "bad"})
	if _, err := FromProtoBundle(b); err == nil {
		t.Error("含非法候选的束逆映射应失败")
	}
}
