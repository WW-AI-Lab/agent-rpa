// stats.go 定义命中率统计的纯类型（任务 2.1，design D4/D5，
// spec「命中率统计接收」）：定位器身份、窗口计数快照与滑动窗口滚动语义。
// 本文件是重排（rank.go/rerank.go）与存储（store.go）的共享契约，
// 窗口编码亦在此单处定义，杜绝存储层另写一份滚动/淘汰逻辑。
package locator

import "github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"

// 滑动窗口与先验伪计数参数（design D4 / Open Questions）：
// 实现期以保守常量冻结，配置化与数据驱动标定归 M4 治理。
const (
	// WindowSize 是滑动窗口容量 N：超容量时淘汰最旧样本（自然遗忘，对近期漂移敏感）。
	WindowSize = 20
	// PriorPseudoCount 是先验伪计数 K：抑制小样本抖动，
	// 首个 miss 不会把高韧性定位器打到谷底。
	PriorPseudoCount = 5
)

// LocatorIdentity 是统计维度的定位器身份（spec：skill_ref + node_id + kind + value）。
// 不含 version：统计是跨版本的运行事实，patch 重排不重置计数。
type LocatorIdentity struct {
	SkillRef string
	NodeID   string
	Kind     skillpkg.LocatorKind
	Value    string
}

// LocatorKey 是节点内识别同一定位器的键（与 skillpkg diff 的 (kind, value) 身份一致）。
type LocatorKey struct {
	Kind  skillpkg.LocatorKind
	Value string
}

// Stats 是某定位器身份在窗口内的命中/尝试计数快照。
// 快照即 rank 重算的完整输入（design D4 可复现性：可持久化供离线重放审计）。
type Stats struct {
	Hits     int
	Attempts int
}

// Window 是定长滑动窗口：按到达序记录步级命中结果，
// 超容量时淘汰最旧样本（spec「滑动窗口淘汰旧样本」scenario）。
type Window struct {
	samples []bool
}

// Push 追加一个步级结果（true=hit）；超出 WindowSize 时丢弃最旧样本。
func (w *Window) Push(hit bool) {
	w.samples = append(w.samples, hit)
	if len(w.samples) > WindowSize {
		w.samples = w.samples[len(w.samples)-WindowSize:]
	}
}

// Snapshot 返回窗口内的命中/尝试计数。
func (w *Window) Snapshot() Stats {
	s := Stats{Attempts: len(w.samples)}
	for _, hit := range w.samples {
		if hit {
			s.Hits++
		}
	}
	return s
}

// EncodeWindow 把窗口编码为 '1'/'0' 序列（最旧在前），供存储层持久化：
// 编码即窗口内容本身，无引擎耦合、可移植（design：只用可移植标准 SQL 类型）。
func EncodeWindow(w *Window) string {
	buf := make([]byte, len(w.samples))
	for i, hit := range w.samples {
		if hit {
			buf[i] = '1'
		} else {
			buf[i] = '0'
		}
	}
	return string(buf)
}

// DecodeWindow 从编码还原窗口；非 '0'/'1' 字符按 miss 处理（防御性容错，
// 统计是可失去数据，坏行退化不阻塞），超长时只保留最新 WindowSize 个样本。
func DecodeWindow(encoded string) *Window {
	w := &Window{}
	for _, c := range encoded {
		w.Push(c == '1')
	}
	return w
}
