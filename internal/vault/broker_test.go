// broker_test.go 覆盖 spec「Secret Broker 解引用与注入」两组 scenario
// （tasks 4.2）：占位解引用仅入运行内存、解引用失败不泄漏明文。
package vault

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
)

// Scenario《占位解引用仅入运行内存》：Resolve 返回明文，而 Store 层与
// 库表直读处处只见密文/占位。
func TestResolvePlaintextOnlyInMemory(t *testing.T) {
	v, dbPath := newTestVault(t)
	ctx := context.Background()
	const plaintext = "s3cret-login-pa55word"

	if err := v.PutSecret(ctx, "ecom.login", KindCredential, []byte(plaintext)); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}

	broker := NewBroker(v, nil)
	// 经 M1 冻结的接口形态消费，锁定契约可替换性（I-1 同款手法）。
	var resolver interpreter.VaultResolver = broker

	got, err := resolver.Resolve(ctx, "%vault:ecom.login%")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != plaintext {
		t.Errorf("Resolve = %q, want %q", got, plaintext)
	}

	// Store 层（密文记录）与库表直读均无明文。
	rec, err := v.store.Get(ctx, "ecom.login")
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	if strings.Contains(string(rec.Ciphertext), plaintext) {
		t.Error("Store 记录含明文")
	}
	if _, ct := rawRow(t, dbPath, "ecom.login"); strings.Contains(ct, plaintext) {
		t.Error("库表直读含明文")
	}
}

// Scenario《解引用失败不泄漏明文》：key 不存在、占位格式非法、解密失败
// 三条失败路径的错误信息都只含占位引用，绝不含库中任何明文。
func TestResolveFailureLeaksNoPlaintext(t *testing.T) {
	v, _ := newTestVault(t)
	ctx := context.Background()
	const plaintext = "top-secret-value-should-never-leak"

	if err := v.PutSecret(ctx, "ecom.login", KindCredential, []byte(plaintext)); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}
	broker := NewBroker(v, nil)

	t.Run("key 不存在", func(t *testing.T) {
		_, err := broker.Resolve(ctx, "%vault:missing.key%")
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want errors.Is(ErrNotFound)", err)
		}
		if !strings.Contains(err.Error(), "%vault:missing.key%") {
			t.Errorf("错误信息缺少占位引用: %v", err)
		}
		if strings.Contains(err.Error(), plaintext) {
			t.Error("错误信息泄漏了明文")
		}
	})

	t.Run("占位格式非法", func(t *testing.T) {
		for _, bad := range []string{"ecom.login", "%vault:%", "%vault:has space%", "vault:ecom.login"} {
			_, err := broker.Resolve(ctx, bad)
			if !errors.Is(err, ErrBadRef) {
				t.Errorf("Resolve(%q) err = %v, want errors.Is(ErrBadRef)", bad, err)
			}
			if err != nil && strings.Contains(err.Error(), plaintext) {
				t.Error("错误信息泄漏了明文")
			}
		}
	})

	t.Run("解密失败（密钥轮换）", func(t *testing.T) {
		// 换掉主密钥后旧密文解不开：报结构化错误而非返回乱码明文。
		t.Setenv(DefaultKeyEnv, strings.Repeat("ff", 32))
		_, err := broker.Resolve(ctx, "%vault:ecom.login%")
		if !errors.Is(err, ErrDecrypt) {
			t.Fatalf("err = %v, want errors.Is(ErrDecrypt)", err)
		}
		if !strings.Contains(err.Error(), "%vault:ecom.login%") {
			t.Errorf("错误信息缺少占位引用: %v", err)
		}
		if strings.Contains(err.Error(), plaintext) {
			t.Error("错误信息泄漏了明文")
		}
	})
}

// AAD 绑定 key：把一条密文整行移植到另一个 key 下 MUST 解密失败——
// 密文不可跨 key 移花接木（crypto.go 的设计动机）。
func TestCiphertextBoundToKey(t *testing.T) {
	v, _ := newTestVault(t)
	ctx := context.Background()

	if err := v.PutSecret(ctx, "ecom.login", KindCredential, []byte("pw")); err != nil {
		t.Fatal(err)
	}
	rec, err := v.store.Get(ctx, "ecom.login")
	if err != nil {
		t.Fatal(err)
	}
	rec.Key = "other.key"
	if err := v.store.Put(ctx, *rec); err != nil {
		t.Fatal(err)
	}
	if _, _, err := v.GetSecret(ctx, "other.key"); !errors.Is(err, ErrDecrypt) {
		t.Errorf("移植密文解密 err = %v, want errors.Is(ErrDecrypt)", err)
	}
}
