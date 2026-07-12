package service

// 覆盖 tasks 3.2（spec service-mode「形状一致性节点准入门（守 I-3/R7）」）：
// 形状一致节点通过、headless/webdriver/不自洽节点被拒且不入调度、
// 容量紧张（注册表为空）仍不放宽门禁。

import (
	"context"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// TestAdmitCoherentNodePasses 覆盖「形状一致节点通过准入」：usable=true
// （自洽、无痕迹）的报告放行并可进入可调度集合。
func TestAdmitCoherentNodePasses(t *testing.T) {
	ctx := context.Background()
	gate := NewShapeAdmissionGate()
	report := core.CoherenceReport{Coherent: true, GeoConsistent: true}

	if err := gate.Admit(ctx, "node-1", report); err != nil {
		t.Fatalf("形状一致节点应通过准入门: %v", err)
	}

	reg := NewMemoryNodeRegistry(gate, nil)
	if err := reg.Register(ctx, "node-1", "10.0.0.1:7443", report); err != nil {
		t.Fatalf("经真实门禁注册应通过: %v", err)
	}
	if sched := reg.Schedulable(ctx); len(sched) != 1 {
		t.Fatalf("通过准入的节点应可调度, got %d", len(sched))
	}
}

// TestAdmitRejectsIncoherentShapes 覆盖「headless 节点被拒准入（R7）」：
// HeadlessTrace / WebdriverTrace / !Coherent 各自单独命中即拒绝，
// 拒绝为 *AdmissionError 且节点不进入调度。
func TestAdmitRejectsIncoherentShapes(t *testing.T) {
	cases := []struct {
		name       string
		report     core.CoherenceReport
		wantReason string
	}{
		{
			name:       "headless 痕迹",
			report:     core.CoherenceReport{Coherent: true, HeadlessTrace: true, Notes: []string{"ua contains HeadlessChrome"}},
			wantReason: "HeadlessChrome",
		},
		{
			name:       "webdriver 痕迹",
			report:     core.CoherenceReport{Coherent: true, WebdriverTrace: true},
			wantReason: "navigator.webdriver",
		},
		{
			name:       "指纹面不自洽",
			report:     core.CoherenceReport{Coherent: false, Notes: []string{"mac UA 配 Linux WebGL"}},
			wantReason: "不自洽",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			gate := NewShapeAdmissionGate()
			err := gate.Admit(ctx, "node-x", tc.report)
			if !IsAdmissionRejected(err) {
				t.Fatalf("usable=false 应被拒绝为 *AdmissionError, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantReason) {
				t.Errorf("Reason 应列出命中的痕迹 %q, got %q", tc.wantReason, err.Error())
			}
			for _, note := range tc.report.Notes {
				if !strings.Contains(err.Error(), note) {
					t.Errorf("Reason 应引用自检诊断 %q, got %q", note, err.Error())
				}
			}

			// 被拒节点不进入任何调度集合。
			reg := NewMemoryNodeRegistry(gate, nil)
			if err := reg.Register(ctx, "node-x", "10.0.0.9:7443", tc.report); !IsAdmissionRejected(err) {
				t.Fatalf("注册应被门禁拒绝, got %v", err)
			}
			if sched := reg.Schedulable(ctx); len(sched) != 0 {
				t.Errorf("被拒节点不得参与调度, got %d", len(sched))
			}
		})
	}
}

// TestAdmitGateNotRelaxedUnderCapacityPressure 覆盖「准入门不被放宽」：
// 注册表为空（容量最紧张）、唯一候选是 headless 节点——门禁仍拒绝，
// Schedulable 保持空，宁可容量受限也不接纳形状矛盾节点（R7）。
// ShapeAdmissionGate 构造函数零参数，类型上不存在放宽旁路。
func TestAdmitGateNotRelaxedUnderCapacityPressure(t *testing.T) {
	ctx := context.Background()
	gate := NewShapeAdmissionGate()
	reg := NewMemoryNodeRegistry(gate, nil)

	if sched := reg.Schedulable(ctx); len(sched) != 0 {
		t.Fatalf("前置：注册表应为空")
	}

	headless := core.CoherenceReport{Coherent: true, HeadlessTrace: true}
	err := reg.Register(ctx, "node-headless", "10.0.0.9:7443", headless)
	if !IsAdmissionRejected(err) {
		t.Fatalf("容量紧张时 headless 节点仍应被拒, got %v", err)
	}
	if sched := reg.Schedulable(ctx); len(sched) != 0 {
		t.Errorf("Schedulable 应保持空（不因容量放宽门禁）, got %d", len(sched))
	}
	// 重试同样被拒：门禁无状态、无"多次尝试后放行"路径。
	if err := reg.Register(ctx, "node-headless", "10.0.0.9:7443", headless); !IsAdmissionRejected(err) {
		t.Errorf("重复尝试仍应被拒, got %v", err)
	}
}
