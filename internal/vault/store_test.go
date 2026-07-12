// store_test.go 覆盖 spec「Vault 加密静态存储」三组 scenario（tasks 4.1）：
// 机密加密落盘（库表直读无明文）、身份画像作为机密治理、主密钥缺失/非法
// 结构化报错。
package vault

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// testMasterKeyHex 是固定 32 字节测试主密钥（仅测试用）。
const testMasterKeyHex = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

// newTestVault 建一个文件承载的 Vault（文件而非内存：scenario 要求直读
// 原始表验证密文），主密钥经环境变量注入。
func newTestVault(t *testing.T) (*Vault, string) {
	t.Helper()
	t.Setenv(DefaultKeyEnv, testMasterKeyHex)
	dbPath := filepath.Join(t.TempDir(), "vault.db")
	store, err := OpenSQLite(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	return NewVault(store, NewEnvKeyProvider("")), dbPath
}

// rawRow 用独立 database/sql 连接直读原始表——模拟"拿到库文件的攻击者"。
func rawRow(t *testing.T, dbPath, key string) (kind, ciphertext string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	defer db.Close()
	err = db.QueryRow(`SELECT kind, ciphertext FROM vault_secret WHERE key = ?`, key).
		Scan(&kind, &ciphertext)
	if err != nil {
		t.Fatalf("直读 vault_secret[%s]: %v", key, err)
	}
	return kind, ciphertext
}

// Scenario《机密加密落盘》：写入站点凭据后直读存储，列内容不含明文、
// 只见密文；主密钥不在库内。
func TestSecretEncryptedAtRest(t *testing.T) {
	v, dbPath := newTestVault(t)
	ctx := context.Background()
	const plaintext = "hunter2-super-secret-password"

	if err := v.PutSecret(ctx, "ecom.login", KindCredential, []byte(plaintext)); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}

	kind, ct := rawRow(t, dbPath, "ecom.login")
	if kind != string(KindCredential) {
		t.Errorf("kind = %q, want credential", kind)
	}
	if ct == "" {
		t.Fatal("密文列为空")
	}
	if strings.Contains(ct, plaintext) {
		t.Error("密文列直读出现明文，违反 I-5")
	}
	raw, err := base64.StdEncoding.DecodeString(ct)
	if err != nil {
		t.Fatalf("密文列不是合法 base64: %v", err)
	}
	if strings.Contains(string(raw), plaintext) {
		t.Error("base64 解码后的密文包含明文，未加密")
	}
	if key, _ := hex.DecodeString(testMasterKeyHex); strings.Contains(string(raw), string(key)) {
		t.Error("密文中出现主密钥材料")
	}

	// 解密回读一致，加密不是单向散列。
	got, gotKind, err := v.GetSecret(ctx, "ecom.login")
	if err != nil {
		t.Fatalf("GetSecret: %v", err)
	}
	if string(got) != plaintext || gotKind != KindCredential {
		t.Errorf("回读 = (%q, %s), want (%q, credential)", got, gotKind, plaintext)
	}
}

// Scenario《身份画像作为机密治理》：cookies + 行为参数按 (profile, seed)
// 加密写入、可按 (profile, seed) 取用，磁盘上无 cookie 明文。
func TestIdentityProfileGovernedAsSecret(t *testing.T) {
	v, dbPath := newTestVault(t)
	ctx := context.Background()
	const cookieValue = "session-token-abcdef123456"

	ip := IdentityProfile{
		Profile:  "berlin-desktop",
		Seed:     "seed-42",
		Cookies:  json.RawMessage(`[{"name":"sid","value":"` + cookieValue + `"}]`),
		Behavior: map[string]any{"typing_wpm": 62.5, "mouse_jitter": "low"},
	}
	if err := v.PutIdentityProfile(ctx, ip); err != nil {
		t.Fatalf("PutIdentityProfile: %v", err)
	}

	kind, ct := rawRow(t, dbPath, IdentityKey("berlin-desktop", "seed-42"))
	if kind != string(KindIdentityProfile) {
		t.Errorf("kind = %q, want identity_profile", kind)
	}
	if strings.Contains(ct, cookieValue) {
		t.Error("身份画像的 cookie 明文出现在密文列，违反 I-5")
	}

	got, err := v.GetIdentityProfile(ctx, "berlin-desktop", "seed-42")
	if err != nil {
		t.Fatalf("GetIdentityProfile: %v", err)
	}
	if got.Profile != "berlin-desktop" || got.Seed != "seed-42" {
		t.Errorf("(profile, seed) = (%s, %s), want (berlin-desktop, seed-42)", got.Profile, got.Seed)
	}
	if !strings.Contains(string(got.Cookies), cookieValue) {
		t.Error("回读的 cookies 丢失")
	}
	if got.Behavior["mouse_jitter"] != "low" {
		t.Errorf("行为参数回读 = %v", got.Behavior)
	}

	// 身份画像与其它机密同库同治理：List 可按类别枚举（元数据，无密文）。
	entries, err := v.List(ctx, KindIdentityProfile)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 1 || entries[0].Key != IdentityKey("berlin-desktop", "seed-42") {
		t.Errorf("List(identity_profile) = %+v", entries)
	}
}

// Scenario《主密钥缺失/非法时结构化报错》：不降级明文存储、不 panic，
// 错误可经 errors.Is 判定且不回显密钥内容。
func TestMasterKeyMissingStructuredError(t *testing.T) {
	cases := []struct {
		name    string
		env     string
		wantErr error
	}{
		{"缺失", "", ErrMasterKeyMissing},
		{"非法编码", "not-a-key!!!", ErrMasterKeyInvalid},
		{"长度不足", hex.EncodeToString([]byte("short")), ErrMasterKeyInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(DefaultKeyEnv, tc.env)
			store, err := OpenSQLite(filepath.Join(t.TempDir(), "vault.db"))
			if err != nil {
				t.Fatalf("OpenSQLite: %v", err)
			}
			v := NewVault(store, NewEnvKeyProvider(""))

			err = v.PutSecret(context.Background(), "ecom.login", KindCredential, []byte("pw"))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("PutSecret err = %v, want errors.Is(%v)", err, tc.wantErr)
			}
			if tc.env != "" && strings.Contains(err.Error(), tc.env) {
				t.Error("错误信息回显了密钥取值")
			}
			// 读路径同样结构化报错，不返回垃圾明文。
			if _, _, err := v.GetSecret(context.Background(), "ecom.login"); err == nil {
				t.Error("GetSecret 在主密钥不可用时未报错")
			}
		})
	}
}

// 迁移幂等 + 与 runmodel/registry 共库不冲突的最小验证：同一连接重复
// Migrate 不报错，vault_schema_migrations 自有记账。
func TestMigrateIdempotent(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 3; i++ {
		if err := Migrate(db); err != nil {
			t.Fatalf("Migrate #%d: %v", i, err)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM vault_schema_migrations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != len(migrations) {
		t.Errorf("迁移记账 = %d, want %d", n, len(migrations))
	}
}
