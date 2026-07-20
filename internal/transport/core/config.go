package core

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

// RuntimeConfig 是 praxis.config `runtime` 段解析后的强类型配置。
// 整段省略是合法状态：返回全默认值、不报错（对齐 daemon/cognition 段的缺省语义）。
type RuntimeConfig struct {
	Pool      PoolConfig
	Recovery  RecoveryConfig
	Guardrail GuardrailConfig
	Proxy     ProxyConfig
	Profile   ProfileConfig
	Driver    DriverConfig
}

// DriverConfig 是 `runtime.driver` 子段（browser-transport-runtime-wiring
// design D4）：承载真实 BrowserNode 驱动的装配参数。默认 Enabled=false 等价
// 无驱动空池（守 I-6）：daemon 照常启动、探索/回放诚实失败，与未接入驱动前
// 逐字一致。仅当显式 Enabled=true 才拉起真实驱动子进程。
//
// I-1：本结构只承载"如何定位并拉起一个外部驱动进程"，不引用任何具体驱动
// 实现库；kind 是驱动种类选择器（首档 "cdp" = driver-cdp），未来接入其它档
// 只增 kind 分支，运行时抽象不变。
type DriverConfig struct {
	// Enabled 是驱动总开关。false（默认）= 无驱动空池（I-6 合法形态）。
	Enabled bool
	// Kind 是驱动种类，默认 "cdp"（T2 driver-cdp）。可扩展点：新档只加分支。
	Kind string
	// VenvPython 是驱动子进程的 venv python 解释器路径（driver-cdp 定位方式：
	// <driver>/.venv/bin/python，经 `python -m driver_cdp --uds <path>` 拉起）。
	VenvPython string
	// Command 是备选定位方式：直接给出驱动可执行文件路径（与 VenvPython 二选一）。
	Command string
	// Args 是拉起驱动子进程时的附加参数（监督器会在其后追加 --uds <path>）。
	Args []string
	// ChromePath 透传给驱动作为 PRAXIS_CHROME_PATH，指向本机真实 Chrome。
	ChromePath string
	// TierMap 是可选 tier→driver kind 映射；当前仅接受等价声明 T2: cdp，
	// 其它档位/驱动尚未装配，启动期拒绝，避免接受实际不会生效的配置。
	TierMap map[string]string
}

// DefaultDriverKind 是缺省驱动种类（首档 T2 driver-cdp）。
const DefaultDriverKind = "cdp"

// DriverLocated 报告是否至少给出一个驱动定位字段；二者互斥由 Validate 守护。
func (d DriverConfig) DriverLocated() bool {
	return d.VenvPython != "" || d.Command != ""
}

// Validate 校验单独构造的 DriverConfig。除 RuntimeConfig 启动解析外，进程监督器
// 的公开构造器也调用此入口，避免程序化调用绕过定位互斥与 tier_map 约束。
func (d DriverConfig) Validate() error {
	return errors.Join(d.validate()...)
}

// PoolConfig 是会话池配置（session-pool spec「Parked 会话池的 LRU + TTL 管理」）。
type PoolConfig struct {
	MaxIdle     int           // Parked 池容量上限，触及即 LRU 淘汰
	ParkedTTL   time.Duration // 单个 Parked 会话的 TTL，达到即回收关闭
	WarmReuse   bool          // 是否启用暖复用（关闭则一律冷启动）
	IdleTimeout time.Duration // Ready 会话空闲多久进入 Draining
}

// RecoveryConfig 是崩溃恢复配置（browser-lifecycle spec「崩溃恢复与检查点续跑」）。
type RecoveryConfig struct {
	MaxRetries int // 重建重试上限，超限转 Failed
}

// GuardrailConfig 是按域并发/速率护栏配置（session-pool spec「按域并发与速率护栏」）。
// 未在 Domains 显式列出的域使用 Default* 值。
type GuardrailConfig struct {
	DefaultConcurrency int
	DefaultRatePerSec  float64
	Domains            map[string]DomainGuardrail
}

// DomainGuardrail 是单个域的护栏覆盖值；0 值表示沿用默认。
type DomainGuardrail struct {
	Concurrency int
	RatePerSec  float64
}

// For 返回目标域生效的护栏值：显式配置优先，缺省回退到 Default*。
func (g GuardrailConfig) For(domain string) DomainGuardrail {
	res := DomainGuardrail{Concurrency: g.DefaultConcurrency, RatePerSec: g.DefaultRatePerSec}
	if d, ok := g.Domains[domain]; ok {
		if d.Concurrency > 0 {
			res.Concurrency = d.Concurrency
		}
		if d.RatePerSec > 0 {
			res.RatePerSec = d.RatePerSec
		}
	}
	return res
}

// ProxyConfig 是可选代理出口配置（session-pool spec「可选代理出口编排（本地优先）」）。
// 默认 Enabled=false（本地直连最一致，03 §7）；仅策略/声誉风险触发时启用。
type ProxyConfig struct {
	Enabled bool
}

// ProfileConfig 是 Identity Profile 库配置（profile spec）。
type ProfileConfig struct {
	// StateBaseDir 是一身份一持久化状态目录的父目录；空时由实现按临时目录派生。
	StateBaseDir string
	// RotationThreshold 是单身份使用次数阈值：达到后从候选集轮换（0 表示不轮换）。
	RotationThreshold int
	// CandidateSeeds 是轮换候选身份集（seed 列表）；为空时不轮换。
	CandidateSeeds []string
}

// 内置默认值（tasks.md 1.3：有默认值、缺省不报错）。
const (
	DefaultMaxIdle            = 8
	DefaultParkedTTL          = 5 * time.Minute
	DefaultWarmReuse          = true
	DefaultIdleTimeout        = 2 * time.Minute
	DefaultRecoveryMaxRetries = 3
	DefaultConcurrency        = 4
	DefaultRatePerSec         = 0.0 // 0 表示不限速
)

// DefaultRuntimeConfig 返回全默认运行时配置。
func DefaultRuntimeConfig() RuntimeConfig {
	return RuntimeConfig{
		Pool: PoolConfig{
			MaxIdle:     DefaultMaxIdle,
			ParkedTTL:   DefaultParkedTTL,
			WarmReuse:   DefaultWarmReuse,
			IdleTimeout: DefaultIdleTimeout,
		},
		Recovery:  RecoveryConfig{MaxRetries: DefaultRecoveryMaxRetries},
		Guardrail: GuardrailConfig{DefaultConcurrency: DefaultConcurrency, DefaultRatePerSec: DefaultRatePerSec, Domains: map[string]DomainGuardrail{}},
		Proxy:     ProxyConfig{Enabled: false},
		Profile:   ProfileConfig{RotationThreshold: 0},
		Driver:    DriverConfig{Enabled: false, Kind: DefaultDriverKind},
	}
}

// runtime 段合法 key：与 internal/config 的 KnownFields(true) 风格一致，
// 未知 key 一律报错，防止拼写错误被静默吞掉。
const (
	cfgKeyPool      = "pool"
	cfgKeyRecovery  = "recovery"
	cfgKeyGuardrail = "guardrail"
	cfgKeyProxy     = "proxy"
	cfgKeyProfile   = "profile"
	cfgKeyDriver    = "driver"
)

// ParseRuntimeConfig 把 internal/config 的宽松占位段（map[string]any）解析为
// 强类型 RuntimeConfig。raw 为 nil/空返回全默认（缺省不报错）；解析错误聚合返回
// 且信息含字段路径，让用户一次修完所有问题（对齐 cognition.ParseConfig 风格）。
func ParseRuntimeConfig(raw map[string]any) (RuntimeConfig, error) {
	cfg := DefaultRuntimeConfig()
	if len(raw) == 0 {
		return cfg, nil
	}

	var errs []error
	for _, key := range sortedKeys(raw) {
		val := raw[key]
		switch key {
		case cfgKeyPool:
			errs = append(errs, parsePool(val, &cfg.Pool)...)
		case cfgKeyRecovery:
			errs = append(errs, parseRecovery(val, &cfg.Recovery)...)
		case cfgKeyGuardrail:
			errs = append(errs, parseGuardrail(val, &cfg.Guardrail)...)
		case cfgKeyProxy:
			errs = append(errs, parseProxy(val, &cfg.Proxy)...)
		case cfgKeyProfile:
			errs = append(errs, parseProfile(val, &cfg.Profile)...)
		case cfgKeyDriver:
			errs = append(errs, parseDriver(val, &cfg.Driver)...)
		default:
			errs = append(errs, fmt.Errorf("runtime.%s: 未知 key", key))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return RuntimeConfig{}, err
	}
	if err := cfg.Validate(); err != nil {
		return RuntimeConfig{}, err
	}
	return cfg, nil
}

func parsePool(val any, out *PoolConfig) []error {
	m, err := cfgMap(val, "runtime.pool")
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, key := range sortedKeys(m) {
		path := "runtime.pool." + key
		switch key {
		case "max_idle":
			if n, err := cfgInt(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.MaxIdle = n
			}
		case "ttl":
			if d, err := cfgDuration(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.ParkedTTL = d
			}
		case "warm_reuse":
			if b, err := cfgBool(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.WarmReuse = b
			}
		case "idle_timeout":
			if d, err := cfgDuration(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.IdleTimeout = d
			}
		default:
			errs = append(errs, fmt.Errorf("%s: 未知 key", path))
		}
	}
	return errs
}

func parseRecovery(val any, out *RecoveryConfig) []error {
	m, err := cfgMap(val, "runtime.recovery")
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, key := range sortedKeys(m) {
		path := "runtime.recovery." + key
		switch key {
		case "max_retries":
			if n, err := cfgInt(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.MaxRetries = n
			}
		default:
			errs = append(errs, fmt.Errorf("%s: 未知 key", path))
		}
	}
	return errs
}

func parseGuardrail(val any, out *GuardrailConfig) []error {
	m, err := cfgMap(val, "runtime.guardrail")
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, key := range sortedKeys(m) {
		path := "runtime.guardrail." + key
		switch key {
		case "default_concurrency":
			if n, err := cfgInt(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.DefaultConcurrency = n
			}
		case "default_rate":
			if r, err := cfgFloat(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.DefaultRatePerSec = r
			}
		case "domains":
			domains, es := parseDomains(m[key])
			errs = append(errs, es...)
			if len(es) == 0 {
				out.Domains = domains
			}
		default:
			errs = append(errs, fmt.Errorf("%s: 未知 key", path))
		}
	}
	return errs
}

func parseDomains(val any) (map[string]DomainGuardrail, []error) {
	table, err := cfgMap(val, "runtime.guardrail.domains")
	if err != nil {
		return nil, []error{err}
	}
	var errs []error
	domains := make(map[string]DomainGuardrail, len(table))
	for _, name := range sortedKeys(table) {
		path := "runtime.guardrail.domains." + name
		entry, err := cfgMap(table[name], path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var dg DomainGuardrail
		for _, key := range sortedKeys(entry) {
			epath := path + "." + key
			switch key {
			case "concurrency":
				if n, err := cfgInt(entry[key], epath); err != nil {
					errs = append(errs, err)
				} else {
					dg.Concurrency = n
				}
			case "rate":
				if r, err := cfgFloat(entry[key], epath); err != nil {
					errs = append(errs, err)
				} else {
					dg.RatePerSec = r
				}
			default:
				errs = append(errs, fmt.Errorf("%s: 未知 key", epath))
			}
		}
		domains[name] = dg
	}
	return domains, errs
}

func parseProfile(val any, out *ProfileConfig) []error {
	m, err := cfgMap(val, "runtime.profile")
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, key := range sortedKeys(m) {
		path := "runtime.profile." + key
		switch key {
		case "state_base_dir":
			if s, err := cfgString(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.StateBaseDir = s
			}
		case "rotation_threshold":
			if n, err := cfgInt(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.RotationThreshold = n
			}
		case "candidate_seeds":
			if seeds, err := cfgStringSlice(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.CandidateSeeds = seeds
			}
		default:
			errs = append(errs, fmt.Errorf("%s: 未知 key", path))
		}
	}
	return errs
}

func parseProxy(val any, out *ProxyConfig) []error {
	m, err := cfgMap(val, "runtime.proxy")
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, key := range sortedKeys(m) {
		path := "runtime.proxy." + key
		switch key {
		case "enabled":
			if b, err := cfgBool(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.Enabled = b
			}
		default:
			errs = append(errs, fmt.Errorf("%s: 未知 key", path))
		}
	}
	return errs
}

// parseDriver 解析 `runtime.driver` 子段。缺省（整段省略）保持 DefaultDriverConfig
// 的 Enabled=false/Kind=cdp（无驱动空池，I-6）。
func parseDriver(val any, out *DriverConfig) []error {
	m, err := cfgMap(val, "runtime.driver")
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, key := range sortedKeys(m) {
		path := "runtime.driver." + key
		switch key {
		case "enabled":
			if b, err := cfgBool(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.Enabled = b
			}
		case "kind":
			if s, err := cfgString(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.Kind = s
			}
		case "venv_python":
			if s, err := cfgString(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.VenvPython = s
			}
		case "command":
			if s, err := cfgString(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.Command = s
			}
		case "args":
			if a, err := cfgStringSlice(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.Args = a
			}
		case "chrome_path":
			if s, err := cfgString(m[key], path); err != nil {
				errs = append(errs, err)
			} else {
				out.ChromePath = s
			}
		case "tier_map":
			tm, es := parseTierMap(m[key])
			errs = append(errs, es...)
			if len(es) == 0 {
				out.TierMap = tm
			}
		default:
			errs = append(errs, fmt.Errorf("%s: 未知 key", path))
		}
	}
	return errs
}

// parseTierMap 解析 tier→driver kind 映射（yaml mapping of string→string）。
func parseTierMap(val any) (map[string]string, []error) {
	table, err := cfgMap(val, "runtime.driver.tier_map")
	if err != nil {
		return nil, []error{err}
	}
	var errs []error
	tm := make(map[string]string, len(table))
	for _, name := range sortedKeys(table) {
		path := "runtime.driver.tier_map." + name
		if s, err := cfgString(table[name], path); err != nil {
			errs = append(errs, err)
		} else {
			tm[name] = s
		}
	}
	return tm, errs
}

// Validate 逐项校验并聚合全部错误（errors.Join 风格）。
func (c RuntimeConfig) Validate() error {
	var errs []error
	if c.Pool.MaxIdle < 0 {
		errs = append(errs, fmt.Errorf("runtime.pool.max_idle: 不得为负，当前 %d", c.Pool.MaxIdle))
	}
	if c.Pool.ParkedTTL < 0 {
		errs = append(errs, fmt.Errorf("runtime.pool.ttl: 不得为负，当前 %s", c.Pool.ParkedTTL))
	}
	if c.Pool.IdleTimeout < 0 {
		errs = append(errs, fmt.Errorf("runtime.pool.idle_timeout: 不得为负，当前 %s", c.Pool.IdleTimeout))
	}
	if c.Recovery.MaxRetries < 0 {
		errs = append(errs, fmt.Errorf("runtime.recovery.max_retries: 不得为负，当前 %d", c.Recovery.MaxRetries))
	}
	if c.Guardrail.DefaultConcurrency < 0 {
		errs = append(errs, fmt.Errorf("runtime.guardrail.default_concurrency: 不得为负，当前 %d", c.Guardrail.DefaultConcurrency))
	}
	if c.Guardrail.DefaultRatePerSec < 0 {
		errs = append(errs, fmt.Errorf("runtime.guardrail.default_rate: 不得为负，当前 %g", c.Guardrail.DefaultRatePerSec))
	}
	for _, name := range sortedDomainKeys(c.Guardrail.Domains) {
		dg := c.Guardrail.Domains[name]
		if dg.Concurrency < 0 {
			errs = append(errs, fmt.Errorf("runtime.guardrail.domains.%s.concurrency: 不得为负，当前 %d", name, dg.Concurrency))
		}
		if dg.RatePerSec < 0 {
			errs = append(errs, fmt.Errorf("runtime.guardrail.domains.%s.rate: 不得为负，当前 %g", name, dg.RatePerSec))
		}
	}
	if c.Profile.RotationThreshold < 0 {
		errs = append(errs, fmt.Errorf("runtime.profile.rotation_threshold: 不得为负，当前 %d", c.Profile.RotationThreshold))
	}
	errs = append(errs, c.Driver.validate()...)
	return errors.Join(errs...)
}

// validate 校验驱动子段（browser-transport-runtime-wiring spec「非法驱动配置
// 启动期失败」）：定位方式始终互斥；tier_map 只接受当前实际消费能力 T2→cdp；
// 启用驱动时定位字段必须齐备、kind 必须受支持。校验发生在启动期，不留到运行期。
func (d DriverConfig) validate() []error {
	var errs []error
	if d.VenvPython != "" && d.Command != "" {
		errs = append(errs, errors.New("runtime.driver: venv_python 与 command 互斥，只能配置其中一个"))
	}
	if len(d.TierMap) > 0 {
		keys := make([]string, 0, len(d.TierMap))
		for tier := range d.TierMap {
			keys = append(keys, tier)
		}
		sort.Strings(keys)
		for _, tier := range keys {
			kind := d.TierMap[tier]
			if tier != "T2" {
				errs = append(errs, fmt.Errorf("runtime.driver.tier_map.%s: 当前仅允许 T2: %s", tier, DefaultDriverKind))
				continue
			}
			if kind != DefaultDriverKind {
				errs = append(errs, fmt.Errorf("runtime.driver.tier_map.T2: 当前仅允许 %q，实际 %q", DefaultDriverKind, kind))
			}
		}
	}
	if !d.Enabled {
		return errs
	}
	if !d.DriverLocated() {
		errs = append(errs, errors.New("runtime.driver: enabled=true 但缺少驱动定位字段（需给出 venv_python 或 command 之一）"))
	}
	kind := d.Kind
	if kind == "" {
		kind = DefaultDriverKind
	}
	if kind != DefaultDriverKind {
		errs = append(errs, fmt.Errorf("runtime.driver.kind: 暂不支持的驱动种类 %q（当前仅 %q）", kind, DefaultDriverKind))
	}
	return errs
}

// ---- 宽松占位段类型断言助手：错误信息统一含字段路径 ----

func cfgBool(v any, path string) (bool, error) {
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("%s: 必须是布尔值，实际为 %T", path, v)
	}
	return b, nil
}

func cfgString(v any, path string) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s: 必须是字符串，实际为 %T", path, v)
	}
	return s, nil
}

// cfgStringSlice 接受 yaml 字符串数组（yaml.v3 解码为 []any）。
func cfgStringSlice(v any, path string) ([]string, error) {
	items, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: 必须是字符串数组，实际为 %T", path, v)
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%s[%d]: 必须是字符串，实际为 %T", path, i, item)
		}
		out = append(out, s)
	}
	return out, nil
}

// cfgInt 只接受整数：yaml.v3 对整数字面量产出 int（超范围时 int64/uint64）。
func cfgInt(v any, path string) (int, error) {
	switch n := v.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	default:
		return 0, fmt.Errorf("%s: 必须是整数，实际为 %T", path, v)
	}
}

// cfgFloat 接受整数或浮点：速率可写成 10 或 10.5。
func cfgFloat(v any, path string) (float64, error) {
	switch n := v.(type) {
	case float64:
		return n, nil
	case int:
		return float64(n), nil
	case int64:
		return float64(n), nil
	default:
		return 0, fmt.Errorf("%s: 必须是数字，实际为 %T", path, v)
	}
}

// cfgDuration 接受人类可读时长字符串（如 "5m"），与 daemon.shutdown_timeout 一致。
func cfgDuration(v any, path string) (time.Duration, error) {
	s, ok := v.(string)
	if !ok {
		return 0, fmt.Errorf("%s: 时长必须是字符串（如 \"5m\"），实际为 %T", path, v)
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%s: 非法时长 %q: %w", path, s, err)
	}
	return d, nil
}

func cfgMap(v any, path string) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: 必须是映射（yaml mapping），实际为 %T", path, v)
	}
	return m, nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedDomainKeys(m map[string]DomainGuardrail) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
