// collect.go 实现录制原料的确定性采集（任务 3.3 / 3.4）：
// 多模态定位器候选（≥2 种 kind，不足显式标记）、断言候选与页面指纹。
// 纯函数、无 IO：探索侧（orchestrator）把 observe/act 的上下文换算成本包
// 输入类型后调用，保持 recorder 不依赖 gRPC 契约包。
package recorder

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// AxInfo 是 observe 快照中一个 AX 节点的录制视角摘要（ref/role/name）。
type AxInfo struct {
	Ref  int64
	Role string
	Name string
}

// CollectLocators 汇集一个交互步的定位器候选：目标元素的 AX 通道（ax + text）
// 加调用方随 act 提供的额外候选（css/xpath/attr/visual 等，Agent 从 DOM 摘要推得）。
// 返回去重后的候选与 insufficient 标记（不同 kind 数 < 2，spec：不足时显式标记）。
func CollectLocators(target *AxInfo, hints []LocatorCandidate) ([]LocatorCandidate, bool) {
	var out []LocatorCandidate
	if target != nil {
		if target.Role != "" || target.Name != "" {
			out = append(out, LocatorCandidate{
				Kind:  skillpkg.LocatorAX,
				Value: axLocatorValue(target.Role, target.Name),
			})
		}
		if target.Name != "" {
			out = append(out, LocatorCandidate{Kind: skillpkg.LocatorText, Value: target.Name})
		}
	}
	for _, h := range hints {
		if h.Value == "" || !validLocatorKind(h.Kind) {
			continue
		}
		out = append(out, h)
	}
	out = dedupeLocators(out)

	kinds := map[skillpkg.LocatorKind]bool{}
	for _, c := range out {
		kinds[c.Kind] = true
	}
	return out, len(kinds) < 2
}

func axLocatorValue(role, name string) string {
	switch {
	case role != "" && name != "":
		return fmt.Sprintf("role=%s name=%s", role, name)
	case role != "":
		return "role=" + role
	default:
		return "name=" + name
	}
}

func validLocatorKind(k skillpkg.LocatorKind) bool {
	switch k {
	case skillpkg.LocatorAX, skillpkg.LocatorCSS, skillpkg.LocatorXPath,
		skillpkg.LocatorAttr, skillpkg.LocatorVisual, skillpkg.LocatorText:
		return true
	}
	return false
}

func dedupeLocators(in []LocatorCandidate) []LocatorCandidate {
	seen := map[string]bool{}
	var out []LocatorCandidate
	for _, c := range in {
		key := string(c.Kind) + "\x00" + c.Value + "\x00" + c.Scope
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

// URLAssertion 构造 url_matches 断言候选（导航/触发跳转步，spec 3.4）。
func URLAssertion(urlPattern string) AssertionCandidate {
	return AssertionCandidate{Kind: skillpkg.AssertURLMatches, Expr: urlPattern}
}

// ElementAppearsAssertion 构造"目标元素出现"断言候选。
func ElementAppearsAssertion(locatorValue string) AssertionCandidate {
	return AssertionCandidate{Kind: skillpkg.AssertElementAppears, Expr: locatorValue}
}

// NonemptyAssertion 构造"抽取字段非空"断言候选（extract 步，spec 3.4）。
func NonemptyAssertion(field string) AssertionCandidate {
	return AssertionCandidate{Kind: skillpkg.AssertNonempty, Expr: field}
}

// ValueEqualsAssertion 构造"值相等"断言候选（type/select 步回读校验）。
func ValueEqualsAssertion(expr string) AssertionCandidate {
	return AssertionCandidate{Kind: skillpkg.AssertValueEquals, Expr: expr}
}

// PageFingerprint 计算关键容器 AX 子树的确定性摘要 hash（spec 3.4：
// 结晶期缓存键与漂移检测原料）。对 role|name 行排序后取 sha256 前 16 字节，
// 与节点枚举顺序无关（同一页面结构 → 同一指纹）。
func PageFingerprint(nodes []AxInfo) string {
	if len(nodes) == 0 {
		return ""
	}
	lines := make([]string, 0, len(nodes))
	for _, n := range nodes {
		lines = append(lines, n.Role+"|"+n.Name)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:16])
}
