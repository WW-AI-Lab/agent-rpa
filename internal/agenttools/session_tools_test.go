// session_tools_test.go 覆盖任务 4.1 的 spec scenario（「低层工具 open_session
// 与 close_session」）：打开归属 / 结晶关闭 / 放弃关闭 / 结晶失败信封。
//
// 「组件 Stop 时未关闭会话按放弃收尾」scenario 归 mcpserver 组件层：需要
// openSession 台账（SessionTable）+ ExploreService 组合，由主 agent 在 5.2
// 装配时实现与覆盖——本层职责只是经 call.registerRun/releaseRun 正确供给
// 台账信号（见下列用例的归属断言），代之以「Complete 失败 → CRYSTALLIZE_FAILED
// 信封且轨迹保留」用例。
package agenttools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
)

// TestOpenSessionRegistersRunAndDrivesObserve 覆盖 scenario「打开会话并驱动
// 原语」：openSession 后归属登记收到 runID，返回的 session 引用可直接驱动
// observe（归属该会话执行并进入其录制上下文）。
func TestOpenSessionRegistersRunAndDrivesObserve(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	tracker := &runTracker{}

	session := mustOpenSession(t, fx.reg, tracker)

	if len(tracker.registered) != 1 || tracker.registered[0] != session {
		t.Fatalf("归属登记 = %v, want [%s]", tracker.registered, session)
	}
	if len(tracker.released) != 0 {
		t.Fatalf("open_session 不应触发释放，released = %v", tracker.released)
	}

	// 录制上下文随会话激活（会话即探索 Run）。
	if _, ok := fx.store.Get(session); !ok {
		t.Fatalf("run %s 的录制上下文未激活", session)
	}
	if st, ok := fx.svc.State(session); !ok || st != orchestrator.RunActive {
		t.Fatalf("run 状态 = %v/%v, want active", st, ok)
	}

	// 串一次 observe 证明 session 引用可驱动原语且归属该会话。
	payload, err := fx.reg.Dispatch(context.Background(),
		tracker.call("observe", map[string]any{"session": session}))
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	obs := payload.(observeToolResult)
	if len(obs.AxTree) == 0 {
		t.Fatal("observe 未返回 AX-tree")
	}

	// 不存在的 session 拒绝：证明 observe 确实按会话归属执行。
	if _, err := fx.reg.Dispatch(context.Background(),
		tracker.call("observe", map[string]any{"session": "run-nonexistent"})); err == nil {
		t.Fatal("对不存在的 session observe 应报错")
	}
}

// TestCloseSessionWithSaveAsCrystallizes 覆盖 scenario「关闭会话并结晶」：
// save_as 走 Complete → 结晶链路，返回技能引用并释放归属与浏览器会话。
func TestCloseSessionWithSaveAsCrystallizes(t *testing.T) {
	cryst := &lowLevelCryst{outcome: &orchestrator.CrystallizeOutcome{
		SkillRef: "my-flow@ecom-x",
		Version:  "1.0.0",
	}}
	fx := newLowLevelToolset(t, cryst)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)

	// 录一步再关闭，结晶器应收到定格的轨迹条目。
	if _, err := fx.reg.Dispatch(context.Background(), tracker.call("act", map[string]any{
		"session": session, "action": "navigate", "url": "https://ecom-x.example",
	})); err != nil {
		t.Fatalf("act(navigate): %v", err)
	}

	payload, err := fx.reg.Dispatch(context.Background(), tracker.call("close_session", map[string]any{
		"session": session, "save_as": "my-flow@ecom-x",
	}))
	if err != nil {
		t.Fatalf("close_session: %v", err)
	}
	res := payload.(closeSessionResult)
	if !res.Crystallized || res.SkillRef != "my-flow@ecom-x" || res.Version != "1.0.0" {
		t.Fatalf("结晶结果 = %+v, want crystallized:true skill_ref:my-flow@ecom-x version:1.0.0", res)
	}
	// save_as 只作"是否结晶"开关 + 期望名留痕（v1 边界：产物名以
	// CrystallizeOutcome.SkillRef 为准，当前由轨迹 meta 经结晶器推导）。
	if res.RequestedName != "my-flow@ecom-x" {
		t.Fatalf("requested_name = %q, want my-flow@ecom-x", res.RequestedName)
	}
	if cryst.called != 1 || len(cryst.entries) != 1 {
		t.Fatalf("结晶器 called=%d entries=%d, want 1/1", cryst.called, len(cryst.entries))
	}
	if st, _ := fx.svc.State(session); st != orchestrator.RunCompleted {
		t.Fatalf("run 状态 = %v, want completed", st)
	}

	// 会话语义结束：归属释放 + 浏览器会话释放。
	if len(tracker.released) != 1 || tracker.released[0] != session {
		t.Fatalf("释放登记 = %v, want [%s]", tracker.released, session)
	}
	if len(fx.node.closeReqs) != 1 {
		t.Fatalf("CloseSession 调用数 = %d, want 1", len(fx.node.closeReqs))
	}
}

// TestCloseSessionWithoutSaveAsAbandons 覆盖 scenario「无 save_as 关闭按放弃
// 收尾」：不结晶、轨迹保留供审计、浏览器会话与归属登记释放。
func TestCloseSessionWithoutSaveAsAbandons(t *testing.T) {
	cryst := &lowLevelCryst{outcome: &orchestrator.CrystallizeOutcome{SkillRef: "x@y", Version: "1.0.0"}}
	fx := newLowLevelToolset(t, cryst)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)

	if _, err := fx.reg.Dispatch(context.Background(), tracker.call("act", map[string]any{
		"session": session, "action": "navigate", "url": "https://ecom-x.example",
	})); err != nil {
		t.Fatalf("act(navigate): %v", err)
	}

	payload, err := fx.reg.Dispatch(context.Background(), tracker.call("close_session", map[string]any{
		"session": session,
	}))
	if err != nil {
		t.Fatalf("close_session: %v", err)
	}
	res := payload.(closeSessionResult)
	if res.Crystallized || res.SkillRef != "" {
		t.Fatalf("放弃关闭不应结晶，got %+v", res)
	}
	if cryst.called != 0 {
		t.Fatalf("放弃关闭不应触发结晶器，called = %d", cryst.called)
	}
	if st, _ := fx.svc.State(session); st != orchestrator.RunAbandoned {
		t.Fatalf("run 状态 = %v, want abandoned", st)
	}

	// 轨迹保留供审计（已定格但仍可查）。
	trace, ok := fx.store.Get(session)
	if !ok {
		t.Fatal("放弃后轨迹应保留供审计")
	}
	if !trace.Closed() || len(trace.Entries()) != 1 {
		t.Fatalf("轨迹应定格且保留 1 条录制，closed=%v entries=%d", trace.Closed(), len(trace.Entries()))
	}

	if len(tracker.released) != 1 || tracker.released[0] != session {
		t.Fatalf("释放登记 = %v, want [%s]", tracker.released, session)
	}
	if len(fx.node.closeReqs) != 1 {
		t.Fatalf("CloseSession 调用数 = %d, want 1", len(fx.node.closeReqs))
	}
}

// TestCloseSessionCrystallizeFailure 覆盖结晶失败路径：Complete 返回错误 →
// CRYSTALLIZE_FAILED 信封（原因透传、run_id 携带），轨迹保留（Run 进
// crystallize_failed）、浏览器会话与归属释放。
func TestCloseSessionCrystallizeFailure(t *testing.T) {
	cryst := &lowLevelCryst{err: errors.New("结晶流水线：动作图为空")}
	fx := newLowLevelToolset(t, cryst)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)

	_, err := fx.reg.Dispatch(context.Background(), tracker.call("close_session", map[string]any{
		"session": session, "save_as": "my-flow@ecom-x",
	}))
	var terr *ToolError
	if !errors.As(err, &terr) || terr.Code != CodeCrystallizeFailed {
		t.Fatalf("err = %v, want ToolError{CRYSTALLIZE_FAILED}", err)
	}
	if terr.RunID != session || !strings.Contains(terr.Reason, "动作图为空") {
		t.Fatalf("信封 = %+v, want run_id=%s 且原因透传", terr, session)
	}

	// 轨迹保留（Run 进 crystallize_failed），会话与归属已释放。
	if st, _ := fx.svc.State(session); st != orchestrator.RunCrystallizeFailed {
		t.Fatalf("run 状态 = %v, want crystallize_failed", st)
	}
	if _, ok := fx.store.Get(session); !ok {
		t.Fatal("结晶失败后轨迹应保留供审计")
	}
	if len(tracker.released) != 1 || tracker.released[0] != session {
		t.Fatalf("释放登记 = %v, want [%s]", tracker.released, session)
	}
	if len(fx.node.closeReqs) != 1 {
		t.Fatalf("CloseSession 调用数 = %d, want 1", len(fx.node.closeReqs))
	}
}

// TestCloseSessionUnknownRunProtocolError：Run 不存在时原样协议错误（不落
// CRYSTALLIZE_FAILED 信封）。
func TestCloseSessionUnknownRunProtocolError(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	tracker := &runTracker{}

	_, err := fx.reg.Dispatch(context.Background(), tracker.call("close_session", map[string]any{
		"session": "run-unknown", "save_as": "x@y",
	}))
	if err == nil {
		t.Fatal("对不存在的 session close 应报错")
	}
	var terr *ToolError
	if errors.As(err, &terr) {
		t.Fatalf("Run 不存在应是协议级错误，实际信封 %+v", terr)
	}
}
