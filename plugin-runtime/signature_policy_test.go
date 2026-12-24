package pluginruntime

import (
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/security/kernel"
)

// writeSignedManifestFixture writes a plugin manifest (plus an optional
// signature file) into a temp dir and returns the manifest path.
//
// sign=true 时用 priv 对**清单字节**做 ed25519 签名，写成 <manifest>.sig ——
// 这正是 VerifyManifestSignatureBytes 校验的那个文件。
func writeSignedManifestFixture(t *testing.T, manifest string, priv ed25519.PrivateKey, sign bool) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "plugin-manifest.json")
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if sign {
		if priv == nil {
			t.Fatal("priv key required to sign")
		}
		sig := ed25519.Sign(priv, []byte(manifest))
		if err := os.WriteFile(path+".sig", sig, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

const sigFixtureManifest = `{
  "schema_version": 3,
  "plugin_id": "fixture-signed",
  "display_name": "Fixture Signed",
  "plugin_version": "0.1.0",
  "build_seq": 1,
  "channel": "dev",
  "gateway_compatibility": {"min_version": "2.5.0", "max_version": "", "api_contract": "gateway-plugin-v2"},
  "api": "^1.0",
  "requires": ["gateway"],
  "provides": [],
  "bindings": [],
  "essential": false,
  "runtime": {"entrypoint": "bin/fixture", "protocol": "http-unix-socket", "health_path": "/plugin/healthz", "handshake_path": "/plugin/handshake", "shutdown_grace_seconds": 5},
  "activation": {"module_key": "fixture-signed", "license_required": false}
}`

// TestLoadManifestBankProfileForcesSignature —— Bank Security Profile 下
// 缺公钥 / 缺 .sig / 验签失败必须**拒载**；非 Bank 画像维持 v1 既有行为
// （不配公钥时照常加载，验签仍在 Supervisor.Start 发生）。
func TestLoadManifestBankProfileForcesSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)

	t.Run("bank profile without pubkey is rejected", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
		t.Setenv(PluginSigningPubkeyEnvKey, "")
		path := writeSignedManifestFixture(t, sigFixtureManifest, priv, true)
		_, err := LoadManifest(path)
		if err == nil || !strings.Contains(err.Error(), "requires a plugin signing public key") {
			t.Fatalf("expected missing-pubkey rejection, got %v", err)
		}
	})

	t.Run("bank profile with missing sig file is rejected", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
		t.Setenv(PluginSigningPubkeyEnvKey, pubHex)
		path := writeSignedManifestFixture(t, sigFixtureManifest, priv, false)
		_, err := LoadManifest(path)
		if err == nil || !strings.Contains(err.Error(), "missing .sig file") {
			t.Fatalf("expected missing-sig rejection, got %v", err)
		}
	})

	t.Run("bank profile with tampered manifest is rejected", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
		t.Setenv(PluginSigningPubkeyEnvKey, pubHex)
		path := writeSignedManifestFixture(t, sigFixtureManifest, priv, true)
		// 签名之后篡改清单字节。
		tampered := strings.Replace(sigFixtureManifest, `"display_name": "Fixture Signed"`, `"display_name": "Tampered"`, 1)
		if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadManifest(path)
		if err == nil || !strings.Contains(err.Error(), "signature verification failed") {
			t.Fatalf("expected tampered-manifest rejection, got %v", err)
		}
	})

	t.Run("bank profile with valid signature is accepted", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
		t.Setenv(PluginSigningPubkeyEnvKey, pubHex)
		path := writeSignedManifestFixture(t, sigFixtureManifest, priv, true)
		m, err := LoadManifest(path)
		if err != nil {
			t.Fatalf("expected signed manifest to load, got %v", err)
		}
		if m.PluginID != "fixture-signed" {
			t.Fatalf("unexpected manifest: %+v", m)
		}
	})

	t.Run("bank profile by tenant list also forces signature", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "bank-tenant-a")
		t.Setenv(PluginSigningPubkeyEnvKey, "")
		path := writeSignedManifestFixture(t, sigFixtureManifest, priv, true)
		_, err := LoadManifest(path)
		if err == nil || !strings.Contains(err.Error(), "requires a plugin signing public key") {
			t.Fatalf("expected bank-tenant rejection, got %v", err)
		}
	})

	t.Run("default profile without pubkey keeps loading", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
		t.Setenv(PluginSigningPubkeyEnvKey, "")
		path := writeSignedManifestFixture(t, sigFixtureManifest, priv, false)
		if _, err := LoadManifest(path); err != nil {
			t.Fatalf("default profile must keep the v1 load path working, got %v", err)
		}
	})
}

// TestSignaturePolicyFromEnvMirrorsKernelBankSwitch —— 加载链的 Bank 判定
// 必须与内核口径同源（同一个解析器），否则会出现「内核按 default 放行、
// 运行时按 bank 拒载」的互相打架。
func TestSignaturePolicyFromEnvMirrorsKernelBankSwitch(t *testing.T) {
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
	t.Setenv(PluginSigningPubkeyEnvKey, "")
	if p := SignaturePolicyFromEnv(); p.RequireSignature {
		t.Fatalf("default profile must not enforce signatures, got %+v", p)
	}

	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
	p := SignaturePolicyFromEnv()
	if !p.RequireSignature {
		t.Fatalf("bank profile must enforce signatures, got %+v", p)
	}
	kernelCfg, err := kernel.LoadConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !kernelCfg.BankProfileActive() {
		t.Fatalf("kernel config disagrees with the signature policy: %+v", kernelCfg)
	}
}
