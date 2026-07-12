// locate_test.go 覆盖切片 B 定位器 scenario（tasks 3.2，spec「定位器有序束
// 尝试」）：rank 排序、命中即停、miss 回退、全 miss 进失败分流；每次尝试
// 入 journal（失败报告原料）。共享构造器见 primitives_test.go。
package interpreter

import (
	"errors"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// sliceBClickPkg 构造单 click 节点技能包（定位器场景共用骨架）。
func sliceBClickPkg(locs []skillpkg.Locator, asserts []skillpkg.Assertion, inputs map[string]skillpkg.InputSpec) *skillpkg.SkillPackage {
	return sliceBPkg("c1", map[string]skillpkg.Node{
		"c1": {Type: skillpkg.NodeClick, Intent: "点提交", Next: skillpkg.NextDone,
			TargetLocators: locs, Assertions: asserts},
	}, inputs)
}

// ---- spec scenario「高 rank 定位器命中即用」----

func TestHighRankLocatorHitStopsBundle(t *testing.T) {
	fc := newFakeClient()
	fc.resolveFunc = resolveByValue(map[string]int64{"role=button name=提交": 42})
	ip := NewInterpreter(nil)

	// 声明序故意把低 rank 放前面：验证按 rank 排序尝试，而非声明序。
	// ax 值含 ${inputs.label}：定位表达先绑定再下发。
	pkg := sliceBClickPkg([]skillpkg.Locator{
		{Kind: skillpkg.LocatorCSS, Value: "#submit", Rank: 0.6},
		{Kind: skillpkg.LocatorAX, Value: "role=button name=${inputs.label}", Rank: 0.9},
	}, nil, map[string]skillpkg.InputSpec{"label": {Type: "string", Required: true}})

	res, err := runSliceB(t, ip, fc, pkg, map[string]any{"label": "提交"})
	if err != nil {
		t.Fatalf("Run 应成功，实际错误: %v", err)
	}

	if len(fc.resolveReqs) != 1 {
		t.Fatalf("Resolve 调用数 = %d, want 1（高 rank 命中即停，css 不再尝试）", len(fc.resolveReqs))
	}
	cands := fc.resolveReqs[0].GetLocator().GetCandidates()
	if len(cands) != 1 || cands[0].GetValue() != "role=button name=提交" {
		t.Fatalf("Resolve 候选 = %v, want 绑定后的 ax 定位表达", cands)
	}
	if cands[0].GetModality() != browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC {
		t.Errorf("ax 模态映射 = %v, want SEMANTIC", cands[0].GetModality())
	}
	if cands[0].GetConfidence() != 0.9 {
		t.Errorf("候选 confidence = %v, want 0.9（承载 rank）", cands[0].GetConfidence())
	}
	if got := fc.clickReqs[0].GetElement().GetId(); got != 42 {
		t.Errorf("点击元素 id = %d, want 42（ax 命中元素）", got)
	}

	atts := res.Journal[0].LocatorAttempts
	if len(atts) != 1 || !atts[0].Hit || atts[0].Kind != skillpkg.LocatorAX {
		t.Errorf("journal 定位尝试 = %+v, want 恰一次 ax 命中", atts)
	}
}

// ---- spec scenario「高 rank miss 后回退低 rank」----

func TestLocatorFallsBackToLowerRank(t *testing.T) {
	fc := newFakeClient()
	fc.resolveFunc = resolveByValue(map[string]int64{"#submit": 7})
	ip := NewInterpreter(nil)

	pkg := sliceBClickPkg([]skillpkg.Locator{
		{Kind: skillpkg.LocatorAX, Value: "role=button name=提交", Rank: 0.9},
		{Kind: skillpkg.LocatorCSS, Value: "#submit", Rank: 0.6},
	}, nil, nil)

	res, err := runSliceB(t, ip, fc, pkg, nil)
	if err != nil {
		t.Fatalf("低 rank 命中后应继续执行，实际错误: %v", err)
	}

	if len(fc.resolveReqs) != 2 {
		t.Fatalf("Resolve 调用数 = %d, want 2（ax miss 后回退 css）", len(fc.resolveReqs))
	}
	if got := fc.clickReqs[0].GetElement().GetId(); got != 7 {
		t.Errorf("点击元素 id = %d, want 7（css 命中元素）", got)
	}

	atts := res.Journal[0].LocatorAttempts
	if len(atts) != 2 {
		t.Fatalf("journal 定位尝试数 = %d, want 2", len(atts))
	}
	if atts[0].Kind != skillpkg.LocatorAX || atts[0].Hit {
		t.Errorf("首次尝试 = %+v, want ax miss", atts[0])
	}
	if atts[1].Kind != skillpkg.LocatorCSS || !atts[1].Hit {
		t.Errorf("第二次尝试 = %+v, want css 命中", atts[1])
	}
}

// ---- spec scenario「全部定位器 miss 触发失败流程」----

func TestAllLocatorsMissTriggerFailureFlow(t *testing.T) {
	fc := newFakeClient()
	fc.resolveFunc = resolveByValue(nil) // 空映射：全部 miss
	ip := NewInterpreter(nil)

	pkg := sliceBClickPkg([]skillpkg.Locator{
		{Kind: skillpkg.LocatorAX, Value: "role=button name=提交", Rank: 0.9},
		{Kind: skillpkg.LocatorCSS, Value: "#submit", Rank: 0.6},
	}, []skillpkg.Assertion{
		{Kind: skillpkg.AssertElementAppears, Expr: "#ok", OnFail: skillpkg.OnFailFail},
	}, nil)

	res, err := runSliceB(t, ip, fc, pkg, nil)
	if !errors.Is(err, ErrLocatorsMiss) {
		t.Fatalf("全 miss 应携带 ErrLocatorsMiss 哨兵，实际: %v", err)
	}
	var ne *NodeError
	if !errors.As(err, &ne) {
		t.Fatalf("on_fail=fail 分流应返回 *NodeError（不得静默跳过），实际: %T", err)
	}
	if ne.NodeID != "c1" {
		t.Errorf("NodeError.NodeID = %q, want c1", ne.NodeID)
	}
	if len(ne.LocatorAttempts) != 2 {
		t.Fatalf("NodeError.LocatorAttempts 数 = %d, want 2（失败报告需完整尝试记录）", len(ne.LocatorAttempts))
	}
	for i, att := range ne.LocatorAttempts {
		if att.Hit {
			t.Errorf("尝试 %d 应为 miss，实际 %+v", i, att)
		}
	}

	if len(fc.clickReqs) != 0 {
		t.Errorf("定位失败后不得执行动作，实际发出 %d 次 HumanClick", len(fc.clickReqs))
	}
	if res == nil || res.Journal[0].Status != NodeStatusFailed {
		t.Error("全 miss 节点应以 failed 入档且结果携带 journal")
	}
}
