// approve_test.go 守护 approve 工具的处置回环语义（任务 4.3 完成标准：
// 恢复/拒绝/非待批三组 + 终态归属释放时序）。fake ApprovalService 只在本
// 文件内定义（gate 5.1a 后由真实 orchestration approve/resume 机制替换）。
package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeApprovals struct {
	approveOutcome *ApprovalOutcome
	approveErr     error
	rejectOutcome  *ApprovalOutcome
	rejectErr      error

	// gotCalls 记录 (method, runID, comment) 供透传断言。
	gotCalls [][3]string
}

func (f *fakeApprovals) Approve(_ context.Context, runID, comment string) (*ApprovalOutcome, error) {
	f.gotCalls = append(f.gotCalls, [3]string{"approve", runID, comment})
	return f.approveOutcome, f.approveErr
}

func (f *fakeApprovals) Reject(_ context.Context, runID, comment string) (*ApprovalOutcome, error) {
	f.gotCalls = append(f.gotCalls, [3]string{"reject", runID, comment})
	return f.rejectOutcome, f.rejectErr
}

// releaseTrackingCall 构造记录 release 回调的 Call（approve 不发起新 Run，
// register 不应出现）。
func releaseTrackingCall(args map[string]any, released *[]string) *Call {
	return &Call{
		Tool: "approve",
		Args: args,
		RegisterRun: func(runID string) {
			*released = append(*released, "register:"+runID)
		},
		ReleaseRun: func(runID string) {
			*released = append(*released, "release:"+runID)
		},
	}
}

// ---- Scenario: 审批通过恢复 Run ----

func TestApproveResumesRun(t *testing.T) {
	approvals := &fakeApprovals{approveOutcome: &ApprovalOutcome{
		RunID:   "run_a1",
		Resumed: true,
		Status:  "succeeded",
	}}
	deps := Deps{Approvals: approvals}

	var callbacks []string
	payload, err := approveTool(context.Background(), deps, releaseTrackingCall(map[string]any{
		"run_id":   "run_a1",
		"decision": "approve",
		"comment":  "验证码已人工处理",
	}, &callbacks))
	if err != nil {
		t.Fatalf("approveTool err = %v", err)
	}
	raw, _ := json.Marshal(payload)
	body := string(raw)
	for _, want := range []string{`"run_id":"run_a1"`, `"resumed":true`, `"status":"succeeded"`} {
		if !strings.Contains(body, want) {
			t.Errorf("payload JSON = %s, want 含 %s", body, want)
		}
	}
	if got := approvals.gotCalls; len(got) != 1 || got[0] != [3]string{"approve", "run_a1", "验证码已人工处理"} {
		t.Errorf("接缝收到 %v, want approve + comment 透传", got)
	}
	// 恢复后到达终态 → 归属释放。
	if len(callbacks) != 1 || callbacks[0] != "release:run_a1" {
		t.Errorf("回调 = %v, want [release:run_a1]", callbacks)
	}
}

// approve 恢复后仍 needs_human：resumed 如实为 true 但不释放归属（回环未完）。
func TestApproveResumedButStillPending(t *testing.T) {
	approvals := &fakeApprovals{approveOutcome: &ApprovalOutcome{
		RunID:   "run_a2",
		Resumed: true,
		Status:  "needs_human",
		Reason:  "captcha",
	}}
	deps := Deps{Approvals: approvals}

	var callbacks []string
	payload, err := approveTool(context.Background(), deps, releaseTrackingCall(
		map[string]any{"run_id": "run_a2", "decision": "approve"}, &callbacks))
	if err != nil {
		t.Fatalf("approveTool err = %v", err)
	}
	result := payload.(approveResult)
	if !result.Resumed || result.Status != "needs_human" {
		t.Errorf("result = %+v, want resumed:true + status 如实透传", result)
	}
	if len(callbacks) != 0 {
		t.Errorf("回调 = %v, want 零调用（未终态不释放）", callbacks)
	}
}

// ---- Scenario: 审批拒绝终止 Run ----

func TestApproveRejectTerminatesRun(t *testing.T) {
	approvals := &fakeApprovals{rejectOutcome: &ApprovalOutcome{
		RunID:   "run_r1",
		Resumed: false,
		Status:  "failed",
		Reason:  "high_risk_pending_approval",
	}}
	deps := Deps{Approvals: approvals}

	var callbacks []string
	payload, err := approveTool(context.Background(), deps, releaseTrackingCall(map[string]any{
		"run_id":   "run_r1",
		"decision": "reject",
	}, &callbacks))
	if err != nil {
		t.Fatalf("approveTool err = %v", err)
	}
	result := payload.(approveResult)
	if result.Resumed || result.Status != "failed" || result.RunID != "run_r1" {
		t.Errorf("result = %+v, want resumed:false + failed 终态", result)
	}
	if got := approvals.gotCalls; len(got) != 1 || got[0][0] != "reject" {
		t.Errorf("接缝收到 %v, want 走 Reject", got)
	}
	if len(callbacks) != 1 || callbacks[0] != "release:run_r1" {
		t.Errorf("回调 = %v, want [release:run_r1]（reject 恒终态）", callbacks)
	}
}

// ---- Scenario: 非待批 Run 返回结构化错误 ----

func TestApproveNotPending(t *testing.T) {
	approvals := &fakeApprovals{approveErr: &ErrNotPending{
		RunID:         "run_done",
		CurrentStatus: "succeeded",
	}}
	deps := Deps{Approvals: approvals}

	var callbacks []string
	_, err := approveTool(context.Background(), deps, releaseTrackingCall(
		map[string]any{"run_id": "run_done", "decision": "approve"}, &callbacks))
	var te *ToolError
	if !errors.As(err, &te) || te.Code != CodeRunNotPending {
		t.Fatalf("err = %v, want RUN_NOT_PENDING 信封", err)
	}
	if te.RunID != "run_done" || te.Reason != "succeeded" {
		t.Errorf("信封 run_id=%q reason=%q, want run_done/succeeded", te.RunID, te.Reason)
	}
	if !strings.Contains(te.Message, "succeeded") {
		t.Errorf("message = %q，应指明当前状态", te.Message)
	}
	// 无状态变更即无归属变更。
	if len(callbacks) != 0 {
		t.Errorf("回调 = %v, want 零调用", callbacks)
	}
}

// ---- 参数与依赖缺席 ----

func TestApproveRejectsUnknownDecision(t *testing.T) {
	deps := Deps{Approvals: &fakeApprovals{}}
	_, err := approveTool(context.Background(), deps,
		&Call{Args: map[string]any{"run_id": "run_x", "decision": "maybe"}})
	var ba *ErrBadArg
	if !errors.As(err, &ba) || ba.Param != "decision" {
		t.Fatalf("err = %v, want decision 参数错误（协议级）", err)
	}
}

func TestApproveUnavailableWhenDepsNil(t *testing.T) {
	_, err := approveTool(context.Background(), Deps{},
		&Call{Args: map[string]any{"run_id": "run_x", "decision": "approve"}})
	var te *ToolError
	if !errors.As(err, &te) || te.Code != CodeUnavailable {
		t.Fatalf("err = %v, want UNAVAILABLE 信封", err)
	}
}
