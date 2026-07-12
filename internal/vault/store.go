// store.go 定义 VAULT_SECRET 的存储抽象（tasks 4.1，spec「Vault 加密静态
// 存储」）：Store 只经手密文——加密/解密发生在 Vault 层，Store 实现在类型
// 层面拿不到明文，"明文绝不落盘"由结构保证而非纪律约定（I-5）。
package vault

import (
	"context"
	"time"
)

// SecretKind 是机密资产类别（蓝图 05 §4 的三类资产）。
type SecretKind string

const (
	// KindCredential 凭据：站点账号/密码/OTP 种子。
	KindCredential SecretKind = "credential"
	// KindIdentityProfile 身份画像：(profile, seed) + cookies + 行为参数，
	// "身份即资产"（I-3：指纹从 (profile, seed) 派生）。
	KindIdentityProfile SecretKind = "identity_profile"
	// KindProxy 代理资产：住宅出口凭据。
	KindProxy SecretKind = "proxy"
)

// Valid 报告类别是否为三类合法资产之一。
func (k SecretKind) Valid() bool {
	switch k {
	case KindCredential, KindIdentityProfile, KindProxy:
		return true
	}
	return false
}

// Record 是一条加密后的机密记录。Key 是 %vault:<key>% 占位的内层路径
// （如 ecom.login），Ciphertext 是 seal 产物（nonce 前置）。
type Record struct {
	Key        string
	Kind       SecretKind
	Ciphertext []byte
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Entry 是 List 返回的元数据视图：枚举不搬运密文，最小暴露面。
type Entry struct {
	Key       string
	Kind      SecretKind
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Store 抽象密文持久化（可移植存储，服务化换后端不改 schema，蓝图 05 §8）。
// 实现 MUST NOT 记录/输出 Ciphertext 之外的机密信息——它也拿不到。
type Store interface {
	// Put 写入或覆盖一条密文记录（覆盖保留 CreatedAt、刷新 UpdatedAt）。
	Put(ctx context.Context, rec Record) error
	// Get 按内层 key 取密文记录；不存在时返回 ErrNotFound。
	Get(ctx context.Context, key string) (*Record, error)
	// Delete 删除记录；不存在时返回 ErrNotFound（诚实报错，不静默）。
	Delete(ctx context.Context, key string) error
	// List 枚举元数据；kind 为空串时枚举全部类别。
	List(ctx context.Context, kind SecretKind) ([]Entry, error)
}
