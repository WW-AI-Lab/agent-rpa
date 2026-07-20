//go:build integration

package integration

// perception_state_test.go 是 harden-browser-perception-state 的 controlled
// real-Chrome gate：本地 HTTP 页面同时包含商品列表与全局登录遮罩，验证真实
// driver 通道对齐、sensing fail-closed 及受限列表 extraction/provenance。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/cdp"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
)

const perceptionStateChromeEnv = "PRAXIS_RUN_PERCEPTION_STATE_CHROME"

const perceptionStatePageHTML = `<!doctype html>
<html><head><title>perception-state-gate</title><style>
body { margin: 0; font-family: sans-serif; }
.card { margin: 24px; padding: 12px; border: 1px solid #ccc; }
.login-mask { position: fixed; inset: 0; z-index: 1000; background: rgba(0,0,0,.75); display: flex; align-items: center; justify-content: center; }
.dialog { width: 420px; padding: 32px; background: white; }
</style></head><body>
<main id="catalog">
  <article class="card"><h2 class="title">Widget</h2><span class="price">$12.50</span><a href="/p/1">详情</a><button>购买</button></article>
  <article class="card"><h2 class="title">Gadget</h2><span class="price">$8.00</span><a href="/p/2">详情</a><button>购买</button></article>
</main>
<div class="login-mask" role="dialog" aria-modal="true">
  <section class="dialog"><h1>登录</h1><input type="password" aria-label="密码"><button>登录</button></section>
</div>
</body></html>`

func TestRealChromePerceptionStateAndListExtraction(t *testing.T) {
	if os.Getenv(perceptionStateChromeEnv) != "1" {
		t.Skipf("真实 Chrome 感知验收为显式 gate；设置 %s=1 后运行", perceptionStateChromeEnv)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(perceptionStatePageHTML))
	}))
	defer srv.Close()

	client := cdp.NewHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	launch, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "perception-state"},
		Tier:     browsernode.Tier_TIER_T2,
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	session := launch.GetSession()
	defer client.CloseSession(ctx, &browsernode.CloseSessionRequest{Session: session}) //nolint:errcheck
	nav, err := client.Navigate(ctx, &browsernode.NavigateRequest{
		Session: session, Url: srv.URL + "/",
		WaitPolicy: &browsernode.WaitPolicy{Until: browsernode.WaitPolicy_UNTIL_LOAD, TimeoutMs: 15000},
	})
	if err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	channels := []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
	}
	req := &browsernode.SnapshotRequest{Session: session, Page: nav.GetPage(), Channels: channels}
	resp, err := client.Snapshot(ctx, req)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	snap, state := resp.GetSnapshot(), resp.GetSnapshot().GetPageState()
	if snap.GetDomSummary() == "" || len(snap.GetScreenshot().GetData()) == 0 || len(snap.GetAxTree()) == 0 {
		t.Fatalf("真实通道 payload 不完整: ax=%d dom=%d shot=%d", len(snap.GetAxTree()), len(snap.GetDomSummary()), len(snap.GetScreenshot().GetData()))
	}
	if state.GetSnapshotId() == "" || state.GetEpoch() == 0 {
		t.Fatalf("PageState 缺稳定 snapshot/epoch: %+v", state)
	}
	if snap.GetScreenshot().GetSnapshotId() != state.GetSnapshotId() || snap.GetScreenshot().GetEpoch() != state.GetEpoch() {
		t.Fatalf("screenshot 未与 PageState 对齐: screenshot=%s/%d state=%s/%d",
			snap.GetScreenshot().GetSnapshotId(), snap.GetScreenshot().GetEpoch(), state.GetSnapshotId(), state.GetEpoch())
	}
	for _, node := range snap.GetAxTree() {
		if node.GetSnapshotId() != state.GetSnapshotId() || node.GetEpoch() != state.GetEpoch() ||
			node.GetRef().GetSnapshotId() != state.GetSnapshotId() || node.GetRef().GetEpoch() != state.GetEpoch() {
			t.Fatalf("AX node/ref 未与 PageState 对齐: node=%+v state=%s/%d", node, state.GetSnapshotId(), state.GetEpoch())
		}
	}
	for _, channel := range state.GetChannels() {
		if channel.GetAvailability() == browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE &&
			(channel.GetSnapshotId() != state.GetSnapshotId() || channel.GetEpoch() != state.GetEpoch()) {
			t.Fatalf("channel 未与 PageState 对齐: %+v state=%s/%d", channel, state.GetSnapshotId(), state.GetEpoch())
		}
	}
	rawLoginSignal := false
	for _, blocker := range state.GetBlockers() {
		if blocker.GetKind() == browsernode.BlockerKind_BLOCKER_KIND_LOGIN_REQUIRED &&
			!blocker.GetBlocking() && blocker.GetReason() != "" {
			rawLoginSignal = true
		}
	}
	rawGlobalLoginModal := false
	for _, modal := range state.GetModals() {
		if modal.GetVisible() && modal.GetGlobal() && modal.GetLogin() && modal.GetDepth() > 0 {
			rawGlobalLoginModal = true
		}
	}
	if !rawLoginSignal || !rawGlobalLoginModal {
		t.Fatalf("driver 必须返回可复核且尚未裁决的 login/modal 原始信号: blockers=%v modals=%v", state.GetBlockers(), state.GetModals())
	}
	backgroundCandidates := 0
	for _, node := range snap.GetAxTree() {
		if node.GetActionable() && node.GetModalDepth() == 0 {
			backgroundCandidates++
		}
	}
	if backgroundCandidates == 0 {
		t.Fatalf("受控页必须产生背景候选，才能验证全局遮罩 fail-closed: ax=%v", snap.GetAxTree())
	}

	evaluation := sensing.EvaluateSnapshot(req, resp, sensing.EvaluationOptions{})
	if !evaluation.PageState.GetBlocked() || evaluation.PageState.GetPrimaryReason() != "login_required" {
		t.Fatalf("登录遮罩未稳定分类: %+v", evaluation.PageState)
	}
	if len(evaluation.PageState.GetConflicts()) == 0 || len(evaluation.SafeCandidates) != 0 {
		t.Fatalf("遮罩/背景冲突必须 fail closed 且安全候选为 0: conflicts=%v safe=%v", evaluation.PageState.GetConflicts(), evaluation.SafeCandidates)
	}
	if evaluation.TokenCost != 0 || evaluation.LLMCalls != 0 {
		t.Fatalf("规则感知不得产生 LLM/Token: %+v", evaluation)
	}

	schema := `{"version":"1","type":"list","scope":".card","items":{"type":"object","fields":{` +
		`"title":{"type":"string","scope":".title","text":true,"required":true},` +
		`"price":{"type":"number","scope":".price","text":true,"regex":"([0-9.]+)","required":true},` +
		`"href":{"type":"string","scope":"a","attribute":"href","required":true}}}}`
	extracted, err := client.Extract(ctx, &browsernode.ExtractRequest{
		Session: session, Page: nav.GetPage(), Schema: schema,
		SnapshotId: state.GetSnapshotId(), Epoch: state.GetEpoch(),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if extracted.GetStatus() != browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED || len(extracted.GetDiagnostics()) != 0 {
		t.Fatalf("真实列表抽取失败: status=%s diagnostics=%v", extracted.GetStatus(), extracted.GetDiagnostics())
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(extracted.GetData().GetJson()), &items); err != nil || len(items) != 2 {
		t.Fatalf("列表结果异常: items=%v err=%v raw=%s", items, err, extracted.GetData().GetJson())
	}
	if items[0]["title"] != "Widget" || items[0]["price"] != 12.5 || len(extracted.GetProvenance()) != 6 {
		t.Fatalf("列表值/provenance 异常: items=%v provenance=%v", items, extracted.GetProvenance())
	}
	expectedPaths := map[string]bool{
		"$[0].href": false, "$[0].price": false, "$[0].title": false,
		"$[1].href": false, "$[1].price": false, "$[1].title": false,
	}
	for _, provenance := range extracted.GetProvenance() {
		if provenance.GetSnapshotId() != state.GetSnapshotId() || provenance.GetEpoch() != state.GetEpoch() ||
			provenance.GetFieldPath() == "" || provenance.GetSourceLocator() == "" || provenance.GetRef().GetId() == 0 ||
			provenance.GetSourceChannel() != browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY {
			t.Fatalf("字段 provenance 未绑定同一 snapshot/locator/ref: %+v", provenance)
		}
		if _, ok := expectedPaths[provenance.GetFieldPath()]; !ok {
			t.Fatalf("出现未预期的字段 provenance 路径: %+v", provenance)
		}
		expectedPaths[provenance.GetFieldPath()] = true
		if provenance.GetFieldPath() == "$[0].href" || provenance.GetFieldPath() == "$[1].href" {
			if provenance.GetSourceKind() != browsernode.ExtractionSourceKind_EXTRACTION_SOURCE_KIND_ATTRIBUTE || provenance.GetAttribute() != "href" {
				t.Fatalf("href provenance 必须指向 attribute/href: %+v", provenance)
			}
		}
		if provenance.GetFieldPath() == "$[0].price" || provenance.GetFieldPath() == "$[1].price" {
			if provenance.GetSourceKind() != browsernode.ExtractionSourceKind_EXTRACTION_SOURCE_KIND_TEXT || provenance.GetConversion() != "regex->number" {
				t.Fatalf("price provenance 必须记录 text 与 regex->number: %+v", provenance)
			}
		}
	}
	for path, seen := range expectedPaths {
		if !seen {
			t.Fatalf("缺少逐字段 provenance: %s", path)
		}
	}
}
