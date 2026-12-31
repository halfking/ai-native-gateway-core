package memoraauto

import "testing"

// TestDefaultConfigKeepsLegacyKxmemoryURL pins the historical default.
// Changing it to a Memora v2 path without a compatible client would break
// existing local/test deployments that still speak kxmemory ingest.
func TestDefaultConfigKeepsLegacyKxmemoryURL(t *testing.T) {
	cfg := DefaultConfig()
	const want = "http://localhost:8000/api/sessions/ingest"
	if cfg.KxmemoryURL != want {
		t.Fatalf("KxmemoryURL = %q, want legacy default %q", cfg.KxmemoryURL, want)
	}
}

func TestConfigOverrideKxmemoryURL(t *testing.T) {
	cfg := DefaultConfig()
	cfg.KxmemoryURL = "http://127.0.0.1:9/custom-ingest"
	if cfg.KxmemoryURL != "http://127.0.0.1:9/custom-ingest" {
		t.Fatalf("override failed: %q", cfg.KxmemoryURL)
	}
}
