//go:build integration

package cdp_test

import (
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/api/proto/contracttest"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/cdp"
)

// TestDriverCDPSatisfiesContract 是 I-1 在异种语言驱动上的验收点：
// 同一套实现无关的契约套件不改一行，换 harness 即把被测对象从 in-memory
// fake 换成 Python driver-cdp 子进程。带 integration tag 是因为它需要
// 本机 venv 与真实 Chrome，默认 go test ./... 不应拉起浏览器。
func TestDriverCDPSatisfiesContract(t *testing.T) {
	contracttest.RunContractSuite(t, cdp.NewHarness)
}
