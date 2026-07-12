// transport_mtls.go 实现 mTLS 双向鉴权的 tls.Config 装配（tasks 2.2，
// spec「mTLS 双向鉴权与证书只经 Vault」，design D8，守 I-5）：
// MTLSSettings 三个字段只承载 %vault:...% 占位，本文件在运行时经
// SecretResolver 解引用出 PEM 文本、就地构造 tls.Config——明文只驻进程
// 内存，绝不出现在配置对象、日志或错误信息中（错误路径只引用占位定位
// 问题字段）。
//
// 产物的消费方向：BuildClientTLS 交给 internal/transport.NewMTLSDialer
// （控制面→节点承载，守 I-1 契约不变）；BuildServerTLS 交给节点侧 gRPC
// server credentials 或远程 inbound 的 WrapInboundListener。transport 包
// 不反向依赖本包，依赖方向保持 service → transport 单向。
package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
)

// BuildClientTLS 构造控制面侧（客户端）的 mTLS 配置：RootCAs 用集群 CA
// 验节点证书链，Certificates 携带本端证书供节点侧互验（双向鉴权缺一不可，
// spec「双向证书校验通过」）。
func BuildClientTLS(ctx context.Context, m MTLSSettings, r SecretResolver) (*tls.Config, error) {
	pool, cert, err := mtlsMaterial(ctx, m, r)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		// 控制面与执行节点都是本仓库二进制，无旧 TLS 栈互通需求，
		// 直接锁定 1.3 收窄握手面。
		MinVersion:   tls.VersionTLS13,
		RootCAs:      pool,
		Certificates: []tls.Certificate{cert},
	}, nil
}

// BuildServerTLS 构造节点/远程 inbound 侧（服务端）的 mTLS 配置：
// RequireAndVerifyClientCert + ClientCAs 强制互验对端证书——任一端证书
// 缺失或不被 CA 信任即拒绝握手，节点不接入、请求不受理（spec「无有效
// 证书拒绝接入」）。NextProtos 留给消费方按承载协议声明（gRPC 经
// grpc.Creds 自动补 h2；HTTP inbound 走 HTTP/1.1 即可）。
func BuildServerTLS(ctx context.Context, m MTLSSettings, r SecretResolver) (*tls.Config, error) {
	pool, cert, err := mtlsMaterial(ctx, m, r)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
		Certificates: []tls.Certificate{cert},
	}, nil
}

// mtlsMaterial 解引用三个占位并装配 CA 池与本端证书。错误信息只引用
// %vault:...% 占位，绝不夹带解引用出的 PEM 内容（守 I-5：明文只驻内存，
// 不落任何留痕面）。
func mtlsMaterial(ctx context.Context, m MTLSSettings, r SecretResolver) (*x509.CertPool, tls.Certificate, error) {
	if !m.Configured() {
		return nil, tls.Certificate{}, fmt.Errorf(
			"%w: service.mtls 需同时提供 ca_cert/cert/key 三个 %%vault:...%% 占位", ErrInvalidConfig)
	}

	caPEM, err := r.Resolve(ctx, m.CACert)
	if err != nil {
		return nil, tls.Certificate{}, fmt.Errorf("service: 解引用 mTLS CA 证书 %s 失败: %w", m.CACert, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(caPEM)) {
		return nil, tls.Certificate{}, fmt.Errorf(
			"%w: mTLS CA 证书（%s 的解引用结果）不是合法的 PEM 证书", ErrInvalidConfig, m.CACert)
	}

	certPEM, err := r.Resolve(ctx, m.Cert)
	if err != nil {
		return nil, tls.Certificate{}, fmt.Errorf("service: 解引用 mTLS 证书 %s 失败: %w", m.Cert, err)
	}
	keyPEM, err := r.Resolve(ctx, m.Key)
	if err != nil {
		return nil, tls.Certificate{}, fmt.Errorf("service: 解引用 mTLS 私钥 %s 失败: %w", m.Key, err)
	}
	// crypto/tls 的装配错误只描述结构问题、不回显输入字节，这里再以 %v
	// 拼入并只用占位标识来源字段，双重保证 PEM 不进错误信息。
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, tls.Certificate{}, fmt.Errorf(
			"%w: mTLS 证书/私钥（%s / %s 的解引用结果）无法装配: %v", ErrInvalidConfig, m.Cert, m.Key, err)
	}
	return pool, cert, nil
}
