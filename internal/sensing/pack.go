// pack.go 实现 Packer（sensing.go 冻结接口）：MultimodalSnapshot →
// cognition.MultimodalContext（spec「认知上下文打包」）。
//
// 边界（design D6，I-4/I-6）：本文件只使用 cognition 的类型与 Sanitizer，
// 不引用 Router/Port/Adapter——打包器只构造上下文值，发起与路由认知请求
// 归 self-heal / 上层编排；无 Agent 在场时本实现同样完整可用。
package sensing

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// ErrArtifactDegraded 标记截图 artifact 写失败后的打包降级（design
// 「Boundaries and Ownership」失败条款：artifact 文件写失败→打包降级为
// 无截图路径并报告）。此时 Pack 仍返回非 nil 的 ctx：ScreenshotArtifact
// 为空、其余通道照常打包（等价 Vision=false 裁剪产物）。调用方凭
// errors.Is(err, ErrArtifactDegraded) 识别降级，并可凭 ctx != nil 决定
// 继续使用降级产物还是整体失败。
var ErrArtifactDegraded = errors.New("sensing: 截图 artifact 写入失败，已降级为无截图上下文")

type packer struct {
	store     ArtifactStore
	sanitizer cognition.Sanitizer
}

var _ Packer = (*packer)(nil)

// NewPacker 创建打包器。sanitizer 复用 internal/cognition 的单一脱敏实现
// （I-5：规则集中，不在本包重写），须非 nil。
func NewPacker(store ArtifactStore, sanitizer cognition.Sanitizer) Packer {
	return &packer{store: store, sanitizer: sanitizer}
}

// Pack 把对齐快照打包为认知上下文值。截图仅在 opts.AgentCaps.Vision=true
// 且快照携带图像数据时经 store 落盘为 artifact:// 引用，信封绝不内联
// 图像字节；Vision=false 时不触发任何 artifact 写入，AX/OCR 文本与
// candidates/ocr 的 bbox 坐标照常携带（无视觉 Agent 的文本化坐标上下文）。
func (p *packer) Pack(snap *browsernode.MultimodalSnapshot, opts PackOptions) (*cognition.MultimodalContext, error) {
	if snap == nil {
		return nil, errors.New("sensing: 待打包快照为 nil")
	}
	mc := &cognition.MultimodalContext{
		AXTree:     axTreeText(snap.AxTree),
		DOMExcerpt: snap.GetDomSummary(),
		OCR:        ocrSpans(snap.Ocr),
		Candidates: axCandidates(snap.AxTree),
	}

	var degraded error
	if opts.AgentCaps.Vision && snap.Screenshot != nil && len(snap.Screenshot.Data) > 0 {
		masks := credentialMaskRegions(snap.AxTree, opts.VaultRefRegions)
		uri, err := p.store.Put(opts.RunID, opts.StepIdx, snap.Screenshot.Data, masks)
		if err != nil {
			degraded = fmt.Errorf("%w (run=%s step=%d): %w", ErrArtifactDegraded, opts.RunID, opts.StepIdx, err)
		} else {
			mc.ScreenshotArtifact = uri
		}
	}

	// 对构造好的上下文集中调一次 Sanitize：文本通道（ax_tree/dom_excerpt/
	// ocr）默认脱敏，%vault:...% 占位不解析（I-5）。
	return p.sanitizer.Sanitize(mc), degraded
}

// axTreeText 把 AX 子树序列化为确定性文本：按快照给定顺序、每节点一行，
// 含 ref/role/name/box。name 用 %q 转义，含引号/换行的名字不破坏
// "一行一节点"的行结构；缺失字段以 "-" 显式标注而非省略，同输入同输出。
func axTreeText(nodes []*browsernode.AxNode) string {
	lines := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		ref := "-"
		if n.Ref != nil {
			ref = strconv.FormatInt(n.Ref.Id, 10)
		}
		box := "-"
		if n.Box != nil {
			box = "(" + fnum(n.Box.X) + "," + fnum(n.Box.Y) + "," + fnum(n.Box.Width) + "," + fnum(n.Box.Height) + ")"
		}
		lines = append(lines, fmt.Sprintf("ref=%s role=%s name=%q box=%s", ref, n.Role, n.Name, box))
	}
	return strings.Join(lines, "\n")
}

func fnum(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

// ocrSpans 把 OCR 通道转为信封形态；float 坐标 math.Round 取整
// （OcrSpan.BBox 契约为整型 [x,y,w,h]）。
func ocrSpans(ocr []*browsernode.OcrText) []cognition.OcrSpan {
	if len(ocr) == 0 {
		return nil
	}
	spans := make([]cognition.OcrSpan, 0, len(ocr))
	for _, t := range ocr {
		if t == nil {
			continue
		}
		span := cognition.OcrSpan{Text: t.Text}
		if t.Box != nil {
			span.BBox = [4]int{roundI(t.Box.X), roundI(t.Box.Y), roundI(t.Box.Width), roundI(t.Box.Height)}
		}
		spans = append(spans, span)
	}
	return spans
}

// axCandidates 从 AX 可交互节点提取定位候选（快照 ax_tree 本就是精简
// 可交互子树）。无 ElementRef 的节点无法被后续动作引用，不作为候选；
// 无 Box 的候选 BBox 留 nil（契约向后兼容语义：无坐标信息）。
func axCandidates(nodes []*browsernode.AxNode) []cognition.Candidate {
	if len(nodes) == 0 {
		return nil
	}
	cands := make([]cognition.Candidate, 0, len(nodes))
	for _, n := range nodes {
		if n == nil || n.Ref == nil {
			continue
		}
		c := cognition.Candidate{Ref: int(n.Ref.Id), Role: n.Role, Name: n.Name}
		if n.Box != nil {
			c.BBox = []int{roundI(n.Box.X), roundI(n.Box.Y), roundI(n.Box.Width), roundI(n.Box.Height)}
		}
		cands = append(cands, c)
	}
	return cands
}

func roundI(v float64) int { return int(math.Round(v)) }

// credentialMaskRegions 汇总落盘遮罩区域的双信号（design 风险 4：单靠
// 凭据输入框识别会漏检）：AX password/secret 类角色节点的包围盒 + 步骤
// %vault:...% 引用元素区域，两路互为补漏。
func credentialMaskRegions(nodes []*browsernode.AxNode, vaultRefRegions []*browsernode.BoundingBox) []*browsernode.BoundingBox {
	var regions []*browsernode.BoundingBox
	for _, n := range nodes {
		if n == nil || n.Box == nil {
			continue
		}
		if isCredentialRole(n.Role) {
			regions = append(regions, n.Box)
		}
	}
	for _, r := range vaultRefRegions {
		if r != nil {
			regions = append(regions, r)
		}
	}
	return regions
}

// isCredentialRole 判定 AX 角色是否凭据输入类。用子串匹配而非精确枚举：
// 各驱动/平台对密码框的 role 报法不一（password / PasswordField /
// secret text field 等），遮罩宁可多遮不可漏遮。
func isCredentialRole(role string) bool {
	r := strings.ToLower(role)
	return strings.Contains(r, "password") || strings.Contains(r, "secret")
}
