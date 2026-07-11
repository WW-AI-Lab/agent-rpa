// rank.go 实现 rank 自学习计算纯函数（任务 2.2，design D4）：
// 滑动窗口命中率与先验伪计数的混合估计，是 Rerank（rerank.go）的唯一打分来源。
package locator

// LearnedRank 按 design D4 计算重排后的 rank：
//
//	rank' = (K·prior + hits) / (K + attempts)，K = PriorPseudoCount
//
// 纯函数：输入仅先验常量与窗口整数计数，无时间/随机/迭代序依赖，
// 同一输入必产出位级一致的输出（spec 确定性/可复现要求）。
//
// 有界性证明（因此不加任何截断兜底）：前置条件为 0 ≤ hits ≤ attempts
// 且 prior ∈ [0,1]，于是分子 K·prior + hits ≤ K + attempts = 分母，
// 且分子 ≥ 0、分母 ≥ K > 0，故结果恒 ∈ [0,1]。前置条件由上游保证——
// hits/attempts 来自同一 Window 样本序列的计数（Snapshot 结构上保证
// hits ≤ attempts），prior 取自先验常量表（rankPriors 全部 ∈ [0,1]）。
// 若在此截断，反而会掩盖上游破坏不变量的缺陷，故刻意不做。
//
// attempts = 0（窗口无样本）时结果为 (K·prior)/K = prior：无证据时
// 精确退回先验，与「无统计不重排」语义自然衔接；K 抑制小样本抖动，
// 首个 miss 不会把高韧性定位器打到谷底。
func LearnedRank(prior float64, s Stats) float64 {
	return (PriorPseudoCount*prior + float64(s.Hits)) / (PriorPseudoCount + float64(s.Attempts))
}
