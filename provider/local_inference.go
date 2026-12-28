package provider

import (
	"net/netip"
	"net/url"
	"strings"
)

// The catalog can group local and cloud offers under the same model. Only
// provider records describe where a particular attempt goes. A self-hosted
// Magpie gateway can relay to a cloud service even on a private address.
const directLocalSQL = `COALESCE(p.kind = 'local' AND p.category = 'self_host'
              AND p.egress_profile = 'direct' AND p.proxy_subscription_id IS NULL
              AND p.code !~* '^magpie([._-]|$)'
              AND COALESCE(p.catalog_code, '') !~* '^magpie([._-]|$)', false) AS direct_local`

// IsLocalInference requires a direct deployment and a private destination.
// Residency alone is model-wide and can be unknown even for a local runtime.
func (c Candidate) IsLocalInference() bool {
	if !c.DirectLocal || strings.TrimSpace(c.RawModel) == "" || !privateInferenceURL(c.BaseURL) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(c.Residency)) {
	case "", "local", "unknown":
	default:
		return false
	}
	// Ollama can delegate individual cloud-tagged models to a remote service.
	for _, model := range []string{c.RawModel, c.OfferRawModel, c.StandardizedName} {
		name := strings.ToLower(strings.TrimSpace(model))
		if strings.HasSuffix(name, ":cloud") || strings.Contains(name, "-cloud") {
			return false
		}
	}
	for _, ep := range c.NativeEndpoints {
		if !privateInferenceURL(ep.BaseURL) {
			return false
		}
	}
	return true
}

func privateInferenceURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "host.docker.internal" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.IsLoopback() || ip.IsPrivate())
}

// AllLocalInference never treats an unresolved route as safe for raw content.
func AllLocalInference(candidates []Candidate) bool {
	if len(candidates) == 0 {
		return false
	}
	for _, c := range candidates {
		if !c.IsLocalInference() {
			return false
		}
	}
	return true
}
