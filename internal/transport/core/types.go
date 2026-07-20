// Package core 是浏览器运行时（browser-lifecycle / session-pool / profile）的
// 叶子基础包：它只承载被三个能力切片共享的契约面——BrowserNode port 接口、
// 会话生命周期状态机、运行时配置、跨切片交接接口与 in-memory 契约桩 FakeNode。
//
// 设计意图（design.md 决策 1/3 + tasks.md 5.3）：本包不 import 任何切片包，
// 因此 profile/lifecycle/pool 三切片都只依赖本包定义的接口、互不依赖，可独立
// 编译与并行实现；具体装配由 internal/transport 的 Component 完成。
//
// I-1：本包用领域类型镜像 BrowserNode 契约的最小子集，运行时逻辑绝不 import
// 生成的 gRPC stub；proto↔领域类型的适配放在 internal/transport 的客户端适配层，
// 使"换驱动只需换适配层、生命周期/池代码零改动"这一可替换性得到结构保证。
package core

// Tier 是隐身阶梯档位，在领域层镜像 browsernode.Tier（T0–T3）。
// 用独立领域类型而非直接复用 proto 枚举，隔离运行时对生成物的依赖（I-1）。
type Tier int

const (
	TierUnspecified Tier = iota
	TierT0               // TLS-HTTP，无浏览器进程
	TierT1               // Patchright
	TierT2               // 裸 CDP
	TierT3               // 极限（代理编排）
)

// Compatible 报告一个已存在会话的档位（have）是否可被期望档位（want）复用。
// 暖复用要求"同身份 + 兼容档位"（session-pool spec）；本函数是 stealth-ladder-tiers
// 兑现的降档兼容规则（spec stealth-ladder「档位降档兼容规则」、design D6）：
//   - 期望未指定（Unspecified）时视为任意兼容（保持既有语义）；
//   - 一个更高或同档的已存在会话可服务更低或同档的期望请求（降档兼容，高档
//     能力覆盖低档需求），即 have >= want；
//   - 一个更低档会话 MUST NOT 服务更高档请求（低档能力不足以承载高档 gate）。
//
// 档位枚举按隐身强度单调递增（TierT0<TierT1<TierT2<TierT3），故"更高档"即枚举值
// 更大；降档兼容以整型序比较表达。语义属阶梯（哪档覆盖哪档），session-pool 只消费
// 本规则、其"同身份且兼容档位"requirement 文本不变。
func (want Tier) Compatible(have Tier) bool {
	if want == TierUnspecified {
		return true
	}
	return have >= want
}

// IdentitySpec 是身份来源标识，镜像 browsernode.IdentitySpec：一个逻辑身份 =
// 一个持久化 Profile，指纹/行为从 (profile, seed) 派生（I-3），本类型只承载来源。
type IdentitySpec struct {
	Profile string // 例：mac-m4-chrome-stable
	Seed    string // 例：identity-A
}

// Geo 是地理一致性约束面：时区/语言/国家。Warming 自检门用它与出口 IP 地理
// 对齐判定（I-3），profile 轮换时也用它保证"身份地理 == 出口地理"。
type Geo struct {
	Timezone string // 例：America/Los_Angeles
	Language string // 例：en-US
	Country  string // 例：US
}

// Consistent 报告两个 Geo 是否一致（空字段视为未约束、自动兼容）。
func (g Geo) Consistent(other Geo) bool {
	if g.Country != "" && other.Country != "" && g.Country != other.Country {
		return false
	}
	if g.Timezone != "" && other.Timezone != "" && g.Timezone != other.Timezone {
		return false
	}
	if g.Language != "" && other.Language != "" && g.Language != other.Language {
		return false
	}
	return true
}

// ProxySpec 是可选代理出口声明，镜像 browsernode.ProxySpec。
// 凭据绝不入 URL 明文，只经 CredentialSecretRef 的 %vault:...% 占位引用（I-5）。
type ProxySpec struct {
	URL                 string
	CredentialSecretRef string
	Geo                 Geo // 出口地理，作为自检门的一致性约束
}

// SessionHandle 是驱动分配并拥有的不透明会话句柄；运行时只持有不解析。
type SessionHandle struct {
	ID string
}

// PageRef 是驱动分配并拥有的不透明页面句柄。零值表示会话尚未产生或尚未
// 观测到当前页面（例如刚完成 LaunchSession、尚未 Navigate）。
type PageRef struct {
	ID string
}

// Caps 是驱动能力声明的最小子集（运行时据 SupportedTiers 做档位决策）。
type Caps struct {
	SupportedTiers []Tier
	JSExecution    bool
}

// CoherenceReport 镜像 browsernode.CoherenceReport：Warming 自检门据此判定是否
// 允许投用（I-3）。字段与契约一致，语义解读集中在 lifecycle 的自检门。
type CoherenceReport struct {
	Coherent       bool     // 指纹面是否自洽
	WebdriverTrace bool     // 是否检出 navigator.webdriver 痕迹
	HeadlessTrace  bool     // 是否检出 HeadlessChrome 痕迹
	GeoConsistent  bool     // 地理是否与出口一致
	Notes          []string // 附加诊断
}

// StateRef 是 SaveState 返回的持久化状态引用，只含不透明路径、不含明文机密（I-5）。
type StateRef struct {
	Path string
}

// Checkpoint 是崩溃恢复的续跑来源（browser-lifecycle spec「崩溃恢复与检查点续跑」）。
// 其具体载体/粒度由 replay-interpreter-zero-token 定义，运行时只消费这些引用：
// 从持久化状态 + 最近 URL + 进度引用续跑，而非从技能起点重跑。
// 机密只经 StateRef 的占位引用，Checkpoint 本身不承载任何明文凭据（I-5）。
type Checkpoint struct {
	URL      string   // 崩溃时的当前 URL
	State    StateRef // 持久化 cookies/localStorage 引用
	Progress string   // 回放进度引用（不透明，由解释器拥有）
}

// Identity 是 profile 库解析出的具体身份：稳定的 (profile, seed) + 地理约束 +
// 该身份专属的持久化状态目录（一身份一目录，跨身份隔离，profile spec）。
type Identity struct {
	Spec     IdentitySpec
	Geo      Geo
	StateDir string // 该身份专属的用户数据/cookies/localStorage 目录
}

// IdentityRequest 是向 profile 库申请身份的入参（session-pool 调度时构造）。
type IdentityRequest struct {
	Domain   string // 目标域，用于按域轮换/护栏归属
	Identity string // 可选：显式指定的逻辑身份（seed）
	Profile  string // 可选：显式指定的 profile；缺省按宿主 OS 匹配
	ProxyGeo *Geo   // 可选：使用代理出口时的出口地理，身份地理须与之一致（I-3）
}
