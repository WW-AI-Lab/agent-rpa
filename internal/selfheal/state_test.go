// state_test.go 覆盖分级状态机 scenario（tasks 1.2）：逐级推进、不跳级、
// 防振荡（design D10）、全级失败升级人工。levelEngine 以 fake 注入，
// 状态机单测不依赖 L1/L2/L3 实现。
package selfheal

import (
	"context"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// fakeEngine 是 levelEngine 的可编排 fake：按级返回预设结局并记录调用序。
type fakeEngine struct {
	c *Coordinator // 供 fake 模拟 D 切片的 noteUsage 行为

	l1Err error
	l2Err error
	l3Err error
	// usageByLevel 模拟该级认知请求的实报用量（成功与失败都可能花 token）。
	usageByLevel map[Level]int64

	writeVersion string
	writeErr     error

	calls     []string
	escalated []error
}

func (e *fakeEngine) run(lvl Level, fail error) (*levelOutcome, error) {
	e.calls = append(e.calls, string(lvl))
	if e.usageByLevel != nil {
		if n, ok := e.usageByLevel[lvl]; ok {
			e.c.noteUsage(cognition.TokenUsage{OutputTokens: n})
		}
	}
	if fail != nil {
		return nil, fail
	}
	return &levelOutcome{
		Locators:   []skillpkg.Locator{{Kind: skillpkg.LocatorCSS, Value: "#fixed", Rank: 1}},
		HitLocator: &skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: "#fixed", Rank: 1},
	}, nil
}

func (e *fakeEngine) runL1(_ context.Context, _ *StepFailure) (*levelOutcome, error) {
	return e.run(LevelL1, e.l1Err)
}
func (e *fakeEngine) runL2(_ context.Context, _ *StepFailure) (*levelOutcome, error) {
	return e.run(LevelL2, e.l2Err)
}
func (e *fakeEngine) runL3(_ context.Context, _ *StepFailure) (*levelOutcome, error) {
	return e.run(LevelL3, e.l3Err)
}
func (e *fakeEngine) writeBack(_ context.Context, _ *StepFailure, _ Level, _ *levelOutcome) (string, error) {
	e.calls = append(e.calls, "writeback")
	return e.writeVersion, e.writeErr
}
func (e *fakeEngine) escalate(_ context.Context, _ *StepFailure, cause error) {
	e.calls = append(e.calls, "escalate")
	e.escalated = append(e.escalated, cause)
}

func newTestCoordinator(t *testing.T, eng *fakeEngine, opts ...Option) *Coordinator {
	t.Helper()
	c := New("run-1", Deps{}, opts...)
	eng.c = c
	c.engine = eng
	return c
}

func failure(node string) *StepFailure {
	return &StepFailure{
		RunID:    "run-1",
		SkillRef: "skill/demo",
		Version:  "1.0.0",
		NodeID:   node,
		NodeType: skillpkg.NodeClick,
		Intent:   "点击确认",
		Locators: []skillpkg.Locator{{Kind: skillpkg.LocatorCSS, Value: "#old", Rank: 1}},
	}
}

func wantCalls(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("调用序 = %v，want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("调用序 = %v，want %v", got, want)
		}
	}
}

func TestHealStepStrictProgressionToL3(t *testing.T) {
	eng := &fakeEngine{l1Err: ErrNoCandidates, l2Err: ErrNoCandidates, writeVersion: "1.1.0"}
	c := newTestCoordinator(t, eng)

	fix, err := c.HealStep(context.Background(), failure("n1"))
	if err != nil {
		t.Fatalf("HealStep err = %v", err)
	}
	if fix.Level != LevelL3 {
		t.Fatalf("fix.Level = %s，want L3", fix.Level)
	}
	if fix.NewVersion != "1.1.0" {
		t.Fatalf("fix.NewVersion = %q", fix.NewVersion)
	}
	wantCalls(t, eng.calls, []string{"L1", "L2", "L3", "writeback"})

	recs := c.Records()
	if len(recs) != 1 || recs[0].FixedBy != LevelL3 || len(recs[0].Attempts) != 3 {
		t.Fatalf("records = %+v", recs)
	}
}

func TestHealStepL1SuccessDoesNotEscalateLevels(t *testing.T) {
	eng := &fakeEngine{writeVersion: "1.0.1"}
	c := newTestCoordinator(t, eng)

	fix, err := c.HealStep(context.Background(), failure("n1"))
	if err != nil {
		t.Fatalf("HealStep err = %v", err)
	}
	if fix.Level != LevelL1 {
		t.Fatalf("fix.Level = %s，want L1", fix.Level)
	}
	// 能低成本解决绝不升级：L1 成功后不得触碰 L2/L3。
	wantCalls(t, eng.calls, []string{"L1", "writeback"})
}

func TestHealStepAllLevelsFailEscalates(t *testing.T) {
	boom := errors.New("boom")
	eng := &fakeEngine{l1Err: boom, l2Err: boom, l3Err: boom}
	c := newTestCoordinator(t, eng)

	_, err := c.HealStep(context.Background(), failure("n1"))
	var hf *HealFailedError
	if !errors.As(err, &hf) {
		t.Fatalf("err = %v，want *HealFailedError", err)
	}
	if !hf.Escalated || len(hf.Attempts) != 3 {
		t.Fatalf("HealFailedError = %+v", hf)
	}
	wantCalls(t, eng.calls, []string{"L1", "L2", "L3", "escalate"})
}

func TestHealStepAntiOscillation(t *testing.T) {
	eng := &fakeEngine{writeVersion: "1.0.1"}
	c := newTestCoordinator(t, eng)

	if _, err := c.HealStep(context.Background(), failure("n1")); err != nil {
		t.Fatalf("首次自愈失败: %v", err)
	}
	eng.calls = nil

	// 同一步修复后再失败：不重复自愈、不进入任何级，直接升级人工（D10）。
	_, err := c.HealStep(context.Background(), failure("n1"))
	if !errors.Is(err, ErrStepAlreadyHealed) {
		t.Fatalf("err = %v，want ErrStepAlreadyHealed", err)
	}
	wantCalls(t, eng.calls, []string{"escalate"})
}

func TestHealStepDifferentStepsRestartFromL1(t *testing.T) {
	eng := &fakeEngine{writeVersion: "1.0.1"}
	c := newTestCoordinator(t, eng)

	if _, err := c.HealStep(context.Background(), failure("n1")); err != nil {
		t.Fatalf("n1 自愈失败: %v", err)
	}
	eng.calls = nil
	// 不同步各自从 L1 起点（design「一个 Run 内多次自愈」）。
	if _, err := c.HealStep(context.Background(), failure("n2")); err != nil {
		t.Fatalf("n2 自愈失败: %v", err)
	}
	wantCalls(t, eng.calls, []string{"L1", "writeback"})
}

func TestHealStepNeedsHumanShortCircuits(t *testing.T) {
	// L2 撞上 human fallback（无驱动降级）：L3 只会撞同一堵墙，
	// 直接升级人工、不再发起 L3（I-6）。
	eng := &fakeEngine{l1Err: ErrNoCandidates, l2Err: ErrNeedsHuman}
	c := newTestCoordinator(t, eng)

	_, err := c.HealStep(context.Background(), failure("n1"))
	if !errors.Is(err, ErrNeedsHuman) {
		t.Fatalf("err = %v，want ErrNeedsHuman", err)
	}
	wantCalls(t, eng.calls, []string{"L1", "L2", "escalate"})
}

func TestHealStepWritebackFailureKeepsFix(t *testing.T) {
	werr := &WritebackError{SkillRef: "skill/demo", Version: "1.0.0", Err: errors.New("conflict")}
	eng := &fakeEngine{writeErr: werr}
	c := newTestCoordinator(t, eng)

	fix, err := c.HealStep(context.Background(), failure("n1"))
	if err != nil {
		t.Fatalf("回写失败不得让修复失败: %v", err)
	}
	if fix.NewVersion != "" || !errors.Is(fix.WritebackErr, werr) {
		t.Fatalf("fix = %+v，want 空版本 + WritebackErr", fix)
	}
}
