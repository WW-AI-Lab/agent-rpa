// router_caps.go 实现能力协商裁剪（design 决策 4）：裁剪发生在
// 「选定适配器之后、Invoke 之前」，由路由器统一执行，禁止适配器静默丢弃。
package cognition

// trimEnvelopeForCaps 按适配器能力声明裁剪信封。裁剪只发生在副本上，
// 不改写传入的 Envelope 及其 MultimodalContext（调用方可能仍持有引用）。
// 当前唯一的形状裁剪规则：vision=false 时移除截图 artifact 引用，文本通道
// （AXTree / DOMExcerpt / OCR / Candidates）保留以继续承载上下文。
// structured_output 的拒选在路由器主流程处理；tool_use / long_context
// 在契约层不影响信封形状，由适配器自身消费。
func trimEnvelopeForCaps(env *Envelope, caps AgentCaps) *Envelope {
	if caps.Vision || env.MultimodalCtx == nil || env.MultimodalCtx.ScreenshotArtifact == "" {
		return env
	}
	out := *env
	mc := *env.MultimodalCtx
	mc.ScreenshotArtifact = ""
	out.MultimodalCtx = &mc
	return &out
}
