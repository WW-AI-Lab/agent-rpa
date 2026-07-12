// priors.go 定义韧性梯度先验（任务 1.1，spec「韧性初始梯度先验」，design D1/D4）。
// 单处定义：结晶初始化（internal/crystallizer 复用）、cognition 归一缺省、
// ReplacementPlan 新增定位器与 Rerank 先验混合全部取自本表；
// 其他组件 MUST NOT 另行定义梯度常量（spec 明文）。
package locator

import "github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"

// TextValuePrefix 是 text kind 映射到 proto LOCATOR_MODALITY_SEMANTIC 时
// value 携带的规范前缀（design D2）：保证 text 与 ax 表达式不混淆、往返无损。
const TextValuePrefix = "text="

// textValuePrefix 是包内引用别名，避免错误消息与映射实现散落字面量。
const textValuePrefix = TextValuePrefix

// rankPriors 是按 kind 的初始 rank 先验，满足梯度
// ax ≥ attr > css = xpath > visual = text，全部 ∈ [0,1]（蓝图 03 §6 / 07 §4）。
// 值与 crystallizer 既有初始化一致，实现期由其切换为复用本表（design）。
var rankPriors = map[skillpkg.LocatorKind]float64{
	skillpkg.LocatorAX:     1.0,
	skillpkg.LocatorAttr:   0.9,
	skillpkg.LocatorCSS:    0.7,
	skillpkg.LocatorXPath:  0.7,
	skillpkg.LocatorVisual: 0.5,
	skillpkg.LocatorText:   0.5,
}

// AllKinds 按梯度全序（韧性降序，同档按 css<xpath、visual<text 的声明序）
// 枚举全部规范 kind，供映射穷举与测试向量复用。
var AllKinds = []skillpkg.LocatorKind{
	skillpkg.LocatorAX,
	skillpkg.LocatorAttr,
	skillpkg.LocatorCSS,
	skillpkg.LocatorXPath,
	skillpkg.LocatorVisual,
	skillpkg.LocatorText,
}

// kindGradeOrder 是 rank 并列时的决胜全序（越小韧性越高）：
// 梯度同档内取 AllKinds 声明序，保证 Rerank 输出全序确定（design D4）。
var kindGradeOrder = func() map[skillpkg.LocatorKind]int {
	m := make(map[skillpkg.LocatorKind]int, len(AllKinds))
	for i, k := range AllKinds {
		m[k] = i
	}
	return m
}()

// PriorRank 返回 kind 的梯度先验；未知 kind 返回 (0, false)。
func PriorRank(kind skillpkg.LocatorKind) (float64, bool) {
	r, ok := rankPriors[kind]
	return r, ok
}

// KindOrder 返回 kind 在梯度全序中的位置（越小韧性越高）；未知 kind 返回 (0, false)。
func KindOrder(kind skillpkg.LocatorKind) (int, bool) {
	o, ok := kindGradeOrder[kind]
	return o, ok
}
