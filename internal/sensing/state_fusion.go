package sensing

// state_fusion.go 实现 browser-perception-state 的确定性融合切片。它只消费
// BrowserNode 冻结契约中的原始事实，不持有 cognition、logger、随机源或时钟：
// 相同输入和规则版本必须得到相同 PageState、候选集合与审计摘要（I-4/I-6）。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	_ "image/png"
	"math"
	"sort"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/protobuf/proto"
)

const (
	// PerceptionRuleVersion 随影响分类或候选结果的规则变更递增。审计面只
	// 记录版本与 hash，不记录 DOM、截图或候选文本原文。
	PerceptionRuleVersion = "browser-perception-state/v1"

	DefaultDOMSummaryLimit = 256 << 10
	DefaultScreenshotLimit = 8 << 20

	DiagnosticSnapshotMismatch = "SNAPSHOT_ALIGNMENT_MISMATCH"
	DiagnosticDocumentMissing  = "DOCUMENT_IDENTITY_MISSING"
	DiagnosticEmptyPayload     = "CHANNEL_PAYLOAD_EMPTY"
	DiagnosticSizeLimit        = "SIZE_LIMIT"
	DiagnosticChannelMissing   = "CHANNEL_INCOMPLETE"
)

// EvaluationOptions 控制纯规则求值。零值使用保守默认大小上限；Viewport
// 为空时优先从截图尺寸推导，仍不可得则要求 driver 的 in_viewport 信号。
type EvaluationOptions struct {
	Viewport           *browsernode.BoundingBox
	MaxDOMSummaryBytes int
	MaxScreenshotBytes int
}

// PerceptionDiagnostic 只携带稳定 code 与 channel，不携带页面原文，因而可
// 安全进入日志或错误 details。
type PerceptionDiagnostic struct {
	Code    string                      `json:"code"`
	Channel browsernode.SnapshotChannel `json:"channel,omitempty"`
}

// MissingChannel 保留 requested channel 的明确不可用原因。availability 可为
// unsupported/timeout/error/unstable/unknown；未请求通道不进入此切片。
type MissingChannel struct {
	Channel      browsernode.SnapshotChannel             `json:"channel"`
	Availability browsernode.SnapshotChannelAvailability `json:"availability"`
	ErrorCode    string                                  `json:"error_code,omitempty"`
}

// AuditChannel 是可记录的逐通道摘要，只含状态、hash 和大小。
type AuditChannel struct {
	Channel      browsernode.SnapshotChannel             `json:"channel"`
	Availability browsernode.SnapshotChannelAvailability `json:"availability"`
	ErrorCode    string                                  `json:"error_code,omitempty"`
	PayloadHash  string                                  `json:"payload_hash,omitempty"`
}

// PerceptionAuditRecord 是感知规则路径唯一应写入日志的形状。它刻意不包含
// URL、title、DOM、截图 bytes、AX name 或 OCR text，防止完整页面/凭据落痕。
type PerceptionAuditRecord struct {
	RuleVersion     string                      `json:"rule_version"`
	SnapshotID      string                      `json:"snapshot_id"`
	Epoch           uint64                      `json:"epoch"`
	Status          browsernode.PageStateStatus `json:"status"`
	Blocked         bool                        `json:"blocked"`
	PrimaryReason   string                      `json:"primary_reason,omitempty"`
	Channels        []AuditChannel              `json:"channels"`
	BlockerKinds    []browsernode.BlockerKind   `json:"blocker_kinds,omitempty"`
	CandidateTotal  uint32                      `json:"candidate_total"`
	CandidateSafe   uint32                      `json:"candidate_safe"`
	DOMBytes        int                         `json:"dom_bytes"`
	DOMHash         string                      `json:"dom_hash,omitempty"`
	ScreenshotBytes int                         `json:"screenshot_bytes"`
	ScreenshotHash  string                      `json:"screenshot_hash,omitempty"`
	LLMCalls        uint64                      `json:"llm_calls"`
	TokenCost       uint64                      `json:"token_cost"`
}

// PerceptionEvaluation 是一次求值结果。SafeCandidates 与 ExcludedCandidates
// 都是输入节点的深拷贝；调用方可投影 safe 列表而不改写 driver 原始响应。
type PerceptionEvaluation struct {
	PageState          *browsernode.PageState `json:"page_state"`
	SafeCandidates     []*browsernode.AxNode  `json:"safe_candidates"`
	ExcludedCandidates []*browsernode.AxNode  `json:"excluded_candidates"`
	MissingChannels    []MissingChannel       `json:"missing_channels,omitempty"`
	Diagnostics        []PerceptionDiagnostic `json:"diagnostics,omitempty"`
	Audit              PerceptionAuditRecord  `json:"audit"`
	LLMCalls           uint64                 `json:"llm_calls"`
	TokenCost          uint64                 `json:"token_cost"`
}

// EvaluateSnapshot 对单个 BrowserNode 响应完成：legacy fail-safe 归一化、
// snapshot/epoch 对齐和通道完整性校验、零 LLM blocker 分类、候选安全过滤、
// 最小审计摘要生成。任何不可判定状态都失败关闭，但本函数不产生输入副作用。
func EvaluateSnapshot(req *browsernode.SnapshotRequest, resp *browsernode.SnapshotResponse, opts EvaluationOptions) *PerceptionEvaluation {
	state := NormalizeSnapshotResponse(req, resp)
	var snap *browsernode.MultimodalSnapshot
	if resp != nil {
		snap = resp.GetSnapshot()
	}
	if snap == nil {
		snap = &browsernode.MultimodalSnapshot{}
	}

	domLimit := opts.MaxDOMSummaryBytes
	if domLimit <= 0 {
		domLimit = DefaultDOMSummaryLimit
	}
	shotLimit := opts.MaxScreenshotBytes
	if shotLimit <= 0 {
		shotLimit = DefaultScreenshotLimit
	}

	result := &PerceptionEvaluation{PageState: state}
	validateSnapshotEnvelope(req, snap, state, domLimit, shotLimit, result)
	classifyBlockers(snap, state, domLimit)
	classifyCandidates(snap, state, resolveViewport(opts.Viewport, snap, shotLimit), result)
	result.Audit = buildPerceptionAudit(snap, state)
	// LLMCalls/TokenCost 的零值是本 API 的冻结语义。实现没有可注入认知端口，
	// 因而调用方不能通过配置把规则路径悄然切换为 LLM 分类。
	return result
}

func validateSnapshotEnvelope(req *browsernode.SnapshotRequest, snap *browsernode.MultimodalSnapshot, state *browsernode.PageState, domLimit, shotLimit int, result *PerceptionEvaluation) {
	wanted := requestedChannels(req)
	statuses := make(map[browsernode.SnapshotChannel]*browsernode.SnapshotChannelStatus, len(state.GetChannels()))
	duplicate := map[browsernode.SnapshotChannel]bool{}
	for _, status := range state.GetChannels() {
		if status == nil {
			continue
		}
		if _, ok := statuses[status.GetChannel()]; ok {
			duplicate[status.GetChannel()] = true
			continue
		}
		statuses[status.GetChannel()] = status
	}

	unstableChannels := map[browsernode.SnapshotChannel]bool{}
	if state.GetDocumentIdentity() == "" {
		degradeState(state, DiagnosticDocumentMissing)
		appendDiagnostic(result, DiagnosticDocumentMissing, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_UNSPECIFIED)
	}

	for _, ch := range allSnapshotChannels {
		status := statuses[ch]
		if status == nil {
			continue // NormalizeSnapshotResponse 已补齐全部冻结通道。
		}
		if duplicate[ch] {
			markChannelUnstable(status, DiagnosticSnapshotMismatch)
			unstableChannels[ch] = true
		}
		if status.GetSnapshotId() != state.GetSnapshotId() || status.GetEpoch() != state.GetEpoch() {
			markChannelUnstable(status, DiagnosticSnapshotMismatch)
			unstableChannels[ch] = true
		}
		if !wanted[ch] {
			// AX 恒被 requestedChannels 加入。其余未请求通道必须显式标成
			// not_requested；driver 额外返回 payload 只做诊断，不消费为事实。
			if status.GetAvailability() != browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_NOT_REQUESTED {
				markChannelUnstable(status, DiagnosticSnapshotMismatch)
				unstableChannels[ch] = true
			}
			continue
		}

		if status.GetAvailability() == browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE {
			if !channelPayloadPresent(ch, snap) {
				status.Availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_ERROR
				status.ErrorCode = DiagnosticEmptyPayload
				appendDiagnostic(result, DiagnosticEmptyPayload, ch)
			}
		}
		if ch == chDOMSummary && len(snap.GetDomSummary()) > domLimit {
			status.Availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_ERROR
			status.ErrorCode = DiagnosticSizeLimit
			appendDiagnostic(result, DiagnosticSizeLimit, ch)
		}
		if ch == chScreenshot && len(snap.GetScreenshot().GetData()) > shotLimit {
			status.Availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_ERROR
			status.ErrorCode = DiagnosticSizeLimit
			appendDiagnostic(result, DiagnosticSizeLimit, ch)
		}

		if status.GetAvailability() == browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE {
			if !payloadAligned(ch, snap, state.GetSnapshotId(), state.GetEpoch()) {
				markChannelUnstable(status, DiagnosticSnapshotMismatch)
				unstableChannels[ch] = true
			}
		}
		if status.GetAvailability() != browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE {
			result.MissingChannels = append(result.MissingChannels, MissingChannel{
				Channel: ch, Availability: status.GetAvailability(), ErrorCode: status.GetErrorCode(),
			})
			degradeState(state, DiagnosticChannelMissing)
			if status.GetAvailability() == browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNSTABLE {
				state.Status = browsernode.PageStateStatus_PAGE_STATE_STATUS_UNSTABLE
			}
		}
	}

	if len(unstableChannels) > 0 {
		channels := sortedChannels(unstableChannels)
		addConflict(state, &browsernode.PageConflict{
			Kind:     browsernode.PageConflictKind_PAGE_CONFLICT_KIND_CHANNEL_MISMATCH,
			Channels: channels,
			Reason:   DiagnosticSnapshotMismatch,
		})
		state.Status = browsernode.PageStateStatus_PAGE_STATE_STATUS_UNSTABLE
		state.Degraded = true
		state.Blocked = true
		appendDiagnostic(result, DiagnosticSnapshotMismatch, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_UNSPECIFIED)
	}

	sort.Slice(result.MissingChannels, func(i, j int) bool {
		return result.MissingChannels[i].Channel < result.MissingChannels[j].Channel
	})
	sort.Slice(result.Diagnostics, func(i, j int) bool {
		if result.Diagnostics[i].Code != result.Diagnostics[j].Code {
			return result.Diagnostics[i].Code < result.Diagnostics[j].Code
		}
		return result.Diagnostics[i].Channel < result.Diagnostics[j].Channel
	})
}

func channelPayloadPresent(ch browsernode.SnapshotChannel, snap *browsernode.MultimodalSnapshot) bool {
	switch ch {
	case chAXTree:
		// 空 AX 树在没有可交互节点的页面是有效 payload；逐通道 status/hash
		// 承担“已采集”的可观测证据。
		return true
	case chScreenshot:
		return snap.GetScreenshot() != nil && len(snap.GetScreenshot().GetData()) > 0
	case chDOMSummary:
		return snap.DomSummary != nil && snap.GetDomSummary() != ""
	case chOCR, chNetwork:
		// OCR/网络结果可合法为空；status=available 表示采集已完成。
		return true
	default:
		return false
	}
}

func payloadAligned(ch browsernode.SnapshotChannel, snap *browsernode.MultimodalSnapshot, id string, epoch uint64) bool {
	match := func(gotID string, gotEpoch uint64) bool { return gotID == id && gotEpoch == epoch }
	switch ch {
	case chAXTree:
		for _, n := range snap.GetAxTree() {
			if n == nil || !match(n.GetSnapshotId(), n.GetEpoch()) || n.GetRef() == nil ||
				!match(n.GetRef().GetSnapshotId(), n.GetRef().GetEpoch()) {
				return false
			}
		}
	case chScreenshot:
		shot := snap.GetScreenshot()
		return shot != nil && match(shot.GetSnapshotId(), shot.GetEpoch())
	case chOCR:
		for _, span := range snap.GetOcr() {
			if span == nil || !match(span.GetSnapshotId(), span.GetEpoch()) {
				return false
			}
		}
	case chNetwork:
		for _, signal := range snap.GetNetwork() {
			if signal == nil || !match(signal.GetSnapshotId(), signal.GetEpoch()) {
				return false
			}
		}
	}
	return true
}

func markChannelUnstable(status *browsernode.SnapshotChannelStatus, code string) {
	status.Availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_UNSTABLE
	status.ErrorCode = code
}

func appendDiagnostic(result *PerceptionEvaluation, code string, ch browsernode.SnapshotChannel) {
	for _, item := range result.Diagnostics {
		if item.Code == code && item.Channel == ch {
			return
		}
	}
	result.Diagnostics = append(result.Diagnostics, PerceptionDiagnostic{Code: code, Channel: ch})
}

func classifyBlockers(snap *browsernode.MultimodalSnapshot, state *browsernode.PageState, domLimit int) {
	// 先保留 driver 已给出的冻结分类；随后只追加通用规则信号。
	blockers := append([]*browsernode.PageBlocker(nil), state.GetBlockers()...)
	// driver adapter 将原始信号投影为 blocking=false 的 PageBlocker 证据，
	// 最终阻断仍在本层产生，避免 transport adapter 越权分类。
	for _, evidence := range state.GetBlockers() {
		if evidence == nil || evidence.GetBlocking() || evidence.GetKind() == browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN {
			continue
		}
		blockers = append(blockers, ruleBlocker(
			evidence.GetKind(), "DRIVER_RAW_SIGNAL", evidence.GetEvidenceChannels()...,
		))
	}
	text := pageSignalText(snap, domLimit)

	visibleGlobal := false
	loginModal := false
	challengeModal := false
	maxModalDepth := uint32(0)
	for _, modal := range state.GetModals() {
		if modal == nil || !modal.GetVisible() {
			continue
		}
		if modal.GetGlobal() {
			visibleGlobal = true
			if modal.GetDepth() > maxModalDepth {
				maxModalDepth = modal.GetDepth()
			}
		}
		loginModal = loginModal || modal.GetLogin()
		challengeModal = challengeModal || modal.GetChallenge()
	}

	hasPassword := false
	backgroundAX := false
	for _, n := range snap.GetAxTree() {
		if n == nil {
			continue
		}
		hasPassword = hasPassword || isCredentialRole(n.GetRole())
		if visibleGlobal && n.GetModalDepth() < maxModalDepth {
			backgroundAX = true
		}
	}

	// password/secret 类可交互控件本身就是授权状态不足的保守信号；安全层
	// 宁可升级人工，也不能因站点未包含固定“登录”文案而放行凭据输入。
	if loginModal || hasPassword || containsAny(text, loginMarkers...) {
		blockers = append(blockers, ruleBlocker(browsernode.BlockerKind_BLOCKER_KIND_LOGIN_REQUIRED, "LOGIN_SIGNAL", chAXTree, chDOMSummary, chScreenshot))
	}
	if containsAny(text, captchaMarkers...) {
		blockers = append(blockers, ruleBlocker(browsernode.BlockerKind_BLOCKER_KIND_CAPTCHA, "CAPTCHA_SIGNAL", chAXTree, chDOMSummary, chOCR))
	}
	if challengeModal || containsAny(text, challengeMarkers...) {
		blockers = append(blockers, ruleBlocker(browsernode.BlockerKind_BLOCKER_KIND_CHALLENGE, "CHALLENGE_SIGNAL", chAXTree, chDOMSummary, chOCR))
	}
	if visibleGlobal {
		blockers = append(blockers, ruleBlocker(browsernode.BlockerKind_BLOCKER_KIND_GLOBAL_MODAL, "GLOBAL_MODAL_SIGNAL", chAXTree, chScreenshot))
	}
	if pageErrorSignal(snap, text) {
		blockers = append(blockers, ruleBlocker(browsernode.BlockerKind_BLOCKER_KIND_PAGE_ERROR, "PAGE_ERROR_SIGNAL", chNetwork, chDOMSummary))
	}
	if loadingSignal(snap) {
		blockers = append(blockers, ruleBlocker(browsernode.BlockerKind_BLOCKER_KIND_LOADING, "LOADING_SIGNAL", chNetwork))
	}
	if visibleGlobal && backgroundAX && channelAvailable(state, chScreenshot) && channelAvailable(state, chAXTree) {
		channels := []browsernode.SnapshotChannel{chAXTree, chScreenshot}
		if channelAvailable(state, chDOMSummary) {
			channels = append(channels, chDOMSummary)
		}
		addConflict(state, &browsernode.PageConflict{
			Kind:     browsernode.PageConflictKind_PAGE_CONFLICT_KIND_CROSS_MODAL,
			Channels: channels, Reason: "VISUAL_MODAL_BACKGROUND_CONFLICT",
		})
	}
	if len(state.GetConflicts()) > 0 {
		blockers = append(blockers, ruleBlocker(browsernode.BlockerKind_BLOCKER_KIND_CONFLICT, "MULTIMODAL_CONFLICT", conflictEvidenceChannels(state)...))
	}

	blockers = dedupeAndSortBlockers(blockers)
	if (state.GetStatus() == browsernode.PageStateStatus_PAGE_STATE_STATUS_UNKNOWN || state.GetDegraded() || state.GetBlocked()) && len(blockers) == 0 {
		blockers = append(blockers, ruleBlocker(browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN, "UNKNOWN_PAGE_STATE"))
	}
	state.Blockers = blockers
	state.Blocked = false
	state.PrimaryReason = ""
	for _, kind := range blockerPriority {
		for _, blocker := range blockers {
			if blocker.GetKind() == kind && blocker.GetBlocking() {
				state.Blocked = true
				state.PrimaryReason = blockerReason(kind)
				break
			}
		}
		if state.PrimaryReason != "" {
			break
		}
	}
	if state.GetBlocked() {
		state.Status = browsernode.PageStateStatus_PAGE_STATE_STATUS_BLOCKED
	} else if state.GetDegraded() {
		state.Status = browsernode.PageStateStatus_PAGE_STATE_STATUS_DEGRADED
	} else if state.GetStatus() == browsernode.PageStateStatus_PAGE_STATE_STATUS_UNKNOWN {
		state.Status = browsernode.PageStateStatus_PAGE_STATE_STATUS_READY
	}
}

var blockerPriority = []browsernode.BlockerKind{
	browsernode.BlockerKind_BLOCKER_KIND_LOGIN_REQUIRED,
	browsernode.BlockerKind_BLOCKER_KIND_CAPTCHA,
	browsernode.BlockerKind_BLOCKER_KIND_CHALLENGE,
	browsernode.BlockerKind_BLOCKER_KIND_PAGE_ERROR,
	browsernode.BlockerKind_BLOCKER_KIND_CONFLICT,
	browsernode.BlockerKind_BLOCKER_KIND_GLOBAL_MODAL,
	browsernode.BlockerKind_BLOCKER_KIND_LOADING,
	browsernode.BlockerKind_BLOCKER_KIND_UNKNOWN,
}

var (
	loginMarkers     = []string{"sign in", "log in", "login", "登录", "登入", "账号登录"}
	captchaMarkers   = []string{"captcha", "recaptcha", "hcaptcha", "验证码", "人机验证"}
	challengeMarkers = []string{"verify you are human", "security check", "challenge", "访问验证", "安全验证", "完成验证"}
	errorMarkers     = []string{"page error", "something went wrong", "无法访问", "页面错误", "加载失败"}
)

func pageSignalText(snap *browsernode.MultimodalSnapshot, domLimit int) string {
	var parts []string
	for _, n := range snap.GetAxTree() {
		if n != nil {
			parts = append(parts, n.GetRole(), n.GetName())
		}
	}
	for _, span := range snap.GetOcr() {
		if span != nil {
			parts = append(parts, span.GetText())
		}
	}
	if len(snap.GetDomSummary()) <= domLimit {
		parts = append(parts, snap.GetDomSummary())
	}
	return strings.ToLower(strings.Join(parts, "\n"))
}

func containsAny(text string, markers ...string) bool {
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func pageErrorSignal(snap *browsernode.MultimodalSnapshot, text string) bool {
	if containsAny(text, errorMarkers...) {
		return true
	}
	for _, signal := range snap.GetNetwork() {
		if signal == nil || signal.GetKind() != "document" {
			continue
		}
		if signal.GetStatus() >= 400 || signal.GetPhase() == browsernode.NetworkSignal_PHASE_LOADING_FAILED {
			return true
		}
	}
	return false
}

func loadingSignal(snap *browsernode.MultimodalSnapshot) bool {
	for _, signal := range snap.GetNetwork() {
		if signal == nil || signal.GetKind() != "document" {
			continue
		}
		switch signal.GetPhase() {
		case browsernode.NetworkSignal_PHASE_REQUEST_SENT, browsernode.NetworkSignal_PHASE_RESPONSE_RECEIVED:
			return true
		}
	}
	return false
}

func ruleBlocker(kind browsernode.BlockerKind, reason string, channels ...browsernode.SnapshotChannel) *browsernode.PageBlocker {
	sort.Slice(channels, func(i, j int) bool { return channels[i] < channels[j] })
	channels = dedupeChannels(channels)
	return &browsernode.PageBlocker{Kind: kind, Blocking: true, Reason: reason, EvidenceChannels: channels}
}

func dedupeAndSortBlockers(in []*browsernode.PageBlocker) []*browsernode.PageBlocker {
	out := make([]*browsernode.PageBlocker, 0, len(in))
	seen := map[string]bool{}
	for _, blocker := range in {
		if blocker == nil {
			continue
		}
		clone := proto.Clone(blocker).(*browsernode.PageBlocker)
		sort.Slice(clone.EvidenceChannels, func(i, j int) bool { return clone.EvidenceChannels[i] < clone.EvidenceChannels[j] })
		clone.EvidenceChannels = dedupeChannels(clone.EvidenceChannels)
		key := blockerKey(clone)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clone)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GetKind() != out[j].GetKind() {
			return out[i].GetKind() < out[j].GetKind()
		}
		if out[i].GetReason() != out[j].GetReason() {
			return out[i].GetReason() < out[j].GetReason()
		}
		return !out[i].GetBlocking() && out[j].GetBlocking()
	})
	return out
}

func blockerKey(blocker *browsernode.PageBlocker) string {
	var b strings.Builder
	b.WriteString(blocker.GetKind().String())
	b.WriteByte('|')
	b.WriteString(blocker.GetReason())
	if blocker.GetBlocking() {
		b.WriteString("|1")
	}
	for _, ch := range blocker.GetEvidenceChannels() {
		b.WriteByte('|')
		b.WriteString(ch.String())
	}
	return b.String()
}

func blockerReason(kind browsernode.BlockerKind) string {
	switch kind {
	case browsernode.BlockerKind_BLOCKER_KIND_LOGIN_REQUIRED:
		return "login_required"
	case browsernode.BlockerKind_BLOCKER_KIND_CAPTCHA:
		return "captcha"
	case browsernode.BlockerKind_BLOCKER_KIND_CHALLENGE:
		return "challenge"
	case browsernode.BlockerKind_BLOCKER_KIND_GLOBAL_MODAL:
		return "global_modal"
	case browsernode.BlockerKind_BLOCKER_KIND_PAGE_ERROR:
		return "page_error"
	case browsernode.BlockerKind_BLOCKER_KIND_LOADING:
		return "loading"
	case browsernode.BlockerKind_BLOCKER_KIND_CONFLICT:
		return "conflict"
	default:
		return "unknown"
	}
}

func conflictEvidenceChannels(state *browsernode.PageState) []browsernode.SnapshotChannel {
	set := map[browsernode.SnapshotChannel]bool{}
	for _, conflict := range state.GetConflicts() {
		for _, ch := range conflict.GetChannels() {
			set[ch] = true
		}
	}
	return sortedChannels(set)
}

func addConflict(state *browsernode.PageState, candidate *browsernode.PageConflict) {
	if candidate == nil {
		return
	}
	sort.Slice(candidate.Channels, func(i, j int) bool { return candidate.Channels[i] < candidate.Channels[j] })
	candidate.Channels = dedupeChannels(candidate.Channels)
	for _, existing := range state.GetConflicts() {
		if existing.GetKind() == candidate.GetKind() && existing.GetReason() == candidate.GetReason() &&
			channelsEqual(existing.GetChannels(), candidate.GetChannels()) {
			return
		}
	}
	state.Conflicts = append(state.Conflicts, candidate)
	sort.Slice(state.Conflicts, func(i, j int) bool {
		if state.Conflicts[i].GetKind() != state.Conflicts[j].GetKind() {
			return state.Conflicts[i].GetKind() < state.Conflicts[j].GetKind()
		}
		return state.Conflicts[i].GetReason() < state.Conflicts[j].GetReason()
	})
}

func classifyCandidates(snap *browsernode.MultimodalSnapshot, state *browsernode.PageState, viewport *browsernode.BoundingBox, result *PerceptionEvaluation) {
	nodes := make([]*browsernode.AxNode, 0, len(snap.GetAxTree()))
	for _, n := range snap.GetAxTree() {
		if n != nil {
			nodes = append(nodes, proto.Clone(n).(*browsernode.AxNode))
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return candidateLess(nodes[i], nodes[j]) })

	hardBlocked := hasHardBlocker(state)
	globalDepth := uint32(0)
	for _, modal := range state.GetModals() {
		if modal != nil && modal.GetVisible() && modal.GetGlobal() && modal.GetDepth() > globalDepth {
			globalDepth = modal.GetDepth()
		}
	}

	counts := map[browsernode.CandidateExclusionReason]uint32{}
	summary := &browsernode.CandidateSafetySummary{Total: uint32(len(nodes))}
	for _, n := range nodes {
		reasons := candidateReasons(n, state, viewport, globalDepth, hardBlocked)
		n.ExclusionReasons = reasons
		for _, reason := range reasons {
			counts[reason]++
		}
		if len(n.SourceChannels) == 0 {
			n.SourceChannels = []browsernode.SnapshotChannel{chAXTree}
		} else {
			sort.Slice(n.SourceChannels, func(i, j int) bool { return n.SourceChannels[i] < n.SourceChannels[j] })
			n.SourceChannels = dedupeChannels(n.SourceChannels)
		}
		if len(reasons) == 0 {
			n.CandidateSafety = browsernode.CandidateSafety_CANDIDATE_SAFETY_SAFE
			summary.Safe++
			result.SafeCandidates = append(result.SafeCandidates, n)
			continue
		}
		if len(reasons) == 1 && reasons[0] == browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_UNKNOWN {
			n.CandidateSafety = browsernode.CandidateSafety_CANDIDATE_SAFETY_UNKNOWN
			summary.Unknown++
		} else {
			n.CandidateSafety = browsernode.CandidateSafety_CANDIDATE_SAFETY_BLOCKED
			summary.Blocked++
		}
		result.ExcludedCandidates = append(result.ExcludedCandidates, n)
	}
	for reason := browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_UNKNOWN; reason <= browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_PAGE_BLOCKED; reason++ {
		if counts[reason] > 0 {
			summary.Excluded = append(summary.Excluded, &browsernode.CandidateExclusionCount{Reason: reason, Count: counts[reason]})
		}
	}
	state.Candidates = summary
}

func candidateReasons(n *browsernode.AxNode, state *browsernode.PageState, viewport *browsernode.BoundingBox, globalDepth uint32, hardBlocked bool) []browsernode.CandidateExclusionReason {
	set := map[browsernode.CandidateExclusionReason]bool{}
	box := n.GetBox()
	if n.GetRef() == nil || box == nil || !validBox(box) {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_INVALID_BBOX] = true
	}
	if n.InViewport != nil {
		if !n.GetInViewport() {
			set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_OUTSIDE_VIEWPORT] = true
		}
	} else if viewport != nil && box != nil && !boxesIntersect(box, viewport) {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_OUTSIDE_VIEWPORT] = true
	} else if viewport == nil {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_UNKNOWN] = true
	}
	if n.Visible == nil || n.Occluded == nil || n.Disabled == nil || n.Actionable == nil {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_UNKNOWN] = true
	}
	if n.Visible != nil && !n.GetVisible() {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_NOT_VISIBLE] = true
	}
	if n.Occluded != nil && n.GetOccluded() {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_OCCLUDED] = true
	}
	if n.Disabled != nil && n.GetDisabled() {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_DISABLED] = true
	}
	if n.Actionable != nil && !n.GetActionable() || !actionableRole(n.GetRole()) {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_NOT_ACTIONABLE] = true
	}
	if globalDepth > 0 && n.GetModalDepth() < globalDepth {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_BEHIND_MODAL] = true
	}
	if hardBlocked || state.GetBlocked() && globalDepth == 0 {
		set[browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_PAGE_BLOCKED] = true
	}

	// 一旦存在可解释的确定原因，UNKNOWN 不再作为主排除原因重复计数。
	if len(set) > 1 {
		delete(set, browsernode.CandidateExclusionReason_CANDIDATE_EXCLUSION_REASON_UNKNOWN)
	}
	reasons := make([]browsernode.CandidateExclusionReason, 0, len(set))
	for reason := range set {
		reasons = append(reasons, reason)
	}
	sort.Slice(reasons, func(i, j int) bool { return reasons[i] < reasons[j] })
	return reasons
}

func hasHardBlocker(state *browsernode.PageState) bool {
	for _, blocker := range state.GetBlockers() {
		if blocker == nil || !blocker.GetBlocking() {
			continue
		}
		switch blocker.GetKind() {
		case browsernode.BlockerKind_BLOCKER_KIND_GLOBAL_MODAL:
			// 普通 global modal 只抑制背景；modal 内候选仍由通用安全规则判断。
		default:
			return true
		}
	}
	return false
}

func actionableRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "button", "link", "textbox", "searchbox", "combobox", "checkbox", "radio", "switch",
		"menuitem", "tab", "option", "slider", "spinbutton", "treeitem", "gridcell", "input",
		"select", "textarea":
		return true
	default:
		return false
	}
}

func validBox(box *browsernode.BoundingBox) bool {
	return box != nil && finite(box.GetX()) && finite(box.GetY()) && finite(box.GetWidth()) && finite(box.GetHeight()) &&
		box.GetWidth() > 0 && box.GetHeight() > 0
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func boxesIntersect(a, b *browsernode.BoundingBox) bool {
	if !validBox(a) || !validBox(b) {
		return false
	}
	return a.GetX() < b.GetX()+b.GetWidth() && a.GetX()+a.GetWidth() > b.GetX() &&
		a.GetY() < b.GetY()+b.GetHeight() && a.GetY()+a.GetHeight() > b.GetY()
}

func resolveViewport(explicit *browsernode.BoundingBox, snap *browsernode.MultimodalSnapshot, shotLimit int) *browsernode.BoundingBox {
	if validBox(explicit) {
		return proto.Clone(explicit).(*browsernode.BoundingBox)
	}
	data := snap.GetScreenshot().GetData()
	if len(data) == 0 || len(data) > shotLimit {
		return nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return nil
	}
	return &browsernode.BoundingBox{Width: float64(config.Width), Height: float64(config.Height)}
}

func candidateLess(a, b *browsernode.AxNode) bool {
	aid, bid := int64(math.MaxInt64), int64(math.MaxInt64)
	if a.GetRef() != nil {
		aid = a.GetRef().GetId()
	}
	if b.GetRef() != nil {
		bid = b.GetRef().GetId()
	}
	if aid != bid {
		return aid < bid
	}
	if a.GetRole() != b.GetRole() {
		return a.GetRole() < b.GetRole()
	}
	if a.GetName() != b.GetName() {
		return a.GetName() < b.GetName()
	}
	return boxSortKey(a.GetBox()) < boxSortKey(b.GetBox())
}

func boxSortKey(box *browsernode.BoundingBox) string {
	if box == nil {
		return ""
	}
	return strings.Join([]string{fnum(box.GetX()), fnum(box.GetY()), fnum(box.GetWidth()), fnum(box.GetHeight())}, "/")
}

func buildPerceptionAudit(snap *browsernode.MultimodalSnapshot, state *browsernode.PageState) PerceptionAuditRecord {
	audit := PerceptionAuditRecord{
		RuleVersion: PerceptionRuleVersion, SnapshotID: state.GetSnapshotId(), Epoch: state.GetEpoch(),
		Status: state.GetStatus(), Blocked: state.GetBlocked(), PrimaryReason: state.GetPrimaryReason(),
		DOMBytes: len(snap.GetDomSummary()), DOMHash: payloadHash([]byte(snap.GetDomSummary())),
		ScreenshotBytes: len(snap.GetScreenshot().GetData()), ScreenshotHash: payloadHash(snap.GetScreenshot().GetData()),
	}
	if state.GetCandidates() != nil {
		audit.CandidateTotal = state.GetCandidates().GetTotal()
		audit.CandidateSafe = state.GetCandidates().GetSafe()
	}
	for _, status := range state.GetChannels() {
		if status == nil {
			continue
		}
		audit.Channels = append(audit.Channels, AuditChannel{
			Channel: status.GetChannel(), Availability: status.GetAvailability(), ErrorCode: status.GetErrorCode(), PayloadHash: status.GetPayloadHash(),
		})
	}
	for _, blocker := range state.GetBlockers() {
		if blocker != nil {
			audit.BlockerKinds = append(audit.BlockerKinds, blocker.GetKind())
		}
	}
	sort.Slice(audit.Channels, func(i, j int) bool { return audit.Channels[i].Channel < audit.Channels[j].Channel })
	sort.Slice(audit.BlockerKinds, func(i, j int) bool { return audit.BlockerKinds[i] < audit.BlockerKinds[j] })
	audit.BlockerKinds = dedupeBlockerKinds(audit.BlockerKinds)
	return audit
}

func payloadHash(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func channelAvailable(state *browsernode.PageState, ch browsernode.SnapshotChannel) bool {
	for _, status := range state.GetChannels() {
		if status.GetChannel() == ch {
			return status.GetAvailability() == browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE
		}
	}
	return false
}

func sortedChannels(set map[browsernode.SnapshotChannel]bool) []browsernode.SnapshotChannel {
	channels := make([]browsernode.SnapshotChannel, 0, len(set))
	for ch := range set {
		channels = append(channels, ch)
	}
	sort.Slice(channels, func(i, j int) bool { return channels[i] < channels[j] })
	return channels
}

func dedupeChannels(in []browsernode.SnapshotChannel) []browsernode.SnapshotChannel {
	if len(in) == 0 {
		return nil
	}
	out := in[:0]
	var last browsernode.SnapshotChannel
	for i, ch := range in {
		if i == 0 || ch != last {
			out = append(out, ch)
			last = ch
		}
	}
	return out
}

func channelsEqual(a, b []browsernode.SnapshotChannel) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func dedupeBlockerKinds(in []browsernode.BlockerKind) []browsernode.BlockerKind {
	if len(in) == 0 {
		return nil
	}
	out := in[:0]
	var last browsernode.BlockerKind
	for i, kind := range in {
		if i == 0 || kind != last {
			out = append(out, kind)
			last = kind
		}
	}
	return out
}
