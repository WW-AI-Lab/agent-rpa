// Package fake 提供 BrowserNode 契约的最小 in-memory 实现。
//
// 它不属于任何隐身档位，唯一职责是作为契约测试套件的被测基线：返回契约层
// 可观察的确定性假数据，用来验证契约本身（消息结构、能力协商语义、I-5
// 机密边界）而非浏览器行为。
package fake

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// Server 实现 browsernode.BrowserNodeServer 的全部 14 个方法。
// 嵌入 UnimplementedBrowserNodeServer 以满足前向兼容要求，但所有方法均被显式覆盖。
//
// fingerprint-coherence 演进：为验证"LaunchSession 携带控制面派生指纹并被驱动
// SelfCheck 消费"这一契约语义，Server 记录每个会话在 LaunchSession 时携带的
// FingerprintSpec，并在 SelfCheck 依据它构造 CoherenceReport（未携带则保持既有
// coherent=true/geo_consistent=true 语义）。这守 I-1 可替换性：真实 driver-cdp
// 换入后同一契约测试可不改复用。
type Server struct {
	browsernode.UnimplementedBrowserNodeServer

	// caps 是本 fake 声明的能力面。缺省（NewServer）声明 T0 语义（无 JS）；
	// stealth-ladder-tiers 的 T1/T2/T3 fake 经 NewServerForTier 注入对应档位声明，
	// 使同一套契约套件可对四档各自裁剪断言（守 I-1 四档可替换）。
	caps *browsernode.Caps

	mu      sync.Mutex
	seq     int
	fps     map[string]*browsernode.FingerprintSpec // sessionID → 携带的指纹（nil=未携带）
	epochs  map[string]uint64                       // sessionID → 当前 document epoch
	snapSeq uint64                                  // 全局采集序号，仅用于确定性 snapshot_id
}

// t0Caps 是 T0 语义能力声明（无 JS 执行、支持 Fetch 旁路）；多模态各通道全声明为
// true：fake 的职责是让契约的全部通道语义可测，而非模拟某真实驱动的裁剪面。
func t0Caps() *browsernode.Caps {
	return &browsernode.Caps{
		JsExecution:           false,
		SupportedTiers:        []browsernode.Tier{browsernode.Tier_TIER_T0},
		Fetch:                 true,
		MultimodalScreenshot:  true,
		MultimodalAxTree:      true,
		MultimodalDom:         true,
		MultimodalOcr:         true,
		MultimodalCoordinates: true,
		MultimodalNetwork:     true,
		ActionEpoch:           true,
		SemanticSelect:        true,
		SemanticScroll:        true,
		ActionOutcome:         true,
		ActionInputPaths:      []browsernode.ActionInputPath{browsernode.ActionInputPath_ACTION_INPUT_PATH_CDP_FALLBACK},
	}
}

// NewServer 返回一个声明 T0 语义的 fake 驱动实例（既有默认，保持向后兼容）。
func NewServer() *Server {
	return &Server{caps: t0Caps(), fps: map[string]*browsernode.FingerprintSpec{}, epochs: map[string]uint64{}}
}

// NewServerForTier 返回一个声明指定档位能力的 fake 驱动（stealth-ladder-tiers 2.4-2.6）：
// T0 无 JS；T1/T2/T3 声明 JS 执行，supported_tiers 覆盖该档及其降档兼容的更低档。
// 用于以同一契约套件验证 T0/T1/T2/T3 四档各自的 Capabilities 裁剪（守 I-1 可替换/热切换）。
func NewServerForTier(tier browsernode.Tier) *Server {
	caps := t0Caps()
	switch tier {
	case browsernode.Tier_TIER_T1:
		caps.JsExecution = true
		caps.SupportedTiers = []browsernode.Tier{browsernode.Tier_TIER_T0, browsernode.Tier_TIER_T1}
	case browsernode.Tier_TIER_T2:
		caps.JsExecution = true
		caps.SupportedTiers = []browsernode.Tier{browsernode.Tier_TIER_T0, browsernode.Tier_TIER_T1, browsernode.Tier_TIER_T2}
	case browsernode.Tier_TIER_T3:
		caps.JsExecution = true
		caps.SupportedTiers = []browsernode.Tier{browsernode.Tier_TIER_T0, browsernode.Tier_TIER_T1, browsernode.Tier_TIER_T2, browsernode.Tier_TIER_T3}
	default:
		// T0 / 未指定：保持 t0Caps 的无 JS 声明。
	}
	return &Server{caps: caps, fps: map[string]*browsernode.FingerprintSpec{}, epochs: map[string]uint64{}}
}

// Capabilities 返回本 fake 声明的能力面（由构造器按档位设定）。
// 契约套件依赖它断言"能力协商能表达各档裁剪"（T0 无 JS、T1+ 有 JS）。
func (s *Server) Capabilities(ctx context.Context, req *browsernode.CapabilitiesRequest) (*browsernode.CapabilitiesResponse, error) {
	return &browsernode.CapabilitiesResponse{Caps: s.caps}, nil
}

func (s *Server) LaunchSession(ctx context.Context, req *browsernode.LaunchSessionRequest) (*browsernode.LaunchSessionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	id := fmt.Sprintf("sess-%d", s.seq)
	// 记录本会话携带的指纹（nil=未携带，SelfCheck 据此保持既有语义）。
	s.fps[id] = req.GetFingerprint()
	s.epochs[id] = 0
	return &browsernode.LaunchSessionResponse{
		Session: &browsernode.SessionHandle{Id: id},
	}, nil
}

func (s *Server) Navigate(ctx context.Context, req *browsernode.NavigateRequest) (*browsernode.NavigateResponse, error) {
	s.mu.Lock()
	s.epochs[req.GetSession().GetId()]++
	s.mu.Unlock()
	return &browsernode.NavigateResponse{
		Page: &browsernode.PageRef{Id: "page-1"},
	}, nil
}

// fakeDomSummary 演示 DOM 摘要的展平约定：每行一个可交互元素，携带
// `[ref=N]` 以与 AX-tree 的 ElementRef 交叉印证；shadow DOM 与 iframe
// 子树就地展平并用 <shadow-root host=...> / <iframe src=...> 边界行标注
// 来源，消费方（Cognition Port 后的 Agent）无需二次解析嵌套文档。
const fakeDomSummary = `[ref=1] button "提交" @(10,20 100x40)
<shadow-root host=[ref=1]>
  [ref=2] span "确认"
</shadow-root>
<iframe src="https://example.com/frame">
  [ref=3] link "帮助"
</iframe>`

// 网络信号用固定常量而非真实时钟：fake 是契约测试基线，输出必须逐次可复跑。
const (
	fakeNetworkRequestID  = "req-fake-1"
	fakeNetworkSentMs     = int64(1700000000000)
	fakeNetworkFinishedMs = int64(1700000000123)
)

// Snapshot 返回对齐的多模态包：AX 节点包围盒与截图声明同一 DPR（2.0），
// 契约要求两通道坐标系一致，避免"截图与 DOM 不同步"。
//
// channels 语义（multimodal-sensing 分级采集）：未设置时保持字段追加前的
// 既有语义（AX+截图，既有契约测试依赖该返回内容）；设置时 AX-tree 恒返回
// 不受裁剪，其余通道只在被显式请求时产出。OCR 还要求 ocr_regions 非空——
// regions 为空时即使请求了 OCR 通道也返回空结果，因为契约禁止整页 OCR。
func (s *Server) Snapshot(ctx context.Context, req *browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
	snapshotID, epoch := s.nextSnapshotIdentity(req.GetSession().GetId())
	visible, occluded, inViewport, disabled, actionable, modalDepth := true, false, true, false, true, uint32(0)
	snapshot := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			{
				Ref:             &browsernode.ElementRef{Id: 1, SnapshotId: snapshotID, Epoch: epoch, SourceChannels: []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE}},
				Role:            "button",
				Name:            "提交",
				Box:             &browsernode.BoundingBox{X: 10, Y: 20, Width: 100, Height: 40},
				SnapshotId:      snapshotID,
				Epoch:           epoch,
				Visible:         &visible,
				Occluded:        &occluded,
				InViewport:      &inViewport,
				Disabled:        &disabled,
				Actionable:      &actionable,
				ModalDepth:      &modalDepth,
				SourceChannels:  []browsernode.SnapshotChannel{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE},
				CandidateSafety: browsernode.CandidateSafety_CANDIDATE_SAFETY_SAFE,
			},
		},
	}

	channels := req.GetChannels()
	if len(channels) == 0 {
		channels = []browsernode.SnapshotChannel{
			browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
			browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT,
		}
		snapshot.Screenshot = fakeScreenshot(snapshotID, epoch)
		snapshot.PageState = fakePageState(req.GetSession().GetId(), snapshotID, epoch, channels, nil)
		return &browsernode.SnapshotResponse{Snapshot: snapshot}, nil
	}

	if hasChannel(channels, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT) {
		snapshot.Screenshot = fakeScreenshot(snapshotID, epoch)
	}
	if hasChannel(channels, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY) {
		snapshot.DomSummary = proto.String(fakeDomSummary)
	}
	if hasChannel(channels, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR) {
		snapshot.Ocr = fakeOcrWithin(req.GetOcrRegions(), snapshotID, epoch)
	}
	if hasChannel(channels, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK) {
		snapshot.Network = fakeNetworkSignals(snapshotID, epoch)
	}
	var channelErrors map[browsernode.SnapshotChannel]string
	if hasChannel(channels, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR) && len(req.GetOcrRegions()) == 0 {
		channelErrors = map[browsernode.SnapshotChannel]string{browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR: "OCR_REGIONS_REQUIRED"}
	}
	snapshot.PageState = fakePageState(req.GetSession().GetId(), snapshotID, epoch, channels, channelErrors)
	return &browsernode.SnapshotResponse{Snapshot: snapshot}, nil
}

func (s *Server) nextSnapshotIdentity(sessionID string) (string, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	epoch := s.epochs[sessionID]
	if epoch == 0 {
		epoch = 1
		s.epochs[sessionID] = epoch
	}
	s.snapSeq++
	return fmt.Sprintf("snap-%s-%d-%d", sessionID, epoch, s.snapSeq), epoch
}

func fakePageState(sessionID, snapshotID string, epoch uint64, requested []browsernode.SnapshotChannel, channelErrors map[browsernode.SnapshotChannel]string) *browsernode.PageState {
	statuses := make([]*browsernode.SnapshotChannelStatus, 0, 5)
	for _, channel := range []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK,
	} {
		availability := browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_NOT_REQUESTED
		errorCode := ""
		if hasChannel(requested, channel) || channel == browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE {
			availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_AVAILABLE
			if code := channelErrors[channel]; code != "" {
				availability = browsernode.SnapshotChannelAvailability_SNAPSHOT_CHANNEL_AVAILABILITY_ERROR
				errorCode = code
			}
		}
		statuses = append(statuses, &browsernode.SnapshotChannelStatus{
			Channel: channel, Availability: availability, ErrorCode: errorCode,
			SnapshotId: snapshotID, Epoch: epoch,
		})
	}
	return &browsernode.PageState{
		Status:           browsernode.PageStateStatus_PAGE_STATE_STATUS_READY,
		SnapshotId:       snapshotID,
		Epoch:            epoch,
		Url:              "https://example.com/contract",
		Title:            "Contract Page",
		DocumentIdentity: fmt.Sprintf("doc-%s-%d", sessionID, epoch),
		CapturedAtMs:     fakeNetworkFinishedMs,
		Channels:         statuses,
		Candidates:       &browsernode.CandidateSafetySummary{Total: 1, Safe: 1},
	}
}

func hasChannel(channels []browsernode.SnapshotChannel, want browsernode.SnapshotChannel) bool {
	for _, ch := range channels {
		if ch == want {
			return true
		}
	}
	return false
}

func fakeScreenshot(snapshotID string, epoch uint64) *browsernode.Screenshot {
	return &browsernode.Screenshot{
		Data:             []byte{0x89, 0x50, 0x4E, 0x47},
		MimeType:         "image/png",
		DevicePixelRatio: 2.0,
		SnapshotId:       snapshotID,
		Epoch:            epoch,
	}
}

// fakeOcrWithin 对每个请求区域返回一段确定性文本，Box 取区域中心一半尺寸
// 的内接盒——天然满足"完全落在区域内"，这正是契约"OCR 只在给定区域执行"
// 的可观察验收面。regions 为空时返回 nil：整页 OCR 被契约禁止。
func fakeOcrWithin(regions []*browsernode.BoundingBox, snapshotID string, epoch uint64) []*browsernode.OcrText {
	var ocr []*browsernode.OcrText
	for i, region := range regions {
		ocr = append(ocr, &browsernode.OcrText{
			Text:       fmt.Sprintf("fake-ocr-%d", i),
			SnapshotId: snapshotID,
			Epoch:      epoch,
			Box: &browsernode.BoundingBox{
				X:      region.GetX() + region.GetWidth()/4,
				Y:      region.GetY() + region.GetHeight()/4,
				Width:  region.GetWidth() / 2,
				Height: region.GetHeight() / 2,
			},
		})
	}
	return ocr
}

// fakeNetworkSignals 返回同一 request_id 关联的一对相位信号，演示"加载完成
// 判定"的最小闭环：REQUEST_SENT 的 status 留 0（请求相位尚无响应，零值即
// "信息缺失"语义），LOADING_FINISHED 携带 status=200。
func fakeNetworkSignals(snapshotID string, epoch uint64) []*browsernode.NetworkSignal {
	const url = "https://example.com/contract/api/data"
	return []*browsernode.NetworkSignal{
		{
			Url:         url,
			Kind:        "xhr",
			Phase:       browsernode.NetworkSignal_PHASE_REQUEST_SENT,
			Method:      "GET",
			RequestId:   fakeNetworkRequestID,
			TimestampMs: fakeNetworkSentMs,
			SnapshotId:  snapshotID,
			Epoch:       epoch,
		},
		{
			Url:         url,
			Kind:        "xhr",
			Phase:       browsernode.NetworkSignal_PHASE_LOADING_FINISHED,
			Method:      "GET",
			Status:      200,
			RequestId:   fakeNetworkRequestID,
			TimestampMs: fakeNetworkFinishedMs,
			SnapshotId:  snapshotID,
			Epoch:       epoch,
		},
	}
}

func (s *Server) Resolve(ctx context.Context, req *browsernode.ResolveRequest) (*browsernode.ResolveResponse, error) {
	return &browsernode.ResolveResponse{
		Element: &browsernode.ElementRef{Id: 1},
	}, nil
}

func (s *Server) HumanClick(ctx context.Context, req *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
	out := fakeSemanticOutcome(req.GetIntent(), 1)
	if out != nil && req.GetIntent().GetKind() == browsernode.SemanticActionKind_SEMANTIC_ACTION_KIND_SELECT {
		switch selected := req.GetIntent().GetSelect().GetSelector().(type) {
		case *browsernode.SelectOption_Value:
			out.SelectedValue = selected.Value
		case *browsernode.SelectOption_Label:
			out.SelectedValue = selected.Label
		case *browsernode.SelectOption_Index:
			out.SelectedValue = fmt.Sprintf("%d", selected.Index)
		}
		out.SelectInputEvents = 1
		out.SelectChangeEvents = 1
		out.InputEventCount = 2
	}
	return &browsernode.HumanClickResponse{Outcome: out}, nil
}

// HumanType 的 I-5 约束：无论走 text 还是 secret_ref 分支，输入内容只在
// driver 内存中消费，绝不回流。ActionOutcome 只报告汇总事件数，且此处
// 不读取、不记录、不转存 req 的文本来源，因此明文与引用都不可能出现在
// response 或日志中。
func (s *Server) HumanType(ctx context.Context, req *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error) {
	return &browsernode.HumanTypeResponse{Outcome: fakeSemanticOutcome(req.GetIntent(), 1)}, nil
}

func (s *Server) HumanScroll(ctx context.Context, req *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error) {
	out := fakeSemanticOutcome(req.GetIntent(), 1)
	if out != nil {
		scroll := req.GetIntent().GetScroll()
		delta := scroll.GetDistance()
		if scroll.GetDirection() == browsernode.ScrollDirection_SCROLL_DIRECTION_UP ||
			scroll.GetDirection() == browsernode.ScrollDirection_SCROLL_DIRECTION_LEFT {
			delta = -delta
		}
		if scroll.GetDirection() == browsernode.ScrollDirection_SCROLL_DIRECTION_LEFT ||
			scroll.GetDirection() == browsernode.ScrollDirection_SCROLL_DIRECTION_RIGHT {
			out.ActualScrollDeltaX = delta
		} else {
			out.ActualScrollDeltaY = delta
		}
		if scroll.GetContainer() != nil {
			out.ActualScrollContainer = proto.Clone(scroll.GetContainer()).(*browsernode.ElementRef)
		}
	}
	return &browsernode.HumanScrollResponse{Outcome: out}, nil
}

func fakeSemanticOutcome(intent *browsernode.ActionIntent, inputEvents uint32) *browsernode.ActionOutcome {
	if intent == nil || intent.GetActionId() == "" {
		// 旧 client 仍得到空 outcome；上层必须把它归一化为 unknown/degraded。
		return nil
	}
	postcondition := browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_NOT_REQUESTED
	if intent.GetPostcondition() != nil {
		postcondition = browsernode.ActionPostconditionState_ACTION_POSTCONDITION_STATE_PENDING
	}
	return &browsernode.ActionOutcome{
		ActionId:      intent.GetActionId(),
		TerminalState: browsernode.ActionTerminalState_ACTION_TERMINAL_STATE_STABLE,
		Stages: []*browsernode.ActionStage{
			{Phase: browsernode.ActionPhase_ACTION_PHASE_INPUT_STARTED},
			{Phase: browsernode.ActionPhase_ACTION_PHASE_INPUT_COMPLETED},
			{Phase: browsernode.ActionPhase_ACTION_PHASE_STABLE},
		},
		ExpectedEpoch:      intent.GetExpectedEpoch(),
		ObservedEpoch:      intent.GetExpectedEpoch(),
		SideEffectState:    browsernode.SideEffectState_SIDE_EFFECT_STATE_COMPLETE,
		NavigationState:    browsernode.ActionNavigationState_ACTION_NAVIGATION_STATE_NOT_STARTED,
		StabilityState:     browsernode.ActionStabilityState_ACTION_STABILITY_STATE_STABLE,
		PostconditionState: postcondition,
		InputEventCount:    inputEvents,
		InputPath:          browsernode.ActionInputPath_ACTION_INPUT_PATH_CDP_FALLBACK,
	}
}

func (s *Server) Extract(ctx context.Context, req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
	// 新 client 会把 observe 得到的 immutable snapshot/epoch 绑定到抽取；fake
	// 必须沿用该事实标识，不能自造下一 capture id 后把合法调用变成 stale。
	// 旧 client 未提供 additive 字段时仍生成确定性身份，保留兼容路径。
	snapshotID, epoch := req.GetSnapshotId(), req.GetEpoch()
	if snapshotID == "" || epoch == 0 {
		snapshotID, epoch = s.nextSnapshotIdentity(req.GetSession().GetId())
	}
	state := fakePageState(req.GetSession().GetId(), snapshotID, epoch, []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
	}, nil)
	return &browsernode.ExtractResponse{
		Data:   &browsernode.StructuredData{Json: `{"title":"Contract Page"}`},
		Status: browsernode.ExtractionStatus_EXTRACTION_STATUS_SUCCEEDED,
		Provenance: []*browsernode.FieldProvenance{{
			FieldPath: "$.title", SourceLocator: "h1", SourceChannel: browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
			SourceKind: browsernode.ExtractionSourceKind_EXTRACTION_SOURCE_KIND_TEXT,
			Ref:        &browsernode.ElementRef{Id: 1, SnapshotId: snapshotID, Epoch: epoch},
			Conversion: "string", SnapshotId: snapshotID, Epoch: epoch,
		}},
		PageState: state,
	}, nil
}

// Fetch 契约语义是"经会话所属浏览器发出"；fake 无浏览器，只回确定值以
// 验证消息往返。body_secret_ref 分支同 HumanType：内容不回流（I-5）。
func (s *Server) Fetch(ctx context.Context, req *browsernode.FetchRequest) (*browsernode.FetchResponse, error) {
	return &browsernode.FetchResponse{
		Status: 200,
		Body:   []byte("fake-body"),
	}, nil
}

func (s *Server) Assert(ctx context.Context, req *browsernode.AssertRequest) (*browsernode.AssertResponse, error) {
	return &browsernode.AssertResponse{Ok: true}, nil
}

// SaveState 返回的是状态引用而非状态内容，契约要求其中不含明文机密（I-5）。
func (s *Server) SaveState(ctx context.Context, req *browsernode.SaveStateRequest) (*browsernode.SaveStateResponse, error) {
	return &browsernode.SaveStateResponse{StatePath: "state://fake"}, nil
}

func (s *Server) CloseSession(ctx context.Context, req *browsernode.CloseSessionRequest) (*browsernode.CloseSessionResponse, error) {
	return &browsernode.CloseSessionResponse{}, nil
}

// SelfCheck 构造一致性报告。未携带 FingerprintSpec（既有语义）时恒返回
// coherent=true/geo_consistent=true；携带时依据指纹面构造报告：跨面自洽（os_family
// 与 UA/WebGL 家族一致）→ coherent；geo.mismatch → geo_consistent=false。这让契约
// 测试可注入"自洽指纹""跨面矛盾指纹""地理冲突指纹"分别验证三条自检门分支。
func (s *Server) SelfCheck(ctx context.Context, req *browsernode.SelfCheckRequest) (*browsernode.SelfCheckResponse, error) {
	s.mu.Lock()
	fp := s.fps[req.GetSession().GetId()]
	s.mu.Unlock()

	if fp == nil {
		return &browsernode.SelfCheckResponse{
			Report: &browsernode.CoherenceReport{Coherent: true, GeoConsistent: true},
		}, nil
	}

	report := &browsernode.CoherenceReport{Coherent: true, GeoConsistent: true}
	uaFam := familyFromUA(fp.GetUserAgent())
	webglFam := familyFromWebGL(fp.GetWebgl().GetUnmaskedRenderer())
	declared := strings.ToLower(fp.GetOsFamily())
	if uaFam == "" || webglFam == "" || uaFam != webglFam || (declared != "" && declared != uaFam) {
		report.Coherent = false
		report.Notes = append(report.Notes,
			fmt.Sprintf("cross-facet mismatch: os_family=%s ua=%s webgl=%s", declared, uaFam, webglFam))
	}
	if fp.GetGeo().GetMismatch() {
		report.GeoConsistent = false
		report.Notes = append(report.Notes, "geo mismatch: profile geo irreconcilable with exit")
	}
	return &browsernode.SelfCheckResponse{Report: report}, nil
}

// familyFromUA / familyFromWebGL 从可观测面归类 OS 家族（小写族名），与
// fingerprint-coherence 判据、driver-cdp selfcheck 探针一致。
func familyFromUA(ua string) string {
	u := strings.ToLower(ua)
	switch {
	case strings.Contains(u, "windows"):
		return "windows"
	case strings.Contains(u, "mac os") || strings.Contains(u, "macintosh"):
		return "macos"
	case strings.Contains(u, "linux") || strings.Contains(u, "x11"):
		return "linux"
	default:
		return ""
	}
}

func familyFromWebGL(renderer string) string {
	r := strings.ToLower(renderer)
	switch {
	case strings.Contains(r, "apple") || strings.Contains(r, "metal"):
		return "macos"
	case strings.Contains(r, "direct3d") || strings.Contains(r, "d3d"):
		return "windows"
	case strings.Contains(r, "mesa") || strings.Contains(r, "llvmpipe") || strings.Contains(r, "opengl"):
		return "linux"
	default:
		return ""
	}
}
