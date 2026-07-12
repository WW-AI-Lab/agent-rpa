// admit.go 实现形状一致性节点准入门（tasks 3.2，spec service-mode
// 「形状一致性节点准入门（守 I-3/R7）」、design D7）。
//
// 判定语义与 stealth-selfcheck 的 usable 对齐：!Coherent（指纹面不自洽）、
// WebdriverTrace、HeadlessTrace 任一命中即 usable=false，一律拒绝——与
// internal/transport/lifecycle 的 evaluateReport（Warming→Ready 自检门）
// 同一判据，节点级准入是同一不变量在集群维度的重述。
//
// GeoConsistent 刻意不作为节点级准入维度：地理一致性约束的是"某个会话的
// 身份画像与其出口 IP"（session-pool 分配出口后由 Warming 自检门以
// GeoMismatch 拒启），是会话/出口级判定；节点宿主本身没有"应当属于哪个
// 地理"的先验，把它抬为节点准入维度会错杀带代理出口能力的合法节点。
package service

import (
	"context"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// ShapeAdmissionGate 是 AdmissionGate 的标准实现。
//
// 结构体刻意零字段、构造函数零参数：R7 的风险形态正是"容量紧张时接纳
// Linux headless 集群"，任何"放宽阈值/容量豁免/临时白名单"参数都会成为
// 该风险的现成旁路，因此门禁从类型上就不存在可配置的松紧度——要接入
// 就必须形状一致，宁可容量受限（spec scenario「准入门不被放宽」）。
type ShapeAdmissionGate struct{}

var _ AdmissionGate = (*ShapeAdmissionGate)(nil)

// NewShapeAdmissionGate 构造形状一致性准入门。不接受任何选项。
func NewShapeAdmissionGate() *ShapeAdmissionGate {
	return &ShapeAdmissionGate{}
}

// Admit 按 usable 语义判定：usable := Coherent && !WebdriverTrace &&
// !HeadlessTrace。拒绝时 Reason 逐条列出命中的痕迹并附上报告 Notes，
// 供观测/审计定位节点被拒的具体探针（spec stealth-selfcheck：usable=false
// 时列出至少一条失败原因）。
func (g *ShapeAdmissionGate) Admit(ctx context.Context, id NodeID, report core.CoherenceReport) error {
	var hits []string
	if !report.Coherent {
		hits = append(hits, "指纹面跨面不自洽（Coherent=false）")
	}
	if report.WebdriverTrace {
		hits = append(hits, "检出 navigator.webdriver 痕迹")
	}
	if report.HeadlessTrace {
		hits = append(hits, "检出 HeadlessChrome 痕迹")
	}
	if len(hits) == 0 {
		return nil
	}
	reason := strings.Join(hits, "；")
	if len(report.Notes) > 0 {
		reason += "（自检诊断: " + strings.Join(report.Notes, "; ") + "）"
	}
	return &AdmissionError{Node: id, Reason: reason}
}
