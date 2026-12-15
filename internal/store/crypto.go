package store

// AES-256-GCM 加解密工具（M3-2 落基建，M3-3 环境变量敏感值加密使用）。
// 设计（docs/m3-plan.md §3）：密钥 32 字节（base64 存 config security.encryption_key，
// 环境变量 LITMUS_ENCRYPTION_KEY 覆盖，零密钥入库）；存储格式 base64(nonce||密文)；
// 每次加密生成随机 12 字节 nonce（同明文两次加密密文不同）。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

// AESKeyLen 加密密钥长度（字节）：AES-256。
const AESKeyLen = 32

// gcmNonceLen GCM 标准 nonce 长度（字节）。
const gcmNonceLen = 12

// ErrBadCipherText 密文格式非法或解密失败（不区分细节，避免向调用方泄露可探 probing 的差异）。
var ErrBadCipherText = errors.New("密文格式非法或解密失败")

// Encrypt 以 AES-256-GCM 加密，返回 base64(nonce||密文) 存储格式。
// key 必须为 32 字节（AESKeyLen），明文可为任意字节（含空）。
func Encrypt(key, plaintext []byte) (string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcmNonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("生成随机 nonce: %w", err)
	}
	sealed := gcm.Seal(nil, nonce, plaintext, nil)
	return base64.StdEncoding.EncodeToString(append(nonce, sealed...)), nil
}

// Decrypt 解开 Encrypt 的存储格式（base64(nonce||密文)）。
// 密钥不符或密文被篡改时返回 ErrBadCipherText（GCM 认证失败与格式错误统一文案）。
func Decrypt(key []byte, stored string) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return nil, ErrBadCipherText
	}
	if len(raw) < gcmNonceLen+gcm.Overhead() {
		return nil, ErrBadCipherText
	}
	plain, err := gcm.Open(nil, raw[:gcmNonceLen], raw[gcmNonceLen:], nil)
	if err != nil {
		return nil, ErrBadCipherText
	}
	return plain, nil
}

// newGCM 构造 AES-256-GCM（密钥长度不合法返回错误，调用方负责明确提示）。
func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != AESKeyLen {
		return nil, fmt.Errorf("加密密钥长度 = %d 字节，期望 %d（AES-256）", len(key), AESKeyLen)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("构造 AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("构造 GCM: %w", err)
	}
	return gcm, nil
}
