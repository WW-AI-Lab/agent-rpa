//go:build integration

package integration

import (
	"io"
	"log/slog"
)

// discardLogger 丢弃日志：集成测试关注运行时行为与不泄漏，不校验日志内容
// （结构化日志字段的断言在各切片单测与 test/invariants 中完成）。
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
