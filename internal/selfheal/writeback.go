// writeback.go 实现回写升版编排与状态处置（tasks 2.2/2.3/2.4，切片 B；
// design D3/D6/D7，spec「回写升版与审计」「回写版本状态处置」）：
// 计划/patch 应用产物 → 版本号计算（patch 级递增；L3 按 RequiredBump）→
// provenance.heal_history 追加 HealRecord{level ∈ L1|L2|L3}（change 脱敏，
// version 形如 "<base> -> <next>"）→ registry.RegisterVersion 唯一写入口 →
// 状态处置（patch 版以修复 Run 构造 ShadowReplayEvidence 走
// draft→trialing→published；L3 版经注入的 ShadowGate 门禁，失败升级人工）→
// 按步级结果语义异步知会统计（失败降级忽略）。
// writeBack 的签名为 1.1 冻结 seam（levelEngine 成员）。
package selfheal

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// writeBack 把修复成果回写升版并处置版本状态，返回新版本号。
// 回写失败返回 *WritebackError（修复执行结果不受影响）；L3 门禁失败返回
// *GateFailedError（版本已回退 draft，调用方置 WritebackErr 并升级人工）。
func (c *Coordinator) writeBack(ctx context.Context, f *StepFailure, lvl Level, out *levelOutcome) (string, error) {
	werr := func(err error) *WritebackError {
		return &WritebackError{SkillRef: f.SkillRef, Version: f.Version, Err: err}
	}
	// 级别取值由推进引擎保证；此处防御编程错误（level 是 heal_history
	// 枚举的唯一生产者，spec「回写升版与审计」level 枚举化 scenario）。
	if !lvl.Valid() {
		return "", werr(fmt.Errorf("非法自愈级别 %q", lvl))
	}

	base, err := c.loadBase(ctx, f.SkillRef, f.Version)
	if err != nil {
		return "", werr(err)
	}

	next, err := c.buildNextDocument(base, out)
	if err != nil {
		return "", werr(err)
	}

	// 自愈回写至少 patch 递增：RequiredBump 可能判 none（如仅 rank 微调
	// 被 diff 判空的极端），但回写必须产生新版本供下次回放命中（SC7）。
	diff := skillpkg.ComputeDiff(base, next)
	required := skillpkg.RequiredBump(base, next, diff)
	newVersion, err := bumpVersion(base.Manifest.Version, atLeastPatch(required))
	if err != nil {
		return "", werr(err)
	}

	next.Manifest.Version = newVersion
	next.Provenance.HealHistory = append(next.Provenance.HealHistory, skillpkg.HealRecord{
		At:    c.now().UTC().Format(time.RFC3339),
		Step:  f.NodeID,
		Level: string(lvl),
		// Change 只承载脱敏描述：%vault:...% 占位原样留痕、本包不解引用（I-5）。
		Change: c.changeDescription(out, lvl, f),
		// 后缀格式是 semver.CheckVersionIncrement 的机器强制面
		// （hasHealEntryFor 要求以 "-> <newVersion>" 结尾）。
		Version: base.Manifest.Version + " -> " + newVersion,
	})

	doc, err := json.Marshal(next)
	if err != nil {
		return "", werr(fmt.Errorf("序列化回写文档: %w", err))
	}
	if c.deps.Registry == nil {
		return "", werr(fmt.Errorf("registry %w", ErrDependencyMissing))
	}
	if _, err := c.deps.Registry.RegisterVersion(ctx, doc); err != nil {
		return "", werr(fmt.Errorf("RegisterVersion 拒收: %w", err))
	}

	// 统计知会（tasks 2.4）：版本已入库即上报——状态处置失败不撤销
	// 修复事实，步级 hit/miss 与状态无关（spec 统计 scenario）。
	c.notifyStats(f, out)

	if err := c.disposeStatus(ctx, f, lvl, newVersion); err != nil {
		return newVersion, err
	}
	return newVersion, nil
}

// buildNextDocument 产出回写用的新文档：L3 用 patch 应用产物，L1/L2 用
// 计划应用产物；两者皆缺是切片间 seam 被破坏的编程错误。
func (c *Coordinator) buildNextDocument(base *skillpkg.SkillPackage, out *levelOutcome) (*skillpkg.SkillPackage, error) {
	switch {
	case out != nil && out.Patched != nil:
		// 深拷贝防回写编排污染级产物：本函数要改 version/heal_history，
		// 而 out 归推进引擎所有（回写失败后 out 仍用于本 Run 修复执行）。
		return deepCopySkill(out.Patched)
	case out != nil && out.Plan != nil:
		return out.Plan.Apply(base)
	default:
		return nil, fmt.Errorf("levelOutcome 无回写载荷（Plan 与 Patched 皆缺）: %w", ErrDependencyMissing)
	}
}

// changeDescription 取 HealRecord.change 描述。schema 强制 minLength 1，
// 空描述会让 RegisterVersion 整体拒收，故按 out.Change → Plan.Description
// → 兜底短语的次序回落（描述缺失不应否决一次成功的修复沉淀）。
func (c *Coordinator) changeDescription(out *levelOutcome, lvl Level, f *StepFailure) string {
	if out.Change != "" {
		return out.Change
	}
	if out.Plan != nil {
		if d := out.Plan.Description(); d != "" {
			return d
		}
	}
	return fmt.Sprintf("%s 修复节点 %s", lvl, f.NodeID)
}

// disposeStatus 按 design D7 分档处置版本状态。
func (c *Coordinator) disposeStatus(ctx context.Context, f *StepFailure, lvl Level, newVersion string) error {
	werr := func(err error) *WritebackError {
		return &WritebackError{SkillRef: f.SkillRef, Version: f.Version, Err: err}
	}

	if lvl == LevelL3 {
		// L3 结构性版本必过影子回放真门禁（"本次侥幸成功"≠"可确定性
		// 复现"）；门禁失败的 trialing→draft 回退归 Gate 契约自身
		// （ShadowGate 注释），本函数不补偿。
		if c.deps.Gate == nil {
			return werr(fmt.Errorf("L3 版本 %s 留 draft：影子回放门禁 %w", newVersion, ErrDependencyMissing))
		}
		published, err := c.deps.Gate.Publish(ctx, f.SkillRef, newVersion)
		if err != nil {
			return werr(fmt.Errorf("影子回放门禁执行失败: %w", err))
		}
		if !published {
			gerr := &GateFailedError{SkillRef: f.SkillRef, Version: newVersion}
			if c.deps.OnEscalation != nil {
				c.deps.OnEscalation(cognition.EscalationEvent{
					RunID:       c.RunID(),
					RequestType: cognition.RequestRepairSubflow,
					Reason:      gerr.Error(),
					At:          c.now(),
				})
			}
			return gerr
		}
		return nil
	}

	// patch 级（L1/L2）：本次修复 Run 的动作图与断言和新版本逐字一致
	// （patch 只改定位器优先序/表达），以其为影子回放等价凭据快速发布，
	// 使下次回放 0 Token 直接命中（design D7，spec「回写版本状态处置」）。
	if err := c.deps.Registry.TransitionStatus(ctx, f.SkillRef, newVersion, skillpkg.StatusTrialing, nil); err != nil {
		return werr(fmt.Errorf("draft→trialing 迁移失败: %w", err))
	}
	evidence := &registry.ShadowReplayEvidence{
		RunRef:        c.RunID(),
		AllAssertions: true,
		Summary:       fmt.Sprintf("%s patch 级修复：修复 Run %s 全断言通过，作影子回放等价凭据", lvl, c.RunID()),
	}
	if err := c.deps.Registry.TransitionStatus(ctx, f.SkillRef, newVersion, skillpkg.StatusPublished, evidence); err != nil {
		return werr(fmt.Errorf("trialing→published 迁移失败: %w", err))
	}
	return nil
}

// notifyStats 异步知会步级命中统计（fire-and-forget）：束内每个非命中
// 定位器各一次 miss、命中定位器一次 hit——上报语义是步级结果而非底层
// 重试次数（防自愈期反复尝试污染计数）。用 context.Background()：统计
// 生命周期不随本次自愈 ctx 取消；错误一律忽略（统计是可失去数据）。
func (c *Coordinator) notifyStats(f *StepFailure, out *levelOutcome) {
	if c.deps.Stats == nil {
		return
	}
	sink := c.deps.Stats
	skillRef, nodeID := f.SkillRef, f.NodeID
	misses := make([]skillpkg.Locator, 0, len(f.Locators))
	var hit *skillpkg.Locator
	if out.HitLocator != nil {
		h := *out.HitLocator
		hit = &h
	}
	for _, loc := range f.Locators {
		if hit != nil && loc.Kind == hit.Kind && loc.Value == hit.Value {
			continue
		}
		misses = append(misses, loc)
	}

	c.statsWG.Add(1)
	go func() {
		defer c.statsWG.Done()
		ctx := context.Background()
		for _, loc := range misses {
			_ = sink.RecordMiss(ctx, locator.LocatorIdentity{
				SkillRef: skillRef, NodeID: nodeID, Kind: loc.Kind, Value: loc.Value,
			})
		}
		if hit != nil {
			_ = sink.RecordHit(ctx, locator.LocatorIdentity{
				SkillRef: skillRef, NodeID: nodeID, Kind: hit.Kind, Value: hit.Value,
			})
		}
	}()
}

// atLeastPatch 把档位钳到自愈回写下限：回写必须产生新版本号，
// none 档提升为 patch（minor/major 保持）。
func atLeastPatch(required skillpkg.BumpKind) skillpkg.BumpKind {
	switch required {
	case skillpkg.BumpMinor, skillpkg.BumpMajor:
		return required
	default:
		return skillpkg.BumpPatch
	}
}

// bumpVersion 按档位递增 MAJOR.MINOR.PATCH（纯函数）：patch 递增末段，
// minor 递增中段清零末段，major 递增首段清零后两段。
func bumpVersion(base string, bump skillpkg.BumpKind) (string, error) {
	parts := strings.Split(base, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("基线版本 %q 不是 MAJOR.MINOR.PATCH 形态", base)
	}
	nums := make([]int, 3)
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return "", fmt.Errorf("基线版本 %q 第 %d 段非法", base, i+1)
		}
		nums[i] = n
	}
	switch bump {
	case skillpkg.BumpMajor:
		nums[0], nums[1], nums[2] = nums[0]+1, 0, 0
	case skillpkg.BumpMinor:
		nums[1], nums[2] = nums[1]+1, 0
	case skillpkg.BumpPatch:
		nums[2]++
	default:
		return "", fmt.Errorf("非法递增档位 %q", bump)
	}
	return fmt.Sprintf("%d.%d.%d", nums[0], nums[1], nums[2]), nil
}
