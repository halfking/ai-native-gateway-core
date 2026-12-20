package admin

// local_provider_decrypt_fallback_test.go — 2026-12-21 glimmer_1_5 现场修复。
//
// 锁定：kind='local' 的供应商凭据允许空密文（本地推理服务不校验
// Authorization）；数据面 provider/client.go 把空密文当「无 key」返回成功，
// 管理面必须同样归一化，否则会话 Ping / 健康检查 / 诊断对这样的凭据报
// "decrypt credential failed"。同时锁定：非 local 供应商的空密文仍 fail-closed，
// 非空损坏密文（如字面 [REDACTED:secret]）绝不被归一化或自动覆盖。

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
)

func TestNormalizeLocalProviderCiphertext(t *testing.T) {
	cases := []struct {
		name       string
		ciphertext string
		kind       string
		want       string
	}{
		{"local empty normalizes to placeholder", "", "local", localNoKeyPlaceholder},
		{"local uppercase kind", "", "LOCAL", localNoKeyPlaceholder},
		{"local non-empty untouched", "v1:k1:abc", "local", "v1:k1:abc"},
		{"local plaintext placeholder untouched", localNoKeyPlaceholder, "local", localNoKeyPlaceholder},
		{"cloud empty stays empty", "", "cloud", ""},
		{"missing kind empty stays empty", "", "", ""},
		{"cloud non-empty untouched", "v1:legacy:xyz", "cloud", "v1:legacy:xyz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeLocalProviderCiphertext(tc.ciphertext, tc.kind); got != tc.want {
				t.Fatalf("normalizeLocalProviderCiphertext(%q, %q) = %q, want %q",
					tc.ciphertext, tc.kind, got, tc.want)
			}
		})
	}
}

func TestDecryptCredStrForProviderKind(t *testing.T) {
	h := newTestHandlerWithKeyring(t)

	t.Run("local empty ciphertext yields placeholder", func(t *testing.T) {
		got, err := h.decryptCredStrForProviderKind("", "local")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != localNoKeyPlaceholder {
			t.Fatalf("got %q, want %q", got, localNoKeyPlaceholder)
		}
	})

	t.Run("local encrypted placeholder still decrypts", func(t *testing.T) {
		env, err := h.encryptCred([]byte(localNoKeyPlaceholder))
		if err != nil {
			t.Fatalf("encryptCred: %v", err)
		}
		got, err := h.decryptCredStrForProviderKind(env, "local")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != localNoKeyPlaceholder {
			t.Fatalf("got %q, want %q", got, localNoKeyPlaceholder)
		}
	})

	t.Run("cloud empty ciphertext remains fail-closed", func(t *testing.T) {
		if _, err := h.decryptCredStrForProviderKind("", "cloud"); err == nil {
			t.Fatal("cloud provider with empty ciphertext must still fail decryption")
		}
	})

	t.Run("local malformed non-empty ciphertext still fails", func(t *testing.T) {
		if _, err := h.decryptCredStrForProviderKind("[REDACTED:secret]", "local"); err == nil {
			t.Fatal("malformed non-empty ciphertext must not be normalized away")
		}
	})
}

func TestRepairLocalProviderEmptyCredentials(t *testing.T) {
	t.Run("backfills encrypted placeholder only for local empty rows", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()

		const envelope = "v1:legacy:repaired-placeholder"
		var encryptedInput string
		encryptor := func(pt []byte) (string, error) {
			encryptedInput = string(pt)
			return envelope, nil
		}

		mock.ExpectExec(regexp.QuoteMeta("UPDATE credentials c")).
			WithArgs([]byte(envelope)).
			WillReturnResult(pgxmock.NewResult("UPDATE", 1))

		repaired, err := RepairLocalProviderEmptyCredentials(context.Background(), mock, encryptor)
		if err != nil {
			t.Fatalf("RepairLocalProviderEmptyCredentials: %v", err)
		}
		if repaired != 1 {
			t.Fatalf("repaired = %d, want 1", repaired)
		}
		if encryptedInput != localNoKeyPlaceholder {
			t.Fatalf("encryptor got %q, want placeholder", encryptedInput)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet SQL expectations: %v", err)
		}
	})

	t.Run("SQL scopes to local kind and empty/NULL ciphertext", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()

		execPattern := `(?s)UPDATE credentials c.*p\.kind = 'local'.*octet_length\(c\.secret_ciphertext\) = 0`
		mock.ExpectExec(execPattern).
			WithArgs([]byte("v1:legacy:enc")).
			WillReturnResult(pgxmock.NewResult("UPDATE", 0))

		repaired, err := RepairLocalProviderEmptyCredentials(context.Background(), mock,
			func([]byte) (string, error) { return "v1:legacy:enc", nil })
		if err != nil {
			t.Fatalf("RepairLocalProviderEmptyCredentials: %v", err)
		}
		if repaired != 0 {
			t.Fatalf("repaired = %d, want 0", repaired)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet SQL expectations: %v", err)
		}
	})

	t.Run("encrypt failure aborts without touching DB", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()

		_, err = RepairLocalProviderEmptyCredentials(context.Background(), mock,
			func([]byte) (string, error) { return "", errors.New("no key") })
		if err == nil || !strings.Contains(err.Error(), "encrypt placeholder") {
			t.Fatalf("expected encrypt placeholder error, got %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unexpected DB call: %v", err)
		}
	})

	t.Run("nil encryptor is a no-op", func(t *testing.T) {
		repaired, err := RepairLocalProviderEmptyCredentials(context.Background(), nil, nil)
		if err != nil || repaired != 0 {
			t.Fatalf("got (%d, %v), want (0, nil)", repaired, err)
		}
	})
}
