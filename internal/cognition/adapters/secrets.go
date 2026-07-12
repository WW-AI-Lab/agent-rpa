// secrets.go 提供 SecretResolver 的开发用最小实现（tasks 1.4，design D7）。
// DEV-ONLY：环境变量映射只用于本地开发与测试，生产装配必须替换为
// M4 orchestration-governance 提供的 vault Secret Broker 实现。
// 占位语法与 internal/vault 的 %vault:<key>% 约定对齐（design Open Questions）。
package adapters

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// vaultRefPattern 与 cognition/config.go 的启动校验同形：只认完整占位。
var vaultRefPattern = regexp.MustCompile(`^%vault:([^%]+)%$`)

// parseVaultRef 提取占位内层 key；非完整占位形态一律拒绝。
// 错误信息只含传入引用本身——按契约它是占位符，不是明文。
func parseVaultRef(ref string) (string, error) {
	m := vaultRefPattern.FindStringSubmatch(ref)
	if m == nil {
		return "", fmt.Errorf("%w: %q 须形如 %%vault:<key>%%", ErrSecretResolve, ref)
	}
	return m[1], nil
}

// EnvSecretResolver 是 DEV-ONLY 的环境变量映射实现：
// %vault:llm.claude% → PRAXIS_VAULT_LLM_CLAUDE（key 内 [.-/] 折叠为下划线、
// 全大写、前缀 PRAXIS_VAULT_）。命名显式标注 dev-only，防误用于生产。
type EnvSecretResolver struct{}

var _ SecretResolver = EnvSecretResolver{}

// NewDevEnvSecretResolver 创建开发用环境变量 resolver。
func NewDevEnvSecretResolver() EnvSecretResolver { return EnvSecretResolver{} }

// Resolve 解析完整 %vault:...% 占位为环境变量取值。
// 环境变量未设置按解析失败处理（错误只含占位符名与环境变量名）。
func (EnvSecretResolver) Resolve(ref string) (string, error) {
	key, err := parseVaultRef(ref)
	if err != nil {
		return "", err
	}
	envName := envNameForKey(key)
	value, ok := os.LookupEnv(envName)
	if !ok || value == "" {
		return "", fmt.Errorf("%w: %s 未映射（dev resolver 期望环境变量 %s）",
			ErrSecretResolve, ref, envName)
	}
	return value, nil
}

// envNameForKey 把占位内层 key 规约为环境变量名。
func envNameForKey(key string) string {
	mapped := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		default:
			return '_'
		}
	}, key)
	return "PRAXIS_VAULT_" + mapped
}
