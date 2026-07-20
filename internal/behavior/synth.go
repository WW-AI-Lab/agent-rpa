// synth.go 实现 interpreter.BehaviorSynthesizer 本体：把动作意图分派到 BrowserNode
// 契约的拟人原语（change 任务 2.1，design D1/D2，spec「只经拟人原语契约执行（I-1）」
// 「BehaviorSynthesizer 本体实现与注入」）。
//
// I-1：只经 HumanClick/HumanType/HumanScroll 表达，不出现任何裸交互或驱动库引用；
// 发往契约的 BehaviorParams 只承载采样约束。
// I-2：每次 Perform 先重采样一组新参数（sample.go），再落地——不复刻任何逐帧数据。
// I-5：type 分支按 Text/SecretRef 二选一设置契约 oneof，机密走 secret_ref、明文不
// 过控制面边界。
package behavior

import (
	"context"
	"fmt"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"google.golang.org/protobuf/proto"
)

// Perform 把一次交互动作意图合成为经契约的拟人执行。执行序：
//  1. 判定重要性档位 → 动作前 macro dwell（控制面停顿，design D3）；
//  2. 从身份风格分布重采样一组 BehaviorParams（I-2）；
//  3. 按 act.Type 分派到 HumanClick/HumanType/HumanScroll（I-1）。
//
// 随机只出现在停顿/采样层，绝不影响断言与控制流（那些在解释器主体，不经本包）。
func (s *Synthesizer) Perform(ctx context.Context, client browsernode.BrowserNodeClient, target interpreter.Target, act interpreter.Action) error {
	behavior, err := s.Synthesize(ctx, target, act)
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
			Intent:   cloneActionIntent(act.Semantic),
		})
		return err

	case skillpkg.NodeTypeText:
		req := &browsernode.HumanTypeRequest{
			Session:  target.Session,
			Page:     target.Page,
			Element:  target.Element,
			Behavior: behavior,
			Intent:   cloneActionIntent(act.Semantic),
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
			Intent:   cloneActionIntent(act.Semantic),
		})
		return err
	}
	return fmt.Errorf("behavior: 动作 %q 不是行为合成器可执行的交互原语", act.Type)
}

// Synthesize 只负责停顿与 BehaviorParams 重采样，不触发任何输入。共享
// SemanticActionExecutor 在安全门通过后消费该 hook 并唯一负责 RPC 注入。
func (s *Synthesizer) Synthesize(ctx context.Context, target interpreter.Target, act interpreter.Action) (*browsernode.BehaviorParams, error) {
	high := isHighImportance(act.Hint)
	if err := s.dwellForAction(ctx, high, act, target); err != nil {
		return nil, err
	}
	return s.sampleForAction(high, act, target), nil
}

func cloneActionIntent(in *browsernode.ActionIntent) *browsernode.ActionIntent {
	if in == nil {
		return nil
	}
	return proto.Clone(in).(*browsernode.ActionIntent)
}

// isHighImportance 判定语义档位是否为高重要性（submit/pay/confirm 类）。只读
// behavior_hint 的语义档位，不读任何数值时序（skillpkg 类型层面已禁止数值时序）。
func isHighImportance(hint *skillpkg.BehaviorHint) bool {
	return hint != nil && hint.Importance == importanceHigh
}
