//go:build integration

package cdp_test

import (
	"sync"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/api/proto/contracttest"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/cdp"
)

// TestDriverCDPSatisfiesContract 是 I-1 在异种语言驱动上的验收点：
// 同一套实现无关的契约套件不改一行，换 harness 即把被测对象从 in-memory
// fake 换成 Python driver-cdp 子进程。带 integration tag 是因为它需要
// 本机 venv 与真实 Chrome，默认 go test ./... 不应拉起浏览器。
func TestDriverCDPSatisfiesContract(t *testing.T) {
	// 真实驱动进程由整套契约共享，避免每个子测试反复启动 Python gRPC server
	// 导致进程/UDS 抖动。各场景的 Chrome session 仍由通用契约夹具逐一关闭，
	// 所有实现继续运行完全相同的断言。
	var (
		once   sync.Once
		client browsernode.BrowserNodeClient
	)
	sharedHarness := func(_ *testing.T) browsernode.BrowserNodeClient {
		once.Do(func() { client = cdp.NewHarness(t) })
		return client
	}
	contracttest.RunContractSuite(t, sharedHarness)
}
