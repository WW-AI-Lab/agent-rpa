// escalate.go 实现被拦升档状态机（3.3）与硬挑战 onEscalation 升级人工（3.4）。
//
// 升档 = 换会话（design D3）：升一档（严格单调、不跳级、被拦不降档）→ 经 session-pool
// Release 旧会话 + Acquire 新档会话 → 写记忆；达阶梯顶（T3）仍被拦转升级人工。
// 硬挑战 MUST NOT 盲目对抗、MUST NOT 靠升档硬闯：直接产出确定性升级事件交人（D4）。
// 全程零 LLM/Cognition，无 Agent 在场亦照常（I-6/I-4）。
package stealth

import (
	"context"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// Escalation 是**请求内**的升档状态（design 并发边界：跨请求实例不共享升档状态）。
// 它持有当前档、当前会话与产生它的选档器，驱动"被拦→升一档→换会话→写记忆"。
type Escalation struct {
	sel      *Selector
	domain   string
	req      core.IdentityRequest
	tier     core.Tier
	identity string
	session  core.Session
}

// Session 返回当前活动会话。
func (e *Escalation) Session() core.Session { return e.session }

// Tier 返回当前档位。
func (e *Escalation) Tier() core.Tier { return e.tier }

// Acquire 在会话请求入口做整体选档并落地为一次会话（3.5 消费 + 3.2 选档）：
// Resolve 选档 → 经 session-pool.Acquire(ctx, req, tier) 取会话，返回请求内升档状态。
// 未装配池返回 ErrNoPool（空池形态回落显式档位由上层处理，I-6 合法形态）。
func (s *Selector) Acquire(ctx context.Context, req core.IdentityRequest) (*Escalation, error) {
	if s.pool == nil {
		return nil, ErrNoPool
	}
	plan, err := s.Resolve(ctx, req.Domain)
	if err != nil {
		return nil, err
	}
	sess, err := s.pool.Acquire(ctx, req, plan.Tier)
	if err != nil {
		return nil, err
	}
	identity := plan.Identity
	if identity == "" {
		identity = req.Identity
	}
	return &Escalation{
		sel:      s,
		domain:   req.Domain,
		req:      req,
		tier:     plan.Tier,
		identity: identity,
		session:  sess,
	}, nil
}

// AcquireExplicit 以调用方显式指定的档位落地一次会话，跳过探针/记忆选档（回滚形态：
// 未装配选档器时的"调用方显式传 tier"路径，tasks 5.6/7.11）。仍返回请求内升档状态，
// 使运行中被拦升档/硬挑战升级人工经同一 API 消费。
func (s *Selector) AcquireExplicit(ctx context.Context, req core.IdentityRequest, tier core.Tier) (*Escalation, error) {
	if s.pool == nil {
		return nil, ErrNoPool
	}
	sess, err := s.pool.Acquire(ctx, req, tier)
	if err != nil {
		return nil, err
	}
	return &Escalation{
		sel:      s,
		domain:   req.Domain,
		req:      req,
		tier:     tier,
		identity: req.Identity,
		session:  sess,
	}, nil
}

// OnFailure 处理一次运行中失败（被拦/软挑战/硬挑战）——升档状态机的唯一入口（3.3/3.4）：
//
//   - 硬挑战（IsHardChallenge）→ 直接 onEscalation 升级人工（不升档硬闯），返回 *EscalationError；
//   - 软拦截（IsBlocked）→ 升一档（严格单调不跳级）：已在阶梯顶（T3）仍被拦则转升级人工；
//     否则经 session-pool Release 旧会话 + Acquire 新档会话（换会话），并写记忆上调 best_tier；
//   - 既非硬挑战也非被拦 → 返回 nil（非升档场景，调用方按普通失败处理）。
//
// 判定为确定性分类（BlockClassifier），换会话经池既有护栏（Release 归还配额、Acquire
// 重取），全程零 Token（I-6/I-4）。
func (e *Escalation) OnFailure(ctx context.Context, sig ProbeSignal) error {
	// 硬挑战优先：不盲目对抗、不靠升档硬闯（SC4）。
	if e.sel.blocks.IsHardChallenge(sig) {
		return e.escalate(ctx, "hard-challenge")
	}
	if !e.sel.blocks.IsBlocked(sig) {
		return nil
	}

	next, ok := NextTier(e.tier)
	if !ok {
		// 已达阶梯顶（T3）仍被拦：不再升档，转升级人工止损。
		return e.escalate(ctx, "top-tier-still-blocked")
	}

	// 换会话：Release 旧 + Acquire 新档（池不感知"为何换"，只收到更高档请求）。
	if err := e.sel.pool.Release(ctx, e.session); err != nil {
		return err
	}
	sess, err := e.sel.pool.Acquire(ctx, e.req, next)
	if err != nil {
		return err
	}
	e.session = sess
	e.tier = next

	// 写记忆：升档后上调该域 best_tier（后续直接命中更高档，避免重复被拦）。
	if e.sel.memory != nil {
		_ = e.sel.memory.Remember(ctx, e.domain, e.tier, e.identity)
	}
	return nil
}

// Success 记录一次会话成功完成：记忆该域最小够用 best_tier 与成功身份 best_identity
// （site-memory 更新策略，4.2）。确定性、零 Token；记忆写入失败降级为忽略（幂等：
// 下次同域会再次探测/记忆），不影响本次会话结果。
func (e *Escalation) Success(ctx context.Context) error {
	if e.sel.memory == nil {
		return nil
	}
	return e.sel.memory.Remember(ctx, e.domain, e.tier, e.identity)
}

// escalate 产出确定性结构化升级事件（含域/档/原因）交注入的 sink（human fallback /
// M4 NeedsHuman），返回 *EscalationError。sink 为 nil 时仍产出事件并止损（无 Agent
// 照常，I-6）；事件产出零 Token、不以任何 Agent 在场为前提（D4）。
func (e *Escalation) escalate(ctx context.Context, reason string) error {
	ev := EscalationEvent{Domain: e.domain, Tier: e.tier, Reason: reason}
	if e.sel.onEscal != nil {
		e.sel.onEscal(ev)
	}
	return &EscalationError{Event: ev}
}
