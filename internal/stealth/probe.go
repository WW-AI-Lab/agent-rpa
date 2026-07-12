// probe.go 实现闸门探针的确定性分类（capability `tier-selection`，3.1）。
//
// 探针本体由既有 BrowserNode 原语组合（一次轻量请求 + 对响应的确定性分类，design D2）——
// 不新增探针 RPC、不动 proto、天然 0 Token（守 I-6/I-4）。本文件承载"信号→gate 层"
// 与"失败特征→软拦截/硬挑战"的确定性分类逻辑（可测的控制面判定），探针的 BrowserNode
// 组合实现由装配层提供并注入（Probe 接口）。
package stealth

// DefaultClassifier 是 gate 层的确定性分类器（design D2）。判定优先级由高到低：
// 硬挑战 → 协议层 → TLS/网络层 → JS 指纹层 → 无 gate。硬挑战不属于"可升档解决的
// gate 层"，但探针命中硬挑战时也如实反映为协议层信号（后续被拦/硬挑战分类再区分处置）。
type DefaultClassifier struct{}

var _ Classifier = DefaultClassifier{}

// Classify 把探针信号确定性映射到 gate 层。纯函数、零外部依赖、零 Token：同信号恒同判定。
//
//   - ProtocolBlock / HardChallenge → GateAutomationProtocol（③层，需 T2 裸 CDP）；
//   - NetworkBlock → GateTLSNetwork（②层）；
//   - ChallengePage 或 RequiresJS → GateJSFingerprint（①层，需真实浏览器执行 JS）；
//   - 皆否 → GateNone（无 gate，静态页/已知 XHR）。
func (DefaultClassifier) Classify(sig ProbeSignal) GateLayer {
	switch {
	case sig.ProtocolBlock || sig.HardChallenge:
		return GateAutomationProtocol
	case sig.NetworkBlock:
		return GateTLSNetwork
	case sig.ChallengePage || sig.RequiresJS:
		return GateJSFingerprint
	default:
		return GateNone
	}
}

// DefaultBlockClassifier 是运行中被拦/硬挑战的确定性分类器（design D5）。保守取向：
// "疑似硬挑战即升级人工"（不盲闯，符合 SC4/N3）；软拦截（挑战页/协议层/网络层）可升档。
type DefaultBlockClassifier struct{}

var _ BlockClassifier = DefaultBlockClassifier{}

// IsBlocked 报告失败是否为可经升档解决的软拦截。硬挑战不算"可升档的被拦"——它单独
// 走升级人工（避免"硬挑战被当软拦截去升档硬闯"）。
func (DefaultBlockClassifier) IsBlocked(sig ProbeSignal) bool {
	if sig.HardChallenge {
		return false
	}
	return sig.ChallengePage || sig.ProtocolBlock || sig.NetworkBlock
}

// IsHardChallenge 报告失败是否为硬挑战（图形/音频验证码、风控人机）——MUST NOT 盲目
// 对抗、MUST NOT 靠升档硬闯，直接走 onEscalation 升级人工。
func (DefaultBlockClassifier) IsHardChallenge(sig ProbeSignal) bool {
	return sig.HardChallenge
}
