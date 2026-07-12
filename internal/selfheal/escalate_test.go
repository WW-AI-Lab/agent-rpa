// escalate_test.go 覆盖升级人工与 Deprecated 处置 scenario（tasks 4.3）：
// 升级事件含 run_id/节点/原因、published 版本 deprecated 迁移、非 published
// 版本迁移错误忽略不 panic、OnEscalation 为 nil 不 panic、事件留痕脱敏
// （I-5 否定用例）。fake SkillStore 参考 state_test.go 风格自写。
package selfheal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// fakeSkillStore 模拟 registry 状态机的 published→deprecated 迁移语义：
// 记录迁移调用，非 published 起点按状态机拒绝（ErrIllegalTransition 同义）。
type fakeSkillStore struct {
	status      skillpkg.Status // 版本当前状态
	transitions []string        // "skillRef@version->to"
}

var errEscIllegalTransition = errors.New("registry: illegal transition")

func (s *fakeSkillStore) GetVersion(context.Context, string, string) (*registry.SkillVersion, error) {
	return nil, errors.New("not used")
}

func (s *fakeSkillStore) RegisterVersion(context.Context, []byte) (*registry.SkillVersion, error) {
	return nil, errors.New("not used")
}

func (s *fakeSkillStore) TransitionStatus(_ context.Context, skillRef, version string, to skillpkg.Status, _ *registry.ShadowReplayEvidence) error {
	if s.status != skillpkg.StatusPublished || to != skillpkg.StatusDeprecated {
		return fmt.Errorf("%w: %s -> %s", errEscIllegalTransition, s.status, to)
	}
	s.transitions = append(s.transitions, skillRef+"@"+version+"->"+string(to))
	s.status = to
	return nil
}

func escFailure() *StepFailure {
	return &StepFailure{
		RunID:    "run-esc",
		SkillRef: "skill/demo",
		Version:  "1.0.0",
		NodeID:   "n7",
		NodeType: skillpkg.NodeClick,
		Intent:   "点击提交",
		Locators: []skillpkg.Locator{{Kind: skillpkg.LocatorCSS, Value: "#old", Rank: 1}},
	}
}

func TestEscalateEmitsEventAndDeprecates(t *testing.T) {
	store := &fakeSkillStore{status: skillpkg.StatusPublished}
	var events []cognition.EscalationEvent
	fixed := time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC)
	c := New("run-esc", Deps{
		Registry:     store,
		OnEscalation: func(ev cognition.EscalationEvent) { events = append(events, ev) },
	}, WithClock(func() time.Time { return fixed }))

	c.escalate(context.Background(), escFailure(), ErrNoCandidates)

	if len(events) != 1 {
		t.Fatalf("升级事件数 = %d，want 1", len(events))
	}
	ev := events[0]
	if ev.RunID != "run-esc" {
		t.Fatalf("RunID = %q", ev.RunID)
	}
	// 自愈升级归 healer 类请求语境。
	if ev.RequestType != cognition.RequestRepairSubflow {
		t.Fatalf("RequestType = %q", ev.RequestType)
	}
	if !strings.Contains(ev.Reason, "n7") || !strings.Contains(ev.Reason, ErrNoCandidates.Error()) {
		t.Fatalf("Reason 须含节点与原因：%q", ev.Reason)
	}
	if ev.ContextRef != "skill/demo#n7" {
		t.Fatalf("ContextRef = %q", ev.ContextRef)
	}
	if !ev.At.Equal(fixed) {
		t.Fatalf("At = %v，want 注入时钟值", ev.At)
	}

	// published 版本被标记 deprecated（版本保留可查由 registry 契约保证）。
	if len(store.transitions) != 1 || store.transitions[0] != "skill/demo@1.0.0->deprecated" {
		t.Fatalf("transitions = %v", store.transitions)
	}
}

func TestEscalateNonPublishedTransitionErrorIgnored(t *testing.T) {
	// draft/trialing 无 deprecate 路径，状态机拒绝属预期：错误忽略不 panic。
	for _, status := range []skillpkg.Status{skillpkg.StatusDraft, skillpkg.StatusTrialing} {
		t.Run(string(status), func(t *testing.T) {
			store := &fakeSkillStore{status: status}
			c := New("run-esc", Deps{Registry: store})

			c.escalate(context.Background(), escFailure(), ErrNoCandidates)

			if len(store.transitions) != 0 {
				t.Fatalf("transitions = %v，want 空", store.transitions)
			}
		})
	}
}

func TestEscalateNilHooksNoPanic(t *testing.T) {
	// OnEscalation 与 Registry 均缺席：升级路径尽力而为、不 panic（I-6
	// 场景下进程不崩溃）。
	c := New("run-esc", Deps{})
	c.escalate(context.Background(), escFailure(), nil)
	c.escalate(context.Background(), escFailure(), errors.New("boom"))
}

func TestEscalateZeroCognitionCalls(t *testing.T) {
	// 升级路径零 token：不做任何 Router 调用（Router 注入也不得被触碰）。
	c := New("run-esc", Deps{Router: l2NeverRouter{t}})
	c.escalate(context.Background(), escFailure(), ErrNoCandidates)
	if c.HealTokens() != 0 {
		t.Fatalf("HealTokens = %d，want 0", c.HealTokens())
	}
}

func TestEscalateEventSanitized(t *testing.T) {
	// I-5 否定用例：失败步带敏感快照文本与 %vault 占位定位器——事件序列化
	// 后不得出现快照文本（明文机密无输入通道进入 cause：cause 来自包内
	// 错误链；此处断言快照内容不被 escalate 采入事件）。
	const sensitive = "AXTREE-PASSWORD-hunter2"
	dom := sensitive
	f := escFailure()
	f.Snapshot = &browsernode.MultimodalSnapshot{DomSummary: &dom}
	f.Locators = append(f.Locators, skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: "%vault:site.password%", Rank: 2})

	var events []cognition.EscalationEvent
	c := New("run-esc", Deps{
		OnEscalation: func(ev cognition.EscalationEvent) { events = append(events, ev) },
	})
	c.escalate(context.Background(), f, ErrNoCandidates)

	if len(events) != 1 {
		t.Fatalf("升级事件数 = %d", len(events))
	}
	raw, err := json.Marshal(events[0])
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(raw), sensitive) {
		t.Fatalf("事件泄露快照文本: %s", raw)
	}
	if strings.Contains(string(raw), "hunter2") {
		t.Fatalf("事件泄露模拟明文: %s", raw)
	}
}

func TestEscalateNeedsHumanCauseStillEmitsEvent(t *testing.T) {
	// cause wrap ErrNeedsHuman 时 Router 已发过一次事件；本包选择接受重复
	// （见 escalate.go 注释：两事件报告不同事实——路由降级 vs 自愈终局），
	// 此处锁定该决策：协调器事件必须携带 node 级 ContextRef。
	var events []cognition.EscalationEvent
	c := New("run-esc", Deps{
		OnEscalation: func(ev cognition.EscalationEvent) { events = append(events, ev) },
	})
	cause := fmt.Errorf("selfheal: L2 认知路由降级人工: %w", ErrNeedsHuman)
	c.escalate(context.Background(), escFailure(), cause)

	if len(events) != 1 || events[0].ContextRef != "skill/demo#n7" {
		t.Fatalf("events = %+v", events)
	}
}
