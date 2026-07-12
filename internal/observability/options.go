// options.go 是 observability 配置面的强类型 Options（tasks 5.3，design D6：
// per-section schema 归本 capability，config 只透传顶层段）。零值即"未配置"，
// normalized 补齐保守默认——默认保守意味着：告警阈值宁少误报（带最小样本
// 门槛）、artifact 保留期与配额宽松（宁多存不误删），与 design Risks
// "误配静默弱化护栏"的方向一致。
package observability

import "time"

// Options 是 observability 段的全部治理旋钮。字段为零值时按
// DefaultOptions 的保守默认生效。
type Options struct {
	// HealFrequencyWindow 是自愈频率的滑动窗口（也是 trust_score 的
	// 自愈频率数据窗口——design Open Questions：与 self-heal 窗口对齐，
	// 单一窗口避免两处标定漂移）。
	HealFrequencyWindow time.Duration
	// HealFrequencyThreshold 是告警阈值：窗口内 自愈事件数/回放 Run 数
	// 超过该比率即告警。
	HealFrequencyThreshold float64
	// HealFrequencyMinEvents 是最小样本门槛：窗口内自愈事件数低于它时
	// 不告警（避免单次自愈误报"频发"）。
	HealFrequencyMinEvents int

	// TierEscalationWindow/TierEscalationThreshold：某域在窗口内被拦
	// 升档达到阈值次数即告警。
	TierEscalationWindow    time.Duration
	TierEscalationThreshold int

	// TrustReviewThreshold：trust_score 低于该值时产生"建议重探索/
	// 人工复核"信号。
	TrustReviewThreshold float64

	// ArtifactRetention：终态 Run 的 artifacts 超过该龄即可清理。
	ArtifactRetention time.Duration
	// ArtifactMaxTotalBytes/ArtifactMaxTotalFiles：artifact 总量配额，
	// 超额时从最老的可清理 Run 起回收。<=0 视为未配置（用默认值）。
	ArtifactMaxTotalBytes int64
	ArtifactMaxTotalFiles int
}

// DefaultOptions 返回全部保守默认值。
func DefaultOptions() Options {
	return Options{
		HealFrequencyWindow:     24 * time.Hour,
		HealFrequencyThreshold:  0.5,
		HealFrequencyMinEvents:  3,
		TierEscalationWindow:    24 * time.Hour,
		TierEscalationThreshold: 3,
		TrustReviewThreshold:    0.4,
		ArtifactRetention:       7 * 24 * time.Hour,
		ArtifactMaxTotalBytes:   2 << 30, // 2 GiB
		ArtifactMaxTotalFiles:   20000,
	}
}

// normalized 把零值/非法值字段替换为保守默认，返回可直接使用的副本。
func (o Options) normalized() Options {
	d := DefaultOptions()
	if o.HealFrequencyWindow <= 0 {
		o.HealFrequencyWindow = d.HealFrequencyWindow
	}
	if o.HealFrequencyThreshold <= 0 {
		o.HealFrequencyThreshold = d.HealFrequencyThreshold
	}
	if o.HealFrequencyMinEvents <= 0 {
		o.HealFrequencyMinEvents = d.HealFrequencyMinEvents
	}
	if o.TierEscalationWindow <= 0 {
		o.TierEscalationWindow = d.TierEscalationWindow
	}
	if o.TierEscalationThreshold <= 0 {
		o.TierEscalationThreshold = d.TierEscalationThreshold
	}
	if o.TrustReviewThreshold <= 0 {
		o.TrustReviewThreshold = d.TrustReviewThreshold
	}
	if o.ArtifactRetention <= 0 {
		o.ArtifactRetention = d.ArtifactRetention
	}
	if o.ArtifactMaxTotalBytes <= 0 {
		o.ArtifactMaxTotalBytes = d.ArtifactMaxTotalBytes
	}
	if o.ArtifactMaxTotalFiles <= 0 {
		o.ArtifactMaxTotalFiles = d.ArtifactMaxTotalFiles
	}
	return o
}
