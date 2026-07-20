package contracttest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

func testPageStateAlignedAndEpochMonotonic(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	session, page := launchAndNavigate(ctx, t, client, browsernode.Tier_TIER_T1)
	channels := []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT,
	}

	first := snapshotWith(ctx, t, client, session, page, channels, nil)
	assertSnapshotStateAligned(t, first, channels)

	if _, err := client.Navigate(ctx, &browsernode.NavigateRequest{
		Session: session, Page: page, Url: "https://example.com/contract?epoch=2",
	}); err != nil {
		t.Fatalf("Navigate(epoch=2): %v", err)
	}
	second := snapshotWith(ctx, t, client, session, page, channels, nil)
	assertSnapshotStateAligned(t, second, channels)
	if second.GetPageState().GetEpoch() <= first.GetPageState().GetEpoch() {
		t.Fatalf("document replacement 后 epoch 未递增: first=%d second=%d", first.GetPageState().GetEpoch(), second.GetPageState().GetEpoch())
	}
}

func assertSnapshotStateAligned(t *testing.T, snapshot *browsernode.MultimodalSnapshot, requested []browsernode.SnapshotChannel) {
	t.Helper()
	state := snapshot.GetPageState()
	if state == nil || state.GetSnapshotId() == "" || state.GetEpoch() == 0 || state.GetDocumentIdentity() == "" {
		t.Fatalf("PageState 缺少不可变身份字段: %+v", state)
	}
	if state.GetStatus() == browsernode.PageStateStatus_PAGE_STATE_STATUS_UNKNOWN {
		t.Fatalf("新 driver 不得返回 UNKNOWN PageState: %+v", state)
	}
	statuses := map[browsernode.SnapshotChannel]*browsernode.SnapshotChannelStatus{}
	for _, status := range state.GetChannels() {
		statuses[status.GetChannel()] = status
		if status.GetSnapshotId() != state.GetSnapshotId() || status.GetEpoch() != state.GetEpoch() {
			t.Errorf("channel status 与 PageState 未对齐: %+v state=%s/%d", status, state.GetSnapshotId(), state.GetEpoch())
		}
	}
	for _, channel := range requested {
		status := statuses[channel]
		if status == nil || status.GetAvailability() != browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE {
			t.Errorf("requested channel %s 未返回 AVAILABLE: %+v", channel, status)
		}
	}
	for i, node := range snapshot.GetAxTree() {
		if node.GetSnapshotId() != state.GetSnapshotId() || node.GetEpoch() != state.GetEpoch() ||
			node.GetRef().GetSnapshotId() != state.GetSnapshotId() || node.GetRef().GetEpoch() != state.GetEpoch() {
			t.Errorf("AxNode[%d]/ref 与 PageState 未对齐: node=%+v state=%s/%d", i, node, state.GetSnapshotId(), state.GetEpoch())
		}
		if node.GetCandidateSafety() == browsernode.CandidateSafety_CANDIDATE_SAFETY_UNKNOWN {
			t.Errorf("新 driver 候选安全状态不得 UNKNOWN: node=%+v", node)
		}
	}
	if shot := snapshot.GetScreenshot(); shot != nil && len(shot.GetData()) > 0 &&
		(shot.GetSnapshotId() != state.GetSnapshotId() || shot.GetEpoch() != state.GetEpoch()) {
		t.Errorf("Screenshot 与 PageState 未对齐: shot=%s/%d state=%s/%d", shot.GetSnapshotId(), shot.GetEpoch(), state.GetSnapshotId(), state.GetEpoch())
	}
}

func testRestrictedExtractAndProvenance(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	session, page := launchAndNavigate(ctx, t, client, browsernode.Tier_TIER_T1)

	schema := `{"version":"1","type":"object","fields":{"title":{"locator":{"kind":"css","value":"h1"},"type":"string","required":true}}}`
	resp, err := client.Extract(ctx, &browsernode.ExtractRequest{Session: session, Page: page, Schema: schema})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if resp.GetStatus() != browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED {
		t.Fatalf("受支持 schema extraction status=%s diagnostics=%v", resp.GetStatus(), resp.GetDiagnostics())
	}
	if strings.Contains(resp.GetData().GetJson(), `"schema"`) {
		t.Fatalf("Extract 不得回显 schema 冒充数据: %s", resp.GetData().GetJson())
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(resp.GetData().GetJson()), &data); err != nil || data["title"] == "" {
		t.Fatalf("Extract 应返回真实 title: data=%v err=%v raw=%s", data, err, resp.GetData().GetJson())
	}
	state := resp.GetPageState()
	if state == nil || state.GetSnapshotId() == "" || state.GetEpoch() == 0 {
		t.Fatalf("Extract 缺 PageState: %+v", state)
	}
	if len(resp.GetProvenance()) == 0 {
		t.Fatal("Extract 成功字段必须带 provenance")
	}
	for _, provenance := range resp.GetProvenance() {
		if provenance.GetSnapshotId() != state.GetSnapshotId() || provenance.GetEpoch() != state.GetEpoch() || provenance.GetFieldPath() == "" {
			t.Errorf("provenance 未绑定同一 snapshot/field: %+v state=%s/%d", provenance, state.GetSnapshotId(), state.GetEpoch())
		}
	}
}
