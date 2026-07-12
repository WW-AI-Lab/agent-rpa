// errors.go 集中定义 vault 的哨兵错误（tasks 4.1/4.2/4.3）。
// 全部错误文案 MUST NOT 携带任何机密明文与主密钥材料（I-5）：
// 可出现的只有 %vault:...% 占位引用、内层 key 路径与环境变量名。
package vault

import "errors"

var (
	// ErrMasterKeyMissing 表示主密钥未注入（环境变量缺失/为空）。
	// 主密钥只允许进程外注入（design D9），缺失时必须结构化报错而非降级明文存储。
	ErrMasterKeyMissing = errors.New("vault: 主密钥未注入")

	// ErrMasterKeyInvalid 表示注入的主密钥编码非法或长度不是 32 字节（AES-256）。
	// 错误文案不回显密钥内容——密钥材料与明文同等敏感。
	ErrMasterKeyInvalid = errors.New("vault: 主密钥非法")

	// ErrNotFound 表示机密 key 不存在。
	ErrNotFound = errors.New("vault: 机密不存在")

	// ErrBadRef 表示 %vault:<key>% 占位格式非法。
	ErrBadRef = errors.New("vault: 机密引用格式非法")

	// ErrDecrypt 表示密文解密失败（密钥轮换/数据损坏/密文被移植到别的 key）。
	// 只暴露"失败"这一事实：底层 AEAD 错误细节不外泄，防止侧信道拼接。
	ErrDecrypt = errors.New("vault: 机密解密失败")

	// ErrNeedsHumanFallback 表示二次验证无法自动完成（TOTP 种子未托管/不可用），
	// 上游 orchestrator 应据此把 Run 暂停为人工回填审批点（NeedsHuman，
	// spec「OTP/2FA 托管与人工回填审批点」）。
	ErrNeedsHumanFallback = errors.New("vault: 需要人工回填")

	// ErrHardChallenge 表示命中图形/音频验证码类硬挑战。vault MUST NOT 尝试
	// 任何自动绕过（蓝图 00 §6/N3）：本包不含也不得引入任何打码/对抗依赖
	// （boundary_test.go 静态守护），判定到硬挑战的调用方一律经
	// errors.Is(err, ErrHardChallenge) 升级人工审批点。
	ErrHardChallenge = errors.New("vault: 硬挑战须升级人工，禁止自动对抗")
)
