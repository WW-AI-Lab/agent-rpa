package locator

import (
	"math"
	"testing"
)

// rankAttemptsCases 与 rankHitsCases 构成有界性遍历矩阵（任务 2.2 完成标准）：
// attempts 覆盖无样本/单样本/满窗口，hits 覆盖全 miss/半命中/全命中。
func rankAttemptsCases() []int { return []int{0, 1, WindowSize} }

func rankHitsCases(attempts int) []int {
	return []int{0, attempts / 2, attempts}
}

// TestLearnedRankDeterminism 守护确定性：同一输入两次调用输出位级一致
// （spec「重排确定性可复现」的打分函数半边，无时间/随机/迭代序依赖）。
func TestLearnedRankDeterminism(t *testing.T) {
	for _, k := range AllKinds {
		prior := mustPrior(t, k)
		for _, attempts := range rankAttemptsCases() {
			for _, hits := range rankHitsCases(attempts) {
				s := Stats{Hits: hits, Attempts: attempts}
				a := LearnedRank(prior, s)
				b := LearnedRank(prior, s)
				if math.Float64bits(a) != math.Float64bits(b) {
					t.Errorf("LearnedRank(%v, %+v) 两次调用不一致: %v vs %v", prior, s, a, b)
				}
			}
		}
	}
}

// TestLearnedRankBoundsAtEdges 守护有界性边界用例：hits=0、hits=attempts、
// attempts=0 全部 ∈ [0,1]，且函数体无截断兜底可触发（有界性由代数证明保证）。
func TestLearnedRankBoundsAtEdges(t *testing.T) {
	for _, k := range AllKinds {
		prior := mustPrior(t, k)
		edges := []Stats{
			{Hits: 0, Attempts: WindowSize},          // 全 miss
			{Hits: WindowSize, Attempts: WindowSize}, // 全命中
			{Hits: 0, Attempts: 0},                   // 无样本
		}
		for _, s := range edges {
			got := LearnedRank(prior, s)
			if got < 0 || got > 1 {
				t.Errorf("LearnedRank(%v, %+v) = %v 越界 [0,1]", prior, s, got)
			}
		}
	}
}

// TestLearnedRankAttemptsZeroEqualsPrior 守护无样本语义：
// attempts=0 时 (K·r0)/K 必须精确等于 r0（无证据精确退回先验，
// 与 Rerank「无统计不重排」衔接处不得引入浮点漂移）。
func TestLearnedRankAttemptsZeroEqualsPrior(t *testing.T) {
	for _, k := range AllKinds {
		prior := mustPrior(t, k)
		if got := LearnedRank(prior, Stats{}); got != prior {
			t.Errorf("kind %s: LearnedRank(prior, {0 0}) = %v, want 精确等于先验 %v", k, got, prior)
		}
	}
}

// TestLearnedRankBoundedFullMatrix 遍历六 kind 先验 × attempts × hits 全组合，
// 断言输出全部 ∈ [0,1]（design D4 有界性在全部合法输入上成立）。
func TestLearnedRankBoundedFullMatrix(t *testing.T) {
	for _, k := range AllKinds {
		prior := mustPrior(t, k)
		for _, attempts := range rankAttemptsCases() {
			for _, hits := range rankHitsCases(attempts) {
				got := LearnedRank(prior, Stats{Hits: hits, Attempts: attempts})
				if got < 0 || got > 1 {
					t.Errorf("kind %s hits=%d attempts=%d: rank %v 越界 [0,1]", k, hits, attempts, got)
				}
			}
		}
	}
}

// TestLearnedRankMonotonicInHits 守护合理性：同 attempts 下 hits 越多 rank 越高
// （命中证据必须单调提升建议，否则自学习方向错误）。
func TestLearnedRankMonotonicInHits(t *testing.T) {
	for _, k := range AllKinds {
		prior := mustPrior(t, k)
		for _, attempts := range []int{1, WindowSize / 2, WindowSize} {
			prev := math.Inf(-1)
			for hits := 0; hits <= attempts; hits++ {
				got := LearnedRank(prior, Stats{Hits: hits, Attempts: attempts})
				if got <= prev {
					t.Errorf("kind %s attempts=%d: rank(hits=%d)=%v 未严格高于 rank(hits=%d)=%v",
						k, attempts, hits, got, hits-1, prev)
				}
				prev = got
			}
		}
	}
}
