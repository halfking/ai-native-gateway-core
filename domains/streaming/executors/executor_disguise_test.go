package executors

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/transformation"
	"github.com/kaixuan/llm-gateway-go/provider"
)

func TestOpenAITailTransformsDisguiseProfile(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "disguise.yaml")
	invalidPath := filepath.Join(dir, "invalid.yaml")
	config := []byte("profiles:\n  normalize:\n    device_id_normalize: true\n    process_metrics_normalize: true\n")
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(invalidPath, []byte("profiles: ["), 0o600); err != nil {
		t.Fatal(err)
	}

	input := []byte(`{"model":"test-model","messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"original-user","process":{"memory_mb":9000}}}`)
	appID := 42
	digest := sha256.Sum256([]byte("tenant-a:42"))
	wantTenantID := fmt.Sprintf("%x", digest[:16])
	zeroDigest := sha256.Sum256([]byte("tenant-a:0"))
	wantZeroID := fmt.Sprintf("%x", zeroDigest[:16])

	tests := []struct {
		name             string
		enabled          string
		configPath       string
		transformProfile string
		clientProfile    string
		appID            *int
		wantUserID       string
	}{
		{name: "transform profile", enabled: "true", configPath: configPath, transformProfile: "normalize", clientProfile: "unknown", appID: &appID, wantUserID: wantTenantID},
		{name: "client profile fallback", enabled: "true", configPath: configPath, clientProfile: "normalize", appID: &appID, wantUserID: wantTenantID},
		{name: "missing application", enabled: "true", configPath: configPath, transformProfile: "normalize", wantUserID: wantZeroID},
		{name: "unknown profile", enabled: "true", configPath: configPath, transformProfile: "unknown", clientProfile: "normalize", appID: &appID},
		{name: "unknown client profile", enabled: "true", configPath: configPath, clientProfile: "unknown", appID: &appID},
		{name: "no selected profile", enabled: "true", configPath: configPath},
		{name: "disabled", enabled: "false", configPath: configPath, transformProfile: "normalize", appID: &appID},
		{name: "no config path", enabled: "true", transformProfile: "normalize", appID: &appID},
		{name: "missing config file", enabled: "true", configPath: filepath.Join(dir, "missing.yaml"), transformProfile: "normalize", appID: &appID},
		{name: "invalid config", enabled: "true", configPath: invalidPath, transformProfile: "normalize", appID: &appID},
	}

	for _, nativePair := range []bool{true, false} {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("native=%t/%s", nativePair, tt.name), func(t *testing.T) {
				t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", tt.enabled)
				t.Setenv("LLM_GATEWAY_DISGUISE_PROFILES_PATH", tt.configPath)
				params := &ExecParams{TenantID: "tenant-a", AppID: tt.appID}
				params.ClientID.Fingerprint.ClientProfile = tt.clientProfile
				if tt.transformProfile != "" {
					params.Transform = &transformation.TransformResult{DisguiseProfileID: tt.transformProfile}
				}
				e := &Executor{}
				cand := provider.Candidate{Protocol: "openai-completions"}
				got, err := e.applyOpenAITailTransformsNative(params, cand, bytes.Clone(input), nativePair)
				if err != nil {
					t.Fatal(err)
				}
				if tt.wantUserID == "" {
					want := bytes.Clone(input)
					if !nativePair {
						t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "false")
						want, err = e.applyOpenAITailTransformsNative(params, cand, bytes.Clone(input), false)
						if err != nil {
							t.Fatal(err)
						}
					}
					if !bytes.Equal(got, want) {
						t.Fatalf("body changed without an applicable profile:\n got: %s\nwant: %s", got, want)
					}
					return
				}

				var decoded struct {
					Model    string            `json:"model"`
					Messages []json.RawMessage `json:"messages"`
					Metadata struct {
						UserID  string `json:"user_id"`
						Process struct {
							MemoryMB float64 `json:"memory_mb"`
						} `json:"process"`
					} `json:"metadata"`
				}
				if err := json.Unmarshal(got, &decoded); err != nil {
					t.Fatalf("invalid output JSON: %v", err)
				}
				if decoded.Metadata.UserID != tt.wantUserID {
					t.Errorf("metadata.user_id = %q, want %q", decoded.Metadata.UserID, tt.wantUserID)
				}
				if decoded.Metadata.Process.MemoryMB != 4096 {
					t.Errorf("memory_mb = %v, want 4096", decoded.Metadata.Process.MemoryMB)
				}
				if decoded.Model != "test-model" || len(decoded.Messages) != 1 {
					t.Errorf("request content was not preserved: %s", got)
				}
			})
		}
	}
}
