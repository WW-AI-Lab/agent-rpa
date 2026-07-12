// caps.go 落实能力声明构造（tasks 1.1 能力覆写约定 + design D10）：
// 按接入形态给出保守基线，经 params 显式覆写（vision/tool_use/long_context）。
// structured_output 恒为 true——它由共享 codec 的严格解码保障而非模型特性，
// 声明 false 会被 Router 既有逻辑拒选。
package adapters

import (
	"fmt"
	"strconv"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// 能力覆写的 params key 约定（spec「能力声明真实性与覆写」）。
const (
	ParamVision      = "vision"
	ParamToolUse     = "tool_use"
	ParamLongContext = "long_context"
)

// CapsForType 返回接入形态的保守能力基线（design D10）：
//   - MCP 类（client / server-inbound 回调）：Agent 本体是完整编排环境，
//     视觉/工具/长上下文缺省可用；
//   - HTTP 类（openai-compatible）：vision 随模型而定缺省 false，
//     tool_use/long_context 保守 false；
//   - CLI 类（openclaw gateway）：最小交互面，除结构化输出外全 false。
func CapsForType(t cognition.AdapterType) cognition.AgentCaps {
	switch t {
	case cognition.AdapterMCPClient, cognition.AdapterMCPServerInbound:
		return cognition.AgentCaps{Vision: true, ToolUse: true, LongContext: true, StructuredOutput: true}
	default:
		return cognition.AgentCaps{StructuredOutput: true}
	}
}

// ApplyCapsOverrides 在基线上应用 params 显式覆写。未出现的 key 保持基线；
// 出现但非法的布尔字面量报错（配置错误应在 Configure 期暴露，不静默忽略）。
// StructuredOutput 不接受覆写：它是 codec 契约而非配置项。
func ApplyCapsOverrides(base cognition.AgentCaps, params map[string]string) (cognition.AgentCaps, error) {
	out := base
	for key, dst := range map[string]*bool{
		ParamVision:      &out.Vision,
		ParamToolUse:     &out.ToolUse,
		ParamLongContext: &out.LongContext,
	} {
		raw, ok := params[key]
		if !ok {
			continue
		}
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return base, fmt.Errorf("%w: params.%s: 非法布尔值 %q", ErrConfig, key, raw)
		}
		*dst = b
	}
	out.StructuredOutput = true
	return out, nil
}
