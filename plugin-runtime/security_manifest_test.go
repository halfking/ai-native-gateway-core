package pluginruntime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSecurityFixture(t *testing.T, securityJSON string) string {
	t.Helper()
	dir := t.TempDir()
	manifest := `{
  "schema_version": 3,
  "plugin_id": "fixture-sec",
  "display_name": "Fixture",
  "plugin_version": "0.1.0",
  "build_seq": 1,
  "channel": "dev",
  "gateway_compatibility": {"min_version": "2.5.0", "max_version": "", "api_contract": "gateway-plugin-v2"},
  "api": "^1.0",
  "requires": ["gateway"],
  "provides": ["sec.redactor.default"],
  "bindings": [],
  "essential": false,
  "runtime": {"entrypoint": "bin/fixture", "protocol": "http-unix-socket", "health_path": "/plugin/healthz", "handshake_path": "/plugin/handshake", "shutdown_grace_seconds": 5},
  "activation": {"module_key": "fixture-sec", "license_required": false}
}`
	if err := os.WriteFile(filepath.Join(dir, "plugin-manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if securityJSON != "" {
		if err := os.WriteFile(filepath.Join(dir, "security.json"), []byte(securityJSON), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "plugin-manifest.json")
}

const validFixtureSecurity = `{
  "schema_version": 1,
  "plugin_id": "fixture-sec",
  "capability_id": "sec.redactor.default",
  "overrides_builtin": true,
  "security_class": true,
  "kind": "redactor",
  "points": ["P3"],
  "data_access": "plaintext",
  "trust_domain": "same_host",
  "network_egress": [],
  "timeout_ms": 300,
  "failure_policy": "fallback_builtin",
  "bank_profile_failure_policy": "fail_closed",
  "default_profile_fallback_to_builtin": true
}`

func TestLoadManifestSecurityJSON(t *testing.T) {
	t.Run("absent security.json is allowed", func(t *testing.T) {
		m, err := LoadManifest(writeSecurityFixture(t, ""))
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if m.Security != nil {
			t.Fatalf("expected nil Security, got %+v", m.Security)
		}
	})

	t.Run("valid security.json is loaded and cross-checked", func(t *testing.T) {
		m, err := LoadManifest(writeSecurityFixture(t, validFixtureSecurity))
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if m.Security == nil || m.Security.CapabilityID != "sec.redactor.default" || m.Security.Kind != "redactor" {
			t.Fatalf("unexpected Security: %+v", m.Security)
		}
	})

	negatives := []struct {
		name string
		sec  string
		want string
	}{
		{
			name: "plaintext with egress",
			sec:  strings.Replace(validFixtureSecurity, `"network_egress": []`, `"network_egress": ["https://dlp.example.com"]`, 1),
			want: "plaintext data_access is forbidden",
		},
		{
			name: "plaintext in an untrusted domain",
			sec:  strings.Replace(validFixtureSecurity, `"trust_domain": "same_host"`, `"trust_domain": "external"`, 1),
			want: "plaintext data_access requires in_process or same_host trust_domain",
		},
		{
			name: "invalid kind",
			sec:  strings.Replace(validFixtureSecurity, `"kind": "redactor"`, `"kind": "not_a_kind"`, 1),
			want: "invalid kind",
		},
		{
			name: "bank fail_open for security_class",
			sec:  strings.Replace(validFixtureSecurity, `"failure_policy": "fallback_builtin"`, `"failure_policy": "fail_open"`, 1),
			want: "fail_open is forbidden",
		},
		{
			name: "plugin_id mismatch",
			sec:  strings.Replace(validFixtureSecurity, `"plugin_id": "fixture-sec"`, `"plugin_id": "other"`, 1),
			want: "does not match plugin-manifest.json plugin_id",
		},
		{
			name: "capability mismatch",
			sec:  strings.Replace(validFixtureSecurity, `"capability_id": "sec.redactor.default"`, `"capability_id": "sec.unknown"`, 1),
			want: "is not declared in plugin-manifest.json provides",
		},
		{
			name: "unknown field",
			sec:  strings.Replace(validFixtureSecurity, `"schema_version": 1,`, `"schema_version": 1, "extra": true,`, 1),
			want: "unknown field",
		},
		{
			name: "invalid data_access enum",
			sec:  strings.Replace(validFixtureSecurity, `"data_access": "plaintext"`, `"data_access": "original_text"`, 1),
			want: "invalid data_access",
		},
		{
			name: "trailing json value",
			sec:  validFixtureSecurity + "\n{\"extra\": true}",
			want: "unexpected trailing",
		},
	}
	for _, tc := range negatives {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadManifest(writeSecurityFixture(t, tc.sec))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestLoadManifestSecurityJSONRequiresDeclaredCapability(t *testing.T) {
	dir := t.TempDir()
	manifest := `{
  "schema_version": 3,
  "plugin_id": "fixture-sec",
  "display_name": "Fixture",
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
  "activation": {"module_key": "fixture-sec", "license_required": false}
}`
	if err := os.WriteFile(filepath.Join(dir, "plugin-manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "security.json"), []byte(validFixtureSecurity), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadManifest(filepath.Join(dir, "plugin-manifest.json"))
	if err == nil || !strings.Contains(err.Error(), "is not declared in plugin-manifest.json provides") {
		t.Fatalf("expected empty provides to reject security capability, got %v", err)
	}
}
