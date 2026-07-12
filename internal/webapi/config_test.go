package webapi

import "testing"

func TestParseConfigDefaultsAndDisable(t *testing.T) {
	cfg, err := ParseConfig(nil, "127.0.0.1:7420")
	if err != nil || !cfg.Enabled || cfg.Authority != "127.0.0.1:7420" {
		t.Fatalf("default config = %#v, %v", cfg, err)
	}
	cfg, err = ParseConfig(map[string]any{"web": map[string]any{"enabled": false}}, "127.0.0.1:7420")
	if err != nil || cfg.Enabled {
		t.Fatalf("disabled config = %#v, %v", cfg, err)
	}
}

func TestParseConfigReportBounds(t *testing.T) {
	cfg, err := ParseConfig(map[string]any{"web": map[string]any{
		"report_ttl_seconds": 3600, "report_total_limit": 1024, "report_cleanup_limit": 8,
	}}, "127.0.0.1:7420")
	if err != nil || cfg.ReportTTL.Hours() != 1 || cfg.ReportTotalLimit != 1024 || cfg.ReportCleanupLimit != 8 {
		t.Fatalf("report config = %#v, %v", cfg, err)
	}
}

func TestParseConfigRejectsUnknownAndInvalidValues(t *testing.T) {
	for _, adapters := range []map[string]any{
		{"web": "yes"},
		{"web": map[string]any{"enabled": "yes"}},
		{"web": map[string]any{"unknown": true}},
		{"web": map[string]any{"upload_limit": 0}},
		{"web": map[string]any{"report_ttl_seconds": 0}},
		{"web": map[string]any{"report_total_limit": -1}},
		{"web": map[string]any{"report_cleanup_limit": 10001}},
	} {
		if _, err := ParseConfig(adapters, "127.0.0.1:7420"); err == nil {
			t.Fatalf("expected error for %#v", adapters)
		}
	}
}
