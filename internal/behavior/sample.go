// sample.go 实现"每次 Perform 从身份风格分布用新鲜熵采样一组 BehaviorParams"
// （change 任务 1.3，design D4，spec「回放期重采样，绝不复刻轨迹（I-2）」）。
//
// I-2（控制面半边）：分布参数由身份确定性派生（稳定），但每次采样用新鲜熵抽取
// 具体值——同 (身份, 档位, 目标) 连续两次采样的参数不逐帧相同。发往契约的
// BehaviorParams 只承载采样约束（hand/tremor/wpm/scroll_style），绝不承载轨迹/
// 逐帧/时序（I-1/I-2）。SampledBehaviors 观测口返回副本，供守护测试断言"重采样非
// 复刻"，只含采样约束、无机密（I-5）。
package behavior

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"google.golang.org/protobuf/proto"
)

// SampledBehavior 是一次重采样产出的行为参数快照（观测用途）。字段与契约
// BehaviorParams 一一对应，只含采样约束、绝无轨迹/时序、绝无机密明文。
type SampledBehavior struct {
	Hand        string
	Tremor      float64
	WPM         uint32
	ScrollStyle string
	// SemanticDigest 只摘要 ActionIntent/目标引用（契约明确不含输入明文），
	// 用于证明完整 intent 参与采样而未被合成器改写。
	SemanticDigest string
}

// sample 从缓存的身份风格分布用新鲜熵采样一组 BehaviorParams，并按重要性档位调制。
// hand/scroll_style 是身份特征（稳定，不逐动作重掷）；tremor/wpm 每次新鲜采样。
func (s *Synthesizer) sample(high bool) *browsernode.BehaviorParams {
	return s.sampleForAction(high, interpreter.Action{}, interpreter.Target{})
}

func (s *Synthesizer) sampleForAction(high bool, act interpreter.Action, target interpreter.Target) *browsernode.BehaviorParams {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.profile

	// tremor：Normal(μ, σ) 采样，高重要性收敛（更稳）。下限截断到微小正值，保证
	// 驱动侧抖动缩放非零、不产生"零抖动固定轨迹"的自动化签名。
	tremor := p.TremorMu + s.rng.NormFloat64()*p.TremorSigma
	if high {
		tremor *= importanceCalmRatio
	}
	tremor *= semanticSamplingScale(act, target)
	tremor = clampFloat(tremor, 0.01, tremorHumanMax)

	// wpm：绕均值的高斯展幅采样，高重要性打得更慢（更谨慎）。截断到人类量级区间。
	mean := p.WPMMean
	if high {
		mean *= importanceCalmRatio
	}
	wpmF := mean + s.rng.NormFloat64()*(p.WPMMean*wpmSampleSpread)
	wpmF = clampFloat(wpmF, wpmHumanLo, wpmHumanHi)
	wpm := uint32(math.Round(wpmF))

	hand := p.Hand
	scroll := p.ScrollStyle

	s.sampled = append(s.sampled, SampledBehavior{
		Hand:           hand,
		Tremor:         tremor,
		WPM:            wpm,
		ScrollStyle:    scroll,
		SemanticDigest: semanticDigest(act, target),
	})

	return &browsernode.BehaviorParams{
		Hand:        &hand,
		Tremor:      &tremor,
		Wpm:         &wpm,
		ScrollStyle: &scroll,
	}
}

// semanticSamplingScale 让 click/type/select/scroll 的完整安全 intent 与目标
// 参与轨迹约束/scroll/dwell 的采样域。幅度限制在 ±8%，语义本身仍按原对象
// 原样下发给 executor/driver。
func semanticSamplingScale(act interpreter.Action, target interpreter.Target) float64 {
	digest := semanticDigestBytes(act, target)
	if digest == ([32]byte{}) {
		return 1
	}
	u := float64(binary.BigEndian.Uint16(digest[:2])) / 65535
	return 0.92 + u*0.16
}

func semanticDigest(act interpreter.Action, target interpreter.Target) string {
	digest := semanticDigestBytes(act, target)
	if digest == ([32]byte{}) {
		return ""
	}
	return hex.EncodeToString(digest[:8])
}

func semanticDigestBytes(act interpreter.Action, target interpreter.Target) [32]byte {
	if act.Semantic == nil && target.Element == nil {
		return [32]byte{}
	}
	h := sha256.New()
	if act.Semantic != nil {
		wire, _ := proto.MarshalOptions{Deterministic: true}.Marshal(act.Semantic)
		h.Write(wire)
	}
	if target.Element != nil {
		wire, _ := proto.MarshalOptions{Deterministic: true}.Marshal(target.Element)
		h.Write(wire)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// SampledBehaviors 返回采样序列副本（守护测试观测口；断言两次执行不逐帧相同）。
func (s *Synthesizer) SampledBehaviors() []SampledBehavior {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SampledBehavior, len(s.sampled))
	copy(out, s.sampled)
	return out
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
