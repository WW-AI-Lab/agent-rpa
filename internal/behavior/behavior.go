// Package behavior 是控制面行为合成本体（M3 behavior-synthesis，change 任务 1.1）。
//
// 它实现 replay-interpreter 冻结的 interpreter.BehaviorSynthesizer 挂载点，替换
// synth.go 的 placeholderSynthesizer 成为生产路径合成器（design D1）：从绑定身份
// (profile, seed) 确定性派生"同身份稳定、异身份有别"的行为风格分布（I-3），每次
// Perform 从该分布用新鲜熵采样一组 BehaviorParams（I-2），按重要性档位调制并经
// BrowserNode 契约的 HumanClick/HumanType/HumanScroll 落地（I-1）。
//
// 架构边界（守护测试锁定，见 test/invariants）：
//   - 只 import 契约（api/proto）、解释器接口面（internal/interpreter）与技能包
//     契约（pkg/skillpkg）——绝不 import 任何具体驱动库或 internal/cognition/LLM SDK；
//   - 发往契约的 BehaviorParams 只承载采样约束（hand/tremor/wpm/scroll_style），
//     绝不承载轨迹/逐帧/时序——"怎么动"由驱动侧按约束重采样（I-2 两层各自重采样）；
//   - 合成全程零 LLM、零 Cognition（I-4），无 Agent 在场亦照常（I-6 行为半边）。
package behavior

import (
	"context"
	"math/rand"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
)

// Identity 是行为风格派生的身份输入（I-3 稳定来源）。它镜像 profile 库的
// IdentitySpec{Profile, Seed} 的两个标签，但刻意用本包自有的最小类型而非
// import internal/transport/core：控制面合成器只需身份标签、不需要传输运行时。
type Identity struct {
	Profile string // 例：mac-m4-chrome-stable
	Seed    string // 例：identity-A（派生的唯一种子，D5/D9）
}

// StyleSource 从身份派生一份稳定的行为风格分布（BehaviorProfile）。
//
// 这是 design D5/D9 的协调 seam：本 change 拥有行为面派生本体，默认实现
// defaultStyleSource 以 IdentitySpec.seed 为唯一种子、在 "behavior" sub-seed
// 命名空间内确定性派生（与 fingerprint-coherence 的 "fingerprint" 命名空间不
// 重叠，故引入行为面不移动指纹字节，D9）。fingerprint-coherence（M3）落地后
// 可提供一个由其关系型 DAG 支撑的 StyleSource 实现注入，本合成器以其结果为准、
// 对解释器的行为与接口签名保持不变（spec「可被指纹 DAG 收纳不改上层契约」）。
type StyleSource interface {
	Derive(id Identity) BehaviorProfile
}

// BehaviorProfile 是一个身份的行为风格分布参数（非样本本身）。它由 (profile,
// seed) 确定性派生、字节级稳定（I-3）；每次 Perform 从这些分布参数用新鲜熵采样
// 具体值（I-2）。固定分布是身份签名的正向价值，固定样本才是回放机器人的负向签名
// （design D4）。
type BehaviorProfile struct {
	Hand        string  // 手偏好："right" / "left"（身份特征，稳定不逐动作变）
	TremorMu    float64 // 抖动强度分布均值
	TremorSigma float64 // 抖动强度分布标准差
	WPMMean     float64 // 打字速度（wpm）分布均值
	ScrollStyle string  // 滚动风格："smooth" / "stepped" / "flick"
	TypoRate    float64 // 内部倾向：错字率（驱动侧键入生物力学消费）
	Overshoot   float64 // 内部倾向：鼠标 overshoot 幅度
}

// 标定常量单处定义（design D8）：风格分布区间、重要性档位倍率、采样展幅、dwell
// 档位与人类量级判据阈值。配置化留 M4 治理统一开段，此处以保守常量冻结。
const (
	// —— 派生：风格分布参数的取值区间（异身份在此区间内有别、同身份稳定）——
	tremorMuLo, tremorMuHi       = 0.15, 0.55 // 抖动均值区间
	tremorSigmaLo, tremorSigmaHi = 0.04, 0.12 // 抖动标准差区间
	wpmMeanLo, wpmMeanHi         = 38.0, 78.0 // 打字速度均值区间（wpm）
	typoRateLo, typoRateHi       = 0.01, 0.05 // 错字率区间
	overshootLo, overshootHi     = 0.06, 0.18 // overshoot 幅度区间
	handRightThreshold           = 0.88       // 派生值 < 该阈值判右手（右手占多数）

	// —— 采样：从分布抽样时的展幅与重要性调制 ——
	wpmSampleSpread     = 0.12 // wpm 采样相对均值的高斯展幅（σ = mean*spread）
	importanceCalmRatio = 0.6  // 高重要性档位对抖动/语速的收敛倍率（更稳更慢）

	// —— 人类量级判据（selfcheck 消费，SC3/SC4）——
	wpmHumanLo, wpmHumanHi = 12.0, 140.0 // 合理人类打字速度区间
	tremorHumanMax         = 1.5         // 抖动上限（超出即非人类量级）

	// —— 重要性缩放停顿（macro dwell，控制面，design D3）——
	dwellNormalLoMs, dwellNormalHiMs = 40.0, 180.0  // 普通档位动作前迟疑（毫秒）
	dwellHighLoMs, dwellHighHiMs     = 350.0, 900.0 // 高重要性档位（submit/pay/confirm）
)

// importanceHigh 是高重要性语义档位标识（与 placeholderSynthesizer/skillpkg
// BehaviorHint 的既有占位约定一致；取值集合随 explore-record-crystallize 对齐）。
const importanceHigh = "high"

// Synthesizer 是绑定单一身份的行为合成本体，实现 interpreter.BehaviorSynthesizer。
// 每个 Run 用其身份构造一个实例（身份在 Run 期固定，design「调用关系」）。
type Synthesizer struct {
	id          Identity
	styleSource StyleSource
	profile     BehaviorProfile

	mu  sync.Mutex
	rng *rand.Rand
	// sampled 记录每次采样出的行为参数（观测口，守护"重采样非复刻"，只含采样
	// 约束、无机密）；dwells 记录每次动作前 macro 停顿时长（观测口）。
	sampled []SampledBehavior
	dwells  []time.Duration

	sleep func(ctx context.Context, d time.Duration) error
}

// Option 配置 Synthesizer 的可注入项（便于 fake 先行与确定性测试）。
type Option func(*Synthesizer)

// WithStyleSource 注入风格派生来源（fingerprint-coherence 落地后以其 DAG 结果
// 为准，D5）；缺省用本 change 的确定性派生兜底。
func WithStyleSource(src StyleSource) Option {
	return func(s *Synthesizer) {
		if src != nil {
			s.styleSource = src
		}
	}
}

// WithRandSeed 固定采样 RNG 种子（仅测试用，复现采样序列的统计性质）；生产路径
// 不设，用系统熵播种、跨进程/跨回放不同（I-2）。注意：它只影响"样本"，不影响
// "分布参数"——分布仍由身份确定性派生（I-3）。
func WithRandSeed(seed int64) Option {
	return func(s *Synthesizer) { s.rng = rand.New(rand.NewSource(seed)) }
}

// WithSleep 注入停顿实现（确定性测试用，记录而不真睡）；缺省为受 ctx 约束的真实
// sleep。
func WithSleep(fn func(ctx context.Context, d time.Duration) error) Option {
	return func(s *Synthesizer) {
		if fn != nil {
			s.sleep = fn
		}
	}
}

func realSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// New 构造绑定身份的行为合成器：先按 Option 配置来源/RNG/sleep，再一次性从身份
// 确定性派生并缓存 BehaviorProfile（I-3：派生一次、跨会话稳定；每次 Perform 只重
// 采样样本，不重派生分布）。
func New(id Identity, opts ...Option) *Synthesizer {
	s := &Synthesizer{
		id:          id,
		styleSource: defaultStyleSource{},
		rng:         rand.New(rand.NewSource(rand.Int63())),
		sleep:       realSleep,
	}
	for _, o := range opts {
		o(s)
	}
	s.profile = s.styleSource.Derive(id)
	return s
}

// Profile 返回本合成器绑定身份派生出的行为风格分布（观测/自检用途）。
func (s *Synthesizer) Profile() BehaviorProfile { return s.profile }

var _ interpreter.BehaviorSynthesizer = (*Synthesizer)(nil)
