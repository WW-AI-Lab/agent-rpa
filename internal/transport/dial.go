// dial.go 冻结控制面 BrowserNode 客户端的承载抽象（service-mode tasks 1.2，
// design D2）：UDS dialer 与 mTLS+TCP dialer 实现同一 DialFunc 签名——
// 承载可替换、契约不变（守 I-1）。上层（orchestrator 的 NodeDialer 接缝）
// 按同一函数形态消费，不感知承载形态。
//
// 具体承载实现（UDS / mTLS+TCP）见 dial_uds.go / dial_mtls.go（tasks 2.1/2.2）。
package transport

import (
	"context"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// DialFunc 建立到一台执行节点 BrowserNode 服务的 gRPC 连接，返回契约
// client 与释放函数。与 orchestrator.NodeDialer 同底层类型，可直接赋值。
type DialFunc func(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error)
