package stealth

import "github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"

// TierName 把领域 Tier 映射到稳定的规范字符串（"T0".."T3"），用于记忆序列化
// （SITE_MEMORY.best_tier）与日志。与 ParseTier 互逆。未指定档返回空串。
func TierName(t core.Tier) string {
	switch t {
	case core.TierT0:
		return "T0"
	case core.TierT1:
		return "T1"
	case core.TierT2:
		return "T2"
	case core.TierT3:
		return "T3"
	default:
		return ""
	}
}

// ParseTier 把规范字符串逆解析为领域 Tier；不可识别（含空串）返回 TierUnspecified。
// 记忆读取时用它把持久化的 best_tier 字符串还原为档位。
func ParseTier(s string) core.Tier {
	switch s {
	case "T0":
		return core.TierT0
	case "T1":
		return core.TierT1
	case "T2":
		return core.TierT2
	case "T3":
		return core.TierT3
	default:
		return core.TierUnspecified
	}
}

// NextTier 返回严格单调升一档的下一档（不跳级）：T0→T1→T1→T2→T2→T3。已在阶梯顶
// （T3）或未指定则返回 (t, false)——调用方据 false 转升级人工（tier-selection
// 「达顶转升级人工」，升档 MUST NOT 跳级、MUST NOT 降档）。
func NextTier(t core.Tier) (core.Tier, bool) {
	switch t {
	case core.TierT0:
		return core.TierT1, true
	case core.TierT1:
		return core.TierT2, true
	case core.TierT2:
		return core.TierT3, true
	default:
		return t, false
	}
}
