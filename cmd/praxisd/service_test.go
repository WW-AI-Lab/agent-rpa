// service_test.go 覆盖 service-mode-multinode tasks 5.2 的三项验证（对应
// spec「本地优先默认与整体回滚」与 7.9/7.10 的装配面）：缺省本地模式装配
// 行为不变（空转组件、零服务化产物）、提供 service 段装配服务化形态
// （mTLS 承载 dialer/远程 inbound TLS/对象存储/节点调度齐备）、撤段回退
// 本地（同一装配函数的纯函数性质——重启即回本地形态）。
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/service"
	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
)

func discardTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestAssembleServiceModeLocalDefaultAndRollback 覆盖「缺省即本地模式」与
// 「整体回退本地模式」：service 段缺省（= 撤段重启后的形态）装配出空转
// 组件，零服务化产物，Start/Stop 无害（与本 change 引入前行为一致）。
func TestAssembleServiceModeLocalDefaultAndRollback(t *testing.T) {
	settings, err := service.ParseConfig(nil)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	asm, err := assembleServiceMode(settings, nil, discardTestLogger())
	if err != nil {
		t.Fatalf("本地模式装配不应失败: %v", err)
	}
	if asm.Component == nil {
		t.Fatal("本地模式必须仍产出空转组件（daemon 组件清单结构不变）")
	}
	if asm.Nodes != nil || asm.Artifacts != nil || asm.InboundTLS != nil || len(asm.NodeDialers) != 0 {
		t.Error("本地模式不得产出任何服务化装配产物（UDS/SQLite/本地文件形态）")
	}
	ctx := context.Background()
	if err := asm.Component.Start(ctx); err != nil {
		t.Fatalf("本地模式组件 Start 应空转成功: %v", err)
	}
	if err := asm.Component.Stop(ctx); err != nil {
		t.Fatalf("本地模式组件 Stop 应空转成功: %v", err)
	}
}

// TestAssembleServiceModeServiceForm 覆盖「提供 service 段装配服务化形态」：
// mTLS 证书经 %vault:...% 占位解引用（明文只驻内存，Settings 结构仍只见
// 占位）、静态节点获得 mTLS+TCP 承载 dialer、远程 inbound 获得服务端 TLS、
// artifacts 切对象存储、节点注册表/准入门/故障转移接线完成。
func TestAssembleServiceModeServiceForm(t *testing.T) {
	broker := newServiceTestBroker(t)

	settings, err := service.ParseConfig(map[string]any{
		"mtls": map[string]any{
			"ca_cert": "%vault:svc.test.ca%",
			"cert":    "%vault:svc.test.cert%",
			"key":     "%vault:svc.test.key%",
		},
		"cluster": map[string]any{
			"nodes": []any{
				map[string]any{"id": "node-1", "addr": "10.0.0.5:7500"},
				map[string]any{"id": "node-2", "addr": "10.0.0.6:7500"},
			},
		},
		"artifacts": map[string]any{
			"backend":    "s3",
			"endpoint":   "http://127.0.0.1:9000",
			"bucket":     "praxis-artifacts",
			"access_key": "%vault:svc.test.ak%",
			"secret_key": "%vault:svc.test.sk%",
		},
		"remote_inbound": true,
	})
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}

	asm, err := assembleServiceMode(settings, broker, discardTestLogger())
	if err != nil {
		t.Fatalf("服务化装配失败: %v", err)
	}
	if len(asm.NodeDialers) != 2 {
		t.Errorf("静态节点应各获得 mTLS 承载 dialer: got %d, want 2", len(asm.NodeDialers))
	}
	if asm.InboundTLS == nil {
		t.Error("remote_inbound 形态必须产出 inbound 服务端 TLS 配置")
	}
	if asm.Artifacts == nil {
		t.Error("artifacts=s3 形态必须产出对象存储后端")
	}
	if asm.Nodes == nil || asm.Component == nil {
		t.Fatal("服务化形态必须装配节点注册表与组件")
	}
	// I-5：装配后配置对象中证书字段仍只见占位（明文只进了 tls.Config 内存）。
	if !strings.HasPrefix(settings.MTLS.CACert, "%vault:") {
		t.Errorf("Settings 中证书字段应保持占位: %q", settings.MTLS.CACert)
	}
	ctx := context.Background()
	if err := asm.Component.Start(ctx); err != nil {
		t.Fatalf("服务化组件 Start: %v", err)
	}
	if err := asm.Component.Stop(ctx); err != nil {
		t.Fatalf("服务化组件 Stop: %v", err)
	}
}

// newServiceTestBroker 构造带内存 SQLite 的 vault Secret Broker，并预置
// mTLS 证书三件套与 S3 凭据的托管条目（主密钥经环境变量注入，对齐 D9）。
func newServiceTestBroker(t *testing.T) *vault.Broker {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("生成测试主密钥失败: %v", err)
	}
	t.Setenv(vault.DefaultKeyEnv, hex.EncodeToString(key))

	db, err := registry.OpenSQLiteDB(":memory:")
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := vault.NewStoreOn(db)
	if err != nil {
		t.Fatalf("vault 存储初始化失败: %v", err)
	}
	v := vault.NewVault(store, nil)

	caPEM, certPEM, keyPEM := genServiceTestCerts(t)
	ctx := context.Background()
	for ref, plain := range map[string]string{
		"svc.test.ca":   caPEM,
		"svc.test.cert": certPEM,
		"svc.test.key":  keyPEM,
		"svc.test.ak":   "praxis-test-access",
		"svc.test.sk":   "praxis-test-secret",
	} {
		if err := v.PutSecret(ctx, ref, vault.KindCredential, []byte(plain)); err != nil {
			t.Fatalf("预置机密 %s 失败: %v", ref, err)
		}
	}
	return vault.NewBroker(v, nil)
}

// genServiceTestCerts 在内存生成自签 CA 与一张 server/client 双用途叶子
// 证书（PEM 文本），绝不落盘（I-5：测试也不产生证书文件）。
func genServiceTestCerts(t *testing.T) (caPEM, certPEM, keyPEM string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成 CA 私钥失败: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "praxis-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("自签 CA 失败: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("解析 CA 失败: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成叶子私钥失败: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "praxis-test-plane"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("签发叶子失败: %v", err)
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatalf("序列化叶子私钥失败: %v", err)
	}

	caPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER}))
	return caPEM, certPEM, keyPEM
}
