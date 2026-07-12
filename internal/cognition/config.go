// config.go 落实 praxis.config cognition 段的强类型 schema、启动校验与
// 日志脱敏（tasks 3.1/3.2/3.3）。入口对接 internal/config 的 Config.Cognition
// 宽松占位段（map[string]any）；daemon main 的装配属 bootstrap-praxisd-skeleton
// 任务 4.2，待接入。本文件只复用冻结契约面的 DriverRef/AdapterConfig/
// AdapterTypes/SandboxIsolated/DefaultModel/HumanAdapterName，不重定义。
package cognition

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// CognitionSettings 是 cognition 段解析后的强类型设置。
// 零配置（整段省略）是一等公民状态：无驱动模式下 0 Token 回放/批量
// 不受影响，L2/L3 认知需求经 Fallback 升级人工（I-6）。
type CognitionSettings struct {
	// AttachedPreferCaller 为 true 时，在场 Agent 发起的 Run 的认知请求
	// 优先回给发起者（缺省 true，蓝图 10 §6）。
	AttachedPreferCaller bool
	// DefaultHealer 承接 detached 自愈类请求（relocate/repair_subflow/validate），
	// BudgetTokens 来自 yaml key budget_tokens_per_step。
	DefaultHealer DriverRef
	// DefaultExplorer 承接 detached 探索类请求（plan/decide_step/assist_crystallize），
	// BudgetTokens 来自 yaml key budget_tokens_per_run。
	DefaultExplorer DriverRef
	// Adapters 是命名适配器表；key 即注册名。
	Adapters map[string]AdapterConfig
	// Fallback 是无驱动/失败时的兜底路径，当前契约唯一取值 human。
	Fallback string
}

// cognition 段合法的 yaml key 集合。与 internal/config 的
// KnownFields(true) 风格一致：未知 key 一律报错，防止拼写错误被静默吞掉。
const (
	cfgKeyAttachedPreferCaller = "attached_prefer_caller"
	cfgKeyDefaultHealer        = "default_healer"
	cfgKeyDefaultExplorer      = "default_explorer"
	cfgKeyAdapters             = "adapters"
	cfgKeyFallback             = "fallback"
)

// defaultSettings 返回"无驱动"缺省设置。Model 预填 DefaultModel：
// 即使 Adapter 为空也保持缺省值语义统一，配置只覆盖显式给出的字段。
func defaultSettings() *CognitionSettings {
	return &CognitionSettings{
		AttachedPreferCaller: true,
		DefaultHealer:        DriverRef{Model: DefaultModel},
		DefaultExplorer:      DriverRef{Model: DefaultModel},
		Adapters:             map[string]AdapterConfig{},
		Fallback:             HumanAdapterName,
	}
}

// ParseConfig 把 Config.Cognition 宽松占位段解析为强类型设置。
// raw 为 nil 或空 map 时返回合法的无驱动缺省设置而非错误（I-6）。
// 解析错误聚合返回且信息含字段路径，让用户一次修完所有问题。
func ParseConfig(raw map[string]any) (*CognitionSettings, error) {
	s := defaultSettings()
	if len(raw) == 0 {
		return s, nil
	}

	var errs []error
	// map 遍历顺序不定，先排序 key 让错误输出可复现。
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		val := raw[key]
		switch key {
		case cfgKeyAttachedPreferCaller:
			b, err := cfgBool(val, "cognition."+cfgKeyAttachedPreferCaller)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			s.AttachedPreferCaller = b
		case cfgKeyDefaultHealer:
			ref, es := parseDriverRef(val, "cognition."+cfgKeyDefaultHealer, "budget_tokens_per_step")
			errs = append(errs, es...)
			if len(es) == 0 {
				s.DefaultHealer = ref
			}
		case cfgKeyDefaultExplorer:
			ref, es := parseDriverRef(val, "cognition."+cfgKeyDefaultExplorer, "budget_tokens_per_run")
			errs = append(errs, es...)
			if len(es) == 0 {
				s.DefaultExplorer = ref
			}
		case cfgKeyAdapters:
			adapters, es := parseAdapters(val)
			errs = append(errs, es...)
			if len(es) == 0 {
				s.Adapters = adapters
			}
		case cfgKeyFallback:
			str, err := cfgString(val, "cognition."+cfgKeyFallback)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			s.Fallback = str
		default:
			errs = append(errs, fmt.Errorf("cognition.%s: 未知 key", key))
		}
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return s, nil
}

// parseDriverRef 解析 default_healer / default_explorer 子段。
// budgetKey 由调用方指定：两类驱动的预算量级不同（per_step vs per_run），
// yaml key 不同但都落到 DriverRef.BudgetTokens。
func parseDriverRef(val any, path, budgetKey string) (DriverRef, []error) {
	ref := DriverRef{Model: DefaultModel}
	section, err := cfgMap(val, path)
	if err != nil {
		return ref, []error{err}
	}

	var errs []error
	keys := make([]string, 0, len(section))
	for k := range section {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		v := section[key]
		switch key {
		case "adapter":
			str, err := cfgString(v, path+".adapter")
			if err != nil {
				errs = append(errs, err)
				continue
			}
			ref.Adapter = str
		case "model":
			str, err := cfgString(v, path+".model")
			if err != nil {
				errs = append(errs, err)
				continue
			}
			ref.Model = str
		case budgetKey:
			n, err := cfgInt64(v, path+"."+budgetKey)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			ref.BudgetTokens = n
		default:
			errs = append(errs, fmt.Errorf("%s.%s: 未知 key", path, key))
		}
	}
	return ref, errs
}

// parseAdapters 解析 adapters 命名表。除 type/sandbox 外的标量字段
// 收进 Params 并统一转 string（冻结的 AdapterConfig.Params 是
// map[string]string）；非标量值报错而非静默丢弃。
func parseAdapters(val any) (map[string]AdapterConfig, []error) {
	table, err := cfgMap(val, "cognition."+cfgKeyAdapters)
	if err != nil {
		return nil, []error{err}
	}

	var errs []error
	adapters := make(map[string]AdapterConfig, len(table))
	names := make([]string, 0, len(table))
	for name := range table {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		path := "cognition.adapters." + name
		entry, err := cfgMap(table[name], path)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		ac := AdapterConfig{Name: name, Params: map[string]string{}}
		entryKeys := make([]string, 0, len(entry))
		for k := range entry {
			entryKeys = append(entryKeys, k)
		}
		sort.Strings(entryKeys)

		for _, key := range entryKeys {
			v := entry[key]
			switch key {
			case "type":
				str, err := cfgString(v, path+".type")
				if err != nil {
					errs = append(errs, err)
					continue
				}
				ac.Type = AdapterType(str)
			case "sandbox":
				str, err := cfgString(v, path+".sandbox")
				if err != nil {
					errs = append(errs, err)
					continue
				}
				ac.Sandbox = str
			default:
				str, err := cfgScalarString(v, path+"."+key)
				if err != nil {
					errs = append(errs, err)
					continue
				}
				ac.Params[key] = str
			}
		}
		adapters[name] = ac
	}
	return adapters, errs
}

// Validate 逐项校验并聚合全部错误（与 internal/config Validate 的
// errors.Join 风格一致）。校验在启动期完成，避免运行期才暴露配置问题。
func (s *CognitionSettings) Validate() error {
	var errs []error

	names := make([]string, 0, len(s.Adapters))
	for name := range s.Adapters {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		ac := s.Adapters[name]
		path := "cognition.adapters." + name

		if !slices.Contains(AdapterTypes, ac.Type) {
			errs = append(errs, fmt.Errorf(
				"%s.type: 非法取值 %q，合法取值为 %s",
				path, string(ac.Type), joinAdapterTypes()))
		}
		if ac.Sandbox != "" && ac.Sandbox != SandboxIsolated {
			errs = append(errs, fmt.Errorf(
				"%s.sandbox: 非法取值 %q，当前唯一合法取值为 %q",
				path, ac.Sandbox, SandboxIsolated))
		}

		paramKeys := make([]string, 0, len(ac.Params))
		for k := range ac.Params {
			paramKeys = append(paramKeys, k)
		}
		sort.Strings(paramKeys)
		for _, k := range paramKeys {
			// 机密字段拒载（I-5）：错误信息只报字段路径，绝不回显值本身，
			// 防止校验错误日志成为泄漏通道。
			if isSecretParamKey(k) && !isVaultRef(ac.Params[k]) {
				errs = append(errs, fmt.Errorf(
					"%s.%s: 疑似明文机密，机密只允许 %%vault:...%% 占位引用（值已隐去）",
					path, k))
			}
		}
	}

	errs = append(errs, s.validateDriverRef("cognition.default_healer", s.DefaultHealer)...)
	errs = append(errs, s.validateDriverRef("cognition.default_explorer", s.DefaultExplorer)...)

	if s.Fallback != HumanAdapterName {
		errs = append(errs, fmt.Errorf(
			"cognition.fallback: 非法取值 %q，当前契约唯一取值为 %q",
			s.Fallback, HumanAdapterName))
	}

	return errors.Join(errs...)
}

// validateDriverRef 校验默认驱动引用：悬空引用与 openclaw 安全约束
// （type: cli 未声明 sandbox: isolated 不得担任 detached 默认驱动，
// design 决策 5——安全约束必须在契约期冻结，不能留给 M5 实现自觉）。
func (s *CognitionSettings) validateDriverRef(path string, ref DriverRef) []error {
	if ref.Adapter == "" {
		return nil
	}
	ac, ok := s.Adapters[ref.Adapter]
	if !ok {
		return []error{fmt.Errorf(
			"%s.adapter: 引用的适配器 %q 未在 cognition.adapters 中定义",
			path, ref.Adapter)}
	}
	if ac.Type == AdapterCLI && ac.Sandbox != SandboxIsolated {
		return []error{fmt.Errorf(
			"%s.adapter: 适配器 %q 为 type: cli 但未声明 sandbox: %s，不得担任 detached 默认驱动",
			path, ref.Adapter, SandboxIsolated)}
	}
	// agent-driver-adapters task 5.2（design D4）：mcp-server-inbound 是
	// attached 专属——回调通道依赖发起 Agent 的在场会话，而 detached 默认
	// 驱动必须无会话依赖，配置期即拒绝而非留到运行期恒失败。
	if ac.Type == AdapterMCPServerInbound {
		return []error{fmt.Errorf(
			"%s.adapter: 适配器 %q 为 type: %s，attached 专属，不得担任 detached 默认驱动（detached 默认驱动不得依赖在场会话）",
			path, ref.Adapter, AdapterMCPServerInbound)}
	}
	return nil
}

// Redacted 返回可安全写入日志与 /statusz 的脱敏视图（I-5）：
// 机密 key 的值若是 %vault:...% 占位符则原样透传（占位符本身不含明文），
// 否则一律替换为 "***"——即使 Validate 已拒载明文，这里仍独立兜底，
// 保证任何实现路径都不可能把疑似明文机密写出。
func (s *CognitionSettings) Redacted() map[string]any {
	adapters := make(map[string]any, len(s.Adapters))
	for name, ac := range s.Adapters {
		params := make(map[string]string, len(ac.Params))
		for k, v := range ac.Params {
			if isSecretParamKey(k) && !isVaultRef(v) {
				params[k] = "***"
			} else {
				params[k] = v
			}
		}
		entry := map[string]any{"type": string(ac.Type)}
		if ac.Sandbox != "" {
			entry["sandbox"] = ac.Sandbox
		}
		if len(params) > 0 {
			entry["params"] = params
		}
		adapters[name] = entry
	}

	return map[string]any{
		cfgKeyAttachedPreferCaller: s.AttachedPreferCaller,
		cfgKeyDefaultHealer:        redactedDriverRef(s.DefaultHealer),
		cfgKeyDefaultExplorer:      redactedDriverRef(s.DefaultExplorer),
		cfgKeyAdapters:             adapters,
		cfgKeyFallback:             s.Fallback,
	}
}

func redactedDriverRef(ref DriverRef) map[string]any {
	return map[string]any{
		"adapter":       ref.Adapter,
		"model":         ref.Model,
		"budget_tokens": ref.BudgetTokens,
	}
}

// secretKeyMarkers 子串命中（大小写不敏感）即视为机密字段。
// 宁可误判非机密也不放过明文机密（api_key/auth_token/client_secret/
// password 等常见变体全部覆盖）。
var secretKeyMarkers = []string{"api_key", "token", "secret", "password"}

func isSecretParamKey(key string) bool {
	lower := strings.ToLower(key)
	for _, marker := range secretKeyMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// vaultRefPattern 匹配完整的 %vault:...% 占位符。要求整值匹配：
// 明文中混嵌占位符（如 "sk-xxx %vault:a%"）仍按明文拒载。
var vaultRefPattern = regexp.MustCompile(`^%vault:[^%]+%$`)

func isVaultRef(v string) bool { return vaultRefPattern.MatchString(v) }

func joinAdapterTypes() string {
	parts := make([]string, len(AdapterTypes))
	for i, t := range AdapterTypes {
		parts[i] = string(t)
	}
	return strings.Join(parts, "|")
}

// ---- 宽松占位段的类型断言助手：错误信息统一含字段路径 ----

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

// cfgInt64 只接受整数：yaml.v3 对整数字面量产出 int（超范围时 int64/uint64），
// 浮点与字符串一律报错，避免预算被静默截断。
func cfgInt64(v any, path string) (int64, error) {
	switch n := v.(type) {
	case int:
		return int64(n), nil
	case int64:
		return n, nil
	case uint64:
		if n > uint64(1<<63-1) {
			return 0, fmt.Errorf("%s: 整数超出 int64 范围", path)
		}
		return int64(n), nil
	default:
		return 0, fmt.Errorf("%s: 必须是整数，实际为 %T", path, v)
	}
}

func cfgMap(v any, path string) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: 必须是映射（yaml mapping），实际为 %T", path, v)
	}
	return m, nil
}

// cfgScalarString 把标量参数统一转 string 装进 AdapterConfig.Params。
// 冻结契约的 Params 是 map[string]string，列表/嵌套映射无法承载，
// 报错让用户改用标量表达（如 args 合并为一个字符串）。
func cfgScalarString(v any, path string) (string, error) {
	switch t := v.(type) {
	case string:
		return t, nil
	case bool:
		return strconv.FormatBool(t), nil
	case int:
		return strconv.Itoa(t), nil
	case int64:
		return strconv.FormatInt(t, 10), nil
	case uint64:
		return strconv.FormatUint(t, 10), nil
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64), nil
	default:
		return "", fmt.Errorf("%s: 参数值必须是标量（string/bool/数字），实际为 %T", path, v)
	}
}
