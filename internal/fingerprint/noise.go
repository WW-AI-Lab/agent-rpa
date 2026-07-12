package fingerprint

// canvas/audio 噪声是"逐身份差异面"（非自洽项，design「canvas/audio 噪声的确定性」）：
// 噪声参数自 sub-seed 确定性派生，同身份恒定（字节级稳定、声誉可累积），不同 seed 不同
// （分离声誉）。幅度落"人类可信范围"的包内常量——既非零（零=可被识别为合成）也非过大
// （过大=可被识别为异常），使噪声看起来像真实设备的固有微差。
//
// 自洽判据 MUST NOT 校验噪声本身（噪声是逐身份差异而非跨面自洽项，design 风险项）。
const (
	// canvasMaxOffset 是各通道像素偏移的上界（含）：±1~±2 是真实设备/驱动间的
	// 常见微差量级，落人类可信范围。
	canvasMaxOffset = 2
	// audioGainSteps 把增益扰动离散到人类可信小幅区间 [−maxGain, +maxGain]。
	audioGainSteps  = 200
	audioMaxGain    = 0.0005
)

// deriveCanvasNoise 从 sub-seed 派生 canvas 噪声参数（确定性）。Seed 供驱动做逐像素
// 确定性扰动；各通道偏移落 [−canvasMaxOffset, canvasMaxOffset]。
func deriveCanvasNoise(root [32]byte) CanvasNoise {
	s := newStream(root, "canvas")
	span := canvasMaxOffset*2 + 1
	return CanvasNoise{
		Seed:    s.uint64(),
		OffsetR: s.intn(span) - canvasMaxOffset,
		OffsetG: s.intn(span) - canvasMaxOffset,
		OffsetB: s.intn(span) - canvasMaxOffset,
	}
}

// deriveAudioNoise 从 sub-seed 派生 audio 噪声参数（确定性）。GainDelta 落人类可信
// 小幅区间，供驱动做 AudioContext 增益确定性扰动。
func deriveAudioNoise(root [32]byte) AudioNoise {
	s := newStream(root, "audio")
	step := s.intn(audioGainSteps*2 + 1)
	delta := (float64(step-audioGainSteps) / float64(audioGainSteps)) * audioMaxGain
	return AudioNoise{
		Seed:      s.uint64(),
		GainDelta: delta,
	}
}
