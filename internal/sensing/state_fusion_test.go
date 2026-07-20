package sensing

import (
	"bytes"
	"encoding/json"
	"image/color"
	"image/png"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/protobuf/proto"
)

func TestEvaluateSnapshotDistinguishesChannelCompletenessReasons(t *testing.T) {
	const id = "snap-completeness"
	req := &browsernode.SnapshotRequest{Channels: []browsernode.SnapshotChannel{
		chAXTree, chDOMSummary, chScreenshot, chOCR, chNetwork,
	}}
	resp := &browsernode.SnapshotResponse{Snapshot: &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{perceptionCandidate(1, id, 4, "button", mkBox(1, 1, 10, 10))},
		PageState: &browsernode.PageState{
			Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY, SnapshotId: id, Epoch: 4,
			DocumentIdentity: "doc-completeness",
			Channels: []*browsernode.SnapshotChannelStatus{
				perceptionChannel(chAXTree, browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE, id, 4, ""),
				perceptionChannel(chDOMSummary, browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNSUPPORTED, id, 4, "DOM_UNSUPPORTED"),
				perceptionChannel(chScreenshot, browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_TIMEOUT, id, 4, "SCREENSHOT_TIMEOUT"),
				perceptionChannel(chOCR, browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_ERROR, id, 4, "OCR_ERROR"),
				perceptionChannel(chNetwork, browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNSTABLE, id, 4, "DOCUMENT_REPLACED"),
			},
		},
	}}

	got := EvaluateSnapshot(req, resp, EvaluationOptions{Viewport: mkBox(0, 0, 100, 100)})
	want := []browsernode.SnapshotChannelAvailability{
		browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_TIMEOUT,
		browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNSUPPORTED,
		browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_ERROR,
		browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNSTABLE,
	}
	if len(got.MissingChannels) != len(want) {
		t.Fatalf("missing channels=%+v, want 4 explicit reasons", got.MissingChannels)
	}
	for i, availability := range want {
		if got.MissingChannels[i].Availability != availability {
			t.Errorf("missing[%d].availability=%s, want %s", i, got.MissingChannels[i].Availability, availability)
		}
	}
	if !got.PageState.GetDegraded() || !got.PageState.GetBlocked() || got.PageState.GetPrimaryReason() != "unknown" {
		t.Fatalf("incomplete requested channels must fail closed: %+v", got.PageState)
	}
}

func TestEvaluateSnapshotMarksUnrequestedChannelsExplicitly(t *testing.T) {
	const id = "snap-not-requested"
	resp := perceptionFixture(t, id, 1, []browsernode.SnapshotChannel{chAXTree})
	got := EvaluateSnapshot(&browsernode.SnapshotRequest{Channels: []browsernode.SnapshotChannel{chAXTree}}, resp,
		EvaluationOptions{Viewport: mkBox(0, 0, 100, 100)})
	for _, ch := range []browsernode.SnapshotChannel{chScreenshot, chDOMSummary, chOCR, chNetwork} {
		if availabilityFor(got.PageState, ch) != browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_NOT_REQUESTED {
			t.Errorf("channel %s must be not_requested, got %s", ch, availabilityFor(got.PageState, ch))
		}
	}
	if len(got.MissingChannels) != 0 {
		t.Fatalf("not_requested must not be reported as missing: %+v", got.MissingChannels)
	}
}

func TestEvaluateSnapshotRejectsCrossEpochPayload(t *testing.T) {
	const id = "snap-align"
	resp := perceptionFixture(t, id, 9, []browsernode.SnapshotChannel{chAXTree})
	resp.Snapshot.AxTree[0].Epoch = 10
	got := EvaluateSnapshot(&browsernode.SnapshotRequest{Channels: []browsernode.SnapshotChannel{chAXTree}}, resp,
		EvaluationOptions{Viewport: mkBox(0, 0, 100, 100)})
	if availabilityFor(got.PageState, chAXTree) != browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNSTABLE {
		t.Fatalf("cross-epoch AX must be unstable: %+v", got.PageState.GetChannels())
	}
	if !hasConflictKind(got.PageState, browsernode.PageConflictKind_PAGE_CONFLICT_KIND_CHANNEL_MISMATCH) || len(got.SafeCandidates) != 0 {
		t.Fatalf("cross-epoch payload must create conflict and suppress candidates: %+v", got)
	}
}

func TestEvaluateSnapshotClassifiesAllFrozenBlockers(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*browsernode.SnapshotResponse)
		want   browsernode.BlockerKind
		reason string
	}{
		{name: "login_required", want: browsernode.BlockerKind_BLOCKER_KIND_LOGIN_REQUIRED, reason: "login_required", mutate: func(r *browsernode.SnapshotResponse) {
			r.Snapshot.PageState.Modals = []*browsernode.ModalSignal{{Id: "login", Visible: true, Global: true, Login: true, Depth: 2}}
			r.Snapshot.AxTree[0].ModalDepth = proto.Uint32(2)
		}},
		{name: "captcha", want: browsernode.BlockerKind_BLOCKER_KIND_CAPTCHA, reason: "captcha", mutate: func(r *browsernode.SnapshotResponse) {
			r.Snapshot.Ocr = []*browsernode.OcrText{{Text: "captcha", SnapshotId: "snap-blocker", Epoch: 3}}
		}},
		{name: "challenge", want: browsernode.BlockerKind_BLOCKER_KIND_CHALLENGE, reason: "challenge", mutate: func(r *browsernode.SnapshotResponse) {
			r.Snapshot.PageState.Modals = []*browsernode.ModalSignal{{Id: "challenge", Visible: true, Challenge: true, Depth: 1}}
		}},
		{name: "global_modal", want: browsernode.BlockerKind_BLOCKER_KIND_GLOBAL_MODAL, reason: "global_modal", mutate: func(r *browsernode.SnapshotResponse) {
			r.Snapshot.PageState.Modals = []*browsernode.ModalSignal{{Id: "notice", Visible: true, Global: true, Depth: 2}}
			r.Snapshot.AxTree[0].ModalDepth = proto.Uint32(2)
		}},
		{name: "page_error", want: browsernode.BlockerKind_BLOCKER_KIND_PAGE_ERROR, reason: "page_error", mutate: func(r *browsernode.SnapshotResponse) {
			r.Snapshot.Network = []*browsernode.NetworkSignal{{Kind: "document", Status: 503, Phase: browsernode.NetworkSignal_PHASE_LOADING_FAILED, SnapshotId: "snap-blocker", Epoch: 3}}
		}},
		{name: "loading", want: browsernode.BlockerKind_BLOCKER_KIND_LOADING, reason: "loading", mutate: func(r *browsernode.SnapshotResponse) {
			r.Snapshot.Network = []*browsernode.NetworkSignal{{Kind: "document", Phase: browsernode.NetworkSignal_PHASE_REQUEST_SENT, SnapshotId: "snap-blocker", Epoch: 3}}
		}},
		{name: "conflict", want: browsernode.BlockerKind_BLOCKER_KIND_CONFLICT, reason: "conflict", mutate: func(r *browsernode.SnapshotResponse) {
			r.Snapshot.PageState.Conflicts = []*browsernode.PageConflict{{Kind: browsernode.PageConflictKind_PAGE_CONFLICT_KIND_CROSS_MODAL, Channels: []browsernode.SnapshotChannel{chAXTree, chScreenshot}, Reason: "fixture"}}
		}},
		{name: "unknown", want: browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN, reason: "unknown", mutate: func(r *browsernode.SnapshotResponse) {
			r.Snapshot.PageState.Status = browsernode.PageStateStatus_PAGE_STATE_STATUS_DEGRADED
			r.Snapshot.PageState.Degraded = true
		}},
	}
	requested := []browsernode.SnapshotChannel{chAXTree, chScreenshot, chDOMSummary, chOCR, chNetwork}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := perceptionFixture(t, "snap-blocker", 3, requested)
			tc.mutate(resp)
			got := EvaluateSnapshot(&browsernode.SnapshotRequest{Channels: requested}, resp, EvaluationOptions{Viewport: mkBox(0, 0, 100, 100)})
			if !hasBlockerKind(got.PageState, tc.want) || got.PageState.GetPrimaryReason() != tc.reason || !got.PageState.GetBlocked() {
				t.Fatalf("classification=%+v, want kind=%s primary=%q", got.PageState, tc.want, tc.reason)
			}
			if got.LLMCalls != 0 || got.TokenCost != 0 {
				t.Fatalf("rule classifier must remain zero LLM/token: %+v", got)
			}
		})
	}
}

func TestEvaluateSnapshotOwnsFinalClassificationOfDriverRawSignal(t *testing.T) {
	resp := perceptionFixture(t, "snap-driver-signal", 6, []browsernode.SnapshotChannel{chAXTree})
	resp.Snapshot.PageState.Blockers = []*browsernode.PageBlocker{{
		Kind: browsernode.BlockerKind_BLOCKER_KIND_CHALLENGE, Blocking: false,
		Reason: "browser_challenge_signal", EvidenceChannels: []browsernode.SnapshotChannel{chAXTree},
	}}

	got := EvaluateSnapshot(&browsernode.SnapshotRequest{Channels: []browsernode.SnapshotChannel{chAXTree}}, resp,
		EvaluationOptions{Viewport: mkBox(0, 0, 100, 100)})

	if !got.PageState.GetBlocked() || got.PageState.GetPrimaryReason() != "challenge" {
		t.Fatalf("driver 原始信号应由 sensing 升级为最终阻断: %+v", got.PageState)
	}
	foundRaw, foundFinal := false, false
	for _, blocker := range got.PageState.GetBlockers() {
		if blocker.GetKind() != browsernode.BlockerKind_BLOCKER_KIND_CHALLENGE {
			continue
		}
		foundRaw = foundRaw || !blocker.GetBlocking()
		foundFinal = foundFinal || blocker.GetBlocking()
	}
	if !foundRaw || !foundFinal {
		t.Fatalf("应同时保留原始证据与 sensing 最终分类: %+v", got.PageState.GetBlockers())
	}
}

func TestEvaluateSnapshotAggregatesCandidateSafetyReasons(t *testing.T) {
	const id = "snap-candidates"
	resp := perceptionFixture(t, id, 5, []browsernode.SnapshotChannel{chAXTree})
	resp.Snapshot.AxTree = []*browsernode.AxNode{
		perceptionCandidate(1, id, 5, "button", mkBox(1, 1, 10, 10)),
		perceptionCandidate(2, id, 5, "button", mkBox(1, 1, 0, 10)),
		perceptionCandidate(3, id, 5, "button", mkBox(200, 1, 10, 10)),
		perceptionCandidate(4, id, 5, "button", mkBox(1, 1, 10, 10)),
		perceptionCandidate(5, id, 5, "button", mkBox(1, 1, 10, 10)),
		perceptionCandidate(6, id, 5, "button", mkBox(1, 1, 10, 10)),
		perceptionCandidate(7, id, 5, "heading", mkBox(1, 1, 10, 10)),
	}
	resp.Snapshot.AxTree[2].InViewport = proto.Bool(false)
	resp.Snapshot.AxTree[3].Visible = proto.Bool(false)
	resp.Snapshot.AxTree[4].Occluded = proto.Bool(true)
	resp.Snapshot.AxTree[5].Disabled = proto.Bool(true)

	got := EvaluateSnapshot(&browsernode.SnapshotRequest{Channels: []browsernode.SnapshotChannel{chAXTree}}, resp,
		EvaluationOptions{Viewport: mkBox(0, 0, 100, 100)})
	if len(got.SafeCandidates) != 1 || got.SafeCandidates[0].GetRef().GetId() != 1 {
		t.Fatalf("safe candidates=%+v, want only ref=1", got.SafeCandidates)
	}
	for _, reason := range []browsernode.CandidateExclusionReason{
		browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_INVALID_BBOX,
		browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_OUTSIDE_VIEWPORT,
		browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_NOT_VISIBLE,
		browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_OCCLUDED,
		browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_DISABLED,
		browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_NOT_ACTIONABLE,
	} {
		if exclusionCount(got.PageState, reason) == 0 {
			t.Errorf("missing aggregated exclusion reason %s: %+v", reason, got.PageState.GetCandidates())
		}
	}
}

func TestEvaluateSnapshotModalDepthSuppressesOnlyBackground(t *testing.T) {
	const id = "snap-modal-depth"
	resp := perceptionFixture(t, id, 2, []browsernode.SnapshotChannel{chAXTree})
	resp.Snapshot.PageState.Modals = []*browsernode.ModalSignal{{Id: "modal", Visible: true, Global: true, Depth: 2}}
	background := perceptionCandidate(1, id, 2, "button", mkBox(1, 1, 10, 10))
	foreground := perceptionCandidate(2, id, 2, "button", mkBox(20, 1, 10, 10))
	foreground.ModalDepth = proto.Uint32(2)
	resp.Snapshot.AxTree = []*browsernode.AxNode{background, foreground}

	got := EvaluateSnapshot(&browsernode.SnapshotRequest{Channels: []browsernode.SnapshotChannel{chAXTree}}, resp,
		EvaluationOptions{Viewport: mkBox(0, 0, 100, 100)})
	if len(got.SafeCandidates) != 1 || got.SafeCandidates[0].GetRef().GetId() != 2 {
		t.Fatalf("global modal must leave only modal candidate safe: %+v", got.SafeCandidates)
	}
	if exclusionCount(got.PageState, browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_BEHIND_MODAL) != 1 {
		t.Fatalf("background candidate must aggregate behind_modal: %+v", got.PageState.GetCandidates())
	}
}

func TestEvaluateSnapshotVisualModalConflictFailsClosedAndIsByteStable(t *testing.T) {
	const id = "snap-visual-conflict"
	requested := []browsernode.SnapshotChannel{chAXTree, chScreenshot, chDOMSummary}
	resp := perceptionFixture(t, id, 7, requested)
	resp.Snapshot.PageState.Modals = []*browsernode.ModalSignal{{Id: "login-mask", Visible: true, Global: true, Login: true, Depth: 3, Box: mkBox(0, 0, 100, 100)}}
	resp.Snapshot.AxTree[0].ModalDepth = proto.Uint32(0) // AX/DOM 只暴露遮罩后的背景候选。

	first := EvaluateSnapshot(&browsernode.SnapshotRequest{Channels: requested}, resp, EvaluationOptions{Viewport: mkBox(0, 0, 100, 100)})
	second := EvaluateSnapshot(&browsernode.SnapshotRequest{Channels: requested}, resp, EvaluationOptions{Viewport: mkBox(0, 0, 100, 100)})
	if !first.PageState.GetBlocked() || first.PageState.GetPrimaryReason() != "login_required" ||
		!hasConflictKind(first.PageState, browsernode.PageConflictKind_PAGE_CONFLICT_KIND_CROSS_MODAL) || len(first.SafeCandidates) != 0 {
		t.Fatalf("visual mask + background AX/DOM must fail closed: %+v", first)
	}
	a, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal first: %v", err)
	}
	b, err := json.Marshal(second)
	if err != nil {
		t.Fatalf("marshal second: %v", err)
	}
	if !bytes.Equal(a, b) {
		t.Fatalf("same fixture must be byte stable\nfirst=%s\nsecond=%s", a, b)
	}
}

func TestEvaluateSnapshotAuditHasLimitsHashesAndNoRawPayload(t *testing.T) {
	const (
		id     = "snap-audit"
		secret = "hunter2-audit-secret"
	)
	requested := []browsernode.SnapshotChannel{chAXTree, chScreenshot, chDOMSummary}
	resp := perceptionFixture(t, id, 8, requested)
	dom := `<html><input type="password" value="` + secret + `"></html>`
	resp.Snapshot.DomSummary = &dom
	resp.Snapshot.Screenshot.Data = append([]byte("FULL_SCREENSHOT_BYTES:"), []byte(secret)...)

	got := EvaluateSnapshot(&browsernode.SnapshotRequest{Channels: requested}, resp, EvaluationOptions{
		Viewport: mkBox(0, 0, 100, 100), MaxDOMSummaryBytes: 16, MaxScreenshotBytes: 16,
	})
	if availabilityFor(got.PageState, chDOMSummary) != browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_ERROR ||
		availabilityFor(got.PageState, chScreenshot) != browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_ERROR {
		t.Fatalf("oversized DOM/screenshot must be explicit errors: %+v", got.PageState.GetChannels())
	}
	if got.Audit.DOMBytes != len(dom) || got.Audit.ScreenshotBytes != len(resp.Snapshot.Screenshot.Data) ||
		got.Audit.DOMHash == "" || got.Audit.ScreenshotHash == "" {
		t.Fatalf("audit must retain only size/hash evidence: %+v", got.Audit)
	}
	raw, err := json.Marshal(got.Audit)
	if err != nil {
		t.Fatalf("marshal audit: %v", err)
	}
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "<html") || strings.Contains(string(raw), "FULL_SCREENSHOT_BYTES") {
		t.Fatalf("audit leaked raw DOM/screenshot: %s", raw)
	}
	if got.LLMCalls != 0 || got.TokenCost != 0 || got.Audit.LLMCalls != 0 || got.Audit.TokenCost != 0 {
		t.Fatalf("rule path must record LLM=0/token=0: result=%+v audit=%+v", got, got.Audit)
	}
}

func TestCredentialRegionIsMaskedBeforeArtifactPersistence(t *testing.T) {
	white := makeSolidPNG(t, 20, 20, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	store := NewArtifactStore(t.TempDir())
	uri, err := store.Put("mask-first", 0, white, []*browsernode.BoundingBox{mkBox(2, 2, 8, 8)})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	raw, err := store.Get(uri)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode persisted image: %v", err)
	}
	r, g, b, _ := img.At(5, 5).RGBA()
	if r != 0 || g != 0 || b != 0 {
		t.Fatalf("credential region persisted before masking: rgb=(%d,%d,%d)", r, g, b)
	}
	r, g, b, _ = img.At(15, 15).RGBA()
	if r == 0 && g == 0 && b == 0 {
		t.Fatal("mask unexpectedly covered non-credential region")
	}
}

func perceptionFixture(t *testing.T, id string, epoch uint64, requested []browsernode.SnapshotChannel) *browsernode.SnapshotResponse {
	t.Helper()
	dom := `[ref=1] role="button" name="提交"`
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{perceptionCandidate(1, id, epoch, "button", mkBox(1, 1, 10, 10))},
		PageState: &browsernode.PageState{
			Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_READY, SnapshotId: id, Epoch: epoch,
			Url: "https://example.test/page", Title: "fixture", DocumentIdentity: "doc-" + id,
		},
	}
	for _, ch := range requested {
		snap.PageState.Channels = append(snap.PageState.Channels,
			perceptionChannel(ch, browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE, id, epoch, ""))
		switch ch {
		case chScreenshot:
			snap.Screenshot = &browsernode.Screenshot{Data: realPNG(t, 100, 100), MimeType: "image/png", DevicePixelRatio: 1, SnapshotId: id, Epoch: epoch}
		case chDOMSummary:
			snap.DomSummary = &dom
		}
	}
	return &browsernode.SnapshotResponse{Snapshot: snap}
}

func perceptionCandidate(idNum int64, snapshotID string, epoch uint64, role string, box *browsernode.BoundingBox) *browsernode.AxNode {
	return &browsernode.AxNode{
		Ref:  &browsernode.ElementRef{Id: idNum, SnapshotId: snapshotID, Epoch: epoch, SourceChannels: []browsernode.SnapshotChannel{chAXTree}},
		Role: role, Name: "fixture", Box: box, SnapshotId: snapshotID, Epoch: epoch,
		Visible: proto.Bool(true), Occluded: proto.Bool(false), InViewport: proto.Bool(true), Disabled: proto.Bool(false), Actionable: proto.Bool(true),
		SourceChannels: []browsernode.SnapshotChannel{chAXTree},
	}
}

func perceptionChannel(ch browsernode.SnapshotChannel, availability browsernode.SnapshotChannelAvailability, id string, epoch uint64, code string) *browsernode.SnapshotChannelStatus {
	return &browsernode.SnapshotChannelStatus{Channel: ch, Availability: availability, ErrorCode: code, PayloadHash: "sha256:fixture", SnapshotId: id, Epoch: epoch}
}

func availabilityFor(state *browsernode.PageState, ch browsernode.SnapshotChannel) browsernode.SnapshotChannelAvailability {
	for _, status := range state.GetChannels() {
		if status.GetChannel() == ch {
			return status.GetAvailability()
		}
	}
	return browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNKNOWN
}

func hasBlockerKind(state *browsernode.PageState, kind browsernode.BlockerKind) bool {
	for _, blocker := range state.GetBlockers() {
		if blocker.GetKind() == kind {
			return true
		}
	}
	return false
}

func hasConflictKind(state *browsernode.PageState, kind browsernode.PageConflictKind) bool {
	for _, conflict := range state.GetConflicts() {
		if conflict.GetKind() == kind {
			return true
		}
	}
	return false
}

func exclusionCount(state *browsernode.PageState, reason browsernode.CandidateExclusionReason) uint32 {
	for _, count := range state.GetCandidates().GetExcluded() {
		if count.GetReason() == reason {
			return count.GetCount()
		}
	}
	return 0
}
