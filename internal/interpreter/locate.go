// locate.go 实现定位器有序束尝试（tasks 3.2，切片 B，spec「定位器有序束
// 尝试」）：按 rank 从高到低逐个经契约 Resolve 尝试，命中即用并停止；
// 全 miss 返回 ErrLocatorsMiss（进 3.5 失败分流，不得静默跳过）。
// 每次尝试记入 RunContext（失败报告的"尝试过的定位器"原料）。
package interpreter

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

var axRolePattern = regexp.MustCompile(`(?:^|[\s,])role=([^\s,]+)`)

// resolveLocators 对节点生效定位器束（nodeLocators：自愈修复优先）做有序
// 尝试，返回命中的 ElementRef；全 miss 返回 ErrLocatorsMiss。
func (e *engine) resolveLocators(ctx context.Context, id string, n skillpkg.Node) (*browsernode.ElementRef, error) {
	locs := e.nodeLocators(id, n)
	if len(locs) == 0 {
		return nil, fmt.Errorf("interpreter: 节点 %q 无定位器可尝试: %w", id, ErrLocatorsMiss)
	}

	// 稳定排序：等 rank 保持技能包声明序（结晶期已按韧性排列，声明序即
	// 次级优先级）。复制后排序，不改写技能包原束。
	ordered := make([]skillpkg.Locator, len(locs))
	copy(ordered, locs)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Rank > ordered[j].Rank })

	for _, loc := range ordered {
		// BindError 是硬失败：引用本身坏了，换定位器重试无意义，原样上抛。
		value, err := e.bindString(id, loc.Value)
		if err != nil {
			return nil, err
		}
		// 逐个单候选 Resolve 而非整束下发：命中序与每个候选的 hit/miss
		// 必须回到解释器侧入 journal；整束下发时驱动只回最终元素，
		// 观测粒度不足以支撑失败报告与自愈定位。
		resp, rerr := e.client.Resolve(ctx, &browsernode.ResolveRequest{
			Session: e.session,
			Page:    e.page,
			Locator: &browsernode.LocatorBundle{Candidates: []*browsernode.Locator{{
				Modality:   locatorModality(loc.Kind),
				Value:      value,
				Confidence: loc.Rank,
			}}},
		})
		hit := rerr == nil && resp.GetElement() != nil
		e.rc.RecordLocatorAttempt(LocatorAttempt{Kind: loc.Kind, Value: value, Rank: loc.Rank, Hit: hit})
		if hit {
			return resp.GetElement(), nil
		}
	}
	return nil, fmt.Errorf("interpreter: 节点 %q 全部 %d 个定位器 miss: %w", id, len(ordered), ErrLocatorsMiss)
}

// resolveActionTarget 把 Resolve 的命中与同一可信 Snapshot 的安全候选关联。
// driver 可在每次 Resolve 时分配新 ref，因此不能拿 fresh ref 去索引旧 AX tree；
// 若 ref 不同，只允许通过 AX/text 语义在快照中唯一匹配候选，CSS/XPath 等无法
// 证明同一元素时 fail closed，绝不合成 actionable=true。
func (e *engine) resolveActionTarget(ctx context.Context, id string, n skillpkg.Node, snapshot *browsernode.MultimodalSnapshot) (*browsernode.ElementRef, error) {
	locs := e.nodeLocators(id, n)
	if len(locs) == 0 {
		return nil, fmt.Errorf("interpreter: 节点 %q 无定位器可尝试: %w", id, ErrLocatorsMiss)
	}
	ordered := append([]skillpkg.Locator(nil), locs...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Rank > ordered[j].Rank })

	for _, loc := range ordered {
		value, err := e.bindString(id, loc.Value)
		if err != nil {
			return nil, err
		}
		resp, rerr := e.client.Resolve(ctx, &browsernode.ResolveRequest{
			Session: e.session,
			Page:    e.page,
			Locator: &browsernode.LocatorBundle{Candidates: []*browsernode.Locator{{
				Modality: locatorModality(loc.Kind), Value: value, Confidence: loc.Rank,
			}}},
		})
		if rerr != nil || resp.GetElement() == nil {
			e.rc.RecordLocatorAttempt(LocatorAttempt{Kind: loc.Kind, Value: value, Rank: loc.Rank, Hit: false})
			continue
		}

		var trusted *browsernode.AxNode
		for _, candidate := range snapshot.GetAxTree() {
			if candidate.GetRef().GetId() == resp.GetElement().GetId() {
				trusted = candidate
				break
			}
		}
		if trusted == nil && (loc.Kind == skillpkg.LocatorAX || loc.Kind == skillpkg.LocatorText) {
			matches := matchAXCandidates(snapshot.GetAxTree(), loc.Kind, value)
			if len(matches) == 1 {
				trusted = matches[0]
			}
		}
		hit := trusted != nil && trusted.GetRef() != nil
		e.rc.RecordLocatorAttempt(LocatorAttempt{Kind: loc.Kind, Value: value, Rank: loc.Rank, Hit: hit})
		if hit {
			return cloneElement(trusted.GetRef()), nil
		}
	}
	return nil, fmt.Errorf("interpreter: 节点 %q 的定位器无法唯一关联可信 AX 候选: %w", id, ErrLocatorsMiss)
}

func matchAXCandidates(candidates []*browsernode.AxNode, kind skillpkg.LocatorKind, value string) []*browsernode.AxNode {
	role, name, contains := "", "", false
	if kind == skillpkg.LocatorText {
		name = strings.TrimSpace(strings.TrimPrefix(value, "text="))
	} else if parts := strings.SplitN(value, ":", 2); len(parts) == 2 && !strings.Contains(parts[0], "=") {
		role, name = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	} else {
		if match := axRolePattern.FindStringSubmatch(value); len(match) == 2 {
			role = strings.Trim(match[1], `"'`)
		}
		if at := strings.Index(value, "name~="); at >= 0 {
			name, contains = strings.TrimSpace(value[at+len("name~="):]), true
		} else if at := strings.Index(value, "name="); at >= 0 {
			name = strings.TrimSpace(value[at+len("name="):])
		}
		name = strings.Trim(strings.TrimSuffix(name, ","), `"'`)
	}

	var out []*browsernode.AxNode
	for _, candidate := range candidates {
		if role != "" && !strings.EqualFold(candidate.GetRole(), role) {
			continue
		}
		if name != "" {
			if contains && !strings.Contains(candidate.GetName(), name) {
				continue
			}
			if !contains && candidate.GetName() != name {
				continue
			}
		}
		if role == "" && name == "" {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

// locatorModality 把 skill-package 定位器 kind 映射到契约 LocatorModality。
func locatorModality(kind skillpkg.LocatorKind) browsernode.LocatorModality {
	switch kind {
	case skillpkg.LocatorAX, skillpkg.LocatorText:
		// text 定位是语义模态的文本形态（契约无独立 TEXT 模态）。
		return browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC
	case skillpkg.LocatorAttr:
		return browsernode.LocatorModality_LOCATOR_MODALITY_ATTRIBUTE
	case skillpkg.LocatorCSS:
		return browsernode.LocatorModality_LOCATOR_MODALITY_CSS
	case skillpkg.LocatorXPath:
		return browsernode.LocatorModality_LOCATOR_MODALITY_XPATH
	case skillpkg.LocatorVisual:
		return browsernode.LocatorModality_LOCATOR_MODALITY_VISUAL
	default:
		return browsernode.LocatorModality_LOCATOR_MODALITY_UNSPECIFIED
	}
}
