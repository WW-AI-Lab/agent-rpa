// config.go 把 config 透传的 observability 宽松段解析为强类型 Options
// （tasks 6.1/6.2，config spec MODIFIED：per-section schema 归本 capability）。
// 未知 key 与非法取值在启动期快速失败（tasks 8.9），缺省/空段返回全默认
// （守 I-6：未配置是合法状态）。
package observability

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

// ParseOptions 解析 observability 配置段。raw 为 nil/空返回 DefaultOptions；
// 解析错误聚合返回且信息含字段路径（对齐 runtime/cognition 段的既定风格）。
func ParseOptions(raw map[string]any) (Options, error) {
	opts := DefaultOptions()
	if len(raw) == 0 {
		return opts, nil
	}

	var errs []error
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		val := raw[key]
		path := "observability." + key
		switch key {
		case "heal_frequency_window":
			setDuration(val, path, &opts.HealFrequencyWindow, &errs)
		case "heal_frequency_threshold":
			setFloat(val, path, &opts.HealFrequencyThreshold, &errs)
		case "heal_frequency_min_events":
			setInt(val, path, &opts.HealFrequencyMinEvents, &errs)
		case "tier_escalation_window":
			setDuration(val, path, &opts.TierEscalationWindow, &errs)
		case "tier_escalation_threshold":
			setInt(val, path, &opts.TierEscalationThreshold, &errs)
		case "trust_review_threshold":
			setFloat(val, path, &opts.TrustReviewThreshold, &errs)
		case "artifact_retention":
			setDuration(val, path, &opts.ArtifactRetention, &errs)
		case "artifact_max_total_bytes":
			var n int
			setInt(val, path, &n, &errs)
			opts.ArtifactMaxTotalBytes = int64(n)
		case "artifact_max_total_files":
			setInt(val, path, &opts.ArtifactMaxTotalFiles, &errs)
		default:
			errs = append(errs, fmt.Errorf("%s: 未知 key", path))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return Options{}, err
	}
	if err := validateOptions(opts); err != nil {
		return Options{}, err
	}
	return opts, nil
}

// validateOptions 逐项校验并聚合全部错误：负值/越界属误配，启动期快速失败
// 而非静默回退默认（design Risks：误配静默弱化护栏）。
func validateOptions(o Options) error {
	var errs []error
	if o.HealFrequencyWindow < 0 {
		errs = append(errs, fmt.Errorf("observability.heal_frequency_window: 不得为负，当前 %s", o.HealFrequencyWindow))
	}
	if o.HealFrequencyThreshold < 0 {
		errs = append(errs, fmt.Errorf("observability.heal_frequency_threshold: 不得为负，当前 %g", o.HealFrequencyThreshold))
	}
	if o.HealFrequencyMinEvents < 0 {
		errs = append(errs, fmt.Errorf("observability.heal_frequency_min_events: 不得为负，当前 %d", o.HealFrequencyMinEvents))
	}
	if o.TierEscalationWindow < 0 {
		errs = append(errs, fmt.Errorf("observability.tier_escalation_window: 不得为负，当前 %s", o.TierEscalationWindow))
	}
	if o.TierEscalationThreshold < 0 {
		errs = append(errs, fmt.Errorf("observability.tier_escalation_threshold: 不得为负，当前 %d", o.TierEscalationThreshold))
	}
	if o.TrustReviewThreshold < 0 || o.TrustReviewThreshold > 1 {
		errs = append(errs, fmt.Errorf("observability.trust_review_threshold: 须在 [0,1]，当前 %g", o.TrustReviewThreshold))
	}
	if o.ArtifactRetention < 0 {
		errs = append(errs, fmt.Errorf("observability.artifact_retention: 不得为负，当前 %s", o.ArtifactRetention))
	}
	if o.ArtifactMaxTotalBytes < 0 {
		errs = append(errs, fmt.Errorf("observability.artifact_max_total_bytes: 不得为负，当前 %d", o.ArtifactMaxTotalBytes))
	}
	if o.ArtifactMaxTotalFiles < 0 {
		errs = append(errs, fmt.Errorf("observability.artifact_max_total_files: 不得为负，当前 %d", o.ArtifactMaxTotalFiles))
	}
	return errors.Join(errs...)
}

// ---- 宽松段类型断言助手（yaml.v3 解码形态）----

func setDuration(v any, path string, out *time.Duration, errs *[]error) {
	s, ok := v.(string)
	if !ok {
		*errs = append(*errs, fmt.Errorf("%s: 时长必须是字符串（如 \"24h\"），实际为 %T", path, v))
		return
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		*errs = append(*errs, fmt.Errorf("%s: 非法时长 %q: %w", path, s, err))
		return
	}
	*out = d
}

func setInt(v any, path string, out *int, errs *[]error) {
	switch n := v.(type) {
	case int:
		*out = n
	case int64:
		*out = int(n)
	default:
		*errs = append(*errs, fmt.Errorf("%s: 必须是整数，实际为 %T", path, v))
	}
}

func setFloat(v any, path string, out *float64, errs *[]error) {
	switch n := v.(type) {
	case float64:
		*out = n
	case int:
		*out = float64(n)
	case int64:
		*out = float64(n)
	default:
		*errs = append(*errs, fmt.Errorf("%s: 必须是数字，实际为 %T", path, v))
	}
}
