// trustscore.go 实现 trust_score 计算与更新（tasks 5.4，spec「trust_score
// 计算」，design D7）：公式集中单处、权重常量集中定义，输入数据（RUN/
// HEAL_EVENT）在 runmodel 完整持久化、可回溯重算；写入只经
// registry.SetTrustScore 既有路径（不直改表、不建并行存储）。低分只产生
// "建议重探索/人工复核"复核信号，不自动 deprecate（design Risks）。
package observability

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// trust_score 公式权重常量（design Open Questions：实现期保守初值，标定
// 后在此单处冻结；调整只改常量、历史可依持久化数据重算）。
const (
	// trustSuccessK：base = 1 - exp(-连续成功数/K)。K=8 时 8 连击 ≈ 0.63、
	// 20 连击 ≈ 0.92——单调递增且新技能起点为 0（保守初值）。
	trustSuccessK = 8.0
	// trustHealPenaltyWeight：自愈惩罚 exp(-W × 自愈频率)。W=1.5 时
	// 每回放一次自愈（频率 1.0）把分数压到 ~22%。
	trustHealPenaltyWeight = 1.5
	// trustCoverageFloor：断言覆盖率因子 = floor + (1-floor)×coverage。
	// 覆盖率为 0 时最多腰斩而非归零——低覆盖降低"成功"的证据力，但
	// 不能抹掉连续成功本身的信号。
	trustCoverageFloor = 0.5
)

// ComputeTrustScore 按集中公式计算 trust_score ∈ [0,1]：
//
//	score = clamp( base(连续成功数) × healPenalty(自愈频率) × covFactor(断言覆盖率) )
//
// 三个因子各自落在 [0,1]，越界输入先钳制再参与计算，结果再整体 clamp
// （spec：越界值不产生）。
func ComputeTrustScore(consecutiveSuccesses int, healFreq runmodel.HealFrequency, assertionCoverage float64) float64 {
	n := float64(consecutiveSuccesses)
	if n < 0 {
		n = 0
	}
	base := 1 - math.Exp(-n/trustSuccessK)

	healPenalty := math.Exp(-trustHealPenaltyWeight * healRate(healFreq))
	covFactor := trustCoverageFloor + (1-trustCoverageFloor)*clamp01(assertionCoverage)

	return clamp01(base * healPenalty * covFactor)
}

// healRate 把窗口计数折算为"每回放的自愈次数"。窗口内无回放却有自愈
// 事件时，用事件数本身作频率——缺分母不该让异常信号消失。
func healRate(f runmodel.HealFrequency) float64 {
	if f.HealEvents <= 0 {
		return 0
	}
	if f.ReplayRuns <= 0 {
		return float64(f.HealEvents)
	}
	return float64(f.HealEvents) / float64(f.ReplayRuns)
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// TrustWriter 是 trust_score 的唯一写出口，与 registry.Registry 的
// SetTrustScore 签名一致：接口收窄让单测可用 fake 断言"只走接口写入"，
// 装配层直接传 registry 实例。
type TrustWriter interface {
	SetTrustScore(ctx context.Context, skillRef string, score float64) error
}

// registry.Registry 必须始终满足 TrustWriter（写路径契约，design D7）。
var _ TrustWriter = (registry.Registry)(nil)

// CoverageSource 提供某技能的断言覆盖率 ∈ [0,1]。RunStore 基于最近一次
// 回放留痕实现它（含断言的步数 / 总步数）；测试可注入 fake。
type CoverageSource interface {
	AssertionCoverage(ctx context.Context, skillRef string) (float64, error)
}

// TrustUpdater 编排一次 trust_score 更新：runmodel 派生数据 → 集中公式 →
// registry 写路径。
type TrustUpdater struct {
	store    runmodel.Store
	writer   TrustWriter
	coverage CoverageSource
	opts     Options
	now      func() time.Time
}

// NewTrustUpdater 构造 TrustUpdater。coverage 为 nil 时覆盖率按中性 1.0
// 计——惩罚必须基于证据，缺数据不应压低全部技能的分数。
func NewTrustUpdater(store runmodel.Store, writer TrustWriter, coverage CoverageSource, opts Options) *TrustUpdater {
	return &TrustUpdater{
		store:    store,
		writer:   writer,
		coverage: coverage,
		opts:     opts.normalized(),
		now:      time.Now,
	}
}

// UpdateTrustScore 消费 runmodel 派生数据计算 trust_score 并经
// registry.SetTrustScore 写入。返回计算出的分数；低于配置阈值时同时返回
// "建议重探索/人工复核"复核信号（结构化告警）。
func (u *TrustUpdater) UpdateTrustScore(ctx context.Context, skillRef string) (float64, *Alert, error) {
	now := u.now()

	consecutive, err := u.store.ConsecutiveSuccesses(ctx, skillRef)
	if err != nil {
		return 0, nil, fmt.Errorf("observability: 查询连续成功数: %w", err)
	}
	freq, err := u.store.HealFrequencyWindow(ctx, skillRef, u.opts.HealFrequencyWindow, now)
	if err != nil {
		return 0, nil, fmt.Errorf("observability: 查询自愈频率: %w", err)
	}
	cov := 1.0
	if u.coverage != nil {
		if cov, err = u.coverage.AssertionCoverage(ctx, skillRef); err != nil {
			return 0, nil, fmt.Errorf("observability: 查询断言覆盖率: %w", err)
		}
	}

	score := ComputeTrustScore(consecutive, freq, cov)
	if err := u.writer.SetTrustScore(ctx, skillRef, score); err != nil {
		return 0, nil, fmt.Errorf("observability: 写入 trust_score: %w", err)
	}

	var alert *Alert
	if score < u.opts.TrustReviewThreshold {
		alert = &Alert{
			Kind:       AlertTrustScoreLow,
			At:         now,
			SkillRef:   skillRef,
			TrustScore: score,
			Threshold:  u.opts.TrustReviewThreshold,
			Message: fmt.Sprintf(
				"技能 %s trust_score=%.3f 低于阈值 %.2f：建议重探索或人工复核",
				skillRef, score, u.opts.TrustReviewThreshold),
		}
	}
	return score, alert, nil
}
