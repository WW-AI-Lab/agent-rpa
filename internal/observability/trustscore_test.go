package observability

import (
	"context"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// fakeTrustWriter 断言写入只走 TrustWriter 接口（registry.SetTrustScore
// 写路径契约，design D7）。
type fakeTrustWriter struct {
	calls []struct {
		skillRef string
		score    float64
	}
}

func (f *fakeTrustWriter) SetTrustScore(_ context.Context, skillRef string, score float64) error {
	f.calls = append(f.calls, struct {
		skillRef string
		score    float64
	}{skillRef, score})
	return nil
}

type fakeCoverage struct{ coverage float64 }

func (f *fakeCoverage) AssertionCoverage(context.Context, string) (float64, error) {
	return f.coverage, nil
}

// TestUpdateTrustScoreViaRegistry 覆盖 spec「依 RUN 数据计算并写入
// trust_score」「不绕过 registry 写路径」：消费 runmodel 派生数据计算并
// 只经 SetTrustScore 接口写入（fake 断言无其它写路径）。
func TestUpdateTrustScoreViaRegistry(t *testing.T) {
	store := openTestRunModel(t)
	ctx := context.Background()
	const skill = "ecom-x.example/checkout@1.2.0"

	// 12 次连续成功回放、零自愈、全覆盖断言 → 分数应显著高于阈值。
	for i := 0; i < 12; i++ {
		seedReplayRun(t, store, runmodel.NewID("run"), skill, t0.Add(time.Duration(i)*time.Minute))
	}

	writer := &fakeTrustWriter{}
	u := NewTrustUpdater(store, writer, &fakeCoverage{coverage: 1.0}, Options{TrustReviewThreshold: 0.4})
	u.now = func() time.Time { return t0.Add(time.Hour) }

	score, alert, err := u.UpdateTrustScore(ctx, skill)
	if err != nil {
		t.Fatalf("UpdateTrustScore: %v", err)
	}
	if len(writer.calls) != 1 {
		t.Fatalf("SetTrustScore 调用次数 = %d, 期望 1", len(writer.calls))
	}
	if writer.calls[0].skillRef != skill || writer.calls[0].score != score {
		t.Fatalf("写入参数不一致: %+v vs score=%v", writer.calls[0], score)
	}
	if score <= 0.4 || score > 1 {
		t.Fatalf("12 连击零自愈的分数应高于复核阈值且在 [0,1]: %v", score)
	}
	if alert != nil {
		t.Fatalf("高分不应产生复核信号: %+v", alert)
	}

	// 自愈频发应把分数压下来（惩罚因子单调性）。
	healRunID := runmodel.NewID("run")
	seedReplayRun(t, store, healRunID, skill, t0.Add(30*time.Minute))
	for i := 0; i < 6; i++ {
		seedHealEvent(t, store, runmodel.NewID("heal"), healRunID, t0.Add(31*time.Minute))
	}
	degraded, _, err := u.UpdateTrustScore(ctx, skill)
	if err != nil {
		t.Fatalf("UpdateTrustScore(自愈后): %v", err)
	}
	if degraded >= score {
		t.Fatalf("自愈频发后分数应下降: %v -> %v", score, degraded)
	}
}

// TestLowTrustScoreReviewSignal 覆盖 spec「低信任分产生复核信号」。
func TestLowTrustScoreReviewSignal(t *testing.T) {
	store := openTestRunModel(t)
	ctx := context.Background()
	const skill = "new.example/skill@0.1.0"

	// 无任何回放历史：保守初值为 0，必然低于阈值。
	writer := &fakeTrustWriter{}
	u := NewTrustUpdater(store, writer, &fakeCoverage{coverage: 1.0}, Options{TrustReviewThreshold: 0.4})

	score, alert, err := u.UpdateTrustScore(ctx, skill)
	if err != nil {
		t.Fatalf("UpdateTrustScore: %v", err)
	}
	if score != 0 {
		t.Fatalf("无历史技能的保守初值应为 0: %v", score)
	}
	if alert == nil {
		t.Fatal("低分必须产生复核信号")
	}
	if alert.Kind != AlertTrustScoreLow || alert.SkillRef != skill ||
		alert.TrustScore != score || alert.Threshold != 0.4 {
		t.Fatalf("复核信号形状不对: %+v", alert)
	}
}

// TestComputeTrustScoreClamped 覆盖 spec「越界值不产生」：各种极端/非法
// 输入下结果恒在 [0,1]。
func TestComputeTrustScoreClamped(t *testing.T) {
	cases := []struct {
		name        string
		consecutive int
		freq        runmodel.HealFrequency
		coverage    float64
	}{
		{"负连击", -5, runmodel.HealFrequency{}, 1.0},
		{"覆盖率越上界", 100, runmodel.HealFrequency{}, 5.0},
		{"覆盖率越下界", 100, runmodel.HealFrequency{}, -3.0},
		{"极端连击", 1 << 20, runmodel.HealFrequency{}, 1.0},
		{"自愈超回放数", 10, runmodel.HealFrequency{HealEvents: 50, ReplayRuns: 2}, 0.5},
		{"有自愈无回放", 10, runmodel.HealFrequency{HealEvents: 7, ReplayRuns: 0}, 1.0},
		{"全零", 0, runmodel.HealFrequency{}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			score := ComputeTrustScore(tc.consecutive, tc.freq, tc.coverage)
			if score < 0 || score > 1 {
				t.Fatalf("score = %v 越界 [0,1]", score)
			}
		})
	}

	// 单调性抽查：连击越多分越高；覆盖率越低分越低。
	low := ComputeTrustScore(2, runmodel.HealFrequency{}, 1.0)
	high := ComputeTrustScore(20, runmodel.HealFrequency{}, 1.0)
	if high <= low {
		t.Fatalf("连击单调性破坏: %v <= %v", high, low)
	}
	fullCov := ComputeTrustScore(10, runmodel.HealFrequency{}, 1.0)
	noCov := ComputeTrustScore(10, runmodel.HealFrequency{}, 0.0)
	if noCov >= fullCov {
		t.Fatalf("低覆盖率应受惩罚: %v >= %v", noCov, fullCov)
	}
}

// TestMetricsCollectedViaInterface 覆盖 spec「采集 Run 级指标」「指标存储
// 可移植」：Run 计数/耗时/成功率/自愈率/token 经 MetricsCollector 接口采集
// 后可查询汇总。
func TestMetricsCollectedViaInterface(t *testing.T) {
	// 经接口而非具体类型消费（可移植性由接口面保证）。
	var collector MetricsCollector = openTestRunStore(t, nil)
	ctx := context.Background()
	const skill = "ecom-x.example/checkout@1.2.0"

	metrics := []RunMetric{
		{RunID: "r1", SkillRef: skill, Mode: runmodel.ModeReplay, Status: runmodel.StatusSucceeded,
			Duration: 2 * time.Second, TokenCost: 0, HealEvents: 0, At: t0},
		{RunID: "r2", SkillRef: skill, Mode: runmodel.ModeReplay, Status: runmodel.StatusSucceeded,
			Duration: 4 * time.Second, TokenCost: 120, HealEvents: 1, At: t0.Add(time.Minute)},
		{RunID: "r3", SkillRef: skill, Mode: runmodel.ModeReplay, Status: runmodel.StatusFailed,
			Duration: 6 * time.Second, TokenCost: 0, HealEvents: 0, At: t0.Add(2 * time.Minute)},
		{RunID: "r4", SkillRef: "other.example/x@1.0.0", Mode: runmodel.ModeExplore, Status: runmodel.StatusSucceeded,
			Duration: time.Second, TokenCost: 999, HealEvents: 0, At: t0.Add(3 * time.Minute)},
	}
	for _, m := range metrics {
		if err := collector.RecordRun(ctx, m); err != nil {
			t.Fatalf("RecordRun(%s): %v", m.RunID, err)
		}
	}

	sum, err := collector.Summary(ctx, MetricsFilter{SkillRef: skill})
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if sum.Runs != 3 || sum.Succeeded != 2 || sum.Failed != 1 {
		t.Fatalf("计数不对: %+v", sum)
	}
	if sum.SuccessRate < 0.66 || sum.SuccessRate > 0.67 {
		t.Fatalf("成功率不对: %v", sum.SuccessRate)
	}
	if sum.RunsWithHeal != 1 || sum.HealRate < 0.33 || sum.HealRate > 0.34 {
		t.Fatalf("自愈率不对: %+v", sum)
	}
	if sum.TotalTokens != 120 {
		t.Fatalf("token 计量不对: %v", sum.TotalTokens)
	}
	if sum.ReplayTokenAnomalies != 1 {
		t.Fatalf("回放 token 异常计数不对: %+v", sum)
	}
	if sum.TotalDuration != 12*time.Second || sum.AvgDuration != 4*time.Second {
		t.Fatalf("耗时汇总不对: %+v", sum)
	}

	// 幂等覆盖：同 run_id 重录不重复计数。
	if err := collector.RecordRun(ctx, metrics[0]); err != nil {
		t.Fatalf("RecordRun(重录): %v", err)
	}
	again, err := collector.Summary(ctx, MetricsFilter{SkillRef: skill})
	if err != nil {
		t.Fatalf("Summary(重录后): %v", err)
	}
	if again.Runs != 3 {
		t.Fatalf("重录后计数应不变: %+v", again)
	}
}
