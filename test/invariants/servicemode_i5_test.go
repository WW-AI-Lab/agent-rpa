// servicemode_i5_test.go 守护 service-mode-multinode 的 I-5 否定用例
// （tasks 7.3，spec「mTLS 双向鉴权与证书只经 Vault」，design D8）：
// `service` 段以 %vault:...% 占位承载 mTLS 证书——配置解析原样透传占位、
// daemon 完整启动→statusz→停止后，日志与 /statusz 中只见占位、无任何
// 明文证书/私钥迹象（PEM 头是最强否定信号）。
//
// 补充说明：mTLS 握手拒绝（无有效证书）与 artifact 遮罩的否定用例分别由
// internal/service/transport_mtls_test.go 与 internal/sensing/
// artifact_object_test.go 覆盖；本文件守护"配置→留痕"这条 daemon 级出口。
package invariants

import (
	"net/http"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/service"
)

// TestServiceSectionCertPlaceholdersNeverLeak 覆盖 scenario「证书只经占位
// 引用不落明文」的 daemon 级出口面。
func TestServiceSectionCertPlaceholdersNeverLeak(t *testing.T) {
	const (
		caRef   = "%vault:cluster.ca_cert%"
		certRef = "%vault:cluster.control_cert%"
		keyRef  = "%vault:cluster.control_key%"
	)
	path := writeTempConfig(t, `
daemon:
  listen: "127.0.0.1:0"
  log:
    format: json
    level: debug
service:
  mtls:
    ca_cert: "`+caRef+`"
    cert: "`+certRef+`"
    key: "`+keyRef+`"
`)
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load = %v, want nil（占位符解引用不属于解析阶段）", err)
	}

	// 段内 schema 校验：占位原样保留在强类型设置中（解析期不解引用）。
	settings, err := service.ParseConfig(cfg.Service)
	if err != nil {
		t.Fatalf("service.ParseConfig = %v, want nil", err)
	}
	if settings.MTLS.CACert != caRef || settings.MTLS.Cert != certRef || settings.MTLS.Key != keyRef {
		t.Fatalf("mTLS 占位应原样保留: %#v", settings.MTLS)
	}

	buf := &syncBuffer{}
	logger, err := daemon.NewLogger(buf, daemon.LogFormatJSON, cfg.Daemon.Log.Level)
	if err != nil {
		t.Fatalf("NewLogger = %v, want nil", err)
	}
	// 主动把占位字段记录一条日志：原样保留断言的前提（对齐
	// vault_placeholder_test.go 的手法）。
	logger.Info("service section loaded", "component", "service",
		"mtls_ca_cert", settings.MTLS.CACert)

	d, srv := assembleDaemon(t, cfg, logger)
	sigs, errCh := startDaemon(t, d, srv)
	code, statuszBody := httpGetBody(t, "http://"+srv.Addr()+"/statusz")
	if code != http.StatusOK {
		t.Fatalf("statusz = %d, want 200", code)
	}
	stopDaemon(t, sigs, errCh)

	// PEM 头与证书 key 都不得出现在 statusz（server 侧只收布尔与版本号）。
	for _, banned := range []string{"BEGIN CERTIFICATE", "BEGIN EC PRIVATE KEY", "BEGIN RSA PRIVATE KEY", "cluster.ca_cert", "%vault:"} {
		if strings.Contains(statuszBody, banned) {
			t.Errorf("statusz body 不得包含 %q:\n%s", banned, statuszBody)
		}
	}
	logs := buf.String()
	for _, banned := range []string{"BEGIN CERTIFICATE", "BEGIN EC PRIVATE KEY", "BEGIN RSA PRIVATE KEY"} {
		if strings.Contains(logs, banned) {
			t.Errorf("日志不得出现明文证书/私钥（%q）:\n%s", banned, logs)
		}
	}
	if !strings.Contains(logs, caRef) {
		t.Errorf("日志应含完整占位符 %q（原样保留断言的前提）:\n%s", caRef, logs)
	}
}
