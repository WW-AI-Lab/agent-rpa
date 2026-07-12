// transport_mtls_test.go 覆盖 tasks 2.2 的三组 scenario（spec「mTLS 双向鉴权
// 与证书只经 Vault」，守 I-5）：双向校验通过、无有效证书拒绝、证书只经占位
// 不落明文。证书全部在测试运行时用 crypto/x509+ecdsa 于内存自签生成、经
// map 型 fake SecretResolver 以 PEM 文本提供——不向仓库写任何 .pem/.key。
//
// 测试辅助符号一律带 mtls 前缀，避免与同包并行切片（node*/admit*/failover*）
// 撞名。
package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport"
)

// 占位引用固定为 spec 示例形态（%vault:cluster.node_cert% 同族），控制面与
// 节点两端各一套叶子证书引用、共享同一集群 CA 引用。
const (
	mtlsRefCA        = "%vault:cluster/ca_cert%"
	mtlsRefNodeCert  = "%vault:cluster/node_cert%"
	mtlsRefNodeKey   = "%vault:cluster/node_key%"
	mtlsRefPlaneCert = "%vault:cluster/cp_cert%"
	mtlsRefPlaneKey  = "%vault:cluster/cp_key%"
)

// TestMTLSMutualAuthEstablishesAndServes 是 scenario「双向证书校验通过」：
// BuildServerTLS/BuildClientTLS 产物配合 2.1 的 NewMTLSDialer，控制面 client
// 与节点 server 完成 mTLS 握手并调通契约 RPC。
func TestMTLSMutualAuthEstablishesAndServes(t *testing.T) {
	pki := mtlsNewTestPKI(t)
	resolver := mtlsResolver(pki)
	ctx := context.Background()

	serverCfg, err := BuildServerTLS(ctx, mtlsServerSettings(), resolver)
	if err != nil {
		t.Fatalf("BuildServerTLS: %v", err)
	}
	if serverCfg.ClientAuth != tls.RequireAndVerifyClientCert {
		t.Fatalf("BuildServerTLS 必须要求并校验客户端证书（双向鉴权），got %v", serverCfg.ClientAuth)
	}
	clientCfg, err := BuildClientTLS(ctx, mtlsClientSettings(), resolver)
	if err != nil {
		t.Fatalf("BuildClientTLS: %v", err)
	}

	addr := mtlsStartFakeNode(t, serverCfg)
	client, release, err := transport.NewMTLSDialer(addr, clientCfg)(ctx)
	if err != nil {
		t.Fatalf("NewMTLSDialer: %v", err)
	}
	t.Cleanup(func() { _ = release() })

	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := client.Capabilities(rpcCtx, &browsernode.CapabilitiesRequest{})
	if err != nil {
		t.Fatalf("mTLS 双向校验通过后 Capabilities 必须可调: %v", err)
	}
	if resp.GetCaps() == nil {
		t.Fatalf("Capabilities 必须返回非空 Caps")
	}
}

// TestMTLSRejectsInvalidPeers 是 scenario「无有效证书拒绝接入」：client 无证书、
// client 证书不被 server CA 信任、server 证书不被 client 信任，三种形态握手
// 都必须失败、连接被拒（RPC 报错，节点不接入）。
func TestMTLSRejectsInvalidPeers(t *testing.T) {
	pki := mtlsNewTestPKI(t)
	resolver := mtlsResolver(pki)
	ctx := context.Background()

	serverCfg, err := BuildServerTLS(ctx, mtlsServerSettings(), resolver)
	if err != nil {
		t.Fatalf("BuildServerTLS: %v", err)
	}
	addr := mtlsStartFakeNode(t, serverCfg)

	trustedCfg, err := BuildClientTLS(ctx, mtlsClientSettings(), resolver)
	if err != nil {
		t.Fatalf("BuildClientTLS: %v", err)
	}

	// 另一颗互不信任的 CA 及其叶子：模拟不受信对端。
	rogueCA, rogueCAKey, rogueCAPEM := mtlsGenCA(t, "svc-test-rogue-ca")
	rogueCertPEM, rogueKeyPEM := mtlsGenLeaf(t, rogueCA, rogueCAKey, "svc-test-rogue-peer")
	rogueLeaf, err := tls.X509KeyPair([]byte(rogueCertPEM), []byte(rogueKeyPEM))
	if err != nil {
		t.Fatalf("装配 rogue 叶子证书: %v", err)
	}
	roguePool := x509.NewCertPool()
	if !roguePool.AppendCertsFromPEM([]byte(rogueCAPEM)) {
		t.Fatalf("装配 rogue CA 池失败")
	}

	cases := []struct {
		name string
		cfg  *tls.Config
	}{
		{
			name: "client 无证书",
			cfg:  &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: trustedCfg.RootCAs},
		},
		{
			name: "client 证书不被 server CA 信任",
			cfg: &tls.Config{
				MinVersion:   tls.VersionTLS13,
				RootCAs:      trustedCfg.RootCAs,
				Certificates: []tls.Certificate{rogueLeaf},
			},
		},
		{
			name: "server 证书不被 client 信任",
			cfg: &tls.Config{
				MinVersion:   tls.VersionTLS13,
				RootCAs:      roguePool,
				Certificates: trustedCfg.Certificates,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, release, err := transport.NewMTLSDialer(addr, tc.cfg)(ctx)
			if err != nil {
				t.Fatalf("NewMTLSDialer 惰性建连不应在拨号期失败: %v", err)
			}
			t.Cleanup(func() { _ = release() })

			rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if _, err := client.Capabilities(rpcCtx, &browsernode.CapabilitiesRequest{}); err == nil {
				t.Fatalf("无有效证书的对端必须被拒绝，Capabilities 却成功")
			}
		})
	}
}

// TestMTLSCertsStayVaultRefsAndErrorsOmitPEM 是 scenario「证书只经占位引用
// 不落明文」：Settings 字段始终只见 %vault:...%；全部错误路径只引用占位、
// 绝不夹带 PEM 内容；构造出的 tls.Config 明文只驻内存。
func TestMTLSCertsStayVaultRefsAndErrorsOmitPEM(t *testing.T) {
	pki := mtlsNewTestPKI(t)
	ctx := context.Background()

	t.Run("未配置齐包裹 ErrInvalidConfig", func(t *testing.T) {
		if _, err := BuildClientTLS(ctx, MTLSSettings{CACert: mtlsRefCA}, mtlsFakeResolver{}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("缺 cert/key 必须包裹 ErrInvalidConfig, got %v", err)
		}
		if _, err := BuildServerTLS(ctx, MTLSSettings{}, mtlsFakeResolver{}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("空 MTLSSettings 必须包裹 ErrInvalidConfig, got %v", err)
		}
	})

	t.Run("解引用失败错误只引用占位", func(t *testing.T) {
		_, err := BuildClientTLS(ctx, mtlsClientSettings(), mtlsFakeResolver{})
		if err == nil {
			t.Fatalf("空 Vault 后端下装配必须失败")
		}
		mtlsAssertNoPEM(t, err.Error())
		if !strings.Contains(err.Error(), mtlsRefCA) {
			t.Errorf("错误信息应引用占位 %s 以定位问题字段: %v", mtlsRefCA, err)
		}
	})

	t.Run("CA 非法 PEM 错误只引用占位", func(t *testing.T) {
		r := mtlsResolver(pki)
		r[mtlsRefCA] = "this-is-not-pem"
		_, err := BuildClientTLS(ctx, mtlsClientSettings(), r)
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("非法 CA PEM 必须包裹 ErrInvalidConfig, got %v", err)
		}
		mtlsAssertNoPEM(t, err.Error())
		if !strings.Contains(err.Error(), mtlsRefCA) {
			t.Errorf("错误信息应引用占位 %s: %v", mtlsRefCA, err)
		}
	})

	t.Run("证书私钥错配错误只引用占位", func(t *testing.T) {
		// 有效 PEM 但键对错配：X509KeyPair 失败路径也不得回显 PEM。
		r := mtlsResolver(pki)
		r[mtlsRefPlaneKey] = pki.serverKeyPEM
		_, err := BuildClientTLS(ctx, mtlsClientSettings(), r)
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("证书/私钥错配必须包裹 ErrInvalidConfig, got %v", err)
		}
		mtlsAssertNoPEM(t, err.Error())
		if !strings.Contains(err.Error(), mtlsRefPlaneKey) {
			t.Errorf("错误信息应引用占位 %s: %v", mtlsRefPlaneKey, err)
		}
	})

	t.Run("Settings 保持占位且产物驻内存", func(t *testing.T) {
		settings := mtlsClientSettings()
		cfg, err := BuildClientTLS(ctx, settings, mtlsResolver(pki))
		if err != nil {
			t.Fatalf("BuildClientTLS: %v", err)
		}
		if len(cfg.Certificates) == 0 || cfg.RootCAs == nil {
			t.Fatalf("产物必须携带内存中的证书与 CA 池")
		}
		for _, ref := range []string{settings.CACert, settings.Cert, settings.Key} {
			if !IsVaultRef(ref) {
				t.Errorf("装配后 Settings 字段必须仍是 %%vault:...%% 占位, got %q", ref)
			}
		}
	})
}

// mtlsAssertNoPEM 断言消息不含任何 PEM 块标记（I-5 否定用例）。
func mtlsAssertNoPEM(t *testing.T, msg string) {
	t.Helper()
	for _, marker := range []string{"BEGIN CERTIFICATE", "BEGIN EC PRIVATE KEY", "BEGIN PRIVATE KEY"} {
		if strings.Contains(msg, marker) {
			t.Errorf("错误信息不得含 PEM 明文（发现 %q）: %s", marker, msg)
		}
	}
}

// ---------------------------------------------------------------------------
// 内存自签 PKI 与 fake Vault（transport_inbound_test.go 复用）
// ---------------------------------------------------------------------------

// mtlsFakeResolver 是 map 型 SecretResolver：键为 %vault:...% 占位、值为 PEM
// 文本，模拟 vault.Broker 的解引用语义（明文只在进程内存）。
type mtlsFakeResolver map[string]string

func (r mtlsFakeResolver) Resolve(_ context.Context, ref string) (string, error) {
	v, ok := r[ref]
	if !ok {
		return "", fmt.Errorf("vault: 引用 %s 无对应条目", ref)
	}
	return v, nil
}

// mtlsTestPKIPEM 持有一套集群 PKI 的 PEM 文本：同一 CA 下节点（server）与
// 控制面（client）各一张叶子证书。
type mtlsTestPKIPEM struct {
	caPEM         string
	serverCertPEM string
	serverKeyPEM  string
	clientCertPEM string
	clientKeyPEM  string
}

func mtlsNewTestPKI(t *testing.T) mtlsTestPKIPEM {
	t.Helper()
	caCert, caKey, caPEM := mtlsGenCA(t, "svc-test-cluster-ca")
	serverCert, serverKey := mtlsGenLeaf(t, caCert, caKey, "svc-test-node")
	clientCert, clientKey := mtlsGenLeaf(t, caCert, caKey, "svc-test-controlplane")
	return mtlsTestPKIPEM{
		caPEM:         caPEM,
		serverCertPEM: serverCert,
		serverKeyPEM:  serverKey,
		clientCertPEM: clientCert,
		clientKeyPEM:  clientKey,
	}
}

func mtlsResolver(p mtlsTestPKIPEM) mtlsFakeResolver {
	return mtlsFakeResolver{
		mtlsRefCA:        p.caPEM,
		mtlsRefNodeCert:  p.serverCertPEM,
		mtlsRefNodeKey:   p.serverKeyPEM,
		mtlsRefPlaneCert: p.clientCertPEM,
		mtlsRefPlaneKey:  p.clientKeyPEM,
	}
}

func mtlsServerSettings() MTLSSettings {
	return MTLSSettings{CACert: mtlsRefCA, Cert: mtlsRefNodeCert, Key: mtlsRefNodeKey}
}

func mtlsClientSettings() MTLSSettings {
	return MTLSSettings{CACert: mtlsRefCA, Cert: mtlsRefPlaneCert, Key: mtlsRefPlaneKey}
}

// mtlsStartFakeNode 用 BuildServerTLS 产物把 fake BrowserNode 挂上 mTLS TCP
// 承载（grpc.Creds 装配，gRPC 自动补 ALPN h2），返回节点地址。清理用 Stop
// 而非 GracefulStop：拒绝握手用例会留下未完成连接。
func mtlsStartFakeNode(t *testing.T, serverCfg *tls.Config) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverCfg)))
	browsernode.RegisterBrowserNodeServer(srv, fake.NewServer())
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Stop)
	return ln.Addr().String()
}

func mtlsGenCA(t *testing.T, cn string) (*x509.Certificate, *ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成 CA 私钥失败: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          mtlsGenSerial(t),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("自签 CA 证书失败: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("解析 CA 证书失败: %v", err)
	}
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return cert, key, caPEM
}

// mtlsGenLeaf 签发一张 server/client 双用途叶子证书，返回 PEM 文本对
// （certPEM, keyPEM）。SAN 覆盖本机回环，测试里的承载地址均为 127.0.0.1。
func mtlsGenLeaf(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, cn string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成叶子私钥失败: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: mtlsGenSerial(t),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("签发叶子证书失败: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("序列化叶子私钥失败: %v", err)
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM
}

func mtlsGenSerial(t *testing.T) *big.Int {
	t.Helper()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatalf("生成证书序列号失败: %v", err)
	}
	return serial
}
