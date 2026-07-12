package invariants

import (
	"net/http"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

const (
	vaultPlaceholder = "%vault:ecom.login%"
	vaultKey         = "ecom.login"
	// 一个假想的解引用后明文：任何输出中都绝不允许出现。
	fakePlaintext = "ecom-password"
)

// TestVaultPlaceholderPassthrough 守护 I-5（任务 5.3）：
// %vault:...% 占位符在配置解析阶段原样透传、vault 段为空也照常启动；
// 完整跑一遍启动→statusz→停止后，日志与 statusz 输出中不得出现占位符
// 之外的 key 衍生形式，更不得出现解引用迹象。
func TestVaultPlaceholderPassthrough(t *testing.T) {
	path := writeTempConfig(t, `
daemon:
  listen: "127.0.0.1:0"
  log:
    format: json
    level: debug
cognition:
  api_key: "`+vaultPlaceholder+`"
vault: {}
`)
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load = %v, want nil（占位符解引用不属于解析阶段）", err)
	}
	if got := cfg.Cognition["api_key"]; got != vaultPlaceholder {
		t.Fatalf("cognition.api_key = %v, want 原样占位符 %q", got, vaultPlaceholder)
	}
	if len(cfg.Vault) != 0 {
		t.Fatalf("vault 段应为空，got %v", cfg.Vault)
	}

	// JSON 日志写入带锁 buffer，事后对全部输出做占位符完整性断言。
	buf := &syncBuffer{}
	logger, err := daemon.NewLogger(buf, daemon.LogFormatJSON, cfg.Daemon.Log.Level)
	if err != nil {
		t.Fatalf("NewLogger = %v, want nil", err)
	}
	// 故意把占位符字段值打进日志：spec 要求日志中的占位符「原样保留」，
	// 若不主动记录一条，下面的完整性断言会因日志中根本没有该 key 而空转。
	logger.Info("config loaded", "component", "daemon",
		"cognition_api_key", cfg.Cognition["api_key"])

	d, srv := assembleDaemon(t, cfg, logger)
	sigs, errCh := startDaemon(t, d, srv)

	code, statuszBody := httpGetBody(t, "http://"+srv.Addr()+"/statusz")
	if code != http.StatusOK {
		t.Fatalf("statusz = %d, want 200", code)
	}

	stopDaemon(t, sigs, errCh)

	// statusz 只汇报装配信息，不得回显配置占位段内容（server 侧只收布尔与版本号）。
	for _, banned := range []string{vaultKey, "%vault:", fakePlaintext} {
		if strings.Contains(statuszBody, banned) {
			t.Errorf("statusz body 不得包含 %q:\n%s", banned, statuszBody)
		}
	}

	logs := buf.String()
	if strings.Contains(logs, fakePlaintext) {
		t.Errorf("日志出现疑似解引用明文 %q:\n%s", fakePlaintext, logs)
	}
	if !strings.Contains(logs, vaultPlaceholder) {
		t.Errorf("日志应含完整占位符 %q（原样保留断言的前提）:\n%s", vaultPlaceholder, logs)
	}
	assertKeyOnlyInsidePlaceholder(t, logs)
}

// assertKeyOnlyInsidePlaceholder 断言输出中每一处 vault key 都是完整占位符
// "%vault:ecom.login%" 的一部分：key 若脱离占位符单独出现，即为解引用/拆解迹象。
func assertKeyOnlyInsidePlaceholder(t *testing.T, output string) {
	t.Helper()
	const prefix = "%vault:"
	for search := output; ; {
		idx := strings.Index(search, vaultKey)
		if idx < 0 {
			return
		}
		start := idx - len(prefix)
		end := idx + len(vaultKey) + 1
		if start < 0 || end > len(search) || search[start:end] != vaultPlaceholder {
			t.Errorf("vault key %q 脱离完整占位符出现，上下文: %q",
				vaultKey, snippet(search, idx))
		}
		search = search[idx+len(vaultKey):]
	}
}

// snippet 截取命中位置前后各 40 字节，便于失败时定位而不倾倒整个日志。
func snippet(s string, idx int) string {
	lo := max(idx-40, 0)
	hi := min(idx+40, len(s))
	return s[lo:hi]
}
