// Package fingerprint 是指纹一致性引擎（Coherence Engine，蓝图 03 §4）：把单一
// 身份来源 (profile, seed) 关系型派生为一份跨面自洽、字节级稳定、地理对齐的
// FingerprintSpec，并定义供自检门/探针核对的自洽判据（Criteria）。
//
// 架构不变量：
//   - I-3（本包核心）：所有指纹面从单一 (profile, seed) 派生、以 OS 家族为单一
//     派生源向各面传播、绝不逐面随机、字节级稳定；同 profile 不同 seed 得不同但
//     各自自洽的指纹。派生是确定性纯函数——无随机源、无时间源、无 I/O。
//   - I-1：本包只 import internal/transport/core 领域类型与标准库，绝不 import 任何
//     具体驱动库、proto 生成 stub 或 LLM 包；派生结果经 BrowserNode 契约表达，
//     proto↔领域类型转换隔离在 internal/transport 适配层。
//   - I-5：FingerprintSpec 只承载可观测指纹面派生值，MUST NOT 含 cookies/localStorage/
//     凭据字段；派生输入仅身份标签 (profile, seed) 与 catalog 归属，绝不含机密。
//
// 与 behavior-synthesis 的边界（design D9）：指纹面与行为面从同一 seed 派生但落在
// 互不重叠的 sub-seed 命名空间；本包定义并拥有指纹面命名空间（namespaceFingerprint），
// 行为参数（hand/tremor/wpm/scrollStyle）不属本包。
package fingerprint

import (
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// OSFamily 是指纹派生的单一 OS 家族源（I-3）：UA/UA-CH、WebGL/ANGLE、platform 等
// 家族面全部从它传播，使"Mac UA 必配 Mac WebGL"这类关系在结构上恒成立、跨面矛盾
// 不可能被派生出来。取值集合与 driver-cdp selfcheck 探针的家族识别一致。
type OSFamily string

const (
	FamilyMacOS   OSFamily = "macOS"
	FamilyWindows OSFamily = "Windows"
	FamilyLinux   OSFamily = "Linux"
)

// BrandVersion 是 UA-CH brands / fullVersionList 的一项（brand + 版本）。
type BrandVersion struct {
	Brand   string
	Version string
}

// UAClientHints 是 UA-CH 高熵提示面（navigator.userAgentData + Sec-CH-UA 请求头
// 同源产出，逐字段一致，避免头/JS 面矛盾）。全部字段自单一 OS 家族源与家族版本
// 基线派生，MUST NOT 逐面独立取值。
type UAClientHints struct {
	Platform          string         // Sec-CH-UA-Platform，如 "macOS"
	PlatformVersion   string         // Sec-CH-UA-Platform-Version，如 "14.5.0"
	Architecture      string         // Sec-CH-UA-Arch，如 "arm"
	Bitness           string         // Sec-CH-UA-Bitness，如 "64"
	Model             string         // Sec-CH-UA-Model，桌面通常为空
	Mobile            bool           // Sec-CH-UA-Mobile，桌面恒 false
	NavigatorPlatform string         // navigator.platform，如 "MacIntel"
	Brands            []BrandVersion // 低熵 brands（major version）
	FullVersionList   []BrandVersion // 高熵 fullVersionList（完整版本）
}

// WebGLParams 是 WebGL / ANGLE renderer 面（家族真实值，受 OS 家族源约束）。
type WebGLParams struct {
	Vendor           string // WebGL VENDOR
	Renderer         string // WebGL RENDERER
	UnmaskedVendor   string // WEBGL_debug_renderer_info UNMASKED_VENDOR_WEBGL
	UnmaskedRenderer string // WEBGL_debug_renderer_info UNMASKED_RENDERER_WEBGL
}

// CanvasNoise 是 canvas 噪声参数（逐身份差异面）：自 sub-seed 确定性派生、幅度落
// 家族内人类可信范围的包内常量。同身份恒定（字节级稳定），不同 seed 有别（分离
// 声誉）。噪声是"逐身份差异"而非"自洽项"，自洽判据不校验噪声本身。
type CanvasNoise struct {
	Seed    uint64 // 供驱动做确定性像素扰动的种子
	OffsetR int    // 各通道像素偏移（家族内可信小幅）
	OffsetG int
	OffsetB int
}

// AudioNoise 是 AudioContext 噪声参数（逐身份差异面），语义同 CanvasNoise。
type AudioNoise struct {
	Seed      uint64  // 供驱动做确定性增益扰动的种子
	GainDelta float64 // 增益扰动量级（家族内可信小幅）
}

// ScreenParams 是 screen / DPR 面（逐 seed 在家族候选内选取，不翻转家族）。
type ScreenParams struct {
	Width            int
	Height           int
	AvailWidth       int
	AvailHeight      int
	ColorDepth       int
	DevicePixelRatio float64
}

// GeoSource 标注地理面的来源，供自检 notes 与审计消费（非机密）。
type GeoSource string

const (
	GeoSourceBaseline       GeoSource = "baseline"        // 无出口，用画像基线地理
	GeoSourceProxyCorrected GeoSource = "proxy-corrected" // 有出口且可调和，向出口校正
)

// GeoProfile 是时区/语言/navigator 地理面（自画像基线派生，带出口时向出口校正）。
// Mismatch 标注"画像固定地理与出口不可调和"——不是错误而是可判定条件，交 Warming
// 自检门以 GeoMismatch 拒启（复用既有 RejectReason，不新增拒启原因，design D5）。
type GeoProfile struct {
	Timezone string
	Language string
	Country  string
	Source   GeoSource
	Mismatch bool
}

// FingerprintSpec 是从 (profile, seed)（+ 可选出口地理）确定性派生的完整指纹（I-3）。
// 它只承载可观测指纹面派生值——MUST NOT 含 cookies/localStorage/凭据（I-5，机密身份
// 资产只经 profile.StateDir 与 Vault 治理）。同输入恒得同输出，无需持久化/缓存。
type FingerprintSpec struct {
	OSFamily      OSFamily      // 单一 OS 家族源（各家族面从此传播）
	UserAgent     string        // 完整 User-Agent 字符串
	ClientHints   UAClientHints // UA-CH 高熵提示（与 UA 同源一致）
	WebGL         WebGLParams   // WebGL / ANGLE renderer
	Canvas        CanvasNoise   // canvas 噪声参数
	Audio         AudioNoise    // audio 噪声参数
	Screen        ScreenParams  // screen / DPR
	Fonts         []string      // 字体子集（家族内可信）
	Geo           GeoProfile    // 时区/语言/navigator 地理
	ChromeVersion string        // 家族版本基线（锚定 catalog，Chrome 升级=catalog 版本更新）
}

// Observed 是"探针在页面内观测到的指纹面"，作为自洽判据 Criteria 的输入。
// 字段对应 stealth-selfcheck 探针可读取的可观测面（navigator/WebGL/地理）。
// 判据据此判定跨面自洽——它是派生规则的对偶（什么组合算自洽，design D7）。
type Observed struct {
	UserAgent         string    // navigator.userAgent
	UAPlatform        string    // navigator.userAgentData.platform
	NavigatorPlatform string    // navigator.platform
	WebGLVendor       string    // UNMASKED_VENDOR_WEBGL（可空）
	WebGLRenderer     string    // UNMASKED_RENDERER_WEBGL
	Timezone          string    // Intl.DateTimeFormat().resolvedOptions().timeZone
	Language          string    // navigator.language
	Country           string    // 观测/推断的地理国家（可空）
	ExitGeo           *core.Geo // 可选：会话出口地理，供地理一致性核对（geo_consistent）
}

// DeriveError 是派生失败的结构化错误——仅可能因"输入身份非法"（如空 profile）产生，
// 由适配层按启动失败处理。派生本身无 I/O、无超时/取消面，不产生其它运行期错误。
type DeriveError struct {
	Reason string
}

func (e *DeriveError) Error() string {
	return fmt.Sprintf("指纹派生失败：%s", e.Reason)
}

// Engine 是指纹一致性引擎实例：持有不可变的家族画像目录（版本化基线）。
// 引擎无共享可变状态，天然并发安全；重建实例（NewEngine）对同一输入产出字节级
// 一致的结果（守 I-3 跨"进程重启"稳定）。
type Engine struct {
	templates map[string]familyTemplate
}

// NewEngine 构造指纹引擎，装载内置家族画像目录。
func NewEngine() *Engine {
	return &Engine{templates: builtinTemplates()}
}
