package main

import (
	"io"
	"log/slog"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
)

// TestAssembleWebAPIDisabledNeedsNoGovernance 验证回滚开关先于任何 Web
// 数据源装配检查生效；关闭 adapter 不要求删除 SQLite，也不改变其它组件。
func TestAssembleWebAPIDisabledNeedsNoGovernance(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters = map[string]any{"web": map[string]any{"enabled": false}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler, err := assembleWebAPI(cfg, nil, nil, nil, logger)
	if err != nil || handler != nil {
		t.Fatalf("disabled assembleWebAPI = (%v, %v), want (nil, nil)", handler, err)
	}
}
