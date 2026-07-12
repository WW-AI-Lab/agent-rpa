package fingerprint

import "testing"

// Test_Noise_StablePerIdentity 守护 2.3 / spec「同身份噪声字节级稳定」：
// 同 seed 派生的 canvas/audio 噪声恒定（声誉可累积）。
func Test_Noise_StablePerIdentity(t *testing.T) {
	root := subSeed(namespaceFingerprint, "identity-A")
	c1, c2 := deriveCanvasNoise(root), deriveCanvasNoise(root)
	if c1 != c2 {
		t.Errorf("canvas 噪声非确定：%+v != %+v", c1, c2)
	}
	a1, a2 := deriveAudioNoise(root), deriveAudioNoise(root)
	if a1 != a2 {
		t.Errorf("audio 噪声非确定：%+v != %+v", a1, a2)
	}
}

// Test_Noise_DiffersPerSeed 守护 2.3 / spec「不同 seed 噪声不同」：分离声誉。
func Test_Noise_DiffersPerSeed(t *testing.T) {
	rootA := subSeed(namespaceFingerprint, "identity-A")
	rootB := subSeed(namespaceFingerprint, "identity-B")
	if deriveCanvasNoise(rootA) == deriveCanvasNoise(rootB) {
		t.Error("不同 seed 的 canvas 噪声相同，未分离")
	}
	if deriveAudioNoise(rootA) == deriveAudioNoise(rootB) {
		t.Error("不同 seed 的 audio 噪声相同，未分离")
	}
}

// Test_Noise_WithinHumanRange 守护 2.3 / design「幅度落人类可信范围」：
// canvas 偏移落 [−canvasMaxOffset, canvasMaxOffset]，audio 增益落 [−audioMaxGain, audioMaxGain]。
func Test_Noise_WithinHumanRange(t *testing.T) {
	for i := 0; i < 200; i++ {
		root := subSeed(namespaceFingerprint, "identity-"+string(rune('A'+i%26))+string(rune('0'+i/26)))
		c := deriveCanvasNoise(root)
		for _, off := range []int{c.OffsetR, c.OffsetG, c.OffsetB} {
			if off < -canvasMaxOffset || off > canvasMaxOffset {
				t.Fatalf("canvas 偏移 %d 越出人类可信范围 ±%d", off, canvasMaxOffset)
			}
		}
		a := deriveAudioNoise(root)
		if a.GainDelta < -audioMaxGain-1e-12 || a.GainDelta > audioMaxGain+1e-12 {
			t.Fatalf("audio 增益 %v 越出人类可信范围 ±%v", a.GainDelta, audioMaxGain)
		}
	}
}
