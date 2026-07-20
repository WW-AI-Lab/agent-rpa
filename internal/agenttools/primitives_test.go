// primitives_test.go 覆盖任务 4.2 的 spec scenario（「低层工具 observe、act 与
// extract」）：三原语透传 / 占位候选 / secretRef 机密边界 / 白名单拒绝 /
// modalities 裁剪。全部经真实 *orchestrator.ExploreService + bufconn fake node
// 执行（暴露层零决策零加工，断言以原语真实行为为准）。
package agenttools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// TestPrimitivesPassthrough 覆盖三原语透传：open → observe（多模态上下文与
// 候选非空）→ act(click ref)（返回新状态摘要且步进录制）→ extract（按 schema
// 返回 data）。
func TestPrimitivesPassthrough(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)
	ctx := context.Background()
	mustNavigateSession(t, fx.reg, tracker, session)

	// observe：截图 base64 + AX-tree（含 ref/box）+ DOM 摘要 + 候选。
	payload, err := fx.reg.Dispatch(ctx, tracker.call("observe", map[string]any{"session": session}))
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	obs := payload.(observeToolResult)
	wantShot := base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4E, 0x47})
	if obs.ScreenshotB64 != wantShot || obs.ScreenshotMime != "image/png" {
		t.Fatalf("截图透传 = (%q, %q), want (%q, image/png)", obs.ScreenshotB64, obs.ScreenshotMime, wantShot)
	}
	if len(obs.AxTree) != 2 {
		t.Fatalf("AX-tree 节点数 = %d, want 2", len(obs.AxTree))
	}
	if n := obs.AxTree[0]; n.Ref != 1 || n.Role != "button" || n.Box.W != 100 {
		t.Fatalf("AX 节点透传失真: %+v", n)
	}
	if obs.DomSummary == "" {
		t.Fatal("DOM 摘要未透传")
	}
	if len(obs.Candidates) == 0 {
		t.Fatal("候选动作列表为空")
	}
	if obs.PageState["snapshot_id"] == "" || len(obs.SafeCandidates) != 2 || obs.TokenCost != 0 {
		t.Fatalf("可信感知字段不完整: page_state=%v safe=%v token=%d", obs.PageState, obs.SafeCandidates, obs.TokenCost)
	}

	// act(click ref)：返回页面新状态摘要，该步进入录制上下文。
	payload, err = fx.reg.Dispatch(ctx, tracker.call("act", map[string]any{
		"session": session, "action": "click", "ref": float64(1), "intent": "点击搜索",
	}))
	if err != nil {
		t.Fatalf("act(click): %v", err)
	}
	act := payload.(actToolResult)
	if act.StepID == "" || len(act.AxTree) == 0 || act.PageFingerprint == "" {
		t.Fatalf("act 新状态摘要不完整: %+v", act)
	}
	if len(fx.node.clickReqs) != 1 || fx.node.clickReqs[0].GetElement().GetId() != 1 {
		t.Fatalf("HumanClick 目标 ref 透传失真: %+v", fx.node.clickReqs)
	}
	trace, _ := fx.store.Get(session)
	if entries := trace.Entries(); len(entries) != 2 || entries[1].StepID != act.StepID {
		t.Fatalf("act 步未进录制上下文: %+v", entries)
	}

	// extract：schema 经 JSON 往返透传，data 按 fake node 返回形状原样回传。
	payload, err = fx.reg.Dispatch(ctx, tracker.call("extract", map[string]any{
		"session": session,
		"schema": map[string]any{
			"title": map[string]any{"locator": map[string]any{"kind": "css", "value": ".title"}, "type": "string"},
			"price": map[string]any{"locator": map[string]any{"kind": "css", "value": ".price"}, "type": "string"},
		},
	}))
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	ext := payload.(extractToolResult)
	if ext.StepID == "" {
		t.Fatal("extract 未返回 step_id")
	}
	extData, ok := ext.Data.(map[string]any)
	if !ok || extData["title"] != "机械键盘" || extData["price"] != "299" {
		t.Fatalf("extract data = %v, want fake node 的确定性返回", ext.Data)
	}
	if ext.TokenCost != 0 {
		t.Fatalf("extract token_cost=%d, want 0", ext.TokenCost)
	}
	if ext.Status != "succeeded" || ext.PageState["snapshot_id"] == "" || len(ext.Provenance) != 2 || len(ext.Diagnostics) != 0 {
		t.Fatalf("extract 可信投影不完整: %+v", ext)
	}
}

// TestObserveCandidatesPlaceholder 覆盖 scenario「observe 返回多模态上下文与
// 占位候选」：textbox 的 type 候选 input 是 %...% 占位形态（原语层语义原样
// 透传，本层不加工）。
func TestObserveCandidatesPlaceholder(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)

	payload, err := fx.reg.Dispatch(context.Background(),
		tracker.call("observe", map[string]any{"session": session}))
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	obs := payload.(observeToolResult)

	var typeCand *candidatePayload
	for i := range obs.Candidates {
		if obs.Candidates[i].Action == "type" {
			typeCand = &obs.Candidates[i]
		}
	}
	if typeCand == nil {
		t.Fatalf("候选中无 type 动作: %+v", obs.Candidates)
	}
	if typeCand.Ref != 2 {
		t.Fatalf("type 候选 ref = %d, want 2（textbox 节点）", typeCand.Ref)
	}
	if !strings.HasPrefix(typeCand.Input, "%") || !strings.HasSuffix(typeCand.Input, "%") {
		t.Fatalf("type 候选 input = %q, want %%...%% 占位形态", typeCand.Input)
	}
}

// TestActSecretRef 覆盖 act 机密边界（I-5）：secret_ref 成功执行且线路层只见
// %vault:...% 占位（HumanType 走 secret_ref oneof 分支、text 分支为空）；
// 明文 text 携带 %vault: 被原语层拒绝且错误不回显入参值。
func TestActSecretRef(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)
	ctx := context.Background()
	mustNavigateSession(t, fx.reg, tracker, session)

	// 先 observe 一次建立 ref 缓存（act 的定位器候选取自 Agent 决策时看到的快照）。
	if _, err := fx.reg.Dispatch(ctx, tracker.call("observe", map[string]any{"session": session})); err != nil {
		t.Fatalf("observe: %v", err)
	}

	payload, err := fx.reg.Dispatch(ctx, tracker.call("act", map[string]any{
		"session": session, "action": "type", "ref": float64(2),
		"secret_ref": "%vault:ecom-x.login%", "intent": "填写登录口令",
	}))
	if err != nil {
		t.Fatalf("act(type, secret_ref): %v", err)
	}
	act := payload.(actToolResult)
	if act.StepID == "" {
		t.Fatal("secret_ref 动作未返回 step_id")
	}

	// 线路层断言：HumanType 收到的是 secret_ref oneof，明文通道为空。
	if len(fx.node.typeReqs) != 1 {
		t.Fatalf("HumanType 调用数 = %d, want 1", len(fx.node.typeReqs))
	}
	req := fx.node.typeReqs[0]
	if req.GetSecretRef() != "%vault:ecom-x.login%" || req.GetText() != "" {
		t.Fatalf("线路层 = (secret_ref=%q, text=%q), want 只走 secret_ref 分支", req.GetSecretRef(), req.GetText())
	}

	// 返回 payload 全文只见占位、无越出 %vault:...% 之外的机密内容。
	raw, _ := json.Marshal(act)
	if strings.Contains(string(raw), "ecom-x.login") {
		t.Fatalf("act 返回不应回显机密引用内容: %s", raw)
	}

	// 明文 text 携带 %vault: → 原语层拒绝，错误不回显入参值。
	_, err = fx.reg.Dispatch(ctx, tracker.call("act", map[string]any{
		"session": session, "action": "type", "ref": float64(2),
		"text": "%vault:ecom-x.login%",
	}))
	if err == nil {
		t.Fatalf("明文 text 携带 %%vault: 应被拒绝")
	}
	if strings.Contains(err.Error(), "ecom-x.login") {
		t.Fatalf("拒绝错误回显了入参值: %v", err)
	}
	if len(fx.node.typeReqs) != 1 {
		t.Fatalf("被拒动作不应触碰浏览器，HumanType 调用数 = %d, want 1", len(fx.node.typeReqs))
	}
}

// 旧 driver 的空 action response 只能诚实呈现 unknown/degraded。即使 RPC
// 无 error，也不得把它提升成 stable/asserted 或可自动重试的成功。
func TestActLegacyEmptyResponseRemainsDegraded(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)
	mustNavigateSession(t, fx.reg, tracker, session)
	ctx := context.Background()
	if _, err := fx.reg.Dispatch(ctx, tracker.call("observe", map[string]any{"session": session})); err != nil {
		t.Fatalf("observe: %v", err)
	}
	fx.node.mu.Lock()
	fx.node.legacyEmptyActionResponses = true
	fx.node.mu.Unlock()

	_, err := fx.reg.Dispatch(ctx, tracker.call("act", map[string]any{
		"session": session, "action": "click", "action_id": "legacy-empty-1",
		"snapshot_id": "snapshot-tools-1", "epoch": float64(1), "ref": float64(1),
	}))
	var toolErr *ToolError
	if !errors.As(err, &toolErr) || toolErr.Code != Code("ACTION_INCOMPLETE") || len(toolErr.Details) != 1 {
		t.Fatalf("legacy empty response err=%v, want ACTION_INCOMPLETE degraded detail", err)
	}
	detail := toolErr.Details[0]
	if detail["degraded"] != true || detail["terminal_state"] != "unknown" ||
		detail["side_effect_state"] != "unknown" || detail["semantic_code"] != "ACTION_INCOMPLETE" {
		t.Fatalf("legacy empty response 被错误提升: %+v", detail)
	}
	if detail["terminal_state"] == "stable" || detail["terminal_state"] == "asserted" {
		t.Fatalf("legacy empty response 不得成为成功终态: %+v", detail)
	}
}

// TestActWhitelistRejection 覆盖 scenario「act 拒绝白名单外动作」：hover 与
// extract（独立原语）都以结构化参数错误拒绝，不触碰浏览器、不产生步进。
func TestActWhitelistRejection(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)
	ctx := context.Background()

	before := fx.node.callCount()
	for _, action := range []string{"hover", "extract"} {
		_, err := fx.reg.Dispatch(ctx, tracker.call("act", map[string]any{
			"session": session, "action": action, "ref": float64(1),
		}))
		var bad *ErrBadArg
		if err == nil || !strings.Contains(err.Error(), "白名单") {
			t.Fatalf("action %q 应被白名单拒绝，err = %v", action, err)
		}
		if !errors.As(err, &bad) || bad.Param != "action" {
			t.Fatalf("action %q 的拒绝应是指明参数路径的 ErrBadArg，err = %#v", action, err)
		}
	}
	if fx.node.callCount() != before {
		t.Fatal("白名单外动作不应触碰浏览器")
	}
	trace, _ := fx.store.Get(session)
	if len(trace.Entries()) != 0 {
		t.Fatalf("白名单外动作不应产生录制步进: %+v", trace.Entries())
	}
}

// TestObserveModalitiesPruning 覆盖 modalities 真正下发：只要 ax →
// SnapshotRequest.channels 只有 AX，无截图/DOM payload；非白名单值拒绝。
func TestObserveModalitiesPruning(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)
	ctx := context.Background()

	payload, err := fx.reg.Dispatch(ctx, tracker.call("observe", map[string]any{
		"session": session, "modalities": []any{"ax"},
	}))
	if err != nil {
		t.Fatalf("observe(modalities=[ax]): %v", err)
	}
	obs := payload.(observeToolResult)
	if obs.ScreenshotB64 != "" || obs.ScreenshotMime != "" || obs.DomSummary != "" {
		t.Fatalf("裁剪后仍返回未选通道: %+v", obs)
	}
	if len(obs.AxTree) == 0 || len(obs.Candidates) == 0 {
		t.Fatalf("ax 通道与候选应保留: %+v", obs)
	}
	if got := fx.node.snapshotReqs[len(fx.node.snapshotReqs)-1].GetChannels(); len(got) != 1 || got[0] != browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE {
		t.Fatalf("modalities 未真实下发到 SnapshotRequest: %v", got)
	}
	// 序列化面复核：未选通道字段整体省略。
	raw, _ := json.Marshal(obs)
	for _, banned := range []string{"screenshot_b64", "dom_summary"} {
		if strings.Contains(string(raw), banned) {
			t.Fatalf("裁剪后 payload 仍含 %q 字段: %s", banned, raw)
		}
	}

	_, err = fx.reg.Dispatch(ctx, tracker.call("observe", map[string]any{
		"session": session, "modalities": []any{"javascript"},
	}))
	var bad *ErrBadArg
	if !errors.As(err, &bad) || bad.Param != "modalities" {
		t.Fatalf("非白名单通道应报 modalities 参数错误，err = %v", err)
	}
}

// blocked/unknown 必须用统一 NEEDS_HUMAN 信封返回，并在 details 暴露
// PageState/diagnostics/token_cost=0；安全候选为空。
func TestObserveBlockerReturnsNeedsHumanEnvelope(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	fx.node.blockerKind = browsernode.BlockerKind_BLOCKER_KIND_LOGIN_REQUIRED
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)

	_, err := fx.reg.Dispatch(context.Background(), tracker.call("observe", map[string]any{"session": session}))
	var toolErr *ToolError
	if !errors.As(err, &toolErr) || toolErr.Code != CodeNeedsHuman {
		t.Fatalf("阻断态 err=%v, want NEEDS_HUMAN", err)
	}
	if toolErr.RunID != session || toolErr.Reason != "login_required" || toolErr.SnapshotID == "" || toolErr.Epoch == 0 {
		t.Fatalf("NEEDS_HUMAN 标识不完整: %+v", toolErr)
	}
	if len(toolErr.Details) != 1 || toolErr.Details[0]["token_cost"] != uint64(0) {
		t.Fatalf("NEEDS_HUMAN details 缺 token_cost=0: %+v", toolErr.Details)
	}
	safe, ok := toolErr.Details[0]["safe_candidates"].([]axNodePayload)
	if !ok || len(safe) != 0 {
		t.Fatalf("阻断态仍暴露 safe_candidates: %#v", toolErr.Details[0]["safe_candidates"])
	}
}

func TestObserveProjectsRequestedOCRAndNetworkPayloads(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)

	got, err := fx.reg.Dispatch(context.Background(), tracker.call("observe", map[string]any{
		"session":  session,
		"channels": []any{"ocr", "network"},
	}))
	if err != nil {
		t.Fatalf("observe OCR/network: %v", err)
	}
	result, ok := got.(observeToolResult)
	if !ok {
		t.Fatalf("observe result type = %T", got)
	}
	if len(result.OCR) != 1 || result.OCR[0].Text != "可见文本" || result.OCR[0].SnapshotID == "" || result.OCR[0].Epoch == 0 {
		t.Fatalf("OCR payload 未投影或未绑定快照: %+v", result.OCR)
	}
	if len(result.Network) != 1 || result.Network[0].Kind != "fetch" || result.Network[0].Phase != "loading_finished" ||
		result.Network[0].SnapshotID == "" || result.Network[0].Epoch == 0 {
		t.Fatalf("network payload 未投影或未绑定快照: %+v", result.Network)
	}
	if len(fx.node.snapshotReqs) != 1 {
		t.Fatalf("Snapshot 请求数 = %d, want 1", len(fx.node.snapshotReqs))
	}
	want := []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK,
	}
	if gotChannels := fx.node.snapshotReqs[0].GetChannels(); !reflect.DeepEqual(gotChannels, want) {
		t.Fatalf("SnapshotRequest.channels = %v, want %v", gotChannels, want)
	}
}

func TestPageStateProjectionUsesStableSemanticStatus(t *testing.T) {
	for _, tc := range []struct {
		status browsernode.PageStateStatus
		want   string
	}{
		{browsernode.PageStateStatus_PAGE_STATE_STATUS_UNKNOWN, "unknown"},
		{browsernode.PageStateStatus_PAGE_STATE_STATUS_READY, "ready"},
		{browsernode.PageStateStatus_PAGE_STATE_STATUS_DEGRADED, "degraded"},
		{browsernode.PageStateStatus_PAGE_STATE_STATUS_BLOCKED, "blocked"},
	} {
		got := pageStateProjection(&browsernode.PageState{Status: tc.status})
		if got["status"] != tc.want {
			t.Errorf("status %s 投影为 %v, want %q", tc.status, got["status"], tc.want)
		}
	}
}

func TestExtractPartialMapsStableSemanticEnvelope(t *testing.T) {
	fx := newLowLevelToolset(t, nil)
	fx.node.extractJSON = `{"title":"Widget"}`
	fx.node.extractStatus = browsernode.ExtractionStatus_EXTRACTION_STATUS_PARTIAL
	fx.node.extractDiagnostics = []*browsernode.ExtractionDiagnostic{{
		Code:      browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_REQUIRED_FIELD_MISSING,
		FieldPath: "$.price", Message: "required value missing",
	}}
	tracker := &runTracker{}
	session := mustOpenSession(t, fx.reg, tracker)

	_, err := fx.reg.Dispatch(context.Background(), tracker.call("extract", map[string]any{
		"session": session,
		"schema": map[string]any{
			"title": map[string]any{"locator": map[string]any{"kind": "css", "value": ".title"}, "type": "string"},
			"price": map[string]any{"locator": map[string]any{"kind": "css", "value": ".price"}, "type": "number", "required": true},
		},
	}))
	var toolErr *ToolError
	if !errors.As(err, &toolErr) || toolErr.Code != CodeRequiredFieldMissing {
		t.Fatalf("partial extract err=%v, want REQUIRED_FIELD_MISSING", err)
	}
	if toolErr.RunID != session || toolErr.SessionID != session || toolErr.SnapshotID == "" || toolErr.Epoch == 0 ||
		toolErr.Reason != "required_field_missing" {
		t.Fatalf("extraction 信封标识不完整: %+v", toolErr)
	}
	if len(toolErr.Details) != 1 || toolErr.Details[0]["status"] != "partial" || toolErr.Details[0]["token_cost"] != uint64(0) {
		t.Fatalf("extraction details 不完整: %+v", toolErr.Details)
	}
}
