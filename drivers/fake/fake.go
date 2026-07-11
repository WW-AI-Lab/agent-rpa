// Package fake 提供 BrowserNode 契约的最小 in-memory 实现。
//
// 它不属于任何隐身档位，唯一职责是作为契约测试套件的被测基线：返回契约层
// 可观察的确定性假数据，用来验证契约本身（消息结构、能力协商语义、I-5
// 机密边界）而非浏览器行为。
package fake

import (
	"context"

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
func (s *Server) Capabilities(ctx context.Context, req *browsernode.CapabilitiesRequest) (*browsernode.CapabilitiesResponse, error) {
	return &browsernode.CapabilitiesResponse{
		Caps: &browsernode.Caps{
			JsExecution:          false,
			SupportedTiers:       []browsernode.Tier{browsernode.Tier_TIER_T0},
			Fetch:                true,
			MultimodalScreenshot: true,
			MultimodalAxTree:     true,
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

// Snapshot 返回对齐的多模态包：AX 节点包围盒与截图声明同一 DPR（2.0），
// 契约要求两通道坐标系一致，避免"截图与 DOM 不同步"。
func (s *Server) Snapshot(ctx context.Context, req *browsernode.SnapshotRequest) (*browsernode.SnapshotResponse, error) {
	return &browsernode.SnapshotResponse{
		Snapshot: &browsernode.MultimodalSnapshot{
			AxTree: []*browsernode.AxNode{
				{
					Ref:  &browsernode.ElementRef{Id: 1},
					Role: "button",
					Name: "提交",
					Box:  &browsernode.BoundingBox{X: 10, Y: 20, Width: 100, Height: 40},
				},
			},
			Screenshot: &browsernode.Screenshot{
				Data:             []byte{0x89, 0x50, 0x4E, 0x47},
				MimeType:         "image/png",
				DevicePixelRatio: 2.0,
			},
		},
	}, nil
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
