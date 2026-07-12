// selfcheck.go 暴露行为一致性判据（change 任务 2.3，spec「行为一致性自检支撑
// （SC3/SC4）」）：供 M3 stealth-ladder-tiers 与会话 SelfCheck 在投用前核对行为面
// 无自动化签名。判据覆盖两类：
//   - 同身份行为风格稳定（同 (profile, seed) 派生字节级稳定；异身份有别）；
//   - 合成动作非瞬移、时序为人类量级（无零位移瞬点/无零时延固定节奏——控制面半边
//     以采样参数与 macro 停顿为观测：wpm/tremor 落人类区间、dwell 非零、采样序列
//     每次重采样而非固定节奏）。
//
// 轨迹几何（Bezier/overshoot/Fitts 的零位移瞬点判定）属驱动侧半边，在
// drivers/driver-cdp 的采样序列上断言；本文件是控制面半边。
package behavior

// styleDistinguishThreshold 是异身份风格"可区分"的归一化阈值：任一数值风格维度
// 归一化差异超过它，或手偏好/滚动风格不同，即判为可区分（spec「异身份风格可区分」）。
const styleDistinguishThreshold = 0.02

// ConsistencyReport 是行为一致性自检结果（可被 stealth-ladder-tiers/SelfCheck 消费）。
type ConsistencyReport struct {
	// StyleStable：本合成器身份派生的风格与重新派生一致（同身份稳定）。
	StyleStable bool
	// HumanScaled：已发生的采样参数与 macro 停顿全部落人类量级（无零时延/越界）。
	HumanScaled bool
	// Resampled：采样序列非固定节奏（有 ≥2 次采样时至少两次不同）；样本不足 2 时
	// 无法判定，置 true 并在 Notes 说明。
	Resampled bool
	Notes     []string
}

// OK 报告全部判据是否满足——任一不满足即行为面不可投用（spec）。
func (r ConsistencyReport) OK() bool {
	return r.StyleStable && r.HumanScaled && r.Resampled
}

// SelfCheck 在当前合成器状态上运行行为一致性自检。
func (s *Synthesizer) SelfCheck() ConsistencyReport {
	rep := ConsistencyReport{}

	// 同身份风格稳定：重新派生并逐字段比对（I-3 字节级稳定的运行时校验）。
	rederived := s.styleSource.Derive(s.id)
	rep.StyleStable = rederived == s.profile
	if !rep.StyleStable {
		rep.Notes = append(rep.Notes, "身份风格派生不稳定（I-3 违规）")
	}

	s.mu.Lock()
	sampled := make([]SampledBehavior, len(s.sampled))
	copy(sampled, s.sampled)
	dwells := make([]int64, len(s.dwells))
	for i, d := range s.dwells {
		dwells[i] = int64(d)
	}
	s.mu.Unlock()

	rep.HumanScaled = true
	for _, sb := range sampled {
		if float64(sb.WPM) < wpmHumanLo || float64(sb.WPM) > wpmHumanHi {
			rep.HumanScaled = false
			rep.Notes = append(rep.Notes, "采样 wpm 越出人类量级区间")
			break
		}
		if sb.Tremor <= 0 || sb.Tremor > tremorHumanMax {
			rep.HumanScaled = false
			rep.Notes = append(rep.Notes, "采样 tremor 非正或越界（疑似零抖动瞬移）")
			break
		}
	}
	for _, d := range dwells {
		if d <= 0 {
			rep.HumanScaled = false
			rep.Notes = append(rep.Notes, "macro 停顿为零时延（固定节奏签名）")
			break
		}
	}

	rep.Resampled = resampled(sampled)
	if len(sampled) < 2 {
		rep.Resampled = true
		rep.Notes = append(rep.Notes, "采样次数不足 2，无法判定重采样方差（默认通过）")
	} else if !rep.Resampled {
		rep.Notes = append(rep.Notes, "采样序列逐帧相同（回放机器人固定节奏签名，I-2 违规）")
	}

	return rep
}

// resampled 报告采样序列是否体现重采样方差（存在两次 tremor/wpm 不同）。
func resampled(samples []SampledBehavior) bool {
	if len(samples) < 2 {
		return false
	}
	first := samples[0]
	for _, sb := range samples[1:] {
		if sb.Tremor != first.Tremor || sb.WPM != first.WPM {
			return true
		}
	}
	return false
}

// StyleStable 报告同一身份两次派生是否字节级一致（跨调用/跨进程稳定，I-3）。
func StyleStable(src StyleSource, id Identity) bool {
	if src == nil {
		src = defaultStyleSource{}
	}
	return src.Derive(id) == src.Derive(id)
}

// StyleDistinguishable 报告两个身份的派生风格是否可区分（异身份有别，I-3）。
func StyleDistinguishable(src StyleSource, a, b Identity) bool {
	if src == nil {
		src = defaultStyleSource{}
	}
	pa, pb := src.Derive(a), src.Derive(b)
	if pa.Hand != pb.Hand || pa.ScrollStyle != pb.ScrollStyle {
		return true
	}
	dims := []struct{ x, y, span float64 }{
		{pa.TremorMu, pb.TremorMu, tremorMuHi - tremorMuLo},
		{pa.TremorSigma, pb.TremorSigma, tremorSigmaHi - tremorSigmaLo},
		{pa.WPMMean, pb.WPMMean, wpmMeanHi - wpmMeanLo},
		{pa.TypoRate, pb.TypoRate, typoRateHi - typoRateLo},
		{pa.Overshoot, pb.Overshoot, overshootHi - overshootLo},
	}
	for _, d := range dims {
		if absFloat(d.x-d.y)/d.span > styleDistinguishThreshold {
			return true
		}
	}
	return false
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
