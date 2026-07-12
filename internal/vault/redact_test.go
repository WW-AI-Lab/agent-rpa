// redact_test.go 覆盖 spec「日志与留痕脱敏」两组 scenario（tasks 4.3）：
// 日志不含解引用明文、页面回显机密被擦除。脱敏是默认行为——Broker 解引用
// 即自动登记，测试不做任何额外开关配置。
package vault

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Scenario《日志不含解引用明文》：机密经 Broker 解引用后，含明文的日志行
// 经 Redact 出口只见 %vault:...% 占位。
func TestRedactorScrubsLogLines(t *testing.T) {
	v, _ := newTestVault(t)
	ctx := context.Background()
	const plaintext = "hunter2-super-secret-password"

	if err := v.PutSecret(ctx, "ecom.login", KindCredential, []byte(plaintext)); err != nil {
		t.Fatal(err)
	}
	broker := NewBroker(v, nil)
	if _, err := broker.Resolve(ctx, "%vault:ecom.login%"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	logLine := fmt.Sprintf("type into #password value=%s then submit", plaintext)
	got := broker.Redactor().Redact(logLine)
	if strings.Contains(got, plaintext) {
		t.Errorf("脱敏后仍含明文: %s", got)
	}
	if !strings.Contains(got, "%vault:ecom.login%") {
		t.Errorf("脱敏后缺少占位: %s", got)
	}
	// 未登记的普通文本不受影响。
	if broker.Redactor().Redact("plain log line") != "plain log line" {
		t.Error("无关文本被误改")
	}
}

// Scenario《页面回显机密被擦除》：抽取结果（结构化值）里意外出现被注入的
// 机密明文，出口经 RedactValue 后只见占位——主动擦除而非约定不记录。
func TestPageEchoScrubbedAtExit(t *testing.T) {
	v, _ := newTestVault(t)
	ctx := context.Background()
	const plaintext = "s3cret-echoed-by-page"

	if err := v.PutSecret(ctx, "ecom.login", KindCredential, []byte(plaintext)); err != nil {
		t.Fatal(err)
	}
	broker := NewBroker(v, nil)
	if _, err := broker.Resolve(ctx, "%vault:ecom.login%"); err != nil {
		t.Fatal(err)
	}

	// 模拟页面把填入的机密回显进抽取结果/确认文案。
	extracted := map[string]any{
		"confirmation": "logged in as user with password " + plaintext,
		"fields":       []any{plaintext, "harmless"},
		"count":        2,
	}
	scrubbed, ok := broker.Redactor().RedactValue(extracted).(map[string]any)
	if !ok {
		t.Fatal("RedactValue 改变了容器类型")
	}
	blob := fmt.Sprintf("%v", scrubbed)
	if strings.Contains(blob, plaintext) {
		t.Errorf("留痕出口仍含明文: %s", blob)
	}
	if !strings.Contains(scrubbed["confirmation"].(string), "%vault:ecom.login%") {
		t.Errorf("回显未被替换为占位: %v", scrubbed["confirmation"])
	}
	if scrubbed["count"] != 2 {
		t.Error("非字符串值被误改")
	}
}
