package autocombo

import (
	"context"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/quotafetcher"
)

// NewQuotaFetcherFromManager adapts a *quotafetcher.Manager into the factory's
// QuotaFetcher interface. Lives in autocombo (not quotafetcher) so the returned
// type is autocombo.fetchedQuota directly — avoiding a cross-package named-type
// mismatch. quotafetcher does not import autocombo, so there is no cycle.
//
// The projection keeps the primary fields used by preflightQuota and retains
// provider-specific Windows/Extra evidence for diagnostics and future
// multi-window preflight. LimitReached is the authoritative short-circuit;
// Total becomes corrected_limit so the existing DB Preflight reads the real cap.
// A Total of 0 (unknown, e.g. balance-only fetch) leaves corrected_limit
// untouched (ApplyFetchedQuota writes NULL).
func NewQuotaFetcherFromManager(mgr *quotafetcher.Manager) QuotaFetcher {
	return quotaFetcherAdapter{mgr: mgr}
}

type quotaFetcherAdapter struct {
	mgr *quotafetcher.Manager
}

func (a quotaFetcherAdapter) FetchQuota(
	ctx context.Context,
	providerCode string,
	credentialID int64,
	providerID int,
	baseURL, apiKey, model, tenantID string,
) (*fetchedQuota, error) {
	qi, err := a.mgr.FetchQuota(ctx, quotafetcher.FetchRequest{
		CredentialID: credentialID,
		ProviderID:   int64(providerID),
		ProviderCode: quotaProviderCode(providerCode, baseURL),
		BaseURL:      baseURL,
		APIKey:       apiKey,
		Model:        model,
		TenantID:     tenantID,
	})
	if err != nil {
		return nil, err
	}
	if qi == nil {
		return nil, nil // fail-open
	}
	out := &fetchedQuota{
		LimitReached:    qi.LimitReached,
		ResetAt:         qi.ResetAt,
		PercentUsed:     qi.PercentUsed,
		Extra:           qi.Extra,
		Fresh:           qi.Fresh,
		HealthyEvidence: qi.HealthyEvidence,
		PrimaryKnown:    qi.PrimaryKnown,
	}
	if len(qi.Windows) > 0 {
		out.Windows = make(map[string]fetchedQuotaWindow, len(qi.Windows))
		for name, window := range qi.Windows {
			out.Windows[name] = fetchedQuotaWindow{
				Used:         window.Used,
				Total:        window.Total,
				PercentUsed:  window.PercentUsed,
				LimitReached: window.LimitReached,
				ResetAt:      window.ResetAt,
			}
		}
	}
	if qi.Total > 0 {
		out.Total = int64(qi.Total)
	}
	return out, nil
}

// compile-time guard: fetchedQuota.ResetAt is *time.Time; keep the import live
// even if the field is the only user.
var _ = (*time.Time)(nil)

func quotaProviderCode(code, baseURL string) string {
	// Never use the official quota endpoint with a third-party relay credential.
	endpoints := map[string]string{"groq-free": "https://api.groq.com/openai/v1", "openrouter-free": "https://openrouter.ai/api/v1", "siliconflow-free": "https://api.siliconflow.cn/v1"}
	if official, ok := endpoints[code]; ok && strings.TrimRight(baseURL, "/") == official {
		return strings.TrimSuffix(code, "-free")
	}
	return code
}
