package fake

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// NewHarness 以进程内 bufconn 起一个真实 gRPC server 并返回已连接的 client，
// 签名兼容 contracttest.NewHarness。默认挂载声明 T0 语义的 fake（既有行为）。
//
// 特意走标准 gRPC client/server 而非直接调用 Server 方法：让请求/响应经过
// 真实 protobuf 序列化路径，后续 I-5 断言才能在线路层捕获"机密是否过边界"。
func NewHarness(t *testing.T) browsernode.BrowserNodeClient {
	return newHarnessWithServer(t, NewServer())
}

// HarnessForTier 返回一个挂载指定档位 fake 的契约测试 harness 工厂
// （stealth-ladder-tiers 2.4-2.6）：让同一契约套件对 T0/T1/T2/T3 各档运行，
// 证明四档满足同套契约测试可替换（守 I-1）。
func HarnessForTier(tier browsernode.Tier) func(t *testing.T) browsernode.BrowserNodeClient {
	return func(t *testing.T) browsernode.BrowserNodeClient {
		return newHarnessWithServer(t, NewServerForTier(tier))
	}
}

func newHarnessWithServer(t *testing.T, server *Server) browsernode.BrowserNodeClient {
	t.Helper()

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	browsernode.RegisterBrowserNodeServer(srv, server)

	go func() {
		// Serve 在 GracefulStop 后返回 nil；bufconn 关闭产生的错误在清理期无害。
		_ = srv.Serve(lis)
	}()

	conn, err := grpc.NewClient(
		"passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial bufconn: %v", err)
	}

	t.Cleanup(func() {
		_ = conn.Close()
		srv.GracefulStop()
		_ = lis.Close()
	})

	return browsernode.NewBrowserNodeClient(conn)
}
