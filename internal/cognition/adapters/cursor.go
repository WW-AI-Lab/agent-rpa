// cursor.go 实现 type: mcp-server-inbound 适配器（tasks 5.1，design D3）：
// attached 专属的 Cursor outbound 回调——把认知请求经"发起会话的反向回调
// 通道"交回正在驱动底座的那个 Agent。刻意不另建任何独立出站连接：新连接
// 不携带发起会话的任务上下文，attached 语义即失效（design D3 否决项）。
//
// 边界（design「Boundaries and Ownership」Cursor 双角色协调点）：本文件只
// 拥有 outbound 半边——CallbackSessionSource 的真实会话表与 inbound MCP
// 业务工具面归 M5 mcp-agent-interface；MCP server→client 的 sampling 类
// 反向请求语义由 CallbackSession 实现方承载，本适配器不感知传输细节。
package adapters

import (
	"context"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// CursorCallbackAdapter 是 attached 专属的 outbound 回调适配器：按信封的
// run_id 取发起会话的反向通道，交回 codec 渲染的认知请求并严格解码返回。
type CursorCallbackAdapter struct {
	sessions CallbackSessionSource
	cfg      cognition.AdapterConfig
	caps     cognition.AgentCaps

	configured bool
}

var _ cognition.Adapter = (*CursorCallbackAdapter)(nil)

// NewCursorCallbackAdapter 创建 Cursor 回调适配器。sessions 由装配注入而非
// 配置给出（回调通道是运行期在场性事实，不是可配置的端点）；真实会话表
// 归 M5 mcp-agent-interface，缺省 nil 等效"恒无在场会话"。
func NewCursorCallbackAdapter(sessions CallbackSessionSource) *CursorCallbackAdapter {
	return &CursorCallbackAdapter{sessions: sessions}
}

// Configure 无必填 params：本形态没有 endpoint/command 之类的传输配置，
// 只处理能力覆写（MCP 类基线，design D10）并缓存配置快照。
func (a *CursorCallbackAdapter) Configure(cfg cognition.AdapterConfig) error {
	caps, err := ApplyCapsOverrides(CapsForType(cognition.AdapterMCPServerInbound), cfg.Params)
	if err != nil {
		return err
	}
	a.cfg, a.caps, a.configured = cfg, caps, true
	return nil
}

// Probe 恒成功：回调通道的可用性取决于运行期该 run_id 是否有在场会话，
// 启动期无从探测——"后端不可达"在本形态不存在，无会话的失败由 Invoke
// 的结构化错误 + Router 既有降级承接（I-6：探测不制造假阴性告警）。
func (a *CursorCallbackAdapter) Probe(ctx context.Context) error { return nil }

func (a *CursorCallbackAdapter) Invoke(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	if !a.configured {
		return nil, ErrNotConfigured
	}
	// 无在场会话（源未接入 / run_id 未命中）立即结构化返回，不阻塞不等待：
	// attached 失败等价"会话不在场"，等待在场是无界阻塞，降级归 Router。
	if a.sessions == nil {
		return nil, fmt.Errorf("%w: run_id=%q（回调会话源未接入）", ErrNoCallbackSession, env.RunID)
	}
	session, ok := a.sessions.CallbackSessionForRun(env.RunID)
	if !ok {
		return nil, fmt.Errorf("%w: run_id=%q", ErrNoCallbackSession, env.RunID)
	}
	// 发起客户端未声明反向认知请求能力时同样按"无在场会话"处理（design D3
	// 取舍：反向请求依赖客户端能力声明，缺失即等价不在场，不做兼容探测）。
	if !session.SupportsCallback() {
		return nil, fmt.Errorf("%w: run_id=%q 的在场会话未声明反向认知请求能力", ErrNoCallbackSession, env.RunID)
	}

	prompt, err := RenderPrompt(env)
	if err != nil {
		return nil, err
	}
	// Callback 前显式检查取消：已取消的请求不应再打扰在场 Agent。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resp, err := session.Callback(ctx, CallbackRequest{
		Prompt:       prompt,
		BudgetTokens: env.Constraints.BudgetTokens,
	})
	if err != nil {
		// %w 保留错误链（含 ctx 取消），不重试——重试与降级归 Router 单点。
		return nil, fmt.Errorf("cursor 回调失败: %w", err)
	}

	value, err := DecodeReturn(env.ReturnSchema, resp.Text)
	if err != nil {
		return nil, err
	}
	return &cognition.Result{
		Value: value,
		Model: resp.Model,
		Usage: NormalizeUsage(resp.InputTokens, resp.OutputTokens),
	}, nil
}

func (a *CursorCallbackAdapter) Capabilities() cognition.AgentCaps { return a.caps }

// Close 幂等：本适配器不持有连接/子进程/映射，回调通道的生命周期归
// inbound 会话所有（M5），这里无资源可释放。
func (a *CursorCallbackAdapter) Close() error { return nil }
