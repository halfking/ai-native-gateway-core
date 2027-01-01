package memoraauto

import "testing"

func TestDecodeConfigAcceptsKxmemoryEndpointAlias(t *testing.T) {
	yamlBody := []byte("enabled: true\nbackend: kxmemory\nkxmemory_endpoint: http://example.invalid/api/sessions/ingest\n")
	cfg, err := DecodeConfig(yamlBody)
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	if cfg.ResolvedBackend() != BackendKxmemory {
		t.Fatalf("backend = %q, want kxmemory", cfg.ResolvedBackend())
	}
	if cfg.KxmemoryURL != "http://example.invalid/api/sessions/ingest" {
		t.Fatalf("KxmemoryURL = %q, want alias value", cfg.KxmemoryURL)
	}
}

func TestDecodeConfigPrefersKxmemoryURLOverAlias(t *testing.T) {
	yamlBody := []byte("kxmemory_url: http://primary.invalid/ingest\nkxmemory_endpoint: http://alias.invalid/ingest\n")
	cfg, err := DecodeConfig(yamlBody)
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	if cfg.KxmemoryURL != "http://primary.invalid/ingest" {
		t.Fatalf("KxmemoryURL = %q, want primary", cfg.KxmemoryURL)
	}
}

func TestDecodeConfigKeepsDefaultBackendKxmemory(t *testing.T) {
	cfg, err := DecodeConfig([]byte("enabled: true\n"))
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	if cfg.ResolvedBackend() != BackendKxmemory {
		t.Fatalf("backend = %q", cfg.ResolvedBackend())
	}
}
