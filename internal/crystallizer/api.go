// api.go 冻结 Crystallizer 的公共契约面（explore-record-crystallize 任务 1.1/6.4，
// 主 agent 定稿）：四步流水线的输入是 recorder 的录制轨迹（共享数据契约），
// 输出是通过 pkg/skillpkg validator 的 draft 技能包 JSON（design D5：不自造格式）。
// 认知辅助是可选注入的函数接缝（I-6）：nil 即无驱动，四步走确定性默认路径。
package crystallizer

import (
	"context"
	"fmt"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// AssistFunc 与 cognition.Router.Dispatch 同形（任务 4.6）：结晶辅助请求经
// Cognition Port 信封发出，计量审计由 Router 单点完成（I-4）。
// 本包不 import 任何 LLM SDK，也不感知适配器形态。
type AssistFunc func(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error)

// Options 是流水线装配选项。零值即"无认知驱动"的确定性默认路径（I-6）。
type Options struct {
	// Assist 为 nil 时全部四步用确定性默认策略；非 nil 时仅用于
	// 参数命名/技能命名/断言补全的可选优化，失败即回退默认。
	Assist AssistFunc
	// AssistBudgetTokens 是辅助调用的 token 预算上限（超预算由 Port 层裁决）。
	AssistBudgetTokens int64
}

// Result 是一次结晶的产物：Doc 已通过 skillpkg.Validate，Package 是解析后的
// 结构化形态（Normalize 已执行）。
type Result struct {
	SkillRef string
	Version  string
	Doc      []byte
	Package  *skillpkg.SkillPackage
	// AssistUsed 报告本次结晶是否成功采纳了认知辅助结果（审计线索）。
	AssistUsed bool
}

// InsufficientLocatorsError 表示部分交互步的定位器候选不足 2 种 kind 且无法
// 确定性补足（spec：标记待补采，不得静默产出脆弱节点）。
type InsufficientLocatorsError struct {
	// Steps 是按轨迹顺序排列的受影响 step_id。
	Steps []string
}

func (e *InsufficientLocatorsError) Error() string {
	return fmt.Sprintf("crystallizer: %d 个交互步定位器候选不足 2 种 kind，需在影子回放前补采: %s",
		len(e.Steps), strings.Join(e.Steps, ", "))
}

// ValidationError 表示结晶产物未通过 skill-package validator（spec：返回
// 结构化错误而非写入非法包）。正常流水线不应触发；触发即流水线自身缺陷。
type ValidationError struct {
	Report *skillpkg.Report
}

func (e *ValidationError) Error() string {
	return "crystallizer: 产物未通过 skill-package 校验: " + e.Report.Error()
}

// EmptyTraceError 表示去噪后无任何可结晶步骤（全部被标记为试错或轨迹为空）。
type EmptyTraceError struct{}

func (e *EmptyTraceError) Error() string {
	return "crystallizer: 录制轨迹去噪后为空，无可结晶步骤"
}
