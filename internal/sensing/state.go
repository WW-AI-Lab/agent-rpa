package sensing

// state.go 冻结 browser-perception-state 的 Go 侧共享类型与 legacy 归一化规则。
// driver/sensing/orchestrator/inbound 均消费同一 proto 事实信封，不在各层复制枚举。

import (
	"fmt"
	"sort"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/protobuf/proto"
)

// 共享类型别名使上层可在不重新定义 wire 枚举的前提下使用 domain 名称。
type (
	PageState              = browsernode.PageState
	ChannelStatus          = browsernode.SnapshotChannelStatus
	Blocker                = browsernode.PageBlocker
	PageConflict           = browsernode.PageConflict
	CandidateSafetySummary = browsernode.CandidateSafetySummary
	ExtractionDiagnostic   = browsernode.ExtractionDiagnostic
	FieldProvenance        = browsernode.FieldProvenance
)

const (
	LegacyMissingPageState  = "LEGACY_MISSING_PAGE_STATE"
	MissingChannelStatus    = "MISSING_CHANNEL_STATUS"
	MissingSnapshotIdentity = "MISSING_SNAPSHOT_IDENTITY"
	ExtractionStatusUnknown = "EXTRACTION_STATUS_UNKNOWN"
)

var allSnapshotChannels = []browsernode.SnapshotChannel{
	browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
	browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT,
	browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
	browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR,
	browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK,
}

// NormalizeSnapshotResponse 复制并归一化 Snapshot 响应。它绝不从 legacy payload
// 猜测“页面安全”：缺 PageState、snapshot_id/epoch 或 requested channel status
// 都会得到 unknown/degraded + blocking unknown，使安全敏感调用失败关闭。
func NormalizeSnapshotResponse(req *browsernode.SnapshotRequest, resp *browsernode.SnapshotResponse) *browsernode.PageState {
	var state *browsernode.PageState
	if resp != nil && resp.GetSnapshot() != nil && resp.GetSnapshot().GetPageState() != nil {
		state = proto.Clone(resp.GetSnapshot().GetPageState()).(*browsernode.PageState)
	} else {
		state = &browsernode.PageState{
			Status:        browsernode.PageStateStatus_PAGE_STATE_STATUS_DEGRADED,
			Degraded:      true,
			Blocked:       true,
			PrimaryReason: "unknown",
			Blockers: []*browsernode.PageBlocker{{
				Kind:     browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN,
				Blocking: true,
				Reason:   LegacyMissingPageState,
			}},
		}
	}

	if state.GetSnapshotId() == "" || state.GetEpoch() == 0 {
		degradeState(state, MissingSnapshotIdentity)
	}

	requested := requestedChannels(req)
	statuses := make(map[browsernode.SnapshotChannel]*browsernode.SnapshotChannelStatus, len(state.GetChannels()))
	for _, status := range state.GetChannels() {
		if status != nil {
			statuses[status.GetChannel()] = status
		}
	}
	for _, channel := range allSnapshotChannels {
		_, wanted := requested[channel]
		status, present := statuses[channel]
		if !wanted {
			if !present {
				state.Channels = append(state.Channels, &browsernode.SnapshotChannelStatus{
					Channel: channel, Availability: browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_NOT_REQUESTED,
					SnapshotId: state.GetSnapshotId(), Epoch: state.GetEpoch(),
				})
			}
			continue
		}
		if !present || status.GetAvailability() == browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNKNOWN {
			if !present {
				status = &browsernode.SnapshotChannelStatus{Channel: channel}
				state.Channels = append(state.Channels, status)
			}
			status.Availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNKNOWN
			status.ErrorCode = MissingChannelStatus
			status.SnapshotId = state.GetSnapshotId()
			status.Epoch = state.GetEpoch()
			degradeState(state, MissingChannelStatus)
		}
	}
	sort.Slice(state.Channels, func(i, j int) bool { return state.Channels[i].GetChannel() < state.Channels[j].GetChannel() })
	return state
}

// NormalizeExtractionResponse 复制并归一化 Extract 响应。零值 status 绝不表示
// 成功；旧 driver 的 data 即使非空也只能作为 degraded payload 供兼容读取。
func NormalizeExtractionResponse(req *browsernode.ExtractRequest, resp *browsernode.ExtractResponse) *browsernode.ExtractResponse {
	if resp == nil {
		resp = &browsernode.ExtractResponse{}
	} else {
		resp = proto.Clone(resp).(*browsernode.ExtractResponse)
	}
	if resp.GetStatus() == browsernode.ExtractionStatus_EXTRACTION_STATUS_UNKNOWN {
		resp.Status = browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED
		resp.Diagnostics = append(resp.Diagnostics, &browsernode.ExtractionDiagnostic{
			Code:    browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_UNKNOWN,
			Message: ExtractionStatusUnknown,
		})
	}
	if resp.GetPageState() == nil {
		resp.PageState = &browsernode.PageState{
			Status: browsernode.PageStateStatus_PAGE_STATE_STATUS_DEGRADED, Degraded: true,
			Blocked: true, PrimaryReason: "unknown",
			Blockers: []*browsernode.PageBlocker{{Kind: browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN, Blocking: true, Reason: LegacyMissingPageState}},
		}
	}
	if resp.GetPageState().GetSnapshotId() == "" || resp.GetPageState().GetEpoch() == 0 {
		degradeState(resp.PageState, MissingSnapshotIdentity)
	}
	if req != nil && (req.GetSnapshotId() != "" || req.GetEpoch() != 0) &&
		(req.GetSnapshotId() != resp.GetPageState().GetSnapshotId() || req.GetEpoch() != resp.GetPageState().GetEpoch()) {
		resp.Status = browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED
		appendExtractionDiagnostic(resp, &browsernode.ExtractionDiagnostic{
			Code: browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_STALE_SNAPSHOT,
			Message: fmt.Sprintf("requested snapshot %s/%d does not match response %s/%d",
				req.GetSnapshotId(), req.GetEpoch(), resp.GetPageState().GetSnapshotId(), resp.GetPageState().GetEpoch()),
		})
	}
	for _, item := range resp.GetProvenance() {
		if item == nil || item.GetFieldPath() == "" || item.GetRef() == nil || item.GetRef().GetId() == 0 ||
			item.GetSourceChannel() == browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_UNSPECIFIED ||
			item.GetSourceKind() == browsernode.ExtractionSourceKind_EXTRACTION_SOURCE_KIND_UNKNOWN {
			resp.Status = browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED
			appendExtractionDiagnostic(resp, &browsernode.ExtractionDiagnostic{
				Code:    browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_UNKNOWN,
				Message: "INVALID_PROVENANCE",
			})
			continue
		}
		if item.GetSnapshotId() != resp.GetPageState().GetSnapshotId() || item.GetEpoch() != resp.GetPageState().GetEpoch() ||
			item.GetRef().GetSnapshotId() != item.GetSnapshotId() || item.GetRef().GetEpoch() != item.GetEpoch() {
			resp.Status = browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED
			appendExtractionDiagnostic(resp, &browsernode.ExtractionDiagnostic{
				Code:      browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_STALE_SNAPSHOT,
				FieldPath: item.GetFieldPath(), Message: "PROVENANCE_SNAPSHOT_MISMATCH",
			})
		}
	}
	data := strings.TrimSpace(resp.GetData().GetJson())
	meaningfulData := data != "" && data != "null" && data != "{}" && data != "[]"
	if resp.GetStatus() == browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED && meaningfulData && len(resp.GetProvenance()) == 0 {
		resp.Status = browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED
		appendExtractionDiagnostic(resp, &browsernode.ExtractionDiagnostic{
			Code:    browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_UNKNOWN,
			Message: "MISSING_PROVENANCE",
		})
	}
	if resp.GetStatus() == browsernode.ExtractionStatus_EXTRACTION_STATUS_PARTIAL && len(resp.GetDiagnostics()) == 0 {
		resp.Status = browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED
		appendExtractionDiagnostic(resp, &browsernode.ExtractionDiagnostic{
			Code:    browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_UNKNOWN,
			Message: "PARTIAL_WITHOUT_DIAGNOSTIC",
		})
	}
	for _, diagnostic := range resp.GetDiagnostics() {
		if diagnostic == nil || diagnostic.GetCode() == browsernode.ExtractionDiagnosticCode_EXTRACTION_DIAGNOSTIC_CODE_UNKNOWN {
			resp.Status = browsernode.ExtractionStatus_EXTRACTION_STATUS_FAILED
		}
	}
	return resp
}

func appendExtractionDiagnostic(resp *browsernode.ExtractResponse, candidate *browsernode.ExtractionDiagnostic) {
	for _, existing := range resp.GetDiagnostics() {
		if existing.GetCode() == candidate.GetCode() && existing.GetFieldPath() == candidate.GetFieldPath() && existing.GetMessage() == candidate.GetMessage() {
			return
		}
	}
	resp.Diagnostics = append(resp.Diagnostics, candidate)
}

func requestedChannels(req *browsernode.SnapshotRequest) map[browsernode.SnapshotChannel]bool {
	requested := map[browsernode.SnapshotChannel]bool{}
	if req == nil || len(req.GetChannels()) == 0 {
		requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE] = true
		requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT] = true
		return requested
	}
	for _, channel := range req.GetChannels() {
		if channel != browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_UNSPECIFIED {
			requested[channel] = true
		}
	}
	requested[browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE] = true
	return requested
}

func degradeState(state *browsernode.PageState, reason string) {
	state.Status = browsernode.PageStateStatus_PAGE_STATE_STATUS_DEGRADED
	state.Degraded = true
	state.Blocked = true
	if state.PrimaryReason == "" {
		state.PrimaryReason = "unknown"
	}
	for _, blocker := range state.Blockers {
		if blocker.GetKind() == browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN && blocker.GetReason() == reason {
			return
		}
	}
	state.Blockers = append(state.Blockers, &browsernode.PageBlocker{
		Kind: browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN, Blocking: true, Reason: reason,
	})
}
