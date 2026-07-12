// totp.go 实现 OTP/2FA 托管（tasks 4.3，spec「OTP/2FA 托管与人工回填审批
// 点」）：TOTP 种子作为 credential 类机密加密治理，按需生成一次性码注入
// 运行内存。生成不了（未托管/取不到）不静默失败——返回 ErrNeedsHumanFallback
// 让 orchestrator 把 Run 暂停为人工回填审批点。
//
// 边界（蓝图 00 §6/N3）：本文件与本包只覆盖"可编程的二次验证"（TOTP）。
// 图形/音频验证码类硬挑战没有任何自动路径——调用方判定到硬挑战时直接以
// ErrHardChallenge 升级人工，vault 不含任何打码/识别/对抗代码。
package vault

import (
	"context"
	"fmt"
	"time"

	"github.com/pquerna/otp/totp"
)

// GenerateTOTP 按 %vault:<key>% 引用取托管种子并生成 at 时刻的一次性码
// （RFC 6238，SHA-1/6 位/30 秒步长——Google Authenticator 兼容默认）。
// 种子未托管/无法取得/不是 credential 类时返回 ErrNeedsHumanFallback，
// 错误信息只含占位引用。
func (b *Broker) GenerateTOTP(ctx context.Context, ref string, at time.Time) (string, error) {
	key, err := ParseRef(ref)
	if err != nil {
		return "", err
	}
	plain, kind, err := b.vault.GetSecret(ctx, key)
	if err != nil {
		// 双 %w：上游既能按 NeedsHuman 走审批回环，也能按原因区分告警。
		return "", fmt.Errorf("%w：TOTP 种子 %s 无法取得: %w", ErrNeedsHumanFallback, Ref(key), err)
	}
	defer zeroBytes(plain)
	if kind != KindCredential {
		return "", fmt.Errorf("%w：%s 不是 credential 类机密，未托管为 TOTP 种子", ErrNeedsHumanFallback, Ref(key))
	}

	// 种子已解引用进内存：与其它机密同等登记脱敏（意外回显时可擦除）。
	seed := string(plain)
	b.redactor.Register(Ref(key), seed)

	code, err := totp.GenerateCode(seed, at)
	if err != nil {
		// 种子存在但不是合法 base32 等：同样无法自动完成，升级人工。
		return "", fmt.Errorf("%w：%s 生成一次性码失败", ErrNeedsHumanFallback, Ref(key))
	}
	return code, nil
}
