// patch.go 实现 L3 ActionGraphPatch 的事务性应用（tasks 2.1，切片 B；
// design D4，spec「L3 子流程重规划（patch 事务性应用）」）：
// 内存副本应用（原文档不可变）→ skillpkg.Validate 全量校验 +
// ComputeDiff/RequiredBump 计算，任一失败整体丢弃并返回 *PatchRejectedError
// （零写入：注册表与技能包文档零触碰）。
//
// PatchOp → action_graph 的寻址与节点约定（design Open Question
// 「subflow_ref 寻址」的 M2 落定，与 M1 action_graph 节点 id 寻址对齐）：
//   - 主链 = 从 entry 沿 next 的线性遍历序（loop/branch 体内节点不可寻址，
//     M2 范围；越界/环路即拒绝）；
//   - PatchOp.StepIdx 是主链下标（0 起）；
//   - PatchOp.Action.TargetRef 是节点 id；Action.Value 是完整 skillpkg.Node
//     的 JSON（replace/insert 时解析）；Action.Kind 冗余携带节点类型；
//   - insert：新节点插入主链 StepIdx 位置（前驱 next 指向新节点、新节点
//     next 指向原占位者；StepIdx == 链长表示追加到 done 前）；
//   - delete：摘除主链 StepIdx 节点并重连前后。
//   - RepairSubflowInput.SubflowRef = 失败节点 id（单节点子流程引用）。
//
// applyPatchTransactional 的签名为 1.1 冻结 seam（l3* 切片调用）。
package selfheal

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// PatchOp.Op 取值集合是 M0 冻结契约（cognition.PatchOp 注释：replace |
// insert | delete）；集合外一律拒绝，不做宽容解释。
const (
	patchOpReplace = "replace"
	patchOpInsert  = "insert"
	patchOpDelete  = "delete"
)

// patchResult 是事务性应用的产物：应用后的新文档（版本号未定，归回写
// 编排）、与基线的 diff、以及 diff 要求的最小递增档位。
type patchResult struct {
	Next *skillpkg.SkillPackage
	Diff skillpkg.Diff
	Bump skillpkg.BumpKind
}

// applyPatchTransactional 把 patch 应用到 base 的内存深拷贝并全量校验。
// base 不被修改；任一环失败返回 *PatchRejectedError（零写入）。
// 本函数不持有 registry，纯函数性质天然满足"拒绝即零写入"（design D4）。
func applyPatchTransactional(base *skillpkg.SkillPackage, patch *cognition.ActionGraphPatch) (*patchResult, error) {
	if base == nil {
		return nil, &PatchRejectedError{Reason: "基线文档缺失"}
	}
	// 空 patch 不产生任何变化：接受它只会造出与基线同构的冗余版本。
	if patch == nil || len(patch.Ops) == 0 {
		return nil, &PatchRejectedError{Reason: "patch 为空（无任何操作）"}
	}

	next, err := deepCopySkill(base)
	if err != nil {
		return nil, &PatchRejectedError{Reason: "基线深拷贝失败", Err: err}
	}

	// 逐 op 顺序应用；每 op 基于应用前序 op 后的主链寻址（insert/delete
	// 会改变链形，StepIdx 语义随之滚动）。
	for i, op := range patch.Ops {
		if rerr := applyPatchOp(next, i, op); rerr != nil {
			return nil, rerr
		}
	}

	doc, err := json.Marshal(next)
	if err != nil {
		return nil, &PatchRejectedError{Reason: "应用产物序列化失败", Err: err}
	}
	// 第二道防线：结构/语义/I-2/I-5 全量校验（交互节点 ≥2 种定位器、
	// 断言必备、时序字段黑名单等），不过即整体拒绝。
	if _, report := skillpkg.Validate(doc); !report.Valid() {
		return nil, &PatchRejectedError{Reason: "应用产物未过 skillpkg 全量校验: " + report.Error()}
	}

	diff := skillpkg.ComputeDiff(base, next)
	bump := skillpkg.RequiredBump(base, next, diff)
	return &patchResult{Next: next, Diff: diff, Bump: bump}, nil
}

// applyPatchOp 在 pkg 上应用单个 op；寻址非法/解码失败返回 *PatchRejectedError。
func applyPatchOp(pkg *skillpkg.SkillPackage, idx int, op cognition.PatchOp) *PatchRejectedError {
	reject := func(reason string, err error) *PatchRejectedError {
		return &PatchRejectedError{
			Reason: fmt.Sprintf("ops[%d] op=%q step_idx=%d: %s", idx, op.Op, op.StepIdx, reason),
			Err:    err,
		}
	}

	chain, err := mainChain(&pkg.ActionGraph)
	if err != nil {
		return reject("主链遍历失败", err)
	}

	switch op.Op {
	case patchOpInsert:
		if op.StepIdx < 0 || op.StepIdx > len(chain) {
			return reject(fmt.Sprintf("StepIdx 越界（主链长度 %d，insert 允许 0..%d）", len(chain), len(chain)), nil)
		}
		id := op.Action.TargetRef
		if id == "" {
			return reject("insert 需要 TargetRef 作为新节点 id", nil)
		}
		if id == skillpkg.NextDone || id == skillpkg.NextLoopBack {
			return reject(fmt.Sprintf("新节点 id %q 与终止哨兵冲突", id), nil)
		}
		if _, exists := pkg.ActionGraph.Nodes[id]; exists {
			return reject(fmt.Sprintf("新节点 id %q 撞已有节点", id), nil)
		}
		node, derr := decodeNodeStrict(op.Action.Value)
		if derr != nil {
			return reject("Action.Value 严格解码失败（契约外字段/非法 JSON）", derr)
		}
		// 链接语义归本算法：新节点 next 指向原占位者/原终点，Value 内的
		// next 不参与拓扑（防 Agent 返回悬空引用破坏主链）。
		if op.StepIdx == len(chain) {
			if len(chain) == 0 {
				node.Next = skillpkg.NextDone
				pkg.ActionGraph.Entry = id
			} else {
				predID := chain[len(chain)-1]
				pred := pkg.ActionGraph.Nodes[predID]
				node.Next = pred.Next // 追加到链尾：保持 done/loop_back 原终点语义
				pred.Next = id
				pkg.ActionGraph.Nodes[predID] = pred
			}
		} else {
			node.Next = chain[op.StepIdx]
			if op.StepIdx == 0 {
				pkg.ActionGraph.Entry = id
			} else {
				predID := chain[op.StepIdx-1]
				pred := pkg.ActionGraph.Nodes[predID]
				pred.Next = id
				pkg.ActionGraph.Nodes[predID] = pred
			}
		}
		pkg.ActionGraph.Nodes[id] = node

	case patchOpReplace:
		if op.StepIdx < 0 || op.StepIdx >= len(chain) {
			return reject(fmt.Sprintf("StepIdx 越界（主链长度 %d），链上无此下标", len(chain)), nil)
		}
		id := chain[op.StepIdx]
		if op.Action.TargetRef != "" && op.Action.TargetRef != id {
			return reject(fmt.Sprintf("TargetRef %q 与主链下标处节点 %q 冲突", op.Action.TargetRef, id), nil)
		}
		node, derr := decodeNodeStrict(op.Action.Value)
		if derr != nil {
			return reject("Action.Value 严格解码失败（契约外字段/非法 JSON）", derr)
		}
		// replace 只换节点内容、保留原 id；Value 未携带 next 时继承原链接，
		// Agent 无需感知链拓扑即可做单节点内容替换。
		if node.Next == "" {
			node.Next = pkg.ActionGraph.Nodes[id].Next
		}
		pkg.ActionGraph.Nodes[id] = node

	case patchOpDelete:
		if op.StepIdx < 0 || op.StepIdx >= len(chain) {
			return reject(fmt.Sprintf("StepIdx 越界（主链长度 %d），链上无此下标", len(chain)), nil)
		}
		id := chain[op.StepIdx]
		if op.Action.TargetRef != "" && op.Action.TargetRef != id {
			return reject(fmt.Sprintf("TargetRef %q 与主链下标处节点 %q 冲突", op.Action.TargetRef, id), nil)
		}
		removed := pkg.ActionGraph.Nodes[id]
		if op.StepIdx == 0 {
			// 摘除链头：entry 顺移到其后继；若后继是哨兵，产物必被
			// Validate 拒绝（entry 悬空），事务性兜底。
			pkg.ActionGraph.Entry = removed.Next
		} else {
			predID := chain[op.StepIdx-1]
			pred := pkg.ActionGraph.Nodes[predID]
			pred.Next = removed.Next
			pkg.ActionGraph.Nodes[predID] = pred
		}
		delete(pkg.ActionGraph.Nodes, id)

	default:
		return reject("未知 op（合法取值 replace | insert | delete）", nil)
	}
	return nil
}

// mainChain 返回从 entry 沿 next 的线性遍历序（遇 done/loop_back/空 next
// 终止）。环路防护：访问计数超节点总数即报错（patch.go 头部冻结约定）。
func mainChain(g *skillpkg.ActionGraph) ([]string, error) {
	chain := make([]string, 0, len(g.Nodes))
	cur := g.Entry
	for cur != "" && cur != skillpkg.NextDone && cur != skillpkg.NextLoopBack {
		node, ok := g.Nodes[cur]
		if !ok {
			return nil, fmt.Errorf("主链引用了不存在的节点 %q", cur)
		}
		chain = append(chain, cur)
		if len(chain) > len(g.Nodes) {
			return nil, fmt.Errorf("主链存在环路（访问计数超节点总数 %d）", len(g.Nodes))
		}
		cur = node.Next
	}
	return chain, nil
}

// decodeNodeStrict 用 DisallowUnknownFields 把 Action.Value 严格解析为节点：
// delay_ms/trajectory 等契约外时序字段在此第一道防线被拒（I-2），
// skillpkg.Validate 的黑名单扫描是第二道（design D4 双层防线）。
func decodeNodeStrict(value string) (skillpkg.Node, error) {
	var n skillpkg.Node
	dec := json.NewDecoder(strings.NewReader(value))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&n); err != nil {
		return skillpkg.Node{}, err
	}
	if dec.More() {
		return skillpkg.Node{}, fmt.Errorf("Value 含多余尾随内容")
	}
	return n, nil
}

// deepCopySkill 经 JSON 往返深拷贝（同 locator.deepCopyPackage 手法）：
// skillpkg 类型即 JSON 契约镜像，往返无损由其 contract 测试守护，
// 复用避免手写逐字段拷贝漂移。
func deepCopySkill(src *skillpkg.SkillPackage) (*skillpkg.SkillPackage, error) {
	doc, err := json.Marshal(src)
	if err != nil {
		return nil, fmt.Errorf("selfheal: 深拷贝 marshal: %w", err)
	}
	return skillpkg.Parse(doc)
}
