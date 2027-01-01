package executors

import (
	"log/slog"

	"github.com/kaixuan/llm-gateway-go/disguise"
)

// applyDisguiseProfile applies named disguise profiles when enabled.
// Anthropic/Gemini bodies usually lack OpenAI metadata and remain unchanged,
// while env-block regex normalization can still take effect.
func applyDisguiseProfile(params *ExecParams, bodyBytes []byte) []byte {
	if params == nil || len(bodyBytes) == 0 {
		return bodyBytes
	}
	if !disguise.IsEnabled() || !disguise.ShouldApply(bodyBytes) {
		return bodyBytes
	}
	profileName := ""
	if params.Transform != nil && params.Transform.DisguiseProfileID != "" {
		profileName = params.Transform.DisguiseProfileID
	} else if params.ClientID.Fingerprint.ClientProfile != "" {
		profileName = params.ClientID.Fingerprint.ClientProfile
	}
	if profileName == "" {
		return bodyBytes
	}
	profile, ok := disguise.LoadProfiles("")[profileName]
	if !ok {
		return bodyBytes
	}
	applicationID := 0
	if params.AppID != nil {
		applicationID = *params.AppID
	}
	out, _ := disguise.Apply(bodyBytes, nil, &profile, params.TenantID, applicationID)
	slog.Debug("disguise layer applied", "profile", profileName)
	return out
}
