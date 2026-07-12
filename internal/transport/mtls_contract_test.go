// mtls_contract_test.go 兑现 tasks 2.4 / spec「契约测试跨承载复用」（守 I-1）：
// 同一套 browsernode-contract 契约套件分别经 UDS 与 mTLS+TCP 两种承载运行，
// 零修改、无跳过、无放宽断言——机器证明承载可替换、14 方法契约不变。
//
// mTLS 的 tls.Config 在测试运行时用 crypto/x509 于内存自签生成，绝不向
// 仓库写任何 .pem/.key（守 I-5）。证书经 %vault:...% 占位构造 tls.Config
// 的生产路径归 internal/service（BuildClientTLS/BuildServerTLS）；本包不
// import internal/service，依赖方向保持 service → transport 单向，因此
// 此处的测试 PKI 自行生成等价配置。
package transport

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/api/proto/contracttest"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
)

// TestContractSuiteOverUDS 以本地默认承载（gRPC over UDS）运行契约套件，
// 是 mTLS+TCP 承载的对照基线（spec「缺省仍本地 UDS 承载」）。
func TestContractSuiteOverUDS(t *testing.T) {
	contracttest.RunContractSuite(t, func(t *testing.T) browsernode.BrowserNodeClient {
		socketPath := udsTestSocketPath(t)
		startFakeOnListener(t, mustListenUnix(t, socketPath))
		return dialForTest(t, NewUDSDialer(socketPath))
	})
}

// TestContractSuiteOverMTLSTCP 以服务化承载（gRPC over mTLS+TCP、双向验证）
// 运行同一契约套件（spec「服务化承载切换契约不变」）。
func TestContractSuiteOverMTLSTCP(t *testing.T) {
	contracttest.RunContractSuite(t, func(t *testing.T) browsernode.BrowserNodeClient {
		pki := newMTLSTestPKI(t)
		ln := mustListenTCP(t)
		addr := ln.Addr().String()
		startFakeOnListener(t, tls.NewListener(ln, pki.server))
		return dialForTest(t, NewMTLSDialer(addr, pki.client))
	})
}

// ---------------------------------------------------------------------------
// 承载测试公共 harness 件（dial_uds_test.go / dial_mtls_test.go 复用）
// ---------------------------------------------------------------------------

// startFakeOnListener 把 drivers/fake 的契约基线实现挂上给定 listener 起真实
// gRPC server：请求经真实序列化与承载路径，契约断言（含 I-5 线路层检查）
// 才对承载形态有效。
func startFakeOnListener(t *testing.T, lis net.Listener) {
	t.Helper()
	srv := grpc.NewServer()
	browsernode.RegisterBrowserNodeServer(srv, fake.NewServer())
	go func() {
		// Serve 在 Stop 后返回；listener 关闭产生的错误在清理期无害。
		_ = srv.Serve(lis)
	}()
	t.Cleanup(srv.Stop)
}

// dialForTest 经被测 DialFunc 建立契约 client，释放函数注册进 t.Cleanup——
// 契约套件的 harness 约定即"返回已连接 client、清理经 t.Cleanup"。
func dialForTest(t *testing.T, dial DialFunc) browsernode.BrowserNodeClient {
	t.Helper()
	client, release, err := dial(context.Background())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = release() })
	return client
}

func mustListenUnix(t *testing.T, socketPath string) net.Listener {
	t.Helper()
	lis, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("listen unix %s: %v", socketPath, err)
	}
	return lis
}

func mustListenTCP(t *testing.T) net.Listener {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	return lis
}

// udsTestSocketPath 生成短名 socket 路径。不用 t.TempDir()：其路径包含
// 子测试全名，在契约套件的长测试名下必然超出 macOS sockaddr_un.sun_path
// 上限（约 104 字节）——与 drivers/cdp harness 的 newSocketPath 同一取舍。
func udsTestSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "praxis-dial-*")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	sock := filepath.Join(dir, "n.sock")
	if len(sock) > 100 {
		_ = os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "praxis-dial-*")
		if err != nil {
			t.Fatalf("在 /tmp 创建临时目录失败: %v", err)
		}
		sock = filepath.Join(dir, "n.sock")
	}
	// t.Cleanup 为 LIFO：目录删除注册在 server 停止之前，实际执行在其后，
	// 不会从运行中的 server 脚下抽走 socket。
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return sock
}

// ---------------------------------------------------------------------------
// 内存自签 PKI（测试运行时生成，不落盘）
// ---------------------------------------------------------------------------

// mtlsTestPKI 是一对可互验的 server/client tls.Config：同一自签 CA 之下的
// 双端叶子证书，server 侧 RequireAndVerifyClientCert 强制双向鉴权。
type mtlsTestPKI struct {
	server *tls.Config
	client *tls.Config
}

func newMTLSTestPKI(t *testing.T) mtlsTestPKI {
	t.Helper()
	caCert, caKey, caPool := mtlsTestCA(t, "praxis-transport-test-ca")
	serverLeaf := mtlsTestLeaf(t, caCert, caKey, "praxis-test-node")
	clientLeaf := mtlsTestLeaf(t, caCert, caKey, "praxis-test-controlplane")
	return mtlsTestPKI{
		server: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{serverLeaf},
			ClientAuth:   tls.RequireAndVerifyClientCert,
			ClientCAs:    caPool,
			// 以 tls.NewListener 直接承载 grpc.NewServer 时须自声明 ALPN h2：
			// gRPC client 侧强制 ALPN 协商（经 grpc.Creds 装配时才会自动追加）。
			NextProtos: []string{"h2"},
		},
		client: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{clientLeaf},
			RootCAs:      caPool,
		},
	}
}

func mtlsTestCA(t *testing.T, cn string) (*x509.Certificate, *ecdsa.PrivateKey, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成 CA 私钥失败: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          mtlsTestSerial(t),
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
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return cert, key, pool
}

func mtlsTestLeaf(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, cn string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成叶子私钥失败: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: mtlsTestSerial(t),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		// 双端叶子同时声明 server/client 用途：测试里同一 helper 供两侧使用。
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:    []string{"localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("签发叶子证书失败: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func mtlsTestSerial(t *testing.T) *big.Int {
	t.Helper()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatalf("生成证书序列号失败: %v", err)
	}
	return serial
}
