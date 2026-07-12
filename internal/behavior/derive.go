// derive.go 实现 (profile, seed) → BehaviorProfile 的确定性派生（change 任务 1.2，
// design D4/D5/D9，spec「行为风格从 (profile, seed) 派生（I-3）」）。
//
// I-3：给定同一 (profile, seed)，派生出的风格分布参数字节级稳定、可跨会话/跨进程
// 复现；不同 seed 产出可区分的风格。派生是无随机、无时间源的纯函数——随机只发生在
// 每次 Perform 的样本层（sample.go），绝不在分布层（design D4）。
//
// D9（与 fingerprint-coherence 的 seed 命名空间协调）：行为面派生落在 "behavior"
// sub-seed 命名空间，与指纹面 "fingerprint" 命名空间互不重叠——引入行为面不移动
// 指纹字节，两面从同一 IdentitySpec.seed 各自稳定派生（不自带第二套 seed）。
package behavior

import (
	"crypto/sha256"
	"encoding/binary"
)

// behaviorNamespace 是行为面 sub-seed 命名空间标签（D9）。版本后缀使未来派生规则
// 演进可显式换代而不静默移动既有身份的风格字节。
const behaviorNamespace = "praxis/behavior-synthesis/v1"

// defaultStyleSource 是本 change 拥有的行为面派生本体（fingerprint-coherence 落地
// 前的兜底；落地后可由 WithStyleSource 注入其 DAG 支撑的实现，见 D5）。
type defaultStyleSource struct{}

var _ StyleSource = defaultStyleSource{}

// Derive 从身份确定性派生行为风格分布。每个风格维度用独立的字段标签派生，彼此
// 去相关；全部维度都源自 (profile, seed)，不存在与身份无关的随机重掷路径。
func (defaultStyleSource) Derive(id Identity) BehaviorProfile {
	root := deriveRoot(id)

	hand := "right"
	if unit(root, "hand") >= handRightThreshold {
		hand = "left"
	}

	scrollStyles := []string{"smooth", "stepped", "flick"}
	scroll := scrollStyles[int(unit(root, "scroll_style")*float64(len(scrollStyles)))%len(scrollStyles)]

	return BehaviorProfile{
		Hand:        hand,
		TremorMu:    lerp(tremorMuLo, tremorMuHi, unit(root, "tremor_mu")),
		TremorSigma: lerp(tremorSigmaLo, tremorSigmaHi, unit(root, "tremor_sigma")),
		WPMMean:     lerp(wpmMeanLo, wpmMeanHi, unit(root, "wpm_mean")),
		ScrollStyle: scroll,
		TypoRate:    lerp(typoRateLo, typoRateHi, unit(root, "typo_rate")),
		Overshoot:   lerp(overshootLo, overshootHi, unit(root, "overshoot")),
	}
}

// deriveRoot 把 (profile, seed) 折进行为面命名空间，得到派生根。seed 是唯一种子
// 输入（D5：不自带第二套 seed），profile 作为身份的另一标签一并混入，使同 seed
// 不同 profile 也可区分而不破坏"seed 唯一来源"的语义。
func deriveRoot(id Identity) [32]byte {
	h := sha256.New()
	h.Write([]byte(behaviorNamespace))
	h.Write([]byte{0x1f})
	h.Write([]byte(id.Seed))
	h.Write([]byte{0x1f})
	h.Write([]byte(id.Profile))
	var root [32]byte
	copy(root[:], h.Sum(nil))
	return root
}

// unit 从派生根与字段标签得到一个 [0,1) 的稳定值。用 sha256(root || label) 的前
// 8 字节大端整数除以 2^64，保证字节级稳定与字段间去相关。
func unit(root [32]byte, label string) float64 {
	h := sha256.New()
	h.Write(root[:])
	h.Write([]byte{0x1f})
	h.Write([]byte(label))
	sum := h.Sum(nil)
	n := binary.BigEndian.Uint64(sum[:8])
	return float64(n) / (1 << 64)
}

// lerp 把 [0,1) 值线性映射到 [lo, hi)。
func lerp(lo, hi, u float64) float64 { return lo + (hi-lo)*u }
