// vault.go 组合 KeyProvider + Store 为加密静态存储本体（tasks 4.1，
// spec「Vault 加密静态存储」）：写入前加密、读出后解密，Store 只见密文。
// 解密产物 []byte 归调用方，用完 MUST 经 zeroBytes 清零（明文生命周期最小化）。
package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// refPrefix/refSuffix 构成 %vault:<key>% 占位——技能包与全部留痕中机密的
// 唯一可见形态（I-5）。
const (
	refPrefix = "%vault:"
	refSuffix = "%"
)

// Ref 把内层 key 包装为 %vault:<key>% 占位。
func Ref(key string) string { return refPrefix + key + refSuffix }

// ParseRef 从占位提取内层 key。格式非法返回 ErrBadRef；错误只回显传入的
// 引用本身——按契约它是占位，不是明文。
func ParseRef(ref string) (string, error) {
	if !strings.HasPrefix(ref, refPrefix) || !strings.HasSuffix(ref, refSuffix) {
		return "", fmt.Errorf("%w: %q 须形如 %%vault:<key>%%", ErrBadRef, ref)
	}
	key := ref[len(refPrefix) : len(ref)-len(refSuffix)]
	if key == "" || strings.ContainsAny(key, "% \t\n") {
		return "", fmt.Errorf("%w: %q 的内层 key 非法", ErrBadRef, ref)
	}
	return key, nil
}

// Vault 是加密静态存储：三类机密（credential/identity_profile/proxy）
// 经 AES-256-GCM 加密后落 Store，主密钥每次操作即取即用即清零。
type Vault struct {
	store Store
	keys  KeyProvider
}

// NewVault 组装加密存储。keys 为 nil 时用默认环境变量密钥源。
func NewVault(store Store, keys KeyProvider) *Vault {
	if keys == nil {
		keys = NewEnvKeyProvider("")
	}
	return &Vault{store: store, keys: keys}
}

// PutSecret 加密写入一条机密。plaintext 归调用方所有，本方法不修改它——
// 调用方应在写入成功后自行清零。
func (v *Vault) PutSecret(ctx context.Context, key string, kind SecretKind, plaintext []byte) error {
	if key == "" {
		return fmt.Errorf("%w：key 为空", ErrBadRef)
	}
	if !kind.Valid() {
		return fmt.Errorf("vault: 非法机密类别 %q", kind)
	}
	ct, err := v.encrypt(key, plaintext)
	if err != nil {
		return fmt.Errorf("vault: 加密 %s: %w", Ref(key), err)
	}
	now := time.Now()
	return v.store.Put(ctx, Record{Key: key, Kind: kind, Ciphertext: ct, CreatedAt: now, UpdatedAt: now})
}

// GetSecret 取出并解密一条机密。返回的明文 []byte 由调用方负责清零。
// 错误路径只含占位引用，绝不含明文/密文/密钥材料。
func (v *Vault) GetSecret(ctx context.Context, key string) ([]byte, SecretKind, error) {
	rec, err := v.store.Get(ctx, key)
	if err != nil {
		return nil, "", err
	}
	plain, err := v.decrypt(key, rec.Ciphertext)
	if err != nil {
		return nil, "", fmt.Errorf("vault: 解密 %s: %w", Ref(key), err)
	}
	return plain, rec.Kind, nil
}

// DeleteSecret 删除一条机密。
func (v *Vault) DeleteSecret(ctx context.Context, key string) error {
	return v.store.Delete(ctx, key)
}

// List 枚举机密元数据（无密文无明文）。
func (v *Vault) List(ctx context.Context, kind SecretKind) ([]Entry, error) {
	return v.store.List(ctx, kind)
}

func (v *Vault) encrypt(key string, plaintext []byte) ([]byte, error) {
	mk, err := v.keys.Key()
	if err != nil {
		return nil, err
	}
	defer zeroBytes(mk)
	return seal(mk, key, plaintext)
}

func (v *Vault) decrypt(key string, sealed []byte) ([]byte, error) {
	mk, err := v.keys.Key()
	if err != nil {
		return nil, err
	}
	defer zeroBytes(mk)
	return openSealed(mk, key, sealed)
}

// ---- 身份画像（"身份即资产"，I-3）----

// IdentityProfile 是身份画像资产：cookies + 行为参数，按 (profile, seed)
// 组织，供身份轮换池取用。Cookies 用 RawMessage 承载——cookie 形状归驱动侧，
// vault 不解释其结构，只保证加密治理。
type IdentityProfile struct {
	Profile  string          `json:"profile"`
	Seed     string          `json:"seed"`
	Cookies  json.RawMessage `json:"cookies,omitempty"`
	Behavior map[string]any  `json:"behavior,omitempty"`
}

// IdentityKey 是身份画像的内层 key 约定：identity.<profile>.<seed>。
// profile/seed 不得含 '%'/空白（ParseRef 的 key 约束一致）。
func IdentityKey(profile, seed string) string {
	return "identity." + profile + "." + seed
}

// PutIdentityProfile 把身份画像作为 identity_profile 类机密加密写入。
func (v *Vault) PutIdentityProfile(ctx context.Context, ip IdentityProfile) error {
	if ip.Profile == "" || ip.Seed == "" {
		return fmt.Errorf("vault: 身份画像须有 profile 与 seed")
	}
	payload, err := json.Marshal(ip)
	if err != nil {
		return fmt.Errorf("vault: marshal identity profile: %w", err)
	}
	defer zeroBytes(payload)
	return v.PutSecret(ctx, IdentityKey(ip.Profile, ip.Seed), KindIdentityProfile, payload)
}

// GetIdentityProfile 按 (profile, seed) 取身份画像。
func (v *Vault) GetIdentityProfile(ctx context.Context, profile, seed string) (*IdentityProfile, error) {
	plain, kind, err := v.GetSecret(ctx, IdentityKey(profile, seed))
	if err != nil {
		return nil, err
	}
	defer zeroBytes(plain)
	if kind != KindIdentityProfile {
		return nil, fmt.Errorf("vault: %s 不是身份画像（kind=%s）", Ref(IdentityKey(profile, seed)), kind)
	}
	var ip IdentityProfile
	if err := json.Unmarshal(plain, &ip); err != nil {
		return nil, fmt.Errorf("vault: unmarshal identity profile %s: %w", Ref(IdentityKey(profile, seed)), err)
	}
	return &ip, nil
}
