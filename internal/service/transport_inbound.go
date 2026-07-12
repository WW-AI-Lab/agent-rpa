// transport_inbound.go 实现 inbound MCP/gRPC/REST 的远程承载演进
// （tasks 2.3，spec「inbound 接口远程承载演进」，design D11）：远程暴露
// 复用 config 既有的 daemon.allow_remote 开关，并强制叠加 mTLS——无 mTLS
// 不得对任何非 loopback 面暴露，校验在启动期快速失败，进程不以不安全
// 形态运行。默认（loopback）行为与本 change 引入前一致。
//
// 本切片只提供校验与承载叠加两个纯函数，工具语义单源不变：inbound 的
// 语义层（internal/mcpserver 等）零改动，装配层（tasks 5.2）在监听点
// 之外套用本文件产物。
package service

import (
	"crypto/tls"
	"fmt"
	"net"
	"strings"
)

// ValidateInbound 校验 inbound 监听地址与远程承载配置的一致性（启动期门）：
//   - loopback 地址一律放行（默认行为不变，spec「默认仍仅监听 loopback」）；
//   - 非 loopback 且未显式 daemon.allow_remote → 拒绝；
//   - 非 loopback 且 allow_remote，但未开启 service.remote_inbound 或未配齐
//     service.mtls → 包裹 ErrMTLSRequired 拒绝（spec「无 mTLS 不得远程暴露」）。
func ValidateInbound(listen string, allowRemote bool, s Settings) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("%w: inbound listen %q 不是合法的 host:port: %v", ErrInvalidConfig, listen, err)
	}
	if inboundLoopbackHost(host) {
		return nil
	}
	if !allowRemote {
		return fmt.Errorf(
			"%w: inbound listen %q 不是 loopback 地址；如确需远程暴露，请显式设置 daemon.allow_remote: true",
			ErrInvalidConfig, listen)
	}
	if !s.RemoteInbound || !s.MTLS.Configured() {
		return fmt.Errorf(
			"%w: inbound listen %q 为非 loopback，必须开启 service.remote_inbound 并配置 service.mtls（ca_cert/cert/key 占位）",
			ErrMTLSRequired, listen)
	}
	return nil
}

// inboundLoopbackHost 与 internal/config 的 isLoopbackHost 同一语义（该符号
// 未导出，此处自带等价判定）：localhost 与 loopback IP 放行；空 host（监听
// 全部接口）与非 IP 主机名一律按非 loopback 处理，走 allow_remote 显式放行。
func inboundLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// WrapInboundListener 给远程 inbound 的监听器叠加 mTLS 承载（tlsCfg 应为
// BuildServerTLS 产物：RequireAndVerifyClientCert 强制互验）。薄封装的取舍：
// 传输叠加发生在 listener 层、对上层 server（MCP/gRPC/REST）完全透明，
// 工具语义单源不变（不触碰 mcp-agent-interface 语义层）。
func WrapInboundListener(ln net.Listener, tlsCfg *tls.Config) net.Listener {
	return tls.NewListener(ln, tlsCfg)
}
