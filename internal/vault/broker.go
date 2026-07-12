// broker.go 实现 Secret Broker（tasks 4.2，spec「Secret Broker 解引用与
// 注入」）：实现 M1 冻结的 interpreter.VaultResolver，把 %vault:<key>% 占位
// 按需解引用为明文、仅注入调用方运行内存（I-5）。每次成功解引用自动登记进
// Redactor——占位是留痕唯一可见形态，脱敏不是可选项。
package vault

import (
	"context"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
)

// Broker 是机密解引用的唯一入口。
type Broker struct {
	vault    *Vault
	redactor *Redactor
}

// 编译期锁定 VaultResolver 契约（I-1 同款手法：接口在 interpreter 侧冻结，
// 本包只替换实现）。
var _ interpreter.VaultResolver = (*Broker)(nil)

// NewBroker 组装 Secret Broker。redactor 为 nil 时自建——Broker 永远带着
// 脱敏登记表工作，不存在"无脱敏"形态。
func NewBroker(v *Vault, redactor *Redactor) *Broker {
	if redactor == nil {
		redactor = NewRedactor()
	}
	return &Broker{vault: v, redactor: redactor}
}

// Redactor 暴露登记表给出口消费方（observability 留痕/审计、daemon 日志）。
func (b *Broker) Redactor() *Redactor { return b.redactor }

// Resolve 实现 interpreter.VaultResolver：解析占位 → 取密文 → 解密 → 返回
// 明文。明文只进调用方运行内存（interpreter 侧以 Secret 包装、回放结束清零）；
// 一切失败路径的错误信息只含占位引用，不含明文/密文/密钥材料。
func (b *Broker) Resolve(ctx context.Context, ref string) (string, error) {
	key, err := ParseRef(ref)
	if err != nil {
		return "", err
	}
	plain, _, err := b.vault.GetSecret(ctx, key)
	if err != nil {
		return "", fmt.Errorf("vault: 解引用 %s 失败: %w", Ref(key), err)
	}
	// string(plain) 产生独立副本后即清零中间 []byte：Broker 内部不留明文，
	// 唯一存续副本在 Redactor 登记表（脱敏必需）与调用方内存。
	value := string(plain)
	zeroBytes(plain)
	b.redactor.Register(Ref(key), value)
	return value, nil
}
