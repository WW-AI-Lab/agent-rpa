// l1.go 实现 L1 本地重定位编排（tasks 3.1/3.3，切片 C；design D2/D3，
// spec「L1 本地重定位（0 Token 束外恢复）」）：束外恢复——经注入的融合
// 重定位原语取候选（含 DOM/AX 子树 diff 等价元素合并，l1_axdiff.go），
// 毫秒级时间预算（ctx deadline）与尝试上限内逐候选经注入验证回调确认；
// 置信低于阈值/冲突标注/预算耗尽判 L1 失败。全程零 LLM、零 Cognition
// Port 调用（I-4），不以任何 Agent 在场为前提（I-6）——本文件不 import
// internal/cognition 的任何符号，只依赖 sensing/skillpkg 类型。
// 成功按候选来源分流回写：束内命中 → BuildPromotion；束外新表达 →
// BuildReplacement（rank 取梯度先验）。
// runL1 的签名为 1.1 冻结 seam（levelEngine 成员）。
package selfheal

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

const (
	// DefaultL1TimeBudget 是 L1 总时间预算初值（design Open Questions ≤200ms）。
	DefaultL1TimeBudget = 200 * time.Millisecond
	// DefaultL1MaxAttempts 是候选验证尝试上限初值（≤3）。
	DefaultL1MaxAttempts = 3
	// DefaultL1MinConfidence 是 L1 判定阈值初值（保守：宁可升 L2 不误修复）。
	DefaultL1MinConfidence = 0.6
)

// withDefaults 把零值字段回落为包内保守常量。
func (cfg L1Config) withDefaults() L1Config {
	if cfg.TimeBudget <= 0 {
		cfg.TimeBudget = DefaultL1TimeBudget
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = DefaultL1MaxAttempts
	}
	if cfg.MinConfidence <= 0 {
		cfg.MinConfidence = DefaultL1MinConfidence
	}
	return cfg
}

// runL1 执行 L1 束外本地恢复（design D2）：解释器已完成束内依 rank 依序
// 尝试，L1 不重复——只做融合重定位 + AX 子树 diff 两路并联的束外重找，
// 候选必经实际定位与该步断言验证。判定阈值归本包（sensing 只打分不裁决）。
// 全程不触碰 c.deps.Router：L1 零 Cognition 是 I-4 的机器保证，无 Agent
// 驱动在场时照常可用（I-6）。
func (c *Coordinator) runL1(ctx context.Context, f *StepFailure) (*levelOutcome, error) {
	// 依赖缺席判 L1 失败升 L2、不 panic（I-6：降级语义按级生效）。
	if c.deps.Fuser == nil {
		return nil, fmt.Errorf("selfheal: L1 融合原语未注入: %w", ErrDependencyMissing)
	}
	if c.deps.Verifier == nil {
		return nil, fmt.Errorf("selfheal: L1 候选验证回调未注入: %w", ErrDependencyMissing)
	}

	// 毫秒级时间预算经 ctx deadline 传递到采集与每次候选验证
	//（spec：预算耗尽 MUST 判 L1 失败并升级 L2）。
	ctx, cancel := context.WithTimeout(ctx, c.l1cfg.TimeBudget)
	defer cancel()

	// 验证前重新采集对齐快照——自愈期间页面可能继续漂移（design Risks
	// 第 4 条）；采集失败回落失败时刻缓存快照：宁可用陈旧证据继续 0 Token
	// 恢复，也不因采集故障直接放弃 L1。
	snap := f.Snapshot
	if c.deps.Snapshots != nil {
		if fresh, err := c.deps.Snapshots.AlignedSnapshot(ctx); err == nil && fresh != nil {
			snap = fresh
		}
	}
	if snap == nil {
		return nil, fmt.Errorf("selfheal: L1 无可用快照（无采集来源且失败步无缓存快照）: %w", ErrNoCandidates)
	}

	target := targetFeaturesFromLocators(f.Locators)
	res, err := c.deps.Fuser.Fuse(target, snap)
	if err != nil {
		return nil, fmt.Errorf("selfheal: L1 融合重定位失败: %w", err)
	}

	// 冲突标注先于一切候选判定（即使最高置信达标）：模态各执一词说明
	// 页面语义含糊，不以冲突候选强行重试（spec「置信不足升级 L2」）。
	if len(res.Conflicts) > 0 {
		return nil, fmt.Errorf("selfheal: L1 融合结果含 %d 处模态冲突: %w", len(res.Conflicts), ErrModalityConflict)
	}

	// AX 子树 diff 等价候选先并入、后判空/判置信：改名场景下融合原语
	// 可能空集或低置信，diff 是该场景的唯一候选来源（design D2 两路并联）。
	// old 快照缺失时跳过 diff 路径（不报错）——diff 是并联补充而非必需项；
	// 采集回落导致新旧同为一份快照时同样跳过（自比对无结构变化可言，
	// 只会把同 role 邻居误判为改名候选）。
	cands := res.Candidates
	if f.Snapshot != nil && snap != f.Snapshot {
		cands = mergeCandidates(cands, axDiffCandidates(target, f.Snapshot, snap))
	}

	if len(cands) == 0 {
		return nil, fmt.Errorf("selfheal: L1 无重定位候选: %w", ErrNoCandidates)
	}
	if cands[0].Confidence < c.l1cfg.MinConfidence {
		return nil, fmt.Errorf("selfheal: L1 最高候选置信 %.2f 低于阈值 %.2f: %w",
			cands[0].Confidence, c.l1cfg.MinConfidence, ErrLowConfidence)
	}

	attempts := 0
	for _, cand := range cands {
		if cand.Confidence < c.l1cfg.MinConfidence {
			break // 候选已按置信降序全序排列，其后只会更低
		}
		// 无 role 生成不出 ax 惯例表达（role= 前缀必备），跳过且不消耗
		// 尝试次数——尝试上限只约束真实验证成本。
		if cand.Role == "" {
			continue
		}
		if attempts >= c.l1cfg.MaxAttempts {
			return nil, fmt.Errorf("selfheal: L1 候选尝试上限 %d 已耗尽: %w", c.l1cfg.MaxAttempts, ErrL1Exhausted)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("selfheal: L1 时间预算耗尽: %w", ErrL1Exhausted)
		}
		attempts++
		loc := skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axLocatorValue(cand.Role, cand.Name)}
		hit, verr := c.deps.Verifier.VerifyLocator(ctx, f, loc)
		if verr != nil {
			if ctx.Err() != nil {
				return nil, fmt.Errorf("selfheal: L1 时间预算耗尽（候选验证中断）: %w", ErrL1Exhausted)
			}
			continue // 单候选验证故障按 miss 处理，不放弃剩余候选
		}
		if hit {
			return c.l1Outcome(ctx, f, loc), nil
		}
	}
	return nil, fmt.Errorf("selfheal: L1 无可验证候选或全部候选验证不通过: %w", ErrNoCandidates)
}

// l1Outcome 构造 L1 成功产物并按候选来源分流回写计划（tasks 3.3，
// design D3）：命中表达已在原束 → BuildPromotion（束内提升 rank）；
// 束外新表达 → BuildReplacement 新增（rank 置 0，由 locator 侧按韧性
// 梯度先验赋值，本包不私定梯度）。Plans 缺席或构造失败不影响修复成功
// 本身（回写降级，design Risks：修复执行结果不依赖回写）：Plan 留 nil、
// Change 注明原因，writeBack 侧转为 WritebackError 告警。
func (c *Coordinator) l1Outcome(ctx context.Context, f *StepFailure, hit skillpkg.Locator) *levelOutcome {
	inBundle := false
	for _, l := range f.Locators {
		if l.Kind == hit.Kind && l.Value == hit.Value {
			// 束内命中沿用原束成员（保留 rank/scope），提升对象与束内
			// 身份一致（(kind,value) 是定位器同一性判据）。
			hit = l
			inBundle = true
			break
		}
	}

	var plan WritePlan
	var planErr error
	switch {
	case c.deps.Plans == nil:
		planErr = fmt.Errorf("计划构造器%w", ErrDependencyMissing)
	case inBundle:
		plan, planErr = c.deps.Plans.BuildPromotion(ctx, f, hit)
	default:
		hit.Rank = 0
		plan, planErr = c.deps.Plans.BuildReplacement(ctx, f, []skillpkg.Locator{hit})
	}

	// 命中定位器排首供解释器重试，原束其余成员保留为后备（不丢历史韧性）。
	locs := make([]skillpkg.Locator, 0, len(f.Locators)+1)
	locs = append(locs, hit)
	for _, l := range f.Locators {
		if l.Kind == hit.Kind && l.Value == hit.Value {
			continue
		}
		locs = append(locs, l)
	}

	// Change 只含定位表达与动作描述，不携带快照文本（I-5 留痕脱敏）。
	change := "L1 束外恢复：新增 ax 定位器 " + hit.Value
	if inBundle {
		change = "L1 束内恢复：提升 ax 定位器 " + hit.Value
	}
	if planErr != nil {
		plan = nil
		change += fmt.Sprintf("（回写计划构造失败：%v）", planErr)
	}

	return &levelOutcome{
		Locators:   locs,
		HitLocator: &hit,
		Plan:       plan,
		Change:     change,
	}
}

// targetFeaturesFromLocators 从失败步既有定位器束提取融合目标特征（纯
// 函数）：ax → Role/Name、text → NearbyText、attr(k=v) → DOMAttributes。
// 解析不出的特征留零值——模态缺省语义由融合原语处理（缺省模态不参与
// 打分也不判冲突，见 sensing.Fuse 契约），本包不猜测。同类特征取束内
// 首个可解析者：束序即 rank 序，先验韧性高者优先（确定性）。
func targetFeaturesFromLocators(locs []skillpkg.Locator) *sensing.TargetFeatures {
	t := &sensing.TargetFeatures{}
	for _, l := range locs {
		switch l.Kind {
		case skillpkg.LocatorAX:
			if t.Role == "" && t.Name == "" {
				if role, name, ok := parseAXLocatorValue(l.Value); ok {
					t.Role, t.Name = role, name
				}
			}
		case skillpkg.LocatorText:
			if t.NearbyText == "" {
				t.NearbyText = l.Value
			}
		case skillpkg.LocatorAttr:
			if k, v, ok := strings.Cut(l.Value, "="); ok && k != "" {
				if t.DOMAttributes == nil {
					t.DOMAttributes = map[string]string{}
				}
				if _, dup := t.DOMAttributes[k]; !dup {
					t.DOMAttributes[k] = v
				}
			}
		}
	}
	return t
}

// parseAXLocatorValue 解析 ax 定位器 value 的既有惯例（crystallizer 生成
// 形如 "role=button name=登录"）：role 必为首段；name 段可缺省；首个
// " name=" 之后整段是 name——name 可含空格，不再切分。非惯例格式返回
// !ok，调用方留零值。
func parseAXLocatorValue(v string) (role, name string, ok bool) {
	rest, found := strings.CutPrefix(v, "role=")
	if !found {
		return "", "", false
	}
	if i := strings.Index(rest, " name="); i >= 0 {
		role, name = rest[:i], rest[i+len(" name="):]
	} else {
		role = rest
	}
	if role == "" {
		return "", "", false
	}
	return role, name, true
}

// axLocatorValue 按既有惯例生成 ax 定位表达——与 crystallizer/locator 的
// value 形状一致，回写产物才能被解释器与三方映射按同一语法消费。
func axLocatorValue(role, name string) string {
	if name == "" {
		return "role=" + role
	}
	return "role=" + role + " name=" + name
}
