package daemon

import (
	"fmt"
	"io"
	"log/slog"
	"os"
)

// 日志格式与级别的合法取值（spec：结构化日志要求 text|json 与 debug|info|warn|error）。
const (
	LogFormatText = "text"
	LogFormatJSON = "json"
)

// NewLogger 构建 daemon 全局根 logger。只依赖 log/slog——design.md 明确拒绝
// 引入 zap/zerolog 等日志框架。format/level 已由 config 层校验，这里仍返回
// 错误而非 panic，保证该函数可被独立复用与单测。
// w 为 nil 时写 stdout。组件名字段由调用方通过 logger.With("component", name) 附加。
func NewLogger(w io.Writer, format, level string) (*slog.Logger, error) {
	if w == nil {
		w = os.Stdout
	}
	lvl, err := parseLogLevel(level)
	if err != nil {
		return nil, err
	}
	opts := &slog.HandlerOptions{Level: lvl}
	var handler slog.Handler
	switch format {
	case LogFormatJSON:
		handler = slog.NewJSONHandler(w, opts)
	case LogFormatText:
		handler = slog.NewTextHandler(w, opts)
	default:
		return nil, fmt.Errorf("unknown log format %q (want %s|%s)", format, LogFormatText, LogFormatJSON)
	}
	return slog.New(handler), nil
}

func parseLogLevel(level string) (slog.Level, error) {
	switch level {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown log level %q (want debug|info|warn|error)", level)
	}
}
