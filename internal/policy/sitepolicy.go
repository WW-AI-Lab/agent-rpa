// sitepolicy.go 定义 Site Policy 实体与存储接口（orchestration-governance
// tasks 3.1，spec policy「Site Policy 按域模型」，design D13）。
//
// 边界：本包是站点速率/并发护栏的策略权威（design D4），session-pool 是
// 会话层执行者——本包不自建会话层计数、不 import transport/orchestrator/
// cognition/vault/observability；机密与本包无关（策略不含机密字段）。
package policy

import (
	"context"
	"errors"
	"fmt"
)

// 哨兵错误：调用方按类别决定回退（如 Get 未命中回退保守默认）。
var (
	ErrPolicyNotFound = errors.New("policy: site policy not found")
	ErrInvalidPolicy  = errors.New("policy: invalid site policy")
)

// SitePolicy 是按域治理策略实体（蓝图 05 §5 ER 的 SITE_POLICY，主键 domain）。
type SitePolicy struct {
	Domain string

	// RatePerSec 是该域的准入速率上限（次/秒）；0 表示不限速——与
	// session-pool 护栏配置的 rate 零值语义一致，避免装配层双向翻译。
	RatePerSec float64

	// MaxConcurrency 是该域并发 Run 上限；显式 0 表示封禁该域（不准入任何
	// Run），与"沿用默认"不同——缺省语义由 Resolve 的保守默认承载。
	MaxConcurrency int

	// ForbiddenZones 是禁行区 URL/路径模式集合：命中即拒。模式语义见
	// zoneMatches（无通配符 = 前缀匹配，`*` 跨段通配）。
	ForbiddenZones []string

	// AllowHighRisk 是高风险动作（下单/支付/不可逆写）许可开关。零值 false
	// 与 cognition 信封 Constraints.AllowWriteActions 的"默认禁止"语义对齐
	// （语义对齐靠字段与文档，不 import cognition）。
	AllowHighRisk bool

	// BudgetTokens 是该域单 Run 默认预算上限：Run 声明的预算超过它即拒。
	BudgetTokens int64
}

// 内置保守默认策略取值（spec「无显式策略走保守默认」）：宁紧勿松——
// 单并发、每秒一次、禁止高风险、预算只够一次适度探索/自愈。
// 比 transport 的 DefaultConcurrency(4) 更紧：无显式策略的域是未评估域。
const (
	DefaultRatePerSec     = 1.0
	DefaultMaxConcurrency = 1
	DefaultBudgetTokens   = int64(10_000)
)

// DefaultPolicy 返回目标域的内置保守默认策略（无显式 Site Policy 时兜底）。
func DefaultPolicy(domain string) SitePolicy {
	return SitePolicy{
		Domain:         domain,
		RatePerSec:     DefaultRatePerSec,
		MaxConcurrency: DefaultMaxConcurrency,
		ForbiddenZones: nil,
		AllowHighRisk:  false,
		BudgetTokens:   DefaultBudgetTokens,
	}
}

// Validate 把非法策略挡在存储之外：负值没有护栏语义（0 已各有明确含义）。
func (p *SitePolicy) Validate() error {
	if p.Domain == "" {
		return fmt.Errorf("%w: domain 必填", ErrInvalidPolicy)
	}
	if p.RatePerSec < 0 {
		return fmt.Errorf("%w: rate_per_sec 不得为负，当前 %g", ErrInvalidPolicy, p.RatePerSec)
	}
	if p.MaxConcurrency < 0 {
		return fmt.Errorf("%w: max_concurrency 不得为负，当前 %d", ErrInvalidPolicy, p.MaxConcurrency)
	}
	if p.BudgetTokens < 0 {
		return fmt.Errorf("%w: budget_tokens 不得为负，当前 %d", ErrInvalidPolicy, p.BudgetTokens)
	}
	return nil
}

// Store 是 Site Policy 持久化接口（spec：MUST 经 Go 接口抽象并复用可移植
// 存储）。实现不向调用方暴露任何数据库引擎专有能力，迁移不触
// registry/runmodel/locator 既有表（design D13）。
type Store interface {
	// Upsert 按 domain 写入/覆盖一条 Site Policy；非法策略返回 ErrInvalidPolicy。
	Upsert(ctx context.Context, p *SitePolicy) error

	// Get 按 domain 精确查询；未配置返回 ErrPolicyNotFound（调用方回退默认）。
	Get(ctx context.Context, domain string) (*SitePolicy, error)

	// List 列举全部显式策略，按 domain 升序——装配层据此把每域上限灌入
	// session-pool 护栏参数（spec「与 session-pool 护栏协调」）。
	List(ctx context.Context) ([]*SitePolicy, error)

	// Close 释放底层存储资源（共库装配时连接归调用方，Close 不关闭它）。
	Close() error
}
