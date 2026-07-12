package sensing

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"sync"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// 缩短契约枚举常量引用，包内统一使用。
const (
	chAXTree     = browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE
	chScreenshot = browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_SCREENSHOT
	chDOMSummary = browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY
	chOCR        = browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR
	chNetwork    = browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK
)

// 默认值均为待校准初值：
//   - defaultRealignLimit 取 design「Open Questions」冻结的初值（重采 ≤2 次），
//     driver-cdp 实施期用真实页面校准；上限存在是为了不死循环（design 风险 1）。
//   - defaultCacheTTL 取 30s：探索/自愈期对同一稳定页面的连续感知间隔在秒级，
//     30s 足以覆盖复用窗口；又足够短，把"键未变但页面已漂移"的陈旧快照
//     暴露窗口压在半分钟内（容器内变化本应由 ContainerAXHash 变化触发 miss，
//     TTL 是对调用方未及时更新 hash 的兜底）。
const (
	defaultRealignLimit = 2
	defaultCacheTTL     = 30 * time.Second
)

// Option 配置编排器构造参数。
type Option func(*orchestrator)

// WithCacheTTL 覆盖快照缓存条目存活时长。
func WithCacheTTL(ttl time.Duration) Option {
	return func(o *orchestrator) { o.ttl = ttl }
}

// WithRealignLimit 覆盖对齐校验失败后的重采次数上限（不含首采）。
func WithRealignLimit(n int) Option {
	return func(o *orchestrator) { o.realignLimit = n }
}

// WithNowFunc 注入时钟。测试用确定性时钟推进 TTL，避免 sleep 型脆弱测试；
// 生产默认 time.Now。
func WithNowFunc(now func() time.Time) Option {
	return func(o *orchestrator) { o.now = now }
}

// NewOrchestrator 构造感知编排器。client 是 BrowserNode 契约 stub——本包
// 只依赖契约接口，不感知底层驱动（I-1）。
func NewOrchestrator(client browsernode.BrowserNodeClient, opts ...Option) Orchestrator {
	o := &orchestrator{
		client:       client,
		cache:        newSnapshotCache(),
		ttl:          defaultCacheTTL,
		realignLimit: defaultRealignLimit,
		now:          time.Now,
	}
	for _, opt := range opts {
		opt(o)
	}
	return o
}

type orchestrator struct {
	client       browsernode.BrowserNodeClient
	cache        *snapshotCache
	ttl          time.Duration
	realignLimit int
	now          func() time.Time

	// Capabilities 结果缓存：驱动能力在进程生命周期内不变（换驱动 = 重建
	// client），首次成功后不再往返。用 mutex + fetched 位而非 sync.Once，
	// 是为了失败不缓存——Capabilities 出错时下次 Sense 可重试。
	capsMu      sync.Mutex
	caps        *browsernode.Caps
	capsFetched bool
}

// Sense 实现 Orchestrator：分级通道构造 → Caps 协商降级 → 缓存查询 →
// Snapshot 采集 → 对齐性校验（有限重采）→ 缓存写入。
func (o *orchestrator) Sense(ctx context.Context, req *Request) (*Result, error) {
	caps, err := o.capabilities(ctx)
	if err != nil {
		return nil, fmt.Errorf("sensing: capabilities: %w", err)
	}

	channels, missing := negotiate(wantedChannels(req), caps)

	// OCR 区域只在 OCR 通道存活（有区域且驱动支持）时随请求下发；
	// 通道被裁剪后残留区域会让驱动困惑于"无 OCR 通道却带区域"。
	var ocrRegions []*browsernode.BoundingBox
	if channelListContains(channels, chOCR) {
		ocrRegions = req.OCRRegions
	}

	// 命中判定用协商后的有效通道集合：缓存必须覆盖本次采集实际会产出的
	// 全部通道（超集条件，见 cacheEntry.channels 注释）；被 Caps 裁剪的
	// 通道无论走缓存还是新采都不会存在，不参与判定，只如实进 missing。
	if !req.CacheKey.Zero() {
		if entry, ok := o.cache.get(req.CacheKey, channels, ocrRegions, o.now()); ok {
			// MissingChannels 按本次请求重新计算而非取缓存条目的记录：
			// 条目可能由通道需求不同的调用写入，其降级标注不代表本次。
			return &Result{Snapshot: entry.snapshot, MissingChannels: missing, FromCache: true}, nil
		}
	}

	snapReq := &browsernode.SnapshotRequest{
		Session:    req.Session,
		Page:       req.Page,
		Channels:   channels,
		OcrRegions: ocrRegions,
	}

	attempts := 0
	var reasons []string
	for attempts <= o.realignLimit {
		attempts++
		resp, err := o.client.Snapshot(ctx, snapReq)
		if err != nil {
			return nil, fmt.Errorf("sensing: snapshot: %w", err)
		}
		snap := resp.GetSnapshot()
		reasons = validateAlignment(snap, channelListContains(channels, chScreenshot))
		if len(reasons) > 0 {
			continue // 拒收未对齐快照，重采（design 风险 1：有限次、不静默使用）
		}
		if !req.CacheKey.Zero() {
			// 只有对齐校验通过的快照才进缓存：未对齐快照连本次调用都
			// 不消费，更不能经缓存扩散给后续调用。
			o.cache.put(req.CacheKey, cacheEntry{
				snapshot:   snap,
				channels:   channelSet(channels),
				ocrRegions: ocrRegions,
				missing:    missing,
				expiresAt:  o.now().Add(o.ttl),
			})
		}
		return &Result{Snapshot: snap, MissingChannels: missing}, nil
	}
	return nil, &AlignmentError{Attempts: attempts, Reasons: reasons}
}

func (o *orchestrator) capabilities(ctx context.Context) (*browsernode.Caps, error) {
	o.capsMu.Lock()
	defer o.capsMu.Unlock()
	if o.capsFetched {
		return o.caps, nil
	}
	resp, err := o.client.Capabilities(ctx, &browsernode.CapabilitiesRequest{})
	if err != nil {
		return nil, err
	}
	// resp.Caps 为 nil 时也标记已取：proto 空值经 nil-safe getter 表现为
	// 全通道不支持，语义即"驱动未声明任何多模态能力"，按最保守降级。
	o.caps = resp.GetCaps()
	o.capsFetched = true
	return o.caps, nil
}

// wantedChannels 按分级采集规则构造所需通道（蓝图 12 §6）：轻通道
// （AX + DOM 摘要）恒为默认；重通道必须由调用方显式声明。
func wantedChannels(req *Request) []browsernode.SnapshotChannel {
	channels := []browsernode.SnapshotChannel{chAXTree, chDOMSummary}
	if req.WantScreenshot {
		channels = append(channels, chScreenshot)
	}
	if len(req.OCRRegions) > 0 {
		// OCR 通道只随区域出现：无区域绝不请求 OCR，从构造上排除整页
		// OCR（spec「OCR 只对目标区域执行」）。
		channels = append(channels, chOCR)
	}
	if req.WantNetwork {
		channels = append(channels, chNetwork)
	}
	return channels
}

// negotiate 将所需通道与驱动 Caps.multimodal_* 声明取交集。AX-tree 恒必含
// 不参与裁剪（契约把它冻结为必含通道）；其余通道缺失即移入 missing，
// 单通道缺失不整体失败（spec「驱动能力协商与降级」），上层据 missing
// 决定是否升档驱动。
func negotiate(wanted []browsernode.SnapshotChannel, caps *browsernode.Caps) (channels, missing []browsernode.SnapshotChannel) {
	for _, ch := range wanted {
		if channelSupported(ch, caps) {
			channels = append(channels, ch)
		} else {
			missing = append(missing, ch)
		}
	}
	return channels, missing
}

func channelSupported(ch browsernode.SnapshotChannel, caps *browsernode.Caps) bool {
	switch ch {
	case chAXTree:
		return true
	case chScreenshot:
		return caps.GetMultimodalScreenshot()
	case chDOMSummary:
		return caps.GetMultimodalDom()
	case chOCR:
		return caps.GetMultimodalOcr()
	case chNetwork:
		return caps.GetMultimodalNetwork()
	default:
		return false
	}
}

// validateAlignment 按 spec「快照对齐性校验」检查快照，返回失败原因列表
// （空即通过）。判据取 design 风险 1 的可验证形式：同一次 Snapshot 调用内、
// DPR 有效、元素↔包围盒映射齐备、包围盒在截图坐标范围内。
func validateAlignment(snap *browsernode.MultimodalSnapshot, wantScreenshot bool) []string {
	if snap == nil {
		return []string{"snapshot is nil"}
	}
	var reasons []string
	var imgW, imgH int
	haveDims := false
	if wantScreenshot {
		shot := snap.GetScreenshot()
		switch {
		case len(shot.GetData()) == 0:
			reasons = append(reasons, "screenshot channel requested but screenshot data is empty")
		case shot.GetDevicePixelRatio() <= 0:
			reasons = append(reasons, "screenshot device_pixel_ratio is not positive")
		default:
			// 包围盒范围校验需要截图像素尺寸。契约不强制 PNG 编码，且
			// fake 驱动/测试快照常用占位字节，DecodeConfig 解析失败时
			// 不视为未对齐——退化为只校验 Ref/Box 存在性，范围校验只对
			// 可解析出尺寸的真实截图生效。
			if cfg, err := png.DecodeConfig(bytes.NewReader(shot.GetData())); err == nil {
				imgW, imgH, haveDims = cfg.Width, cfg.Height, true
			}
		}
	}
	for _, node := range snap.GetAxTree() {
		// ax_tree 按契约即"精简可交互子树"，每个节点都是可交互节点，
		// 逐一要求 Ref 与 Box 齐备——缺任一则无法跨模态交叉印证。
		if node.GetRef() == nil {
			reasons = append(reasons, fmt.Sprintf("interactive ax node %q missing element ref", node.GetName()))
		}
		box := node.GetBox()
		if box == nil {
			reasons = append(reasons, fmt.Sprintf("interactive ax node %q missing bounding box", node.GetName()))
			continue
		}
		// Box 与截图同一 DPR 坐标系（契约 BoundingBox 注释），可直接与
		// 解码出的像素尺寸比较。
		if haveDims && (box.GetX() < 0 || box.GetY() < 0 ||
			box.GetX()+box.GetWidth() > float64(imgW) ||
			box.GetY()+box.GetHeight() > float64(imgH)) {
			reasons = append(reasons, fmt.Sprintf("interactive ax node %q box exceeds screenshot bounds", node.GetName()))
		}
	}
	return reasons
}

func channelListContains(list []browsernode.SnapshotChannel, ch browsernode.SnapshotChannel) bool {
	for _, c := range list {
		if c == ch {
			return true
		}
	}
	return false
}

func channelSet(list []browsernode.SnapshotChannel) map[browsernode.SnapshotChannel]bool {
	set := make(map[browsernode.SnapshotChannel]bool, len(list))
	for _, ch := range list {
		set[ch] = true
	}
	return set
}
