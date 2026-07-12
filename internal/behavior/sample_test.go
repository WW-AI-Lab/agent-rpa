package behavior

import "testing"

// 任务 1.3 / 7.2：两次采样非逐帧相同（重采样非复刻，I-2）。
func TestSampleResampledEachCall(t *testing.T) {
	s := New(Identity{Profile: "p", Seed: "identity-A"})
	const n = 32
	for i := 0; i < n; i++ {
		s.sample(false)
	}
	got := s.SampledBehaviors()
	if len(got) != n {
		t.Fatalf("采样序列长度 = %d, want %d", len(got), n)
	}
	// 至少存在两次 (tremor, wpm) 不同——固定序列即回放机器人签名。
	allSame := true
	for _, sb := range got[1:] {
		if sb.Tremor != got[0].Tremor || sb.WPM != got[0].WPM {
			allSame = false
			break
		}
	}
	if allSame {
		t.Fatal("采样序列逐帧相同，违反 I-2（重采样非复刻）")
	}
}

// 任务 1.3：分布参数不变（身份稳定），而样本变化（每次新鲜）。
func TestSampleDistributionStableSamplesVary(t *testing.T) {
	id := Identity{Profile: "p", Seed: "identity-A"}
	s := New(id)
	before := s.Profile()
	for i := 0; i < 20; i++ {
		s.sample(false)
	}
	after := s.Profile()
	if before != after {
		t.Fatalf("采样过程中风格分布参数被改动：%+v → %+v", before, after)
	}
	// 采样落在人类量级区间内。
	for _, sb := range s.SampledBehaviors() {
		if float64(sb.WPM) < wpmHumanLo || float64(sb.WPM) > wpmHumanHi {
			t.Errorf("采样 wpm=%d 越出人类量级", sb.WPM)
		}
		if sb.Tremor <= 0 || sb.Tremor > tremorHumanMax {
			t.Errorf("采样 tremor=%v 越界", sb.Tremor)
		}
	}
}

// 任务 1.3：观测口返回副本，外部改动不影响内部状态。
func TestSampledBehaviorsReturnsCopy(t *testing.T) {
	s := New(Identity{Profile: "p", Seed: "x"})
	s.sample(false)
	snap := s.SampledBehaviors()
	if len(snap) != 1 {
		t.Fatalf("采样数 = %d, want 1", len(snap))
	}
	snap[0].WPM = 99999 // 篡改副本
	if s.SampledBehaviors()[0].WPM == 99999 {
		t.Fatal("观测口未返回副本：外部篡改影响了内部状态")
	}
}

// 任务 2.2 半边：高重要性档位收敛（更慢/更稳）——统计上 wpm 更低。
func TestSampleImportanceCalmsInput(t *testing.T) {
	s := New(Identity{Profile: "p", Seed: "identity-A"})
	const n = 400
	var sumNormal, sumHigh float64
	for i := 0; i < n; i++ {
		sumNormal += float64(s.sample(false).GetWpm())
	}
	s2 := New(Identity{Profile: "p", Seed: "identity-A"})
	for i := 0; i < n; i++ {
		sumHigh += float64(s2.sample(true).GetWpm())
	}
	if sumHigh/n >= sumNormal/n {
		t.Fatalf("高重要性档位未收敛输入速度：high 均值 %.1f ≥ normal 均值 %.1f", sumHigh/n, sumNormal/n)
	}
}
