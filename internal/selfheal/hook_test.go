// hook_test.go 覆盖 hook 适配语义（tasks 5.2 单元侧；集成侧见
// test/integration/selfheal_hook_test.go）：失败上下文透传、修复结果
// 转换、TokenCost 恒为 0（I-4 裁决）、失败原样上抛。
package selfheal

import (
	"context"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

func TestHookConvertsRequestAndFix(t *testing.T) {
	eng := &fakeEngine{writeVersion: "1.0.1"}
	c := newTestCoordinator(t, eng)
	h := NewHook(c, "skill/demo", "1.0.0")

	assertion := &skillpkg.Assertion{Kind: skillpkg.AssertElementAppears, Expr: "#ok", OnFail: skillpkg.OnFailHeal}
	fix, err := h.Heal(context.Background(), interpreter.HealRequest{
		NodeID:          "n1",
		NodeType:        skillpkg.NodeClick,
		Intent:          "点击确认",
		Locators:        []skillpkg.Locator{{Kind: skillpkg.LocatorCSS, Value: "#old", Rank: 1}},
		FailedAssertion: assertion,
	})
	if err != nil {
		t.Fatalf("Heal err = %v", err)
	}
	if len(fix.Locators) == 0 || fix.Locators[0].Value != "#fixed" {
		t.Fatalf("fix.Locators = %+v", fix.Locators)
	}
	if fix.TokenCost != 0 {
		t.Fatalf("fix.TokenCost = %d，want 0（I-4：回放路径计量不被自愈污染）", fix.TokenCost)
	}
}

func TestHookTokenCostZeroEvenWithCognitiveHeal(t *testing.T) {
	// L2 修复花了 Agent 侧 token：用量进协调器 heal 计量，
	// 不进解释器 token_cost（spec「Token 计量边界」L2 scenario）。
	eng := &fakeEngine{
		l1Err:        ErrNoCandidates,
		usageByLevel: map[Level]int64{LevelL2: 77},
		writeVersion: "1.0.1",
	}
	c := newTestCoordinator(t, eng)
	h := NewHook(c, "skill/demo", "1.0.0")

	fix, err := h.Heal(context.Background(), interpreter.HealRequest{
		NodeID: "n1", NodeType: skillpkg.NodeClick,
		Locators: []skillpkg.Locator{{Kind: skillpkg.LocatorCSS, Value: "#old", Rank: 1}},
	})
	if err != nil {
		t.Fatalf("Heal err = %v", err)
	}
	if fix.TokenCost != 0 {
		t.Fatalf("fix.TokenCost = %d，want 0", fix.TokenCost)
	}
	if c.HealTokens() != 77 {
		t.Fatalf("HealTokens() = %d，want 77（heal 计量单独可断言）", c.HealTokens())
	}
}

func TestHookPropagatesFailure(t *testing.T) {
	eng := &fakeEngine{l1Err: ErrNoCandidates, l2Err: ErrNeedsHuman}
	c := newTestCoordinator(t, eng)
	h := NewHook(c, "skill/demo", "1.0.0")

	fix, err := h.Heal(context.Background(), interpreter.HealRequest{NodeID: "n1"})
	if fix != nil {
		t.Fatalf("失败时 fix = %+v，want nil", fix)
	}
	var hf *HealFailedError
	if !errors.As(err, &hf) {
		t.Fatalf("err = %v，want *HealFailedError（解释器按 fail 中止）", err)
	}
}
