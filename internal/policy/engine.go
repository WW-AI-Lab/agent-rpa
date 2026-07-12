// engine.go 实现 Policy Engine 准入门（tasks 3.2/3.3，spec「Policy Engine
// 准入门」「高风险动作许可与审批引导」「与 session-pool 护栏协调」，蓝图 05 §2）。
package policy

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// TriggerKind 是 Run 的触发类型。准入判定逻辑与触发类型无关（spec：准入门
// 对所有触发类型一致生效、无一例外）——字段只作审计留痕，Admit 不读取它。
type TriggerKind string

const (
	TriggerManual  TriggerKind = "manual"
	TriggerCron    TriggerKind = "cron"
	TriggerEvent   TriggerKind = "event"
	TriggerWebhook TriggerKind = "webhook"
)

// 结构化拒绝原因常量（spec：Rejected 必须携带结构化原因）。
// 取值形态与 runmodel 升级原因一致用字符串常量，供留痕/告警消费不漂移。
const (
	ReasonBudgetExceeded      = "BUDGET_EXCEEDED"
	ReasonForbiddenZone       = "FORBIDDEN_ZONE"
	ReasonRateLimited         = "RATE_LIMITED"
	ReasonConcurrencyExceeded = "CONCURRENCY_EXCEEDED"
	// ReasonHighRiskNeedsApproval 伴随 NeedsApproval=true：不是拒绝，是导向
	// 审批点（orchestrator 据此落 needs_approval ESCALATION）。
	ReasonHighRiskNeedsApproval = "HIGH_RISK_NEEDS_APPROVAL"
	// ReasonPolicyUnavailable：策略存储读取失败时 fail-closed——准入门读不到
	// 策略权威就放行会静默弱化护栏，宁可拒绝让调用方重试。
	ReasonPolicyUnavailable = "POLICY_UNAVAILABLE"
)

// AdmissionRequest 是一次 Run 准入请求（Run 从 Queued 迁移前由 orchestrator
// 构造）。RunID/Mode/Trigger 是审计上下文，判定只依赖 Domain/TargetURL/
// HighRiskAction/BudgetTokens 与站点策略。
type AdmissionRequest struct {
	RunID  string
	Mode   runmodel.Mode
	Domain string
	// TargetURL 是 Run 的目标入口 URL，用于禁行区匹配。
	TargetURL string
	// HighRiskAction 声明该 Run 将执行高风险动作（下单/支付/不可逆写）。
	// 由调用方依技能包节点标注给出，与 cognition 的 IsWriteAction 语义对齐。
	HighRiskAction bool
	// BudgetTokens 是该 Run 声明的 token 预算；0 表示零 Token（回放路径）。
	BudgetTokens int64
	Trigger      TriggerKind
}

// Decision 是准入判定结果。三种形态：
//   - Admitted=true：全部护栏通过，放行；
//   - NeedsApproval=true：唯一未过项是未授权高风险动作——导向审批点而非
//     拒绝（spec「高风险动作许可与审批引导」）；
//   - 二者皆 false：Rejected，Reason 携带结构化原因。
type Decision struct {
	Admitted      bool
	NeedsApproval bool
	// Reason 是结构化原因码（Reason* 常量）；Admitted 时为空。
	Reason string
	// Detail 是人类可读补充（命中的模式、计数对比等），供留痕与告警。
	Detail string
}

// ConcurrencyView 是按域活跃数的只读视图（tasks 3.2）：并发计数的事实来源
// 是会话层（session-pool），policy 只做准入时刻的判定输入——由装配层把
// session-pool 的真实计数接到这里，本包绝不自建会话层计数（design D4，
// 避免双重计数）。
type ConcurrencyView interface {
	Active(domain string) int
}

// Guardrail 是策略权威导出的每域护栏参数（spec「与 session-pool 护栏协调」）：
// 装配层以此驱动 session-pool 的 DomainGuardrail，二者不各自维护冲突上限。
type Guardrail struct {
	Concurrency int
	RatePerSec  float64
}

// Engine 是 Policy Engine 准入门。判定输入 = Site Policy（store）+
// 会话层活跃数（view）+ 准入时刻（now，可注入以便测试）。
type Engine struct {
	store Store
	view  ConcurrencyView
	now   func() time.Time

	// lastAdmit 记录每域最近一次准入放行时刻，实现准入门自身的速率检查。
	// 这不是会话层计数（design D4）：会话/请求速率仍由 session-pool 执行，
	// 这里只保证准入决定本身不超过策略速率。
	mu        sync.Mutex
	lastAdmit map[string]time.Time
}

// NewEngine 构造准入门。view 为 nil 时并发检查退化为 0 活跃（尚未接入
// 会话层视图的装配形态）——上限仍经 GuardrailFor 由 session-pool 强制。
func NewEngine(store Store, view ConcurrencyView) *Engine {
	return &Engine{
		store:     store,
		view:      view,
		now:       time.Now,
		lastAdmit: make(map[string]time.Time),
	}
}

// Resolve 返回目标域生效的 Site Policy：显式策略优先，未配置回退内置
// 保守默认（spec「无显式策略走保守默认」）。
func (e *Engine) Resolve(ctx context.Context, domain string) (SitePolicy, error) {
	p, err := e.store.Get(ctx, domain)
	if errors.Is(err, ErrPolicyNotFound) {
		return DefaultPolicy(domain), nil
	}
	if err != nil {
		return SitePolicy{}, err
	}
	return *p, nil
}

// GuardrailFor 导出目标域的护栏参数（策略权威，tasks 3.3）：session-pool
// 的按域并发/速率护栏参数由此驱动，policy 不在会话层重复实现计数。
func (e *Engine) GuardrailFor(ctx context.Context, domain string) (Guardrail, error) {
	p, err := e.Resolve(ctx, domain)
	if err != nil {
		return Guardrail{}, err
	}
	return Guardrail{Concurrency: p.MaxConcurrency, RatePerSec: p.RatePerSec}, nil
}

// Admit 执行准入判定（tasks 3.2）：校验禁行区、预算、并发、速率、高风险
// 许可，全过 → Admitted，任一不过 → Rejected + 结构化原因。判定逻辑不读
// req.Trigger（一致生效由此保证，单测以 cron vs manual 证明）。
func (e *Engine) Admit(ctx context.Context, req AdmissionRequest) Decision {
	pol, err := e.Resolve(ctx, req.Domain)
	if err != nil {
		return Decision{Reason: ReasonPolicyUnavailable, Detail: err.Error()}
	}

	// 禁行区最先判：命中即绝对拒绝，不进入任何后续宽限（含审批）路径。
	if pattern, hit := matchForbiddenZone(pol.ForbiddenZones, req.TargetURL); hit {
		return Decision{
			Reason: ReasonForbiddenZone,
			Detail: fmt.Sprintf("目标 %s 命中禁行区模式 %q", req.TargetURL, pattern),
		}
	}

	if req.BudgetTokens > pol.BudgetTokens {
		return Decision{
			Reason: ReasonBudgetExceeded,
			Detail: fmt.Sprintf("声明预算 %d 超出站点策略上限 %d", req.BudgetTokens, pol.BudgetTokens),
		}
	}

	active := 0
	if e.view != nil {
		active = e.view.Active(req.Domain)
	}
	if active >= pol.MaxConcurrency {
		return Decision{
			Reason: ReasonConcurrencyExceeded,
			Detail: fmt.Sprintf("域 %s 活跃数 %d 已达并发上限 %d", req.Domain, active, pol.MaxConcurrency),
		}
	}

	if !e.admitWithinRate(req.Domain, pol.RatePerSec) {
		return Decision{
			Reason: ReasonRateLimited,
			Detail: fmt.Sprintf("域 %s 准入速率超过上限 %g/s", req.Domain, pol.RatePerSec),
		}
	}

	// 高风险许可最后判：其余护栏全过才导向审批点——审批人只需要裁决
	// "是否允许高风险动作"这一件事，不该替护栏兜底（spec：导向审批而非
	// 直接执行或静默拒绝；语义与 cognition allow_write_actions 一致）。
	if req.HighRiskAction && !pol.AllowHighRisk {
		e.releaseRateSlot(req.Domain)
		return Decision{
			NeedsApproval: true,
			Reason:        ReasonHighRiskNeedsApproval,
			Detail:        fmt.Sprintf("域 %s 未显式授权高风险动作，导向审批点", req.Domain),
		}
	}

	return Decision{Admitted: true}
}

// admitWithinRate 以"最近一次放行时刻 + 最小间隔"实现准入速率检查并预占
// 本次放行时刻；rate<=0 表示不限速。预占（而非判定后另行记录）保证并发
// Admit 之间不会同时通过同一速率窗口。
func (e *Engine) admitWithinRate(domain string, rate float64) bool {
	if rate <= 0 {
		return true
	}
	minInterval := time.Duration(float64(time.Second) / rate)

	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	if last, ok := e.lastAdmit[domain]; ok && now.Sub(last) < minInterval {
		return false
	}
	e.lastAdmit[domain] = now
	return true
}

// releaseRateSlot 归还预占的速率槽位：导向审批的请求没有真正放行，
// 不应消耗该域的准入速率配额。
func (e *Engine) releaseRateSlot(domain string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.lastAdmit, domain)
}

// matchForbiddenZone 返回首个命中的禁行区模式。匹配目标依模式形态选择：
// 含 "://" 匹配完整 URL、以 "/" 开头匹配路径、否则匹配 host+path；
// URL 解析失败时对原始串匹配（准入是系统边界，坏输入不放过禁行判定）。
func matchForbiddenZone(patterns []string, rawURL string) (string, bool) {
	if len(patterns) == 0 || rawURL == "" {
		return "", false
	}
	u, err := url.Parse(rawURL)
	for _, pattern := range patterns {
		target := rawURL
		if err == nil {
			switch {
			case strings.Contains(pattern, "://"):
				target = rawURL
			case strings.HasPrefix(pattern, "/"):
				target = u.Path
			default:
				target = u.Host + u.Path
			}
		}
		if zoneMatches(pattern, target) {
			return pattern, true
		}
	}
	return "", false
}

// zoneMatches：无通配符 = 前缀匹配（"/admin" 封锁整棵子树，禁行区的直觉
// 语义）；含 `*` = 全串通配匹配，`*` 跨 "/"（URL 禁行以整段路径为单位，
// path.Match 的单段星语义在此反直觉）。
func zoneMatches(pattern, target string) bool {
	if !strings.Contains(pattern, "*") {
		return strings.HasPrefix(target, pattern)
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(target, parts[0]) {
		return false
	}
	rest := target[len(parts[0]):]
	for _, part := range parts[1 : len(parts)-1] {
		idx := strings.Index(rest, part)
		if idx < 0 {
			return false
		}
		rest = rest[idx+len(part):]
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}
