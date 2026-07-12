// dial_uds_test.go 覆盖 tasks 2.1 的 UDS 承载侧：本地默认承载（"unix:"+path
// + insecure creds，与 drivers/cdp harness 既有形态一致）经 NewUDSDialer
// 可调通契约方法，且 client 契约面恰好 14 方法（守 I-1）。
package transport

import (
	"context"
	"reflect"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// TestUDSDialerServesContractMethods 断言：真实 gRPC server 挂在 unix socket
// listener（无 TLS，形态与现状一致）时，UDS dialer 返回的契约 client 能走通
// 会话生命周期核心方法。
func TestUDSDialerServesContractMethods(t *testing.T) {
	socketPath := udsTestSocketPath(t)
	startFakeOnListener(t, mustListenUnix(t, socketPath))

	client := dialForTest(t, NewUDSDialer(socketPath))
	callCoreContractMethods(t, client)
}

// TestBrowserNodeClientExposesExactly14Methods 是 I-1 的静态守护：两种承载
// 返回的是同一 BrowserNodeClient 契约面，方法数恰为 14、不增不减
// （spec「服务化承载切换契约不变」）。
func TestBrowserNodeClientExposesExactly14Methods(t *testing.T) {
	const want = 14
	got := reflect.TypeOf((*browsernode.BrowserNodeClient)(nil)).Elem().NumMethod()
	if got != want {
		t.Fatalf("BrowserNodeClient 契约面必须恰好 %d 方法（守 I-1），got %d", want, got)
	}
}

// callCoreContractMethods 走通 Capabilities → LaunchSession → SelfCheck →
// CloseSession：覆盖能力协商与会话生命周期两端，是承载可用性的最小闭环
// （契约语义的完整断言归 mtls_contract_test.go 的套件复用）。
func callCoreContractMethods(t *testing.T, client browsernode.BrowserNodeClient) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	capsResp, err := client.Capabilities(ctx, &browsernode.CapabilitiesRequest{})
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	if capsResp.GetCaps() == nil || len(capsResp.GetCaps().GetSupportedTiers()) == 0 {
		t.Fatalf("Capabilities 必须返回非空 Caps 与 SupportedTiers，got %v", capsResp.GetCaps())
	}

	launchResp, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: "dial-test-profile", Seed: "dial-test-seed"},
		Tier:     browsernode.Tier_TIER_T0,
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	session := launchResp.GetSession()
	if session.GetId() == "" {
		t.Fatalf("LaunchSession 必须返回非空 session 句柄")
	}

	selfCheckResp, err := client.SelfCheck(ctx, &browsernode.SelfCheckRequest{Session: session})
	if err != nil {
		t.Fatalf("SelfCheck: %v", err)
	}
	if selfCheckResp.GetReport() == nil {
		t.Fatalf("SelfCheck 必须返回非空 CoherenceReport")
	}

	if _, err := client.CloseSession(ctx, &browsernode.CloseSessionRequest{Session: session}); err != nil {
		t.Fatalf("CloseSession: %v", err)
	}
}
