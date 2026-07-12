// transport_inbound_test.go 覆盖 tasks 2.3 的三组 scenario（spec「inbound
// 接口远程承载演进」）：远程需 allow_remote+mTLS、无 mTLS 拒绝远程、默认
// loopback 放行。PKI/resolver 辅助件复用 transport_mtls_test.go（同包），
// 本文件符号带 inbound 前缀避免与并行切片撞名。
package service

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// TestValidateInboundLoopbackAllowedByDefault 是 scenario「默认仍仅监听
// loopback」：loopback 面无须 allow_remote/mTLS 一律放行，默认行为与本
// change 引入前一致。
func TestValidateInboundLoopbackAllowedByDefault(t *testing.T) {
	for _, listen := range []string{"127.0.0.1:4317", "localhost:8080", "[::1]:9000"} {
		if err := ValidateInbound(listen, false, Settings{}); err != nil {
			t.Errorf("loopback %q 必须默认放行: %v", listen, err)
		}
	}
}

// TestValidateInboundRemoteRequiresAllowRemoteAndMTLS 覆盖非 loopback 面的
// 启动期门：未 allow_remote 拒绝；allow_remote 但缺 service.remote_inbound
// 或 service.mtls 时包裹 ErrMTLSRequired 拒绝（进程不以不安全形态运行）；
// 三者齐备放行。
func TestValidateInboundRemoteRequiresAllowRemoteAndMTLS(t *testing.T) {
	ready := Settings{RemoteInbound: true, MTLS: mtlsServerSettings()}

	cases := []struct {
		name        string
		listen      string
		allowRemote bool
		settings    Settings
		wantErr     error // nil = 放行
	}{
		{"未 allow_remote 拒绝远程", "0.0.0.0:8443", false, ready, ErrInvalidConfig},
		{"allow_remote 但无 mTLS", "0.0.0.0:8443", true, Settings{RemoteInbound: true}, ErrMTLSRequired},
		{"allow_remote 但未开 remote_inbound", "0.0.0.0:8443", true, Settings{MTLS: mtlsServerSettings()}, ErrMTLSRequired},
		{"非 IP 主机名同样按远程处理", "praxis.internal:8443", true, Settings{}, ErrMTLSRequired},
		{"allow_remote + remote_inbound + mTLS 齐备放行", "0.0.0.0:8443", true, ready, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateInbound(tc.listen, tc.allowRemote, tc.settings)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("齐备配置必须放行: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("want errors.Is(err, %v), got %v", tc.wantErr, err)
			}
		})
	}
}

// TestWrapInboundListenerEnforcesClientCert 是 scenario「远程 inbound 需
// allow_remote 叠加 mTLS」的承载侧：ValidateInbound 齐备放行后，经
// WrapInboundListener 承载的 HTTP server 强制客户端证书——无证书 client
// 被拒、有证书 client 成功，语义层（handler）对承载零感知。
func TestWrapInboundListenerEnforcesClientCert(t *testing.T) {
	pki := mtlsNewTestPKI(t)
	resolver := mtlsResolver(pki)
	ctx := context.Background()

	settings := Settings{RemoteInbound: true, MTLS: mtlsServerSettings()}
	if err := ValidateInbound("0.0.0.0:8443", true, settings); err != nil {
		t.Fatalf("allow_remote+remote_inbound+mTLS 齐备时 ValidateInbound 必须放行: %v", err)
	}

	serverCfg, err := BuildServerTLS(ctx, settings.MTLS, resolver)
	if err != nil {
		t.Fatalf("BuildServerTLS: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	const inboundBody = "inbound-ok"
	httpSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, inboundBody)
	})}
	go func() { _ = httpSrv.Serve(WrapInboundListener(ln, serverCfg)) }()
	t.Cleanup(func() { _ = httpSrv.Close() })

	url := "https://" + ln.Addr().String() + "/"
	clientCfg, err := BuildClientTLS(ctx, mtlsClientSettings(), resolver)
	if err != nil {
		t.Fatalf("BuildClientTLS: %v", err)
	}

	t.Run("无证书 client 被拒", func(t *testing.T) {
		noCert := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: clientCfg.RootCAs}
		httpClient := &http.Client{
			Transport: &http.Transport{TLSClientConfig: noCert},
			Timeout:   10 * time.Second,
		}
		resp, err := httpClient.Get(url)
		if err == nil {
			resp.Body.Close()
			t.Fatalf("无客户端证书的请求必须被 mTLS 拒绝，却收到响应 %s", resp.Status)
		}
	})

	t.Run("有证书 client 成功", func(t *testing.T) {
		httpClient := &http.Client{
			Transport: &http.Transport{TLSClientConfig: clientCfg},
			Timeout:   10 * time.Second,
		}
		resp, err := httpClient.Get(url)
		if err != nil {
			t.Fatalf("持有效证书的请求必须成功: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("读取响应失败: %v", err)
		}
		if resp.StatusCode != http.StatusOK || string(body) != inboundBody {
			t.Fatalf("want 200 %q, got %s %q", inboundBody, resp.Status, body)
		}
	})
}
