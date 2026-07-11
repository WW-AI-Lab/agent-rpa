// Package fake 提供 BrowserNode 契约的最小 in-memory 实现。
//
// 它不属于任何隐身档位，唯一职责是作为契约测试套件的被测基线：返回契约层
// 可观察的确定性假数据，用来验证契约本身（消息结构、能力协商语义、I-5
// 机密边界）而非浏览器行为。
package fake

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	browsernode "Agent-RPA/api/proto"
)

// Server 实现 browsernode.BrowserNodeServer 的全部 14 个方法。
// 嵌入 UnimplementedBrowserNodeServer 以满足前向兼容要求，但所有方法均被显式覆盖。
type Server struct {
	browsernode.UnimplementedBrowserNodeServer
}

// NewServer 返回一个无状态的 fake 驱动实例。
func NewServer() *Server {
	return &Server{}
}

// Capabilities 声明 T0 语义：无 JS 执行能力、支持 Fetch 旁路。
// 契约套件依赖该组合断言"能力协商能表达 T0 的裁剪"。
// 多模态各通道全部声明为 true：fake 的职责是让契约的全部通道语义可测，
// 而非模拟某个真实驱动的裁剪面。
func (s *Server) Capabilities(ctx context.Context, req *browsernode.CapabilitiesRequest) (*browsernode.CapabilitiesResponse, error) {
	return &browsernode.CapabilitiesResponse{
		Caps: &browsernode.Caps{
			JsExecution:           false,
			SupportedTiers:        []browsernode.Tier{browsernode.Tier_TIER_T0},
			Fetch:                 true,
			MultimodalScreenshot:  true,
			MultimodalAxTree:      true,
			MultimodalDom:         true,
			MultimodalOcr:         true,
			MultimodalCoordinates: true,
			MultimodalNetwork:     true,
		},
	}, nil
}

func (s *Server) LaunchSession(ctx context.Context, req *browsernode.LaunchSessionRequest) (*browsernode.LaunchSessionResponse, error) {
	return &browsernode.LaunchSessionResponse{
		Session: &browsernode.SessionHandle{Id: "sess-1"},
	}, nil
}

func (s *Server) Navigate(ctx context.Context, req *browsernode.NavigateRequest) (*browsernode.NavigateResponse, error) {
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
	snapshot := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			{
				Ref:  &browsernode.ElementRef{Id: 1},
				Role: "button",
				Name: "提交",
				Box:  &browsernode.BoundingBox{X: 10, Y: 20, Width: 100, Height: 40},
			},
		},
	}

	channels := req.GetChannels()
	if len(channels) == 0 {
		snapshot.Screenshot = fakeScreenshot()
		return &browsernode.SnapshotResponse{Snapshot: snapshot}, nil
	}

	if hasChannel(channels, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT) {
		snapshot.Screenshot = fakeScreenshot()
	}
	if hasChannel(channels, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY) {
		snapshot.DomSummary = proto.String(fakeDomSummary)
	}
	if hasChannel(channels, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR) {
		snapshot.Ocr = fakeOcrWithin(req.GetOcrRegions())
	}
	if hasChannel(channels, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK) {
		snapshot.Network = fakeNetworkSignals()
	}
	return &browsernode.SnapshotResponse{Snapshot: snapshot}, nil
}

func hasChannel(channels []browsernode.SnapshotChannel, want browsernode.SnapshotChannel) bool {
	for _, ch := range channels {
		if ch == want {
			return true
		}
	}
	return false
}

func fakeScreenshot() *browsernode.Screenshot {
	return &browsernode.Screenshot{
		Data:             []byte{0x89, 0x50, 0x4E, 0x47},
		MimeType:         "image/png",
		DevicePixelRatio: 2.0,
	}
}

// fakeOcrWithin 对每个请求区域返回一段确定性文本，Box 取区域中心一半尺寸
// 的内接盒——天然满足"完全落在区域内"，这正是契约"OCR 只在给定区域执行"
// 的可观察验收面。regions 为空时返回 nil：整页 OCR 被契约禁止。
func fakeOcrWithin(regions []*browsernode.BoundingBox) []*browsernode.OcrText {
	var ocr []*browsernode.OcrText
	for i, region := range regions {
		ocr = append(ocr, &browsernode.OcrText{
			Text: fmt.Sprintf("fake-ocr-%d", i),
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
func fakeNetworkSignals() []*browsernode.NetworkSignal {
	const url = "https://example.com/contract/api/data"
	return []*browsernode.NetworkSignal{
		{
			Url:         url,
			Kind:        "xhr",
			Phase:       browsernode.NetworkSignal_PHASE_REQUEST_SENT,
			Method:      "GET",
			RequestId:   fakeNetworkRequestID,
			TimestampMs: fakeNetworkSentMs,
		},
		{
			Url:         url,
			Kind:        "xhr",
			Phase:       browsernode.NetworkSignal_PHASE_LOADING_FINISHED,
			Method:      "GET",
			Status:      200,
			RequestId:   fakeNetworkRequestID,
			TimestampMs: fakeNetworkFinishedMs,
		},
	}
}

func (s *Server) Resolve(ctx context.Context, req *browsernode.ResolveRequest) (*browsernode.ResolveResponse, error) {
	return &browsernode.ResolveResponse{
		Element: &browsernode.ElementRef{Id: 1},
	}, nil
}

func (s *Server) HumanClick(ctx context.Context, req *browsernode.HumanClickRequest) (*browsernode.HumanClickResponse, error) {
	return &browsernode.HumanClickResponse{}, nil
}

// HumanType 的 I-5 约束：无论走 text 还是 secret_ref 分支，输入内容只在
// driver 内存中消费，绝不回流。HumanTypeResponse 本身无任何字段，且此处
// 不读取、不记录、不转存 req 的文本来源，因此明文与引用都不可能出现在
// response 或日志中。
func (s *Server) HumanType(ctx context.Context, req *browsernode.HumanTypeRequest) (*browsernode.HumanTypeResponse, error) {
	return &browsernode.HumanTypeResponse{}, nil
}

func (s *Server) HumanScroll(ctx context.Context, req *browsernode.HumanScrollRequest) (*browsernode.HumanScrollResponse, error) {
	return &browsernode.HumanScrollResponse{}, nil
}

func (s *Server) Extract(ctx context.Context, req *browsernode.ExtractRequest) (*browsernode.ExtractResponse, error) {
	return &browsernode.ExtractResponse{
		Data: &browsernode.StructuredData{Json: "{}"},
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

func (s *Server) SelfCheck(ctx context.Context, req *browsernode.SelfCheckRequest) (*browsernode.SelfCheckResponse, error) {
	return &browsernode.SelfCheckResponse{
		Report: &browsernode.CoherenceReport{
			Coherent:       true,
			WebdriverTrace: false,
			HeadlessTrace:  false,
			GeoConsistent:  true,
		},
	}, nil
}
