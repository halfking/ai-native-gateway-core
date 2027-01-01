package memoraauto

import (
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// DecodeConfig parses YAML into Config and accepts the historical
// kxmemory_endpoint alias when kxmemory_url is absent from the document.
// Backend defaults remain kxmemory; this never selects memora_v2 implicitly.
func DecodeConfig(data []byte) (*Config, error) {
	cfg := DefaultConfig()
	raw := map[string]any{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	if _, hasURL := raw["kxmemory_url"]; !hasURL {
		if v, ok := raw["kxmemory_endpoint"]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				cfg.KxmemoryURL = strings.TrimSpace(s)
			}
		}
	}
	return cfg, nil
}
