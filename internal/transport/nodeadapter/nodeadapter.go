// Package nodeadapter 是 browser-transport-runtime-wiring 的 I-1 落点（design D2）：
// 把 proto 生成的 browsernode.BrowserNodeClient（14 方法契约客户端）适配为运行时
// 消费的 core.BrowserNode（生命周期/会话池所需的 5 方法子集），并完成 proto 与
// core 领域类型的双向转换。
//
// 边界（design「Boundaries and Ownership」）：具体驱动库只经 BrowserNode 契约
// 进入，运行时其余部分只依赖 core.BrowserNode 抽象——替换驱动 SHALL NOT 要求
// 改动生命周期/会话池代码。proto↔core 转换只发生在本包，转换先例见
// internal/transport/fingerprint_adapter.go。
//
// 本包只 import proto stub 与 core 领域包，不 import 任何具体驱动实现库（守 I-1）。
package nodeadapter

import (
	"context"
	"sync"

	"google.golang.org/grpc"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// Adapter 把 BrowserNodeClient 适配为 core.BrowserNode。它是 5 方法子集在
// 契约客户端之上的薄包装：不持有会话状态（会话生命周期归 lifecycle），只做
// 每次调用的 proto↔core 转换。
type Adapter struct {
	client        *trackingClient
	launchBuilder LaunchRequestBuilder
}

var _ core.BrowserNode = (*Adapter)(nil)

// LaunchRequestBuilder 是控制面启动适配边界：把完整 Identity/Tier/Proxy 翻译
// 为契约请求。生产监督器注入 transport.BuildLaunchRequestForTier，使
// fingerprint-coherence 的单源派生进入真实 LaunchSession；默认 builder 保留
// 无指纹契约路径，供 fake/回滚形态使用。
type LaunchRequestBuilder func(id core.Identity, tier core.Tier, proxy *core.ProxySpec) (*browsernode.LaunchSessionRequest, error)

// Option 配置适配器的可选启动接缝。
type Option func(*Adapter)

// WithLaunchRequestBuilder 注入控制面启动请求构造器。nil 保持默认无指纹路径。
func WithLaunchRequestBuilder(builder LaunchRequestBuilder) Option {
	return func(a *Adapter) {
		if builder != nil {
			a.launchBuilder = builder
		}
	}
}

// New 用契约客户端构造适配器。client 由进程监督器经 NewUDSDialer 取得。
func New(client browsernode.BrowserNodeClient, opts ...Option) *Adapter {
	a := &Adapter{client: &trackingClient{
		BrowserNodeClient: client,
		pages:             make(map[string]core.PageRef),
	}, launchBuilder: defaultLaunchRequest}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// RawClient 暴露底层 14 方法契约客户端，供 0 Token 回放解释器消费
// （interpreter.Run 需要完整客户端 + SessionHandle，session-pool spec
// 「会话租约向回放暴露底层浏览器句柄」，design D1）。这是唯一对外暴露原始
// 客户端的出口：会话池/生命周期只经 core.BrowserNode 抽象消费本适配器。
func (a *Adapter) RawClient() browsernode.BrowserNodeClient { return a.client }

// CurrentPage 返回指定会话最近一次成功 Navigate 产生的页面句柄。LaunchSession
// 契约不返回 PageRef，因此刚启动且尚未导航的会话返回零值。
func (a *Adapter) CurrentPage(s core.SessionHandle) core.PageRef {
	return a.client.currentPage(s.ID)
}

// trackingClient 透明包裹完整 14 方法契约客户端，仅覆盖会改变页面归属的
// Navigate/CloseSession；其余方法由嵌入接口原样转发。这样解释器仍消费完整
// BrowserNodeClient，同时 lifecycle.Session.Page 能读取同一连接的当前页面。
type trackingClient struct {
	browsernode.BrowserNodeClient

	mu    sync.RWMutex
	pages map[string]core.PageRef
}

var _ browsernode.BrowserNodeClient = (*trackingClient)(nil)

func (c *trackingClient) Navigate(ctx context.Context, in *browsernode.NavigateRequest, opts ...grpc.CallOption) (*browsernode.NavigateResponse, error) {
	resp, err := c.BrowserNodeClient.Navigate(ctx, in, opts...)
	if err == nil && in.GetSession().GetId() != "" && resp.GetPage().GetId() != "" {
		c.mu.Lock()
		c.pages[in.GetSession().GetId()] = core.PageRef{ID: resp.GetPage().GetId()}
		c.mu.Unlock()
	}
	return resp, err
}

func (c *trackingClient) CloseSession(ctx context.Context, in *browsernode.CloseSessionRequest, opts ...grpc.CallOption) (*browsernode.CloseSessionResponse, error) {
	resp, err := c.BrowserNodeClient.CloseSession(ctx, in, opts...)
	if in.GetSession().GetId() != "" {
		c.mu.Lock()
		delete(c.pages, in.GetSession().GetId())
		c.mu.Unlock()
	}
	return resp, err
}

func (c *trackingClient) currentPage(sessionID string) core.PageRef {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.pages[sessionID]
}

// Capabilities 返回驱动能力声明。
func (a *Adapter) Capabilities(ctx context.Context) (core.Caps, error) {
	resp, err := a.client.Capabilities(ctx, &browsernode.CapabilitiesRequest{})
	if err != nil {
		return core.Caps{}, err
	}
	return capsFromProto(resp.GetCaps()), nil
}

// LaunchSession 绑定完整身份 + 档位 + 可选代理，返回会话句柄。请求构造由
// launchBuilder 单点负责：生产路径携统一派生指纹，回滚/fake 路径保持无指纹。
func (a *Adapter) LaunchSession(ctx context.Context, id core.Identity, tier core.Tier, proxy *core.ProxySpec) (core.SessionHandle, error) {
	req, err := a.launchBuilder(id, tier, proxy)
	if err != nil {
		return core.SessionHandle{}, err
	}
	resp, err := a.client.LaunchSession(ctx, req)
	if err != nil {
		return core.SessionHandle{}, err
	}
	return sessionFromProto(resp.GetSession()), nil
}

func defaultLaunchRequest(id core.Identity, tier core.Tier, proxy *core.ProxySpec) (*browsernode.LaunchSessionRequest, error) {
	return &browsernode.LaunchSessionRequest{
		Identity: identityToProto(id.Spec),
		Tier:     tierToProto(tier),
		Proxy:    proxyToProto(proxy),
	}, nil
}

// SelfCheck 返回一致性报告，供 Warming 自检门判定是否投用（I-3）。
func (a *Adapter) SelfCheck(ctx context.Context, s core.SessionHandle) (core.CoherenceReport, error) {
	resp, err := a.client.SelfCheck(ctx, &browsernode.SelfCheckRequest{
		Session: sessionToProto(s),
	})
	if err != nil {
		return core.CoherenceReport{}, err
	}
	return coherenceFromProto(resp.GetReport()), nil
}

// SaveState 持久化会话状态，返回不含明文机密的状态引用（I-5）。
func (a *Adapter) SaveState(ctx context.Context, s core.SessionHandle) (core.StateRef, error) {
	resp, err := a.client.SaveState(ctx, &browsernode.SaveStateRequest{
		Session: sessionToProto(s),
	})
	if err != nil {
		return core.StateRef{}, err
	}
	return core.StateRef{Path: resp.GetStatePath()}, nil
}

// CloseSession 释放会话资源（驱动侧连带关闭其 Chrome）。
func (a *Adapter) CloseSession(ctx context.Context, s core.SessionHandle) error {
	_, err := a.client.CloseSession(ctx, &browsernode.CloseSessionRequest{
		Session: sessionToProto(s),
	})
	return err
}

// ---------------------------------------------------------------------------
// proto ↔ core 领域类型转换（集中于本适配层，守 I-1）
// ---------------------------------------------------------------------------

// tierToProto 把领域档位转为 proto 枚举。档位枚举在两侧按隐身强度单调递增，
// 逐档映射；未知值回落 UNSPECIFIED（驱动视为任意兼容）。
func tierToProto(t core.Tier) browsernode.Tier {
	switch t {
	case core.TierT0:
		return browsernode.Tier_TIER_T0
	case core.TierT1:
		return browsernode.Tier_TIER_T1
	case core.TierT2:
		return browsernode.Tier_TIER_T2
	case core.TierT3:
		return browsernode.Tier_TIER_T3
	default:
		return browsernode.Tier_TIER_UNSPECIFIED
	}
}

// tierFromProto 是 tierToProto 的逆映射。
func tierFromProto(t browsernode.Tier) core.Tier {
	switch t {
	case browsernode.Tier_TIER_T0:
		return core.TierT0
	case browsernode.Tier_TIER_T1:
		return core.TierT1
	case browsernode.Tier_TIER_T2:
		return core.TierT2
	case browsernode.Tier_TIER_T3:
		return core.TierT3
	default:
		return core.TierUnspecified
	}
}

func identityToProto(id core.IdentitySpec) *browsernode.IdentitySpec {
	return &browsernode.IdentitySpec{Profile: id.Profile, Seed: id.Seed}
}

// proxyToProto 转换可选代理声明。nil（本地直连）返回 nil。凭据只经
// CredentialSecretRef 的 %vault:...% 占位，绝不入 URL 明文（I-5）；Geo 是
// 自检门的领域约束、不属契约 ProxySpec 字段，故不过 proto 边界。
func proxyToProto(p *core.ProxySpec) *browsernode.ProxySpec {
	if p == nil {
		return nil
	}
	return &browsernode.ProxySpec{
		Url:                 p.URL,
		CredentialSecretRef: p.CredentialSecretRef,
	}
}

func sessionToProto(s core.SessionHandle) *browsernode.SessionHandle {
	return &browsernode.SessionHandle{Id: s.ID}
}

// sessionFromProto 把 proto 会话句柄逆转为领域类型；nil 返回零值句柄。
func sessionFromProto(s *browsernode.SessionHandle) core.SessionHandle {
	if s == nil {
		return core.SessionHandle{}
	}
	return core.SessionHandle{ID: s.GetId()}
}

// capsFromProto 转换驱动能力声明；nil 返回零值 Caps。
func capsFromProto(c *browsernode.Caps) core.Caps {
	if c == nil {
		return core.Caps{}
	}
	tiers := make([]core.Tier, 0, len(c.GetSupportedTiers()))
	for _, t := range c.GetSupportedTiers() {
		tiers = append(tiers, tierFromProto(t))
	}
	return core.Caps{
		SupportedTiers: tiers,
		JSExecution:    c.GetJsExecution(),
	}
}

// coherenceFromProto 转换一致性报告；nil 返回零值（视为不自洽，自检门据此拒启）。
func coherenceFromProto(r *browsernode.CoherenceReport) core.CoherenceReport {
	if r == nil {
		return core.CoherenceReport{}
	}
	return core.CoherenceReport{
		Coherent:       r.GetCoherent(),
		WebdriverTrace: r.GetWebdriverTrace(),
		HeadlessTrace:  r.GetHeadlessTrace(),
		GeoConsistent:  r.GetGeoConsistent(),
		Notes:          append([]string(nil), r.GetNotes()...),
	}
}
