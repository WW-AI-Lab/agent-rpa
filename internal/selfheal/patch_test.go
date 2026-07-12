// patch_test.go 覆盖 L3 patch 事务性应用 scenario（tasks 2.1；design D4，
// spec「L3 子流程重规划（patch 事务性应用）」）：合法 insert 接受、
// 校验失败/时序字段/寻址非法拒绝、拒绝即零写入且基线不可变。
package selfheal

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// insertConfirmPatch 构造"流程多一步"的合法 patch：主链尾部（StepIdx == 链长）
// 追加确认点击节点 n3。
func insertConfirmPatch() *cognition.ActionGraphPatch {
	return &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{{
		Op:      "insert",
		StepIdx: 2,
		Action: cognition.Action{
			Kind:      "click",
			TargetRef: "n3",
			Value: `{
				"type": "click",
				"intent": "确认弹窗",
				"target_locators": [
					{"kind": "ax", "value": "role=button,name~=确认", "rank": 0.9},
					{"kind": "css", "value": "#confirm", "rank": 0.5}
				],
				"assertions": [{"kind": "element_appears", "expr": "role=status,name~=已确认"}]
			}`,
		},
	}}}
}

func TestPatchInsertNodeAccepted(t *testing.T) {
	base := wbBasePackage(t)
	baseBefore := mustMarshal(t, base)

	res, err := applyPatchTransactional(base, insertConfirmPatch())
	if err != nil {
		t.Fatalf("合法 insert patch 被拒: %v", err)
	}

	// 应用产物过全量校验且链形正确：n2 → n3 → done。
	if _, report := skillpkg.Validate(mustMarshal(t, res.Next)); !report.Valid() {
		t.Fatalf("应用产物未过校验:\n%s", report.Error())
	}
	if got := res.Next.ActionGraph.Nodes["n2"].Next; got != "n3" {
		t.Fatalf("前驱 next = %q，want n3", got)
	}
	if got := res.Next.ActionGraph.Nodes["n3"].Next; got != skillpkg.NextDone {
		t.Fatalf("追加节点 next = %q，want 保持原终点 done", got)
	}

	if len(res.Diff.Added) != 1 || res.Diff.Added[0] != "n3" {
		t.Fatalf("diff.Added = %v，want [n3]", res.Diff.Added)
	}
	// 节点增删 → RequiredBump 至少 minor（spec「L3 修复按 RequiredBump 升版」）。
	if res.Bump != skillpkg.BumpMinor && res.Bump != skillpkg.BumpMajor {
		t.Fatalf("Bump = %s，want ≥ minor", res.Bump)
	}

	// 基线不可变（design D4：应用于内存副本，原文档零触碰）。
	if !bytes.Equal(baseBefore, mustMarshal(t, base)) {
		t.Fatal("base 在 patch 应用后被修改")
	}
}

func TestPatchRejectsSingleLocatorKind(t *testing.T) {
	base := wbBasePackage(t)
	patch := &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{{
		Op:      "replace",
		StepIdx: 1,
		Action: cognition.Action{
			Kind:      "click",
			TargetRef: "n2",
			Value: `{
				"type": "click",
				"intent": "提交表单",
				"target_locators": [{"kind": "css", "value": "#submit-v2", "rank": 0.9}],
				"assertions": [{"kind": "element_appears", "expr": "role=status"}]
			}`,
		},
	}}}

	_, err := applyPatchTransactional(base, patch)
	var rejected *PatchRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("err = %v，want *PatchRejectedError（交互节点仅剩 1 种定位器 kind）", err)
	}
}

func TestPatchRejectsTimingField(t *testing.T) {
	base := wbBasePackage(t)
	baseBefore := mustMarshal(t, base)
	patch := &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{{
		Op:      "insert",
		StepIdx: 2,
		Action: cognition.Action{
			Kind:      "click",
			TargetRef: "n3",
			// delay_ms 是契约外时序字段：DisallowUnknownFields 第一道防线
			// 必须在解码期即拒（I-2），不等 Validate 黑名单。
			Value: `{
				"type": "click",
				"intent": "确认",
				"delay_ms": 120,
				"target_locators": [
					{"kind": "ax", "value": "role=button", "rank": 0.9},
					{"kind": "css", "value": "#c", "rank": 0.5}
				],
				"assertions": [{"kind": "element_appears", "expr": "x"}]
			}`,
		},
	}}}

	_, err := applyPatchTransactional(base, patch)
	var rejected *PatchRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("err = %v，want *PatchRejectedError（delay_ms 严格解码拒绝）", err)
	}
	if !bytes.Equal(baseBefore, mustMarshal(t, base)) {
		t.Fatal("base 在拒绝路径上被修改")
	}
}

func TestPatchRejectsIllegalAddressing(t *testing.T) {
	validNode := `{
		"type": "click",
		"intent": "x",
		"target_locators": [
			{"kind": "ax", "value": "role=button", "rank": 0.9},
			{"kind": "css", "value": "#x", "rank": 0.5}
		],
		"assertions": [{"kind": "element_appears", "expr": "x"}]
	}`
	cases := []struct {
		name string
		op   cognition.PatchOp
	}{
		{"未知op", cognition.PatchOp{Op: "swap", StepIdx: 0, Action: cognition.Action{TargetRef: "n1"}}},
		{"delete越界", cognition.PatchOp{Op: "delete", StepIdx: 5, Action: cognition.Action{TargetRef: "n9"}}},
		{"replace越界", cognition.PatchOp{Op: "replace", StepIdx: 2, Action: cognition.Action{Value: validNode}}},
		{"负下标", cognition.PatchOp{Op: "insert", StepIdx: -1, Action: cognition.Action{TargetRef: "n3", Value: validNode}}},
		{"insert超链长", cognition.PatchOp{Op: "insert", StepIdx: 3, Action: cognition.Action{TargetRef: "n3", Value: validNode}}},
		{"insert空TargetRef", cognition.PatchOp{Op: "insert", StepIdx: 0, Action: cognition.Action{Value: validNode}}},
		{"insert撞已有id", cognition.PatchOp{Op: "insert", StepIdx: 0, Action: cognition.Action{TargetRef: "n2", Value: validNode}}},
		{"replace的TargetRef与下标冲突", cognition.PatchOp{Op: "replace", StepIdx: 1, Action: cognition.Action{TargetRef: "n1", Value: validNode}}},
		{"非法ValueJSON", cognition.PatchOp{Op: "insert", StepIdx: 0, Action: cognition.Action{TargetRef: "n3", Value: "{not-json"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := wbBasePackage(t)
			_, err := applyPatchTransactional(base, &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{tc.op}})
			var rejected *PatchRejectedError
			if !errors.As(err, &rejected) {
				t.Fatalf("err = %v，want *PatchRejectedError", err)
			}
		})
	}
}

func TestPatchRejectsEmptyAndNil(t *testing.T) {
	base := wbBasePackage(t)
	for _, patch := range []*cognition.ActionGraphPatch{nil, {}} {
		var rejected *PatchRejectedError
		if _, err := applyPatchTransactional(base, patch); !errors.As(err, &rejected) {
			t.Fatalf("空 patch err = %v，want *PatchRejectedError", err)
		}
	}
}

func TestPatchRejectsCyclicMainChain(t *testing.T) {
	// 环路防护（patch.go 冻结约定）：next 成环时访问计数超节点总数即拒绝。
	base := wbBasePackage(t)
	n1 := base.ActionGraph.Nodes["n1"]
	n2 := base.ActionGraph.Nodes["n2"]
	n1.Next, n2.Next = "n2", "n1"
	base.ActionGraph.Nodes["n1"], base.ActionGraph.Nodes["n2"] = n1, n2

	var rejected *PatchRejectedError
	if _, err := applyPatchTransactional(base, insertConfirmPatch()); !errors.As(err, &rejected) {
		t.Fatalf("err = %v，want *PatchRejectedError（主链环路）", err)
	}
}

func TestPatchRejectionLeavesRegistryUntouched(t *testing.T) {
	// 拒绝即零写入 scenario：非法 patch 全程不触碰注册表——
	// applyPatchTransactional 是纯函数，store 版本数与基线文档均不变。
	base := wbBasePackage(t)
	baseDoc := mustMarshal(t, base)
	store := newFakeStore()
	store.seed(t, baseDoc, skillpkg.StatusPublished)

	patch := &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{{
		Op: "delete", StepIdx: 0, Action: cognition.Action{TargetRef: "n1"},
	}, {
		// 第二 op 寻址非法：整体拒绝，第一 op 的效果也不得外泄。
		Op: "replace", StepIdx: 9, Action: cognition.Action{},
	}}}
	var rejected *PatchRejectedError
	if _, err := applyPatchTransactional(base, patch); !errors.As(err, &rejected) {
		t.Fatalf("err = %v，want *PatchRejectedError", err)
	}

	if n := store.versionCount(wbSkillRef); n != 1 {
		t.Fatalf("store 版本数 = %d，want 1（拒绝路径零新版本）", n)
	}
	stored, err := store.GetVersion(context.Background(), wbSkillRef, wbBaseVersion)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	if !bytes.Equal(stored.Document, baseDoc) || !bytes.Equal(mustMarshal(t, base), baseDoc) {
		t.Fatal("拒绝路径上基线文档被部分修改")
	}
}

func TestPatchDeleteAndReplaceRelink(t *testing.T) {
	// delete 摘除并重连 + replace 未携带 next 时继承原链接（应用约定）。
	base := wbBasePackage(t)
	patch := &cognition.ActionGraphPatch{Ops: []cognition.PatchOp{
		insertConfirmPatch().Ops[0], // 先加 n3：n1 → n2 → n3
		{Op: "delete", StepIdx: 1, Action: cognition.Action{TargetRef: "n2"}}, // 摘 n2：n1 → n3
		{Op: "replace", StepIdx: 1, Action: cognition.Action{
			TargetRef: "n3",
			Value: `{
				"type": "click",
				"intent": "确认弹窗（改版）",
				"target_locators": [
					{"kind": "ax", "value": "role=button,name~=OK", "rank": 0.9},
					{"kind": "text", "value": "OK", "rank": 0.4}
				],
				"assertions": [{"kind": "element_appears", "expr": "role=status"}]
			}`,
		}},
	}}

	res, err := applyPatchTransactional(base, patch)
	if err != nil {
		t.Fatalf("组合 patch 被拒: %v", err)
	}
	if _, ok := res.Next.ActionGraph.Nodes["n2"]; ok {
		t.Fatal("delete 后 n2 仍在图中")
	}
	if got := res.Next.ActionGraph.Nodes["n1"].Next; got != "n3" {
		t.Fatalf("delete 后 n1.next = %q，want n3（重连）", got)
	}
	n3 := res.Next.ActionGraph.Nodes["n3"]
	if n3.Intent != "确认弹窗（改版）" {
		t.Fatalf("replace 未生效: intent = %q", n3.Intent)
	}
	if n3.Next != skillpkg.NextDone {
		t.Fatalf("replace 未继承原链接: next = %q，want done", n3.Next)
	}
	if len(res.Diff.Removed) != 1 || res.Diff.Removed[0] != "n2" {
		t.Fatalf("diff.Removed = %v，want [n2]", res.Diff.Removed)
	}
}
