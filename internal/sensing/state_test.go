package sensing

import (
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

func TestNormalizeLegacySnapshotFailsClosed(t *testing.T) {
	req := &browsernode.SnapshotRequest{Channels: []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
	}}
	resp := &browsernode.SnapshotResponse{Snapshot: &browsernode.MultimodalSnapshot{
		AxTree:     []*browsernode.AxNode{{Ref: &browsernode.ElementRef{Id: 7}, Role: "button", Name: "背景按钮"}},
		DomSummary: ptr("<button>背景按钮</button>"),
	}}
	state := NormalizeSnapshotResponse(req, resp)
	if !state.GetDegraded() || !state.GetBlocked() || state.GetStatus() != browsernode.PageStateStatus_PAGE_STATE_STATUS_DEGRADED {
		t.Fatalf("legacy snapshot 必须 unknown/degraded 且 fail closed: %+v", state)
	}
	for _, channel := range []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
	} {
		if got := channelAvailability(state, channel); got != browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNKNOWN {
			t.Errorf("requested channel %s availability=%s, want UNKNOWN", channel, got)
		}
	}
}

func TestNormalizeCompleteStatePreservesReady(t *testing.T) {
	req := &browsernode.SnapshotRequest{Channels: []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE}}
	resp := &browsernode.SnapshotResponse{Snapshot: &browsernode.MultimodalSnapshot{PageState: &browsernode.PageState{
		Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY, SnapshotId: "snap-1", Epoch: 1,
		Channels: []*browsernode.SnapshotChannelStatus{{
			Channel:      browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
			Availability: browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE,
			SnapshotId:   "snap-1", Epoch: 1,
		}},
	}}}
	state := NormalizeSnapshotResponse(req, resp)
	if state.GetStatus() != browsernode.PageStateStatus_PAGE_STATE_STATUS_READY || state.GetDegraded() || state.GetBlocked() {
		t.Fatalf("完整 state 不应被降级: %+v", state)
	}
}

func TestNormalizeLegacyExtractionNeverTreatsSchemaEchoAsSuccess(t *testing.T) {
	resp := NormalizeExtractionResponse(nil, &browsernode.ExtractResponse{
		Data: &browsernode.StructuredData{Json: `{"schema":"echo"}`},
	})
	if resp.GetStatus() != browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED || len(resp.GetDiagnostics()) == 0 {
		t.Fatalf("legacy extract 必须失败关闭: %+v", resp)
	}
}

func TestNormalizeExtractionRejectsMissingOrCrossSnapshotProvenance(t *testing.T) {
	req := &browsernode.ExtractRequest{SnapshotId: "snap-1", Epoch: 1}
	ready := func() *browsernode.PageState {
		return &browsernode.PageState{Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY, SnapshotId: "snap-1", Epoch: 1}
	}
	missing := NormalizeExtractionResponse(req, &browsernode.ExtractResponse{
		Data:   &browsernode.StructuredData{Json: `{"title":"Widget"}`},
		Status: browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED, PageState: ready(),
	})
	if missing.GetStatus() != browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED ||
		missing.GetDiagnostics()[0].GetMessage() != "MISSING_PROVENANCE" {
		t.Fatalf("非空成功结果缺 provenance 必须失败关闭: %+v", missing)
	}

	mismatch := NormalizeExtractionResponse(req, &browsernode.ExtractResponse{
		Data:   &browsernode.StructuredData{Json: `{"title":"Widget"}`},
		Status: browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED, PageState: ready(),
		Provenance: []*browsernode.FieldProvenance{{
			FieldPath: "$.title", SourceLocator: ".title",
			Ref:           &browsernode.ElementRef{Id: 7, SnapshotId: "snap-2", Epoch: 2},
			SourceChannel: browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
			SourceKind:    browsernode.ExtractionSourceKind_EXTRACTION_SOURCE_KIND_TEXT,
			SnapshotId:    "snap-2", Epoch: 2,
		}},
	})
	if mismatch.GetStatus() != browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED ||
		mismatch.GetDiagnostics()[0].GetCode() != browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_STALE_SNAPSHOT {
		t.Fatalf("跨 snapshot provenance 必须失败关闭: %+v", mismatch)
	}
}

func channelAvailability(state *browsernode.PageState, channel browsernode.SnapshotChannel) browsernode.SnapshotChannelAvailability {
	for _, status := range state.GetChannels() {
		if status.GetChannel() == channel {
			return status.GetAvailability()
		}
	}
	return browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNKNOWN
}

func ptr(v string) *string { return &v }
