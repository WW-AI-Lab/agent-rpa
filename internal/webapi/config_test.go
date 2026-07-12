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

func TestParseConfigRejectsUnknownAndInvalidValues(t *testing.T) {
	for _, adapters := range []map[string]any{
		{"web": "yes"},
		{"web": map[string]any{"enabled": "yes"}},
		{"web": map[string]any{"unknown": true}},
		{"web": map[string]any{"upload_limit": 0}},
	} {
		if _, err := ParseConfig(adapters, "127.0.0.1:7420"); err == nil {
			t.Fatalf("expected error for %#v", adapters)
		}
	}
}
