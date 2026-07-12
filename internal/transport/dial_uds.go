// dial_uds.go 实现 DialFunc 的本地 UDS 承载（tasks 2.1，design D2）：
// 与既有 drivers/cdp harness 的 "unix:"+path + insecure creds 拨号形态
// 逐字一致——`service` 段缺省时本地承载行为不变（spec「缺省仍本地 UDS 承载」）。
// UDS 上不加 TLS 是刻意取舍：socket 由文件系统权限保护、通信不出宿主，
// 与现状语义一致；mTLS 只属于跨宿主的 TCP 承载（dial_mtls.go）。
package transport

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// NewUDSDialer 返回经 Unix domain socket 连接执行节点 BrowserNode 服务的
// DialFunc。ctx 参数不参与建连：grpc.NewClient 是惰性建连，真实连接在首个
// RPC 时按该 RPC 的 ctx 建立，DialFunc 签名里的 ctx 留给未来需要阻塞式
// 建连的承载。
func NewUDSDialer(socketPath string) DialFunc {
	return func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
		conn, err := grpc.NewClient(
			"unix:"+socketPath,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
		if err != nil {
			return nil, nil, err
		}
		return browsernode.NewBrowserNodeClient(conn), conn.Close, nil
	}
}
