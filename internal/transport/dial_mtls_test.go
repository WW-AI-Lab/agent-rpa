// dial_mtls_test.go 覆盖 tasks 2.1 的 mTLS+TCP 承载侧：同一 fake BrowserNode
// 挂 TLS TCP listener（双向验证）时，NewMTLSDialer 返回的契约 client 与 UDS
// 承载走通完全相同的方法集（守 I-1：换承载不换契约）。
package transport

import (
	"crypto/tls"
	"testing"
)

func TestMTLSDialerServesContractMethods(t *testing.T) {
	pki := newMTLSTestPKI(t)
	ln := mustListenTCP(t)
	addr := ln.Addr().String()
	startFakeOnListener(t, tls.NewListener(ln, pki.server))

	client := dialForTest(t, NewMTLSDialer(addr, pki.client))
	callCoreContractMethods(t, client)
}
