package freediscovery

import (
	"net"
	"net/url"
	"sort"
	"strings"
)

// ProviderPreset built-in provider preset (sourced from Orbi
// templates/pi-providers/*.json, multi-tenantified).
// SeedTemplate uses the preset to create a template in one step, reducing
// manual entry.
type ProviderPreset struct {
	ProviderCode string
	DisplayName  string
	BaseURL      string
	APIType      APIType
	APIKeyEnv    string // empty = keyless
	TosURL       string
	TosVerdict   string
	TosNotes     string
	// FreeOf judges whether an upstream model entry is free
	// (nil = default :free suffix rule).
	FreeOf func(m modelEntry) bool
	// PoolKeyOf infers the shared quota pool (nil = no shared pool).
	PoolKeyOf func(modelID string) string
	// QuotaEstimator estimates the free quota (nil = no estimate, 0).
	QuotaEstimator func(modelID string) (monthly, daily int64)
}

// builtinPresets is the built-in preset registry. To add a new provider, just
// append here.
var builtinPresets = map[string]*ProviderPreset{
	"ollama": {
		ProviderCode: "ollama",
		DisplayName:  "Ollama (Local Free Models)",
		// The gateway normally runs in Docker while Ollama runs on the host.
		// Operators running both processes on the same host can override this
		// base URL with http://localhost:11434/v1 when creating the template.
		BaseURL: "http://host.docker.internal:11434/v1",
		APIType: APITypeOpenAICompletions,
		// Ollama's local OpenAI-compatible endpoint does not require a key.
		// Private destinations remain protected by HTTPScanner's SSRF guard.
		APIKeyEnv: "",
		TosURL:    "https://github.com/ollama/ollama/blob/main/LICENSE",
		// The server is MIT, but model checkpoints have independent licenses.
		TosVerdict: "caution",
		TosNotes:   "Local inference is free of upstream API charges; review each model checkpoint license and host capacity before enabling it",
		// Locally installed models have no per-request upstream charge. Ollama
		// can also expose signed-in cloud models, so exclude the documented
		// cloud suffixes instead of treating every /v1/models item as free.
		FreeOf: ollamaLocalModelIsFree,
		// All models share the capacity of the local Ollama host. This is a
		// grouping key for quota accounting, not a promise of hardware capacity.
		PoolKeyOf: func(string) string { return "ollama-local-pool" },
		// Zero means no externally published token quota is known. The pool key
		// still lets the quota tracker aggregate local-host usage.
		QuotaEstimator: func(string) (int64, int64) { return 0, 0 },
	},
	"groq": {
		ProviderCode: "groq",
		DisplayName:  "Groq Cloud (Free Tier)",
		BaseURL:      "https://api.groq.com/openai/v1",
		APIType:      APITypeOpenAICompletions,
		APIKeyEnv:    "$GROQ_API_KEY",
		TosURL:       "https://groq.com/terms-of-use/",
		TosVerdict:   "caution",
		TosNotes:     "Free tier documented (RPM/RPD/TPD limits); production proxy of free tier is a gray area — review before scale",
		// Groq free tier is metered per account+model: every model returned by
		// /models is usable on a free account.
		FreeOf: func(modelEntry) bool { return true },
		// Quota is counted per model (no cross-model shared pool).
		QuotaEstimator: func(string) (int64, int64) { return 0, 14400 },
	},
	"openrouter": {
		ProviderCode: "openrouter",
		DisplayName:  "OpenRouter (Free Models)",
		BaseURL:      "https://openrouter.ai/api/v1",
		APIType:      APITypeOpenAICompletions,
		APIKeyEnv:    "$OPENROUTER_API_KEY",
		TosURL:       "https://openrouter.ai/docs/api-reference/limits",
		TosVerdict:   "ok",
		TosNotes:     "':'-suffixed models are officially free; all :free models share one daily request pool per account",
		// The default rule already covers this (:free suffix / zero pricing);
		// explicitly left as nil.
		PoolKeyOf: func(modelID string) string {
			if strings.HasSuffix(modelID, ":free") {
				return "openrouter-free-pool"
			}
			return ""
		},
		QuotaEstimator: func(modelID string) (int64, int64) {
			if strings.HasSuffix(modelID, ":free") {
				return 0, 50
			}
			return 0, 0
		},
	},
	"google-ai-studio": {
		ProviderCode: "google-ai-studio",
		DisplayName:  "Google AI Studio (Free Tier)",
		BaseURL:      "https://generativelanguage.googleapis.com/v1beta",
		APIType:      APITypeGoogleGenerativeAI,
		APIKeyEnv:    "$GOOGLE_API_KEY",
		TosURL:       "https://ai.google.dev/gemini-api/terms",
		TosVerdict:   "caution",
		TosNotes:     "Free tier granted via AI Studio; Google may use prompts to improve products — not for sensitive workloads",
	},
	"siliconflow": {
		ProviderCode: "siliconflow",
		DisplayName:  "SiliconFlow (Free Models)",
		BaseURL:      "https://api.siliconflow.cn/v1",
		APIType:      APITypeOpenAICompletions,
		APIKeyEnv:    "$SILICONFLOW_API_KEY",
		TosURL:       "https://www.siliconflow.cn/agreement",
		TosVerdict:   "unknown",
		TosNotes:     "Free model list changes frequently; verify per-model pricing before import",
	},
	"zhipu": {
		ProviderCode: "zhipu",
		DisplayName:  "Zhipu BigModel (Free Models)",
		BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
		APIType:      APITypeOpenAICompletions,
		APIKeyEnv:    "$ZHIPU_API_KEY",
		TosURL:       "https://open.bigmodel.cn/dev/api/free",
		TosVerdict:   "unknown",
		TosNotes:     "glm-*-8b/9b flash models documented as free with RPM limits",
	},
}

func ollamaLocalModelIsFree(m modelEntry) bool {
	id := strings.ToLower(strings.TrimSpace(m.ID))
	return id != "" && !strings.HasSuffix(id, ":cloud") && !strings.HasSuffix(id, "-cloud")
}

// ollamaLocalEndpointAllowed keeps the Ollama preset's local-free semantics
// from being applied to Ollama Cloud or an unrelated public proxy. The generic
// scanner still performs the SSRF check. Operators may use a custom local host
// when it is explicitly present in LLM_GATEWAY_FD_PRIVATE_ALLOWLIST.
func ollamaLocalEndpointAllowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || host == "ollama.com" || strings.HasSuffix(host, ".ollama.com") {
		return false
	}
	switch host {
	case "localhost", "host.docker.internal", "ollama":
		return true
	}

	for _, rule := range PrivateAllowlistRules() {
		rule = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(rule, ".")))
		if rule == "" {
			continue
		}
		if ip := net.ParseIP(host); ip != nil {
			if ruleIP := net.ParseIP(rule); ruleIP != nil && ruleIP.Equal(ip) {
				return true
			}
			if _, network, parseErr := net.ParseCIDR(rule); parseErr == nil && network.Contains(ip) {
				return true
			}
			continue
		}
		if strings.HasPrefix(rule, "*.") && strings.HasSuffix(host, rule[1:]) {
			return true
		}
		if host == rule {
			return true
		}
	}
	return false
}

// GetPreset returns the built-in preset (nil if not found).
func GetPreset(providerCode string) *ProviderPreset {
	return builtinPresets[providerCode]
}

// ListPresetCodes returns all built-in preset codes (stable alphabetical output).
func ListPresetCodes() []string {
	codes := make([]string, 0, len(builtinPresets))
	for code := range builtinPresets {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}

// PresetToCreateRequest converts the preset into a create request (displayName
// can be overridden).
func PresetToCreateRequest(p *ProviderPreset) *CreateTemplateRequest {
	verdict := p.TosVerdict
	if verdict == "" {
		verdict = "unknown"
	}
	return &CreateTemplateRequest{
		ProviderCode:   p.ProviderCode,
		DisplayName:    p.DisplayName,
		BaseURL:        p.BaseURL,
		APIType:        p.APIType,
		APIKeyEnv:      p.APIKeyEnv,
		ModelsEndpoint: "/models",
		TosURL:         p.TosURL,
		TosVerdict:     verdict,
		TosNotes:       p.TosNotes,
	}
}
