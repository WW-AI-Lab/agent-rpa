// dial_mtls.go 实现 DialFunc 的 mTLS+TCP 承载（tasks 2.1，design D2/D8）：
// 服务化模式下控制面↔执行节点这一跳把 UDS 换为 mTLS over TCP，客户端仍是
// 同一 BrowserNode 契约 stub——承载可替换、14 方法与领域类型零改动（守 I-1）。
//
// 本文件只消费调用方给定的 *tls.Config，不解引用任何证书占位：证书经
// %vault:...% 到 tls.Config 的构造归 internal/service（BuildClientTLS，守 I-5），
// internal/transport 不依赖 service 包，保持承载层与装配层的依赖方向单向。
package transport

import (
	"context"
	"crypto/tls"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// NewMTLSDialer 返回经 mTLS over TCP 连接远程执行节点 BrowserNode 服务的
// DialFunc。addr 为 host:port；tlsCfg 须携带 RootCAs（验节点证书链）与本端
// 客户端证书（供节点侧 RequireAndVerifyClientCert 互验，spec「mTLS 双向鉴权」）。
// 与 NewUDSDialer 同：grpc.NewClient 惰性建连，握手失败在首个 RPC 时以
// 连接错误暴露，节点不被接入。
func NewMTLSDialer(addr string, tlsCfg *tls.Config) DialFunc {
	return func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
		conn, err := grpc.NewClient(
			addr,
			grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)),
		)
		if err != nil {
			return nil, nil, err
		}
		return browsernode.NewBrowserNodeClient(conn), conn.Close, nil
	}
}
