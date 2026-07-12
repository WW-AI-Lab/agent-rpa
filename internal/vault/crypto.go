// crypto.go 实现机密的对称加密本体（tasks 4.1，design D9/Open Questions）：
// AES-256-GCM（标准库），随机 nonce 前置在密文里存储——无需额外列，
// 且保证同一明文两次加密产生不同密文（不可做相等性推断）。
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
	"io"
)

// seal 加密明文，返回 nonce||ciphertext||tag。
// aad 绑定存储 key：把密文整行移植到另一个 key 下会解密失败，
// 防止"用低敏 key 的读权限换取高敏密文"的移花接木。
func seal(key []byte, aad string, plaintext []byte) ([]byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("vault: 生成 nonce: %w", err)
	}
	return aead.Seal(nonce, nonce, plaintext, []byte(aad)), nil
}

// openSealed 解密 seal 的产物。任何失败只返回 ErrDecrypt：
// AEAD 底层错误不外泄，调用方（Broker）再附上占位引用。
func openSealed(key []byte, aad string, sealed []byte) ([]byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < aead.NonceSize() {
		return nil, ErrDecrypt
	}
	nonce, ct := sealed[:aead.NonceSize()], sealed[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, ct, []byte(aad))
	if err != nil {
		return nil, ErrDecrypt
	}
	return plain, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != masterKeyLen {
		return nil, fmt.Errorf("%w：长度须为 %d 字节", ErrMasterKeyInvalid, masterKeyLen)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMasterKeyInvalid, err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMasterKeyInvalid, err)
	}
	return aead, nil
}

// zeroBytes 清零敏感字节。Go 无法清零字符串，[]byte 是明文生命周期
// 最小化的最深防线（与 interpreter.Secret.zero 同构）。
func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
