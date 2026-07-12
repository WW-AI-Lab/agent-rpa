// rerank.go 实现命中率自学习确定性重排建议（任务 2.3，
// spec「命中率自学习确定性重排」，design D4/D6/D7）。
package locator

import (
	"sort"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// Rerank 对某节点的定位器束按统计快照产出 rank 重排建议。
//
// 语义（spec MUST）：
//   - 有统计样本（stats 中存在条目且 Attempts > 0）的定位器，rank 重算为
//     LearnedRank(该 kind 梯度先验, 统计)——r0 取梯度先验而非包内现有 rank，
//     使重算结果只由 (kind, 统计快照) 决定，可离线重放审计（design D4）；
//   - 无统计样本（无条目或 Attempts == 0）保持技能包内现有 rank：
//     无证据不重排，避免把"没跑过"误判为"不可靠"；
//   - 输出全序：rank 降序，并列按 kind 梯度序升序 → value 字典序升序决胜。
//
// 需要重算但 kind 无先验定义时返回 *UnknownKindError——先验是重算的必要
// 输入，静默跳过会让建议悄悄失真；无统计的未知 kind 保持原样即可，
// 不重算就不需要先验，剔除反而会丢失束内既有候选。
//
// 纯函数、只产建议（design D6/D7）：输出是新切片（Locator 全部字段为
// 值类型，元素复制即深拷贝），绝不修改输入束与 stats 快照，不触任何
// 存储/registry——生效仅经 self-heal-tiered 回写 patch 版本，本函数签名
// 无回写能力即是「重排建议不直接生效」的结构保证。
func Rerank(locs []skillpkg.Locator, stats map[LocatorKey]Stats) ([]skillpkg.Locator, error) {
	out := make([]skillpkg.Locator, len(locs))
	copy(out, locs)

	for i := range out {
		s, ok := stats[LocatorKey{Kind: out[i].Kind, Value: out[i].Value}]
		if !ok || s.Attempts == 0 {
			continue
		}
		prior, ok := PriorRank(out[i].Kind)
		if !ok {
			return nil, &UnknownKindError{Kind: out[i].Kind}
		}
		out[i].Rank = LearnedRank(prior, s)
	}

	// 决胜链在 (rank, kind, value) 上是全序，而 skill-package 校验保证束内
	// 同 kind 同 value 不重复，故不存在决胜不了的并列——无需稳定排序即可
	// 保证输出与输入顺序无关（spec「重排确定性可复现」）。
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Rank != b.Rank {
			return a.Rank > b.Rank
		}
		oa, ob := rerankKindOrder(a.Kind), rerankKindOrder(b.Kind)
		if oa != ob {
			return oa < ob
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Value < b.Value
	})
	return out, nil
}

// rerankKindOrder 把 kind 映射到并列决胜位置。无先验定义的 kind（只可能是
// 无统计被原样保留的候选）统一排在全部规范 kind 之后、再按 kind 字典序
// 决胜——即使输入携带非规范 kind，输出仍是确定全序（spec 确定性要求）。
func rerankKindOrder(kind skillpkg.LocatorKind) int {
	if o, ok := KindOrder(kind); ok {
		return o
	}
	return len(AllKinds)
}
