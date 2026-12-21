package freediscovery

import "testing"

func TestOllamaPresetIsKeylessLocalProvider(t *testing.T) {
	p := GetPreset("ollama")
	if p == nil {
		t.Fatal("ollama preset is missing")
	}
	if p.ProviderCode != "ollama" {
		t.Fatalf("provider code = %q, want ollama", p.ProviderCode)
	}
	if p.BaseURL != "http://host.docker.internal:11434/v1" {
		t.Fatalf("base URL = %q, want local Ollama OpenAI endpoint", p.BaseURL)
	}
	if p.APIType != APITypeOpenAICompletions {
		t.Fatalf("API type = %q, want %q", p.APIType, APITypeOpenAICompletions)
	}
	if p.APIKeyEnv != "" {
		t.Fatalf("API key env = %q, want keyless", p.APIKeyEnv)
	}
	if p.TosVerdict != "caution" {
		t.Fatalf("ToS verdict = %q, want caution for model-specific licenses", p.TosVerdict)
	}

	req := PresetToCreateRequest(p)
	if req.ModelsEndpoint != "/models" {
		t.Fatalf("models endpoint = %q, want /models", req.ModelsEndpoint)
	}
	if msg := req.ValidateCreate(); msg != "" {
		t.Fatalf("keyless Ollama request is invalid: %s", msg)
	}
}

func TestOllamaPresetTreatsModelsAsLocalFreeCapacity(t *testing.T) {
	p := GetPreset("ollama")
	if p == nil || p.FreeOf == nil || p.PoolKeyOf == nil || p.QuotaEstimator == nil {
		t.Fatal("ollama preset must define local free-model hooks")
	}

	for _, modelID := range []string{"llama3.2:3b", "qwen3:8b", "custom-model"} {
		if !p.FreeOf(modelEntry{ID: modelID}) {
			t.Errorf("model %q was not classified as locally free", modelID)
		}
		if got := p.PoolKeyOf(modelID); got != "ollama-local-pool" {
			t.Errorf("pool key for %q = %q, want ollama-local-pool", modelID, got)
		}
		monthly, daily := p.QuotaEstimator(modelID)
		if monthly != 0 || daily != 0 {
			t.Errorf("quota for %q = (%d,%d), want zero/unbounded estimate", modelID, monthly, daily)
		}
	}
	for _, modelID := range []string{"gemma4:cloud", "qwen3-cloud", "GEMMA4:CLOUD", "qwen3-CLOUD"} {
		if p.FreeOf(modelEntry{ID: modelID}) {
			t.Errorf("cloud model %q must not be classified as locally free", modelID)
		}
	}
	for _, modelID := range []string{"", "  "} {
		if p.FreeOf(modelEntry{ID: modelID}) {
			t.Errorf("blank model %q must not be classified as locally free", modelID)
		}
	}
	for _, modelID := range []string{"cloud:gemma4", "qwen3-cloudy"} {
		if !p.FreeOf(modelEntry{ID: modelID}) {
			t.Errorf("non-cloud-suffix model %q should remain locally free", modelID)
		}
	}
}

func TestOllamaPresetIsListed(t *testing.T) {
	for _, code := range ListPresetCodes() {
		if code == "ollama" {
			return
		}
	}
	t.Fatal("ollama preset is not listed")
}
