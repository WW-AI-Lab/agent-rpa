// usage.go 是共享 codec 的 usage 归一化侧（tasks 1.3，I-4）：
// 各家后端实报的 token 计数 → cognition.TokenUsage。
// 契约（spec「TokenUsage 归一化上报（I-4）」）：缺失上报零值、禁止任何
// 本地估算（字符数换算等）——审计宁可少计不可虚计；负值按缺失处理。
package adapters

import "github.com/WW-AI-Lab/Agent-RPA/internal/cognition"

// NormalizeUsage 把后端实报的输入/输出 token 数归一化为 TokenUsage。
// 后端未提供（调用方传 0）或实报负值时落零值。
func NormalizeUsage(inputTokens, outputTokens int64) cognition.TokenUsage {
	if inputTokens < 0 {
		inputTokens = 0
	}
	if outputTokens < 0 {
		outputTokens = 0
	}
	return cognition.TokenUsage{InputTokens: inputTokens, OutputTokens: outputTokens}
}
