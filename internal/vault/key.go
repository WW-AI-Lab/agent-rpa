// key.go 定义主密钥注入接口（tasks 4.1，design D9）：主密钥是 I-5 的单点，
// 强制进程外来源（环境注入；M6 服务化可换 KMS 实现同一接口），
// MUST NOT 落配置/库/日志。
package vault

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
)

// DefaultKeyEnv 是主密钥的默认环境变量名。
const DefaultKeyEnv = "PRAXIS_VAULT_KEY"

// masterKeyLen 固定 32 字节：只做 AES-256，不提供可配的弱档位。
const masterKeyLen = 32

// KeyProvider 抽象主密钥来源。实现 MUST 从进程外取得密钥（环境变量/keychain/
// KMS），每次调用返回独立副本——调用方用完即清零，不影响后续取用。
type KeyProvider interface {
	Key() ([]byte, error)
}

// EnvKeyProvider 从环境变量读取 hex 或 base64 编码的 32 字节主密钥。
// 本地优先场景的保守默认（design Open Questions）；不缓存，进程内轮换
// 环境变量即时生效。
type EnvKeyProvider struct {
	envVar string
}

var _ KeyProvider = (*EnvKeyProvider)(nil)

// NewEnvKeyProvider 构造环境变量密钥源；envVar 为空时用 DefaultKeyEnv。
func NewEnvKeyProvider(envVar string) *EnvKeyProvider {
	if envVar == "" {
		envVar = DefaultKeyEnv
	}
	return &EnvKeyProvider{envVar: envVar}
}

func (p *EnvKeyProvider) Key() ([]byte, error) {
	raw, ok := os.LookupEnv(p.envVar)
	if !ok || raw == "" {
		return nil, fmt.Errorf("%w：环境变量 %s 未设置", ErrMasterKeyMissing, p.envVar)
	}
	key, err := decodeMasterKey(raw)
	if err != nil {
		// 只报环境变量名，不回显取值——非法值也可能是差一位的真密钥。
		return nil, fmt.Errorf("%w：环境变量 %s 须为 hex 或 base64 编码的 %d 字节", ErrMasterKeyInvalid, p.envVar, masterKeyLen)
	}
	return key, nil
}

// decodeMasterKey 按 hex → base64(std) → base64(raw) 顺序尝试解码。
// hex 优先：64 字符 hex 与 base64 存在歧义时按 hex 解释（文档约定）。
func decodeMasterKey(raw string) ([]byte, error) {
	candidates := [](func(string) ([]byte, error)){
		hex.DecodeString,
		base64.StdEncoding.DecodeString,
		base64.RawStdEncoding.DecodeString,
	}
	for _, decode := range candidates {
		b, err := decode(raw)
		if err != nil {
			continue
		}
		if len(b) == masterKeyLen {
			return b, nil
		}
		zeroBytes(b)
	}
	return nil, ErrMasterKeyInvalid
}
