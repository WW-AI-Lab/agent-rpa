// l2.go 实现 L2 单步重定位编排（tasks 4.1，切片 D；design D5/D9，
// spec「L2 单步重定位」「在场性路由复用」「自愈上下文脱敏（I-5）」）：
// 构造 Relocate 信封——multimodal_ctx 经注入打包器、failed_locators 经注入
// 正向映射、constraints.budget_tokens 显式携带每步上限（perStepBudget）、
// return_schema=LOCATOR_BUNDLE——经 Router.Dispatch 发出；返回束经注入
// 归一化（别名归一/非法剔除）后逐候选验证命中。
// 归一化为空/全部验证不通过/NeedsHuman/请求失败判 L2 失败。
// 成功经 BuildReplacement 构造回写计划（patch 级）。
// runL2 的签名为 1.1 冻结 seam（levelEngine 成员）。
//
// 本文件对 cognition 的依赖只有信封/返回类型与 Router 接口，
// Router.Dispatch 是唯一 Agent 调用点（design D9：本包零路由逻辑、
// 零适配器感知；脱敏/裁剪/护栏/审计全部复用 Router 单点编排）。
package selfheal

import (
	"context"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// runL2 执行 L2 单步重定位。
func (c *Coordinator) runL2(ctx context.Context, f *StepFailure) (*levelOutcome, error) {
	// Router 缺席等价"无任何驱动配置"：L3 同样无从发起认知请求，逐级
	// 空转只会烧时间，直升人工（I-6；推进引擎对 ErrNeedsHuman 短路）。
	if c.deps.Router == nil {
		return nil, fmt.Errorf("selfheal: L2 无认知路由（等价无驱动配置）: %w", ErrNeedsHuman)
	}
	// Mapper/Verifier 缺席只判本级失败升 L3。语义仍正确：Verifier 同时是
	// L3 接受 patch 后重试验证的前提，缺席时 L3 也无法产出可信修复。
	if c.deps.Mapper == nil {
		return nil, fmt.Errorf("selfheal: L2 locator 映射层: %w", ErrDependencyMissing)
	}
	if c.deps.Verifier == nil {
		return nil, fmt.Errorf("selfheal: L2 候选验证回调: %w", ErrDependencyMissing)
	}

	// 自愈期间页面可能继续漂移（design Risks）：优先按需采集对齐快照，
	// 采集失败回落失败时刻快照——不阻塞 L2，误差由候选实际验证兜底；
	// 采集错误不并入错误链，避免采集内容进入自愈留痕（I-5）。
	snap := f.Snapshot
	if c.deps.Snapshots != nil {
		if aligned, err := c.deps.Snapshots.AlignedSnapshot(ctx); err == nil && aligned != nil {
			snap = aligned
		}
	}

	// multimodal_ctx 经打包器构造并原样透传：脱敏责任在打包器 + Router
	// Sanitizer 双防线（I-5），本包不自建第三套规则。打包器缺席或打包
	// 失败置 nil 继续——Agent 拿到 failed_locators 仍可工作，上下文缺失
	// 只降低命中率；打包错误同样不并入错误链（不留快照内容）。
	var mc *cognition.MultimodalContext
	if c.deps.Packer != nil && snap != nil {
		if packed, err := c.deps.Packer.PackContext(ctx, f, snap); err == nil {
			mc = packed
		}
	}

	// failed_locators 经 locator-repository 唯一翻译层正向映射，本包不私写
	// 映射（spec「L2 单步重定位」）；映射失败判 L2 失败升 L3。
	failed, err := c.deps.Mapper.MapFailedLocators(f.Locators)
	if err != nil {
		return nil, fmt.Errorf("selfheal: L2 failed_locators 正向映射失败: %w", err)
	}

	// 预算必须非零显式携带（design D5）：Router 只在调用方为零时注入驱动
	// 预算，attached 模式无驱动配置——不显式携带则护栏对 attached 失效。
	env := &cognition.Envelope{
		RequestType:   cognition.RequestRelocate,
		RunID:         c.RunID(),
		SkillRef:      f.SkillRef,
		Step:          &cognition.StepRef{Intent: f.Intent},
		MultimodalCtx: mc,
		Constraints:   cognition.Constraints{BudgetTokens: c.perStepBudget()},
		ReturnSchema:  cognition.SchemaLocatorBundle,
		Relocate:      &cognition.RelocateInput{StepIntent: f.Intent, FailedLocators: failed},
	}

	res, err := c.deps.Router.Dispatch(ctx, env)
	if res != nil {
		// 成功失败都计量（I-4）：token 已在 Agent 侧发生，弃计只会让
		// 每 Run 护栏失真（design「L2 预算超限的判定」）。
		c.noteUsage(res.Usage)
	}
	if err != nil {
		return nil, fmt.Errorf("selfheal: L2 认知请求失败: %w", err)
	}
	if res.NeedsHuman {
		// Router 已产生升级事件（human fallback / 护栏拦截），本包只转发
		// 不重复制造（spec「升级人工与 Deprecated 处置」）。
		if res.Escalation != nil && c.deps.OnEscalation != nil {
			c.deps.OnEscalation(*res.Escalation)
		}
		return nil, fmt.Errorf("selfheal: L2 认知路由降级人工: %w", ErrNeedsHuman)
	}

	bundle, ok := res.Value.(*cognition.LocatorBundle)
	if !ok {
		return nil, fmt.Errorf("selfheal: L2 返回值类型 %T 非 *cognition.LocatorBundle: %w", res.Value, ErrNoCandidates)
	}

	// 未经归一化与验证的候选绝不接受（spec「返回束必须归一化并验证」）：
	// 归一化（别名归一/非法剔除）归 locator-repository 唯一翻译层。
	candidates, err := c.deps.Mapper.NormalizeBundle(bundle)
	if err != nil {
		return nil, fmt.Errorf("selfheal: L2 返回束归一化失败: %w: %w", err, ErrNoCandidates)
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("selfheal: L2 返回束归一化后为空: %w", ErrNoCandidates)
	}

	var hit *skillpkg.Locator
	for i := range candidates {
		verified, verr := c.deps.Verifier.VerifyLocator(ctx, f, candidates[i])
		if verr != nil || !verified {
			// 单候选验证错误视同 miss：换下一个候选而非中止本级，
			// 验证通道的偶发故障不应吞掉后续可用候选。
			continue
		}
		cand := candidates[i]
		hit = &cand
		break
	}
	if hit == nil {
		return nil, fmt.Errorf("selfheal: L2 全部归一化候选验证不通过: %w", ErrNoCandidates)
	}

	// 修复束：命中定位器排首供解释器优先重试，原束其余保留为后备表达
	// （回写侧的 rank 语义归 ReplacementPlan，此处只影响本次重试顺序）。
	locs := make([]skillpkg.Locator, 0, len(f.Locators)+1)
	locs = append(locs, *hit)
	for _, l := range f.Locators {
		if l.Kind == hit.Kind && l.Value == hit.Value {
			continue
		}
		locs = append(locs, l)
	}

	// Change 只含定位器表达的脱敏描述：快照/机密内容不入自愈留痕（I-5），
	// %vault:...% 占位若出现在定位器表达中允许原样保留。
	change := fmt.Sprintf("L2 重定位：新增 %s 定位器 %s", hit.Kind, hit.Value)

	// 回写计划构造失败不推翻修复：修复执行结果已验证成立，计划缺席只
	// 意味着"修复未沉淀"（design Risks：下次同样漂移会再次触发、幂等重建）。
	var plan WritePlan
	if c.deps.Plans == nil {
		change += "；回写计划缺席（无计划构造器，修复未沉淀）"
	} else if p, perr := c.deps.Plans.BuildReplacement(ctx, f, []skillpkg.Locator{*hit}); perr != nil {
		change += fmt.Sprintf("；回写计划构造失败（修复未沉淀）：%v", perr)
	} else {
		plan = p
	}

	return &levelOutcome{
		Locators:   locs,
		HitLocator: hit,
		Plan:       plan,
		Change:     change,
	}, nil
}
