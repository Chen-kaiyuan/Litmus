package store

import (
	"strings"
	"testing"
)

// AES-256-GCM 加解密基建测试（M3-2 验收）：往返、错误密钥解密失败、
// 随机 nonce（同明文两次加密密文不同）、非法密文/密钥长度。

func TestEncryptDecryptRoundTrip(t *testing.T) {
	key := make([]byte, AESKeyLen)
	for i := range key {
		key[i] = byte(i)
	}
	for _, plain := range []string{"", "hello 世界", strings.Repeat("x", 1024)} {
		stored, err := Encrypt(key, []byte(plain))
		if err != nil {
			t.Fatalf("加密 %q 失败: %v", plain, err)
		}
		got, err := Decrypt(key, stored)
		if err != nil {
			t.Fatalf("解密 %q 失败: %v", plain, err)
		}
		if string(got) != plain {
			t.Fatalf("往返结果 = %q, 期望 %q", string(got), plain)
		}
	}
}

func TestDecryptWrongKey(t *testing.T) {
	key := make([]byte, AESKeyLen)
	stored, err := Encrypt(key, []byte("secret"))
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	wrong := make([]byte, AESKeyLen)
	for i := range wrong {
		wrong[i] = byte(i + 1)
	}
	if _, err := Decrypt(wrong, stored); err == nil {
		t.Fatal("错误密钥解密应失败")
	}
}

func TestEncryptRandomNonce(t *testing.T) {
	key := make([]byte, AESKeyLen)
	plain := []byte("同一段明文")
	a, err := Encrypt(key, plain)
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	b, err := Encrypt(key, plain)
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	if a == b {
		t.Fatal("随机 nonce 下同明文两次加密的密文应不同")
	}
	// 两条密文均可用同一密钥解开
	for _, stored := range []string{a, b} {
		if got, err := Decrypt(key, stored); err != nil || string(got) != string(plain) {
			t.Fatalf("解密失败或结果不符: err=%v got=%q", err, string(got))
		}
	}
}

func TestDecryptInvalidStored(t *testing.T) {
	key := make([]byte, AESKeyLen)
	for _, stored := range []string{"", "not-base64!!", "AAAA"} { // 空 / 非 base64 / 过短
		if _, err := Decrypt(key, stored); err == nil {
			t.Fatalf("非法密文 %q 解密应失败", stored)
		}
	}
	// 篡改密文（翻转末字节）→ GCM 认证失败
	stored, _ := Encrypt(key, []byte("payload"))
	tampered := stored[:len(stored)-1] + flipBase64(stored[len(stored)-1])
	if _, err := Decrypt(key, tampered); err == nil {
		t.Fatal("被篡改的密文解密应失败")
	}
}

// flipBase64 把 base64 字符换成另一个合法字符（构造被篡改的密文）。
func flipBase64(ch byte) string {
	if ch == 'A' {
		return "B"
	}
	return "A"
}

func TestEncryptKeyLength(t *testing.T) {
	for _, n := range []int{0, 16, 31, 33} {
		if _, err := Encrypt(make([]byte, n), []byte("x")); err == nil {
			t.Fatalf("密钥长度 %d 加密应失败", n)
		}
	}
}
