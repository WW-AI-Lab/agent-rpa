// synth.go 提供 BehaviorSynthesizer 的最小占位实现（tasks 1.2，design D2）：
// 每次 Perform 都从时序参数域重新采样（I-2：重采样非复刻），采样输入只有
// behavior_hint 的语义档位——占位不消费任何逐帧轨迹字段（Action 类型层面也
// 不存在此类字段）。生物力学本体（Bezier/Fitts/lognormal/OS 级注入）属 M3
// behavior-synthesis，替换实现不改接口。
//
// 随机性边界（design Risks）：随机只出现在行为合成时序，不影响断言结果与
// 控制流求值——控制流/断言在解释器主体，不经本文件。
package interpreter

import (
	"context"
	"fmt"
	"math/rand"
	"sync"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"google.golang.org/protobuf/proto"
)

// placeholderSynthesizer 是满足 I-2 的最小占位：把 hint 档位映射为采样域，
// 每次调用独立采样 BehaviorParams 并经契约拟人原语执行。
type placeholderSynthesizer struct {
	mu  sync.Mutex
	rng *rand.Rand

	// sampled 记录每次采样的 (tremor, wpm)，供"重采样非复刻"守护测试观测
	// 两次回放的时序序列不逐帧相同。只含采样参数，无机密。
	sampled []SampledTiming
}

// SampledTiming 是一次重采样产出的时序参数（观测用途）。
type SampledTiming struct {
	Tremor float64
	WPM    uint32
}

// NewPlaceholderSynthesizer 构造占位合成器。seed<0 时用非确定性种子
// （生产路径）；测试可传固定 seed 复现采样序列本身的统计性质，但同一
// 解释器实例内每次 Perform 仍是新采样。
func NewPlaceholderSynthesizer(seed int64) BehaviorSynthesizer {
	var rng *rand.Rand
	if seed < 0 {
		rng = rand.New(rand.NewSource(rand.Int63())) // 全局源自播种，跨进程/跨回放不同
	} else {
		rng = rand.New(rand.NewSource(seed))
	}
	return &placeholderSynthesizer{rng: rng}
}

var _ BehaviorSynthesizer = (*placeholderSynthesizer)(nil)

// Perform 采样时序参数并把动作意图落到 BrowserNode 拟人原语（I-1）。
func (p *placeholderSynthesizer) Perform(ctx context.Context, client browsernode.BrowserNodeClient, target Target, act Action) error {
	behavior, err := p.Synthesize(ctx, target, act)
	if err != nil {
		return err
	}

	switch act.Type {
	case skillpkg.NodeClick, skillpkg.NodeSelect:
		_, err := client.HumanClick(ctx, &browsernode.HumanClickRequest{
			Session:  target.Session,
			Page:     target.Page,
			Element:  target.Element,
			Behavior: behavior,
			Intent:   cloneIntent(act.Semantic),
		})
		return err

	case skillpkg.NodeTypeText:
		req := &browsernode.HumanTypeRequest{
			Session:  target.Session,
			Page:     target.Page,
			Element:  target.Element,
			Behavior: behavior,
			Intent:   cloneIntent(act.Semantic),
		}
		if act.SecretRef != "" {
			// I-5：机密走契约 oneof 的 secret_ref 分支，明文不过传输边界。
			req.TextSource = &browsernode.HumanTypeRequest_SecretRef{SecretRef: act.SecretRef}
		} else {
			req.TextSource = &browsernode.HumanTypeRequest_Text{Text: act.Text}
		}
		_, err := client.HumanType(ctx, req)
		return err

	case skillpkg.NodeScroll:
		_, err := client.HumanScroll(ctx, &browsernode.HumanScrollRequest{
			Session:  target.Session,
			Page:     target.Page,
			Target:   target.Element,
			Behavior: behavior,
			Intent:   cloneIntent(act.Semantic),
		})
		return err
	}
	return fmt.Errorf("interpreter: 动作 %q 不是行为合成器可执行的交互原语", act.Type)
}

// Synthesize 只采样 BehaviorParams，不注入输入，供共享 actionexec 在完成
// precondition gate 后调用。
func (p *placeholderSynthesizer) Synthesize(_ context.Context, _ Target, act Action) (*browsernode.BehaviorParams, error) {
	return p.sample(act.Hint), nil
}

func cloneIntent(in *browsernode.ActionIntent) *browsernode.ActionIntent {
	if in == nil {
		return nil
	}
	return proto.Clone(in).(*browsernode.ActionIntent)
}

// sample 从 hint 档位映射的参数域独立采样一组 BehaviorParams。
// importance 只影响采样域（高重要性 → 更稳的抖动/更慢的输入），
// 不允许任何数值时序输入（skillpkg BehaviorHint 类型层面已禁止）。
func (p *placeholderSynthesizer) sample(hint *skillpkg.BehaviorHint) *browsernode.BehaviorParams {
	p.mu.Lock()
	defer p.mu.Unlock()

	tremorLo, tremorHi, wpmLo, wpmHi := 0.2, 0.8, 35, 75
	if hint != nil && hint.Importance == "high" {
		tremorLo, tremorHi, wpmLo, wpmHi = 0.1, 0.4, 25, 55
	}
	tremor := tremorLo + p.rng.Float64()*(tremorHi-tremorLo)
	wpm := uint32(wpmLo + p.rng.Intn(wpmHi-wpmLo+1))

	p.sampled = append(p.sampled, SampledTiming{Tremor: tremor, WPM: wpm})
	return &browsernode.BehaviorParams{Tremor: &tremor, Wpm: &wpm}
}

// SampledTimings 返回采样序列副本（守护测试观测口；断言两次回放不逐帧相同）。
func SampledTimings(s BehaviorSynthesizer) []SampledTiming {
	p, ok := s.(*placeholderSynthesizer)
	if !ok {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]SampledTiming, len(p.sampled))
	copy(out, p.sampled)
	return out
}
