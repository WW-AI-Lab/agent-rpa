package webapi

import (
	"fmt"
	"time"
)

type Config struct {
	Enabled            bool
	Authority          string
	JSONBodyLimit      int64
	UploadLimit        int64
	CSRFTokenTTL       time.Duration
	UploadTimeout      time.Duration
	ReportTTL          time.Duration
	ReportTotalLimit   int64
	ReportCleanupLimit int
}

func DefaultConfig() Config {
	return Config{
		Enabled:            true,
		JSONBodyLimit:      DefaultJSONBodyLimit,
		UploadLimit:        32 << 20,
		CSRFTokenTTL:       15 * time.Minute,
		UploadTimeout:      30 * time.Second,
		ReportTTL:          24 * time.Hour,
		ReportTotalLimit:   64 << 20,
		ReportCleanupLimit: 128,
	}
}

// ParseConfig 只消费 adapters.web 宽松段；缺省启用本地管理面。远程授权不
// 在本 change 范围，authority 始终由 daemon listen 注入而非配置回显。
func ParseConfig(adapters map[string]any, authority string) (Config, error) {
	cfg := DefaultConfig()
	cfg.Authority = authority
	raw, ok := adapters["web"]
	if !ok {
		return cfg, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return Config{}, fmt.Errorf("adapters.web 必须为映射")
	}
	for key, value := range m {
		switch key {
		case "enabled":
			v, ok := value.(bool)
			if !ok {
				return Config{}, fmt.Errorf("adapters.web.enabled 必须为 bool")
			}
			cfg.Enabled = v
		case "json_body_limit":
			n, ok := integer(value)
			if !ok || n <= 0 {
				return Config{}, fmt.Errorf("adapters.web.json_body_limit 必须为正整数")
			}
			cfg.JSONBodyLimit = n
		case "upload_limit":
			n, ok := integer(value)
			if !ok || n <= 0 {
				return Config{}, fmt.Errorf("adapters.web.upload_limit 必须为正整数")
			}
			cfg.UploadLimit = n
		case "report_ttl_seconds":
			n, ok := integer(value)
			if !ok || n <= 0 {
				return Config{}, fmt.Errorf("adapters.web.report_ttl_seconds 必须为正整数")
			}
			cfg.ReportTTL = time.Duration(n) * time.Second
		case "report_total_limit":
			n, ok := integer(value)
			if !ok || n <= 0 {
				return Config{}, fmt.Errorf("adapters.web.report_total_limit 必须为正整数")
			}
			cfg.ReportTotalLimit = n
		case "report_cleanup_limit":
			n, ok := integer(value)
			if !ok || n <= 0 || n > 10000 {
				return Config{}, fmt.Errorf("adapters.web.report_cleanup_limit 必须为 1..10000")
			}
			cfg.ReportCleanupLimit = int(n)
		default:
			return Config{}, fmt.Errorf("adapters.web.%s 是未知字段", key)
		}
	}
	return cfg, nil
}

func integer(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), float64(int64(v)) == v
	default:
		return 0, false
	}
}
