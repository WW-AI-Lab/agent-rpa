package config

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
)

// Validate 逐项校验并聚合全部错误（spec：SHALL 逐项列出错误，不遇错即停），
// 让用户一次修完所有问题。
func (c *Config) Validate() error {
	var errs []error

	errs = append(errs, c.validateListen()...)

	if !slices.Contains(LogFormats, c.Daemon.Log.Format) {
		errs = append(errs, fmt.Errorf(
			"daemon.log.format: 非法取值 %q，合法取值为 %s",
			c.Daemon.Log.Format, strings.Join(LogFormats, "|")))
	}
	if !slices.Contains(LogLevels, c.Daemon.Log.Level) {
		errs = append(errs, fmt.Errorf(
			"daemon.log.level: 非法取值 %q，合法取值为 %s",
			c.Daemon.Log.Level, strings.Join(LogLevels, "|")))
	}
	if c.Daemon.ShutdownTimeout.Duration() <= 0 {
		errs = append(errs, fmt.Errorf(
			"daemon.shutdown_timeout: 必须为正时长，当前为 %s",
			c.Daemon.ShutdownTimeout.Duration()))
	}

	return errors.Join(errs...)
}

func (c *Config) validateListen() []error {
	host, port, err := net.SplitHostPort(c.Daemon.Listen)
	if err != nil {
		return []error{fmt.Errorf(
			"daemon.listen: %q 不是合法的 host:port: %w", c.Daemon.Listen, err)}
	}
	if port == "" {
		return []error{fmt.Errorf(
			"daemon.listen: %q 缺少端口", c.Daemon.Listen)}
	}
	// 安全边界归 config 校验拥有（design.md）：默认只允许 loopback，
	// 暴露到非 loopback 必须显式 allow_remote: true。
	if !isLoopbackHost(host) && !c.Daemon.AllowRemote {
		return []error{fmt.Errorf(
			"daemon.listen: %q 不是 loopback 地址；如确需对外监听，请显式设置 daemon.allow_remote: true",
			c.Daemon.Listen)}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	// 非 IP 的主机名与空 host（表示监听全部接口）都按非 loopback 处理，
	// 走 allow_remote 显式放行。
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
