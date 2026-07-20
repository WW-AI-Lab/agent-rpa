package behavior

import (
	"context"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"google.golang.org/protobuf/proto"
)

func TestSemanticIntentParticipatesInSamplingWithoutMutation(t *testing.T) {
	makeAction := func(distance float64) interpreter.Action {
		return interpreter.Action{Type: skillpkg.NodeScroll, Semantic: &browsernode.ActionIntent{
			ActionId: "action-1", Kind: browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL,
			ExpectedSnapshotId: "snap-1", ExpectedEpoch: 1,
			Scroll: &browsernode.ScrollIntent{
				Direction: browsernode.ScrollDirection_SCROLL_DIRECTION_DOWN,
				Distance:  distance, Unit: browsernode.ScrollUnit_SCROLL_UNIT_CSS_PIXEL,
				Container:            &browsernode.ElementRef{Id: 7, SnapshotId: "snap-1", Epoch: 1},
				ScrollIntoViewTarget: &browsernode.ElementRef{Id: 8, SnapshotId: "snap-1", Epoch: 1},
				ReadingIntent:        true,
			},
			Postcondition: &browsernode.Assertion{Expression: `{"kind":"element_visible","expr":"#done"}`},
		}}
	}

	a, b := makeAction(1200), makeAction(600)
	originalA := proto.Clone(a.Semantic).(*browsernode.ActionIntent)
	sa := New(Identity{Profile: "p", Seed: "identity-A"}, WithRandSeed(9), WithSleep(nopSleep))
	sb := New(Identity{Profile: "p", Seed: "identity-A"}, WithRandSeed(9), WithSleep(nopSleep))
	if _, err := sa.Synthesize(context.Background(), target(), a); err != nil {
		t.Fatalf("Synthesize A: %v", err)
	}
	if _, err := sb.Synthesize(context.Background(), target(), b); err != nil {
		t.Fatalf("Synthesize B: %v", err)
	}

	sampleA, sampleB := sa.SampledBehaviors()[0], sb.SampledBehaviors()[0]
	if sampleA.SemanticDigest == "" || sampleA.SemanticDigest == sampleB.SemanticDigest {
		t.Fatalf("完整 scroll intent 未参与采样摘要: A=%+v B=%+v", sampleA, sampleB)
	}
	if sampleA.Tremor == sampleB.Tremor && sa.Dwells()[0] == sb.Dwells()[0] {
		t.Fatal("相同 RNG 下不同 distance 未调制轨迹约束或 dwell")
	}
	if !proto.Equal(a.Semantic, originalA) {
		t.Fatalf("合成器改写了 option/scroll/postcondition: before=%+v after=%+v", originalA, a.Semantic)
	}
}

func TestPerformForwardsSelectAndScrollIntentByteForByte(t *testing.T) {
	tests := []interpreter.Action{
		{Type: skillpkg.NodeSelect, Semantic: &browsernode.ActionIntent{
			ActionId: "select-1", Kind: browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT,
			Select:        &browsernode.SelectOption{Selector: &browsernode.SelectOption_Index{Index: 2}},
			Postcondition: &browsernode.Assertion{Expression: "selected=2"},
		}},
		{Type: skillpkg.NodeScroll, Semantic: &browsernode.ActionIntent{
			ActionId: "scroll-1", Kind: browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SCROLL,
			Scroll: &browsernode.ScrollIntent{Direction: browsernode.ScrollDirection_SCROLL_DIRECTION_LEFT,
				Distance: 3, Unit: browsernode.ScrollUnit_SCROLL_UNIT_VIEWPORT,
				Container: &browsernode.ElementRef{Id: 7}, ReadingIntent: true},
			Postcondition: &browsernode.Assertion{Expression: "scrollLeft>0"},
		}},
	}
	for _, act := range tests {
		fc := newFakeClient()
		s := New(Identity{Profile: "p", Seed: "identity-A"}, WithRandSeed(3), WithSleep(func(context.Context, time.Duration) error { return nil }))
		want := proto.Clone(act.Semantic).(*browsernode.ActionIntent)
		if err := s.Perform(context.Background(), fc, target(), act); err != nil {
			t.Fatalf("Perform: %v", err)
		}
		var got *browsernode.ActionIntent
		if act.Type == skillpkg.NodeSelect {
			got = fc.clickReqs[0].GetIntent()
		} else {
			got = fc.scrollReqs[0].GetIntent()
		}
		if !proto.Equal(got, want) || !proto.Equal(act.Semantic, want) {
			t.Fatalf("intent 未原样下发或被改写: got=%+v want=%+v after=%+v", got, want, act.Semantic)
		}
	}
}

func TestDifferentActionIDResamplesButKeepsSemanticResult(t *testing.T) {
	s := New(Identity{Profile: "p", Seed: "identity-A"}, WithRandSeed(13), WithSleep(nopSleep))
	base := &browsernode.ActionIntent{Kind: browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT,
		Select:        &browsernode.SelectOption{Selector: &browsernode.SelectOption_Value{Value: "sku-42"}},
		Postcondition: &browsernode.Assertion{Expression: "value=sku-42"}}
	for _, id := range []string{"attempt-1", "attempt-2"} {
		intent := proto.Clone(base).(*browsernode.ActionIntent)
		intent.ActionId = id
		if _, err := s.Synthesize(context.Background(), target(), interpreter.Action{Type: skillpkg.NodeSelect, Semantic: intent}); err != nil {
			t.Fatalf("Synthesize %s: %v", id, err)
		}
		if intent.GetSelect().GetValue() != "sku-42" || intent.GetPostcondition().GetExpression() != "value=sku-42" {
			t.Fatalf("attempt %s 改写了业务语义: %+v", id, intent)
		}
	}
	samples := s.SampledBehaviors()
	if len(samples) != 2 || (samples[0].Tremor == samples[1].Tremor && samples[0].WPM == samples[1].WPM && s.Dwells()[0] == s.Dwells()[1]) {
		t.Fatalf("不同 action_id 未重采样: %+v dwell=%v", samples, s.Dwells())
	}
}
