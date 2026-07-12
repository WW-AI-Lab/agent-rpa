// totp_test.go 覆盖 spec「OTP/2FA 托管与人工回填审批点」两组 scenario
// （tasks 4.3）：TOTP 种子生成一次性码、无法生成时暴露人工回填审批点。
package vault

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

// rfc6238Seed 是 RFC 6238 附录 B 测试种子 "12345678901234567890" 的 base32。
const rfc6238Seed = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

// Scenario《TOTP 种子生成一次性码》：种子作为 credential 类机密加密托管，
// 固定时刻生成的 6 位码与 RFC 6238 测试向量一致（T=59s → 94287082 的
// 低 6 位 287082），且经库自身验证通过；种子明文不出现在库表。
func TestGenerateTOTPFromHostedSeed(t *testing.T) {
	v, dbPath := newTestVault(t)
	ctx := context.Background()

	if err := v.PutSecret(ctx, "ecom.totp", KindCredential, []byte(rfc6238Seed)); err != nil {
		t.Fatal(err)
	}
	broker := NewBroker(v, nil)

	at := time.Unix(59, 0).UTC()
	code, err := broker.GenerateTOTP(ctx, "%vault:ecom.totp%", at)
	if err != nil {
		t.Fatalf("GenerateTOTP: %v", err)
	}
	if code != "287082" {
		t.Errorf("code = %q, want RFC 6238 向量低 6 位 287082", code)
	}
	ok, err := totp.ValidateCustom(code, rfc6238Seed, at, totp.ValidateOpts{Period: 30, Digits: 6})
	if err != nil || !ok {
		t.Errorf("库自身验证失败: ok=%v err=%v", ok, err)
	}

	// 种子与其它机密同等治理：库表直读只见密文，且解引用后被登记脱敏。
	if _, ct := rawRow(t, dbPath, "ecom.totp"); strings.Contains(ct, rfc6238Seed) {
		t.Error("TOTP 种子明文落盘")
	}
	if got := broker.Redactor().Redact("seed is " + rfc6238Seed); strings.Contains(got, rfc6238Seed) {
		t.Error("解引用后的种子未被脱敏登记")
	}
}

// Scenario《无法自动生成时暴露人工回填审批点》：种子未托管/类别不符时返回
// ErrNeedsHumanFallback 哨兵，供 orchestrator 把 Run 暂停为 NeedsHuman；
// 错误信息只含占位引用。
func TestGenerateTOTPNeedsHumanFallback(t *testing.T) {
	v, _ := newTestVault(t)
	ctx := context.Background()
	broker := NewBroker(v, nil)

	t.Run("种子未托管", func(t *testing.T) {
		_, err := broker.GenerateTOTP(ctx, "%vault:missing.totp%", time.Now())
		if !errors.Is(err, ErrNeedsHumanFallback) {
			t.Fatalf("err = %v, want errors.Is(ErrNeedsHumanFallback)", err)
		}
		if !strings.Contains(err.Error(), "%vault:missing.totp%") {
			t.Errorf("错误信息缺少占位引用: %v", err)
		}
	})

	t.Run("类别不是 credential", func(t *testing.T) {
		if err := v.PutSecret(ctx, "proxy.eu", KindProxy, []byte("user:pass@1.2.3.4")); err != nil {
			t.Fatal(err)
		}
		_, err := broker.GenerateTOTP(ctx, "%vault:proxy.eu%", time.Now())
		if !errors.Is(err, ErrNeedsHumanFallback) {
			t.Fatalf("err = %v, want errors.Is(ErrNeedsHumanFallback)", err)
		}
		if strings.Contains(err.Error(), "user:pass@1.2.3.4") {
			t.Error("错误信息泄漏了机密明文")
		}
	})

	t.Run("种子不是合法 base32", func(t *testing.T) {
		if err := v.PutSecret(ctx, "ecom.badseed", KindCredential, []byte("!!!not-base32!!!")); err != nil {
			t.Fatal(err)
		}
		_, err := broker.GenerateTOTP(ctx, "%vault:ecom.badseed%", time.Now())
		if !errors.Is(err, ErrNeedsHumanFallback) {
			t.Fatalf("err = %v, want errors.Is(ErrNeedsHumanFallback)", err)
		}
		if strings.Contains(err.Error(), "!!!not-base32!!!") {
			t.Error("错误信息泄漏了种子内容")
		}
	})
}
