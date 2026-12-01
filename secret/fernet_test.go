package secret

import (
	"encoding/base64"
	"testing"
)

func TestDecryptFernetPythonToken(t *testing.T) {
	key, err := FernetKeyFromSecret("", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	got, err := DecryptFernet([]byte("gAAAAABqFnoxaiaW-xfzoiIZjE-7WrhwY6GAe241ir6CzS-ywsLI1gTe8QdKvN1mHgdX6WieRaY6c0ErYbdXz-6-FIwqjT66jA=="), key)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if got != "sk-test-secret" {
		t.Fatalf("expected sk-test-secret, got %q", got)
	}
}

func TestFernetKeyDerivedFromSecret(t *testing.T) {
	key, err := FernetKeyFromSecret("01234567890123456789012345678901", "")
	if err != nil {
		t.Fatalf("derive key: %v", err)
	}
	if len(key) != 32 {
		t.Fatalf("expected 32 byte key, got %d", len(key))
	}
}

// 2026-12-01 本地排查轮：EK 含标准 base64 字符（'+'/'/'）时 URL-safe 双解码
// 全失败，fernet 分支静默失效（本地实撞：vapeur 凭据全部 unknown format）。
// 修法是 StdEncoding 兜底；本测试钉住「同一 32 字节密钥的三种字母表写法必须
// 解出相同字节」——否则未来再把兜底删掉，门不会红。
func TestFernetKeyFromSecretAcceptsStdEncoding(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i)
	}
	urlsafe := base64.URLEncoding.EncodeToString(raw)
	std := base64.StdEncoding.EncodeToString(raw)

	fromURL, err := FernetKeyFromSecret("", urlsafe)
	if err != nil {
		t.Fatalf("urlsafe key: %v", err)
	}
	fromStd, err := FernetKeyFromSecret("", std)
	if err != nil {
		t.Fatalf("std key: %v", err)
	}
	if string(fromURL) != string(fromStd) {
		t.Fatalf("std encoding decoded to different bytes than urlsafe")
	}
}

// 同族缺口：KeyringFromEnv 的 decodeBase64URLKey 也要接受标准字母表（同轮修）。
func TestKeyringFromEnvAcceptsStdEncoding(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(0xA0 + byte(i))
	}
	std := base64.StdEncoding.EncodeToString(raw)

	t.Setenv("KEYRING_JSON", "")
	t.Setenv("KEYRING_CURRENT_KID", "")
	kr, err := KeyringFromEnv("", std)
	if err != nil {
		t.Fatalf("keyring from std CEK: %v", err)
	}
	got, gerr := kr.getKey("legacy")
	if gerr != nil {
		t.Fatalf("legacy key: %v", gerr)
	}
	var want [32]byte
	copy(want[:], raw)
	if got != want {
		t.Fatalf("std CEK decoded to different bytes")
	}
}
