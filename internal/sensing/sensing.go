// Package sensing 是多模态感知层（蓝图 12：底座采集、Agent 融合）。
//
// 职责：分级采集编排（轻通道默认、重通道按需、OCR 局部化）、驱动 Caps
// 协商与降级、快照对齐性校验、快照缓存与失效、认知上下文打包（artifact
// 引用 + 脱敏 + AgentCaps 裁剪）、截图 artifact 最小本地存储、确定性多
// 模态融合重定位原语（0 Token 交叉印证打分）。
//
// 架构边界（design「Boundaries and Ownership」）：
//   - 一切采集经 BrowserNode 契约 stub 表达，本包不 import 任何具体驱动库
//     与 drivers/ 代码（I-1）。
//   - 融合原语零 LLM、无随机、同输入同输出（I-4）；本包不发起任何认知
//     调用——打包器只构造 cognition.MultimodalContext 值，发起与路由归
//     self-heal / 上层编排（design D6，I-6：无 Agent 时本包完整可用）。
//   - 打包产物默认脱敏（I-5）：文本通道经 internal/cognition Sanitizer，
//     截图落盘前遮罩凭据区域。
//
// 本文件冻结包的公开接口面（tasks 1.4）；orchestrate*/cache*（切片 A）、
// pack*/artifact*（切片 B）、fuse*（切片 C）分别实现，不得改动本接口。
package sensing

import (
	"context"
	"fmt"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// ---------------------------------------------------------------------------
// 感知请求 → 对齐快照（编排器，切片 A 实现）
// ---------------------------------------------------------------------------

// Request 是一次感知请求。零值语义 = 轻通道采集（AX-tree + DOM 摘要）：
// 重通道（截图/OCR）必须由调用方显式声明（蓝图 12 §6 分级采集）。
type Request struct {
	Session *browsernode.SessionHandle
	Page    *browsernode.PageRef

	// WantScreenshot 显式声明需要截图重通道（复杂页处理、自愈、探索需视觉）。
	WantScreenshot bool
	// OCRRegions 非空时加入 OCR 通道并局部化到这些区域（截图坐标系）。
	// 本包禁止整页 OCR：无区域则不请求 OCR 通道。
	OCRRegions []*browsernode.BoundingBox
	// WantNetwork 显式声明需要网络/加载信号通道。
	WantNetwork bool

	// CacheKey 是快照缓存键输入；零值表示本次请求不参与缓存。
	CacheKey CacheKey
}

// CacheKey 是快照缓存键 = URL 模式 + 关键容器 AX 子树 hash（蓝图 02 §7），
// 外加会话隔离维度（多 Run 共享进程时防跨会话陈旧快照）。
type CacheKey struct {
	URLPattern      string
	ContainerAXHash string
	SessionID       string
}

// Zero 报告缓存键是否为零值（不参与缓存）。
func (k CacheKey) Zero() bool { return k == CacheKey{} }

// Result 是一次感知的产出：对齐性校验通过的快照 + 降级/缓存标注。
type Result struct {
	Snapshot *browsernode.MultimodalSnapshot
	// MissingChannels 是因驱动 Caps 缺失被降级去除的通道（结果如实标注，
	// 供上层决定是否升档；单通道缺失不整体失败）。
	MissingChannels []browsernode.SnapshotChannel
	// FromCache 标记本次结果来自快照缓存（未发起 Snapshot 调用）。
	FromCache bool
}

// Orchestrator 是感知编排器：感知请求 → 对齐快照。
// 实现：分级通道构造 → Caps 协商降级 → Snapshot 采集 → 对齐性校验
// （不通过有限重采，上限后返回 *AlignmentError）→ 缓存。
type Orchestrator interface {
	Sense(ctx context.Context, req *Request) (*Result, error)
}

// AlignmentError 是对齐性校验重采上限后的结构化错误（design 风险 1：
// 有限重采、不死循环、不静默使用未对齐快照）。
type AlignmentError struct {
	// Attempts 是已尝试的采集次数（含首采）。
	Attempts int
	// Reasons 是最后一次校验失败的原因列表。
	Reasons []string
}

func (e *AlignmentError) Error() string {
	return fmt.Sprintf("sensing: snapshot misaligned after %d attempts: %v", e.Attempts, e.Reasons)
}

// ---------------------------------------------------------------------------
// 快照 → MultimodalContext（打包器，切片 B 实现）
// ---------------------------------------------------------------------------

// PackOptions 控制一次打包：artifact 归属（run/step）、目标 Agent 能力
// 裁剪与凭据遮罩信号。
type PackOptions struct {
	RunID   string
	StepIdx int
	// AgentCaps 用于按能力裁剪：Vision=false 时不携带 screenshot_artifact，
	// 改发 AX+OCR 文本+坐标文本化上下文（蓝图 12 §2 / 10 §5）。
	AgentCaps cognition.AgentCaps
	// VaultRefRegions 是步骤引用 %vault:...% 的输入元素区域（截图坐标系），
	// 与 AX password 类角色双信号定位落盘遮罩区域（I-5）。
	VaultRefRegions []*browsernode.BoundingBox
}

// Packer 把对齐快照打包为认知上下文值。打包器 MUST NOT 发起任何认知
// 调用（design D6）；文本通道经 cognition Sanitizer 脱敏；截图经
// ArtifactStore 落盘为 artifact:// 引用，不内联二进制。
type Packer interface {
	Pack(snap *browsernode.MultimodalSnapshot, opts PackOptions) (*cognition.MultimodalContext, error)
}

// ArtifactStore 是截图 artifact 的最小本地存储（design D5）：URI 契约
// artifact://run_<id>/step<N>.png 冻结，治理后端（配额/清理/远端）留 M4 替换。
// 本接口是 artifacts blob 的后端切换点（service-mode）：本地文件参考实现
// （artifact.go）与对象存储后端（artifact_object.go）在同一接口之下、
// URI 契约与落盘前遮罩（I-5）逐字一致，上层不感知具体 blob 后端。
type ArtifactStore interface {
	// Put 遮罩 maskRegions（截图坐标系）后落盘，返回 artifact:// URI。
	// 遮罩先于写盘：磁盘上不存在含明文凭据像素的文件（I-5）。
	Put(runID string, stepIdx int, png []byte, maskRegions []*browsernode.BoundingBox) (string, error)
	// Get 按 Put 返回的 URI 回读图像字节（供有视觉能力的适配器取图）。
	Get(uri string) ([]byte, error)
}

// ---------------------------------------------------------------------------
// 目标特征 + 快照 → 候选置信排序（融合原语，切片 C 实现）
// ---------------------------------------------------------------------------

// TargetFeatures 是待重定位元素的既有特征（来自失败步的技能包定位信息）。
// 各特征可缺省：缺省的模态不参与打分（不加分也不判冲突）。
type TargetFeatures struct {
	// Role/Name 是 AX 语义特征（role + accessible name）。
	Role string
	Name string
	// NearbyText 是 OCR 邻近文本特征：期望出现在目标附近的文字。
	NearbyText string
	// AnchorBox 是相对关键容器的包围盒锚点（相对坐标，抗整体布局漂移，
	// 蓝图 12 §3）；ContainerBox 是录制时关键容器的绝对包围盒。
	AnchorBox    *browsernode.BoundingBox
	ContainerBox *browsernode.BoundingBox
	// DOMAttributes 是稳定 DOM 属性特征（如 data-testid / name / type）。
	DOMAttributes map[string]string
}

// Modality 标注融合打分的证据来源模态。
type Modality string

const (
	ModalityAX     Modality = "ax"
	ModalityOCR    Modality = "ocr"
	ModalityAnchor Modality = "anchor"
	ModalityDOM    Modality = "dom"
)

// ScoredCandidate 是一个融合候选：各模态得分与冲突标注全量携带，
// 供自愈审计与人工复核消费（design Quality Attributes 可观测性）。
type ScoredCandidate struct {
	Ref        *browsernode.ElementRef
	Role       string
	Name       string
	Box        *browsernode.BoundingBox
	Confidence float64
	// ModalityScores 是各模态原始得分（键为 Modality 常量）。
	ModalityScores map[Modality]float64
}

// FusionResult 是融合重定位的产出：候选按置信降序、并列按 ElementRef
// 升序稳定排序（I-4 确定性）。
type FusionResult struct {
	Candidates []ScoredCandidate
	// Conflicts 是模态间冲突标注：不同模态把最高分投给了不同候选时
	// 如实记录，供上层（L1 判定或 L2 升级）复核。
	Conflicts []Conflict
}

// Conflict 记录一次模态间冲突：两个模态各自的最优候选不一致。
type Conflict struct {
	ModalityA  Modality
	CandidateA *browsernode.ElementRef
	ModalityB  Modality
	CandidateB *browsernode.ElementRef
}

// Fuser 是确定性多模态融合重定位原语（蓝图 12 §3/§5）：
// 零 LLM、无随机、无时间源，同输入同输出（I-4）。
// 这是 self-heal-tiered L1 的能力来源；本包只提供打分与排序，
// L1 判定阈值与自愈编排由 self-heal-tiered 拥有。
type Fuser interface {
	Fuse(target *TargetFeatures, snap *browsernode.MultimodalSnapshot) (*FusionResult, error)
}
