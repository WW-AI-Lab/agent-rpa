// Package contracttest 沉淀定位器三方映射的可导出测试向量（任务 6.3，design D1）。
// internal/locator 是 M2 唯一翻译层，本包是其语义单源：
// multimodal-sensing / self-heal-tiered 的契约测试 MUST 复用这些向量，
// 保证三个 change 对同一定位器产出同一身份（防别名漂移与 rank 语义分叉）。
// 期望值全部为字面量：翻译语义（含梯度先验）变更时向量显式失败，
// 契约演进必须经此处可见，而非被实现悄然带走。
package contracttest

import (
	"math"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ErrorKind 是期望错误类别的哨兵标签：外部消费方按类别断言，
// 不耦合 internal/locator 的具体错误类型也能表达契约。
type ErrorKind string

const (
	// ErrInvalidModality 对应 *locator.InvalidModalityError。
	ErrInvalidModality ErrorKind = "invalid_modality"
	// ErrConfidence 对应 *locator.ConfidenceError（proto 双向）
	// 或归一化剔除报告中前缀为 locator.RejectReasonInvalidConfidence 的项。
	ErrConfidence ErrorKind = "confidence"
	// ErrUnknownStrategy 对应归一化剔除报告中前缀为
	// locator.RejectReasonUnknownStrategy 的项。
	ErrUnknownStrategy ErrorKind = "unknown_strategy"
	// ErrPrefixConflict 对应 *locator.PrefixConflictError。
	ErrPrefixConflict ErrorKind = "prefix_conflict"
)

// ProtoVector 描述一次 skillpkg → proto → skillpkg 的合法往返。
type ProtoVector struct {
	Name           string
	In             skillpkg.Locator
	WantModality   browsernode.LocatorModality
	WantValue      string
	WantConfidence float64
	WantRoundTrip  skillpkg.Locator
}

// CognitionVector 描述一次 skillpkg → cognition → skillpkg 的合法往返。
type CognitionVector struct {
	Name          string
	In            skillpkg.Locator
	WantCandidate locator.StrategyCandidate
	WantRoundTrip skillpkg.Locator
}

// InvalidProtoVector 描述 proto → skillpkg 方向的非法输入。
type InvalidProtoVector struct {
	Name       string
	Modality   int32 // 允许携带越界值，消费方转换为 browsernode.LocatorModality
	Value      string
	Confidence float64
	WantError  ErrorKind
}

// InvalidLocatorVector 描述 skillpkg → proto 方向的非法输入。
type InvalidLocatorVector struct {
	Name      string
	In        skillpkg.Locator
	WantError ErrorKind
}

// InvalidStrategyVector 描述 cognition 归一化方向的非法候选：
// 单独成束归一化时返回 *locator.EmptyBundleError，
// 报告首项 Reason 以 WantReasonPrefix 开头且携带原始 strategy 与位置。
type InvalidStrategyVector struct {
	Name             string
	In               locator.StrategyCandidate
	WantError        ErrorKind
	WantReasonPrefix string
}

// AliasVector 描述 strategy 别名（含大小写/空白变体）的归一目标。
type AliasVector struct {
	Name     string
	Strategy string
	WantKind skillpkg.LocatorKind
}

// 六 kind 的代表性定位表达式（蓝图 07 §4 形态），向量间共用保证可比性。
const (
	axExpr     = "role=button,name~=搜索"
	attrExpr   = "[data-testid=submit]"
	cssExpr    = "button[type=submit]"
	xpathExpr  = "//button[@type='submit']"
	visualExpr = "anchor=logo,dx=12,dy=40"
	textExpr   = "搜索"
)

// ProtoVectors 覆盖六 kind × 边界 rank {0, 1} 共 12 条 + 各 kind 代表性中间值。
// proto 方向 rank↔confidence 等值传递，边界 0 与 1 均逐字段无损还原
// （缺省先验规则只存在于 cognition 方向）。
var ProtoVectors = []ProtoVector{
	// --- ax ↔ SEMANTIC ---
	{
		Name:           "ax-rank-0",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 0},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
		WantValue:      axExpr,
		WantConfidence: 0,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 0},
	},
	{
		Name:           "ax-rank-1",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 1},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
		WantValue:      axExpr,
		WantConfidence: 1,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 1},
	},
	{
		// spec「skillpkg 定位器映射为 proto Locator」scenario 原例。
		Name:           "ax-rank-0.9",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 0.9},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
		WantValue:      axExpr,
		WantConfidence: 0.9,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 0.9},
	},
	// --- attr ↔ ATTRIBUTE ---
	{
		Name:           "attr-rank-0",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 0},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_ATTRIBUTE,
		WantValue:      attrExpr,
		WantConfidence: 0,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 0},
	},
	{
		Name:           "attr-rank-1",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 1},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_ATTRIBUTE,
		WantValue:      attrExpr,
		WantConfidence: 1,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 1},
	},
	{
		Name:           "attr-rank-0.85",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 0.85},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_ATTRIBUTE,
		WantValue:      attrExpr,
		WantConfidence: 0.85,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 0.85},
	},
	// --- css ↔ CSS ---
	{
		Name:           "css-rank-0",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 0},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_CSS,
		WantValue:      cssExpr,
		WantConfidence: 0,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 0},
	},
	{
		Name:           "css-rank-1",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 1},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_CSS,
		WantValue:      cssExpr,
		WantConfidence: 1,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 1},
	},
	{
		Name:           "css-rank-0.7",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 0.7},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_CSS,
		WantValue:      cssExpr,
		WantConfidence: 0.7,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 0.7},
	},
	// --- xpath ↔ XPATH ---
	{
		Name:           "xpath-rank-0",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 0},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_XPATH,
		WantValue:      xpathExpr,
		WantConfidence: 0,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 0},
	},
	{
		Name:           "xpath-rank-1",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 1},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_XPATH,
		WantValue:      xpathExpr,
		WantConfidence: 1,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 1},
	},
	{
		Name:           "xpath-rank-0.65",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 0.65},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_XPATH,
		WantValue:      xpathExpr,
		WantConfidence: 0.65,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 0.65},
	},
	// --- visual ↔ VISUAL ---
	{
		Name:           "visual-rank-0",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 0},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_VISUAL,
		WantValue:      visualExpr,
		WantConfidence: 0,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 0},
	},
	{
		Name:           "visual-rank-1",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 1},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_VISUAL,
		WantValue:      visualExpr,
		WantConfidence: 1,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 1},
	},
	{
		Name:           "visual-rank-0.5",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 0.5},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_VISUAL,
		WantValue:      visualExpr,
		WantConfidence: 0.5,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 0.5},
	},
	// --- text ↔ SEMANTIC + "text=" 前缀（design D2）---
	{
		Name:           "text-rank-0",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 0},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
		WantValue:      "text=搜索",
		WantConfidence: 0,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 0},
	},
	{
		Name:           "text-rank-1",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 1},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
		WantValue:      "text=搜索",
		WantConfidence: 1,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 1},
	},
	{
		// spec「text 定位器正映射带前缀」scenario 原例。
		Name:           "text-rank-0.3",
		In:             skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 0.3},
		WantModality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
		WantValue:      "text=搜索",
		WantConfidence: 0.3,
		WantRoundTrip:  skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 0.3},
	},
}

// CognitionVectors 覆盖六 kind × {中间 rank, 边界 rank 0}。
// 关键语义（spec「confidence 缺省时 rank 取梯度先验」，非缺陷）：
// rank = 0 经 cognition 往返时 confidence = 0 被判定为"未设"，
// 归一化按 spec 缺省规则取该 kind 的梯度先验——期望还原 rank 是先验值而非 0；
// rank ∈ (0,1] 时逐字段无损。先验字面量与 internal/locator 冻结常量一致
// （ax=1.0, attr=0.9, css/xpath=0.7, visual/text=0.5）。
var CognitionVectors = []CognitionVector{
	// --- rank ∈ (0,1]：逐字段无损 ---
	{
		Name:          "ax-rank-0.8",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 0.8},
		WantCandidate: locator.StrategyCandidate{Strategy: "ax", Value: axExpr, Confidence: 0.8},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 0.8},
	},
	{
		Name:          "attr-rank-0.85",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 0.85},
		WantCandidate: locator.StrategyCandidate{Strategy: "attr", Value: attrExpr, Confidence: 0.85},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 0.85},
	},
	{
		Name:          "css-rank-1",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 1},
		WantCandidate: locator.StrategyCandidate{Strategy: "css", Value: cssExpr, Confidence: 1},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 1},
	},
	{
		Name:          "xpath-rank-0.65",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 0.65},
		WantCandidate: locator.StrategyCandidate{Strategy: "xpath", Value: xpathExpr, Confidence: 0.65},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 0.65},
	},
	{
		Name:          "visual-rank-0.45",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 0.45},
		WantCandidate: locator.StrategyCandidate{Strategy: "visual", Value: visualExpr, Confidence: 0.45},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 0.45},
	},
	{
		Name:          "text-rank-0.3",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 0.3},
		WantCandidate: locator.StrategyCandidate{Strategy: "text", Value: textExpr, Confidence: 0.3},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 0.3},
	},
	// --- rank = 0：confidence 缺省 → 还原 rank 取梯度先验（spec 既定语义）---
	{
		Name:          "ax-rank-0-defaults-to-prior",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 0},
		WantCandidate: locator.StrategyCandidate{Strategy: "ax", Value: axExpr, Confidence: 0},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: axExpr, Rank: 1.0},
	},
	{
		Name:          "attr-rank-0-defaults-to-prior",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 0},
		WantCandidate: locator.StrategyCandidate{Strategy: "attr", Value: attrExpr, Confidence: 0},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorAttr, Value: attrExpr, Rank: 0.9},
	},
	{
		Name:          "css-rank-0-defaults-to-prior",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 0},
		WantCandidate: locator.StrategyCandidate{Strategy: "css", Value: cssExpr, Confidence: 0},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: 0.7},
	},
	{
		Name:          "xpath-rank-0-defaults-to-prior",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 0},
		WantCandidate: locator.StrategyCandidate{Strategy: "xpath", Value: xpathExpr, Confidence: 0},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorXPath, Value: xpathExpr, Rank: 0.7},
	},
	{
		Name:          "visual-rank-0-defaults-to-prior",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 0},
		WantCandidate: locator.StrategyCandidate{Strategy: "visual", Value: visualExpr, Confidence: 0},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorVisual, Value: visualExpr, Rank: 0.5},
	},
	{
		Name:          "text-rank-0-defaults-to-prior",
		In:            skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 0},
		WantCandidate: locator.StrategyCandidate{Strategy: "text", Value: textExpr, Confidence: 0},
		WantRoundTrip: skillpkg.Locator{Kind: skillpkg.LocatorText, Value: textExpr, Rank: 0.5},
	},
}

// InvalidProtoVectors 覆盖 proto → skillpkg 方向的非法输入。
var InvalidProtoVectors = []InvalidProtoVector{
	{Name: "unspecified-modality", Modality: 0, Value: "x", Confidence: 0.5, WantError: ErrInvalidModality},
	{Name: "out-of-range-modality-99", Modality: 99, Value: "x", Confidence: 0.5, WantError: ErrInvalidModality},
	{Name: "nan-confidence", Modality: 3 /* CSS */, Value: cssExpr, Confidence: math.NaN(), WantError: ErrConfidence},
	{Name: "negative-confidence", Modality: 3 /* CSS */, Value: cssExpr, Confidence: -0.1, WantError: ErrConfidence},
}

// InvalidLocatorVectors 覆盖 skillpkg → proto 方向的非法输入。
var InvalidLocatorVectors = []InvalidLocatorVector{
	{Name: "nan-rank", In: skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: math.NaN()}, WantError: ErrConfidence},
	{Name: "negative-rank", In: skillpkg.Locator{Kind: skillpkg.LocatorCSS, Value: cssExpr, Rank: -0.5}, WantError: ErrConfidence},
	// design D2 风险项：ax value 携带规范前缀会与 text 逆映射混淆，边界处拒绝。
	{Name: "ax-text-prefix-conflict", In: skillpkg.Locator{Kind: skillpkg.LocatorAX, Value: "text=搜索", Rank: 0.9}, WantError: ErrPrefixConflict},
}

// InvalidStrategyVectors 覆盖 cognition 归一化方向的非法候选。
var InvalidStrategyVectors = []InvalidStrategyVector{
	{
		Name:             "unknown-strategy-vision-llm",
		In:               locator.StrategyCandidate{Strategy: "vision-llm", Value: "screenshot-region", Confidence: 0.6},
		WantError:        ErrUnknownStrategy,
		WantReasonPrefix: locator.RejectReasonUnknownStrategy,
	},
	{
		Name:             "nan-confidence",
		In:               locator.StrategyCandidate{Strategy: "css", Value: cssExpr, Confidence: math.NaN()},
		WantError:        ErrConfidence,
		WantReasonPrefix: locator.RejectReasonInvalidConfidence,
	},
	{
		Name:             "negative-confidence",
		In:               locator.StrategyCandidate{Strategy: "css", Value: cssExpr, Confidence: -1},
		WantError:        ErrConfidence,
		WantReasonPrefix: locator.RejectReasonInvalidConfidence,
	},
}

// AliasVectors 覆盖 spec 别名表（aria/semantic → ax、data-testid/testid → attr）
// 及大小写与首尾空白变体。
var AliasVectors = []AliasVector{
	{Name: "aria-lower", Strategy: "aria", WantKind: skillpkg.LocatorAX},
	{Name: "aria-upper", Strategy: "ARIA", WantKind: skillpkg.LocatorAX},
	{Name: "semantic-lower", Strategy: "semantic", WantKind: skillpkg.LocatorAX},
	{Name: "semantic-mixed-padded", Strategy: " Semantic ", WantKind: skillpkg.LocatorAX},
	{Name: "data-testid-lower", Strategy: "data-testid", WantKind: skillpkg.LocatorAttr},
	{Name: "data-testid-mixed", Strategy: "Data-TestId", WantKind: skillpkg.LocatorAttr},
	{Name: "testid-lower", Strategy: "testid", WantKind: skillpkg.LocatorAttr},
	{Name: "testid-upper-padded", Strategy: " TESTID ", WantKind: skillpkg.LocatorAttr},
}
