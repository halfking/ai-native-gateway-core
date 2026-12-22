package quotafetcher

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/providercap"
	"github.com/kaixuan/llm-gateway-go/pkg/httputil"
)

// openrouterFetcher hits OpenRouter's documented usage endpoints to read the
// per-key USD cap + account credits. Mirrors OmniRoute openrouterQuotaFetcher.ts.
//
// Two endpoints (same auth, both GET):
//   - GET /api/v1/key      → { data: { limit, limit_remaining, limit_reset,
//     is_free_tier, usage, usage_daily, ... } }
//   - GET /api/v1/credits   → { data: { total_credits, total_usage } }
//
// limit/limit_remaining are per-key USD caps (null = unlimited/never set).
// limit_reset is null when the cap never resets. We merge both into one
// QuotaInfo: LimitReached when hasCap && limitRemaining<=0; PercentUsed from
// the cap; credits fill in Extra for observability.
//
// Fail-open: 401/403 invalidates the cache + returns nil (revoked/rotated key).
// Any other error returns nil (graceful unknown, never blocks preflight).
type openrouterFetcher struct {
	cache    *quotaCache
	throttle *MinIntervalThrottle
	hc       *http.Client
}

const (
	orKeyPath     = "/api/v1/key"
	orCreditsPath = "/api/v1/credits"
	orFetchBudget = 8 * time.Second
)

// openrouterEndpoint joins an OpenRouter usage path to the configured base.
// Provider templates commonly store https://openrouter.ai/api/v1, while the
// endpoint constants already include /api/v1. Avoid producing the invalid
// /api/v1/api/v1/... path in that configuration, while still accepting a bare
// host or a reverse-proxy prefix.
func openrouterEndpoint(baseURL, endpointPath string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	path := strings.TrimLeft(strings.TrimSpace(endpointPath), "/")
	if base == "" || path == "" {
		return ""
	}
	if strings.HasSuffix(base, "/api/v1") {
		const apiPrefix = "api/v1/"
		if strings.HasPrefix(path, apiPrefix) {
			path = strings.TrimPrefix(path, apiPrefix)
		}
		return base + "/" + path
	}
	return base + "/" + path
}

// OpenRouter's daily free-model counter is account-wide but only applies to
// :free variants. Keep the cached projection separate for free and paid model
// requests so a free lookup cannot make a later paid lookup inherit the daily
// request limit (or vice versa).
func openrouterCacheKey(credentialID int64, model string) int64 {
	if !isOpenrouterFreeModel(model) {
		return credentialID
	}
	return -credentialID - 1
}

func (f *openrouterFetcher) invalidateCache(credentialID int64) {
	f.cache.Invalidate(credentialID)
	f.cache.Invalidate(openrouterCacheKey(credentialID, ":free"))
}

func newOpenrouterFetcher(cache *quotaCache, throttle *MinIntervalThrottle) *openrouterFetcher {
	return &openrouterFetcher{
		cache:    cache,
		throttle: throttle,
		hc:       &http.Client{Timeout: orFetchBudget},
	}
}

// orKeyResponse is the subset of GET /api/v1/key we consume.
type orKeyResponse struct {
	Data struct {
		Limit                  *float64                  `json:"limit"`           // per-key USD cap, null = unlimited
		LimitRemaining         *float64                  `json:"limit_remaining"` // null = unlimited
		LimitReset             *string                   `json:"limit_reset"`     // ISO time, null = never resets
		IsFreeTier             bool                      `json:"is_free_tier"`
		Usage                  float64                   `json:"usage"`
		UsageDaily             float64                   `json:"usage_daily"`
		UsageWeekly            float64                   `json:"usage_weekly"`
		UsageMonthly           float64                   `json:"usage_monthly"`
		FreeModelDailyRequests *orFreeModelDailyRequests `json:"free_model_daily_requests"`
	} `json:"data"`
}

// orFreeModelDailyRequests is the request-count window OpenRouter applies to
// model IDs ending in :free. It is intentionally separate from the USD key cap
// above. Paid model variants are not gated by this field.
type orFreeModelDailyRequests struct {
	Used      float64 `json:"used"`
	Limit     float64 `json:"limit"`
	Remaining float64 `json:"remaining"`
}

// orCreditsResponse is the subset of GET /api/v1/credits we consume.
type orCreditsResponse struct {
	Data struct {
		TotalCredits *float64 `json:"total_credits"`
		TotalUsage   *float64 `json:"total_usage"`
	} `json:"data"`
}

func (f *openrouterFetcher) Fetch(ctx context.Context, req FetchRequest) (*QuotaInfo, error) {
	if req.APIKey == "" || req.BaseURL == "" {
		return nil, nil
	}
	// Cache hit → no network.
	cacheKey := openrouterCacheKey(req.CredentialID, req.Model)
	if qi, ok := f.cache.Get(cacheKey); ok {
		return qi, nil
	}

	// Throttle: serialize genuine network calls across all fetchers using the
	// shared throttle so N free-pool keys don't all hit OpenRouter at once.
	keyURL := openrouterEndpoint(req.BaseURL, orKeyPath)
	if blocked, reason := providercap.EgressBlocked(keyURL); blocked {
		providercap.WarnBlocked("quotafetcher.openrouter", keyURL, reason)
		return nil, nil
	}
	f.throttle.Acquire(ctx)

	// Call #1 — /key (authoritative for the cap + remaining).
	keyData, status, ok := f.getJSON(ctx, keyURL, req.APIKey)
	if !ok {
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			f.invalidateCache(req.CredentialID)
		}
		return nil, nil // fail-open
	}
	var keyRes orKeyResponse
	if err := json.Unmarshal(keyData, &keyRes); err != nil {
		return nil, nil
	}

	// Call #2 — /credits (best-effort account totals).
	var creditsRes orCreditsResponse
	creditsURL := openrouterEndpoint(req.BaseURL, orCreditsPath)
	if blocked, reason := providercap.EgressBlocked(creditsURL); !blocked {
		if creditsData, _, cok := f.getJSON(ctx, creditsURL, req.APIKey); cok {
			_ = json.Unmarshal(creditsData, &creditsRes)
		}
	} else {
		providercap.WarnBlocked("quotafetcher.openrouter", creditsURL, reason)
	}

	qi := f.buildQuota(keyRes, creditsRes, req.Model)
	qi.Fresh = true
	qi.HealthyEvidence = true
	f.cache.Set(cacheKey, qi)
	return qi, nil
}

// buildQuota merges /key + /credits into a QuotaInfo. The free-model daily
// request window is only authoritative for a :free model variant. OpenRouter
// exposes that account-level counter even when the key has no USD cap. The
// variadic model keeps older package-local callers source-compatible while
// allowing Fetch to pass the requested model for the free-window decision.
func (f *openrouterFetcher) buildQuota(keyRes orKeyResponse, creditsRes orCreditsResponse, models ...string) *QuotaInfo {
	model := ""
	if len(models) > 0 {
		model = models[0]
	}
	qi := &QuotaInfo{
		Extra:   map[string]any{"quota_scope": "openrouter_account"},
		Windows: map[string]Window{},
	}
	d := keyRes.Data

	// Cap-derived usage (the signal that drives LimitReached).
	hasCap := d.Limit != nil && *d.Limit > 0
	if hasCap {
		limit := *d.Limit
		remaining := 0.0
		if d.LimitRemaining != nil {
			remaining = *d.LimitRemaining
		}
		qi.Total = limit
		qi.Used = limit - remaining
		if remaining <= 0 {
			qi.LimitReached = true
			qi.PercentUsed = 1
		} else {
			qi.PercentUsed = qi.Used / limit
		}
		if qi.PercentUsed < 0 {
			qi.PercentUsed = 0
		}
	}

	// Reset time.
	if d.LimitReset != nil && *d.LimitReset != "" {
		if t, err := time.Parse(time.RFC3339, *d.LimitReset); err == nil {
			utc := t.UTC()
			qi.ResetAt = &utc
		}
	}
	if hasCap {
		qi.PrimaryKnown = true
		qi.Windows["key_cap"] = Window{
			Used:         qi.Used,
			Total:        qi.Total,
			PercentUsed:  qi.PercentUsed,
			LimitReached: qi.LimitReached,
			ResetAt:      qi.ResetAt,
		}
	}

	// Observability extras (surface to UI/logs, not consumed by preflight).
	qi.Extra["is_free_tier"] = d.IsFreeTier
	qi.Extra["usage_daily"] = d.UsageDaily
	qi.Extra["usage_monthly"] = d.UsageMonthly
	if creditsRes.Data.TotalCredits != nil {
		qi.Extra["total_credits"] = *creditsRes.Data.TotalCredits
	}
	if creditsRes.Data.TotalUsage != nil {
		qi.Extra["total_usage"] = *creditsRes.Data.TotalUsage
	}
	// Credit balance as a fallback signal when no cap is set.
	if !hasCap && creditsRes.Data.TotalCredits != nil && creditsRes.Data.TotalUsage != nil {
		qi.PrimaryKnown = true
		bal := *creditsRes.Data.TotalCredits - *creditsRes.Data.TotalUsage
		qi.Extra["credit_balance"] = bal
		if bal <= 0 {
			qi.LimitReached = true
			qi.PercentUsed = 1
		}
	}

	// OpenRouter's free-model request cap is a separate UTC-day window. Do not
	// apply it to paid model variants, even when the account response carries a
	// zero remaining value for the shared account-level field.
	if isOpenrouterFreeModel(model) {
		if daily := d.FreeModelDailyRequests; daily != nil && daily.Limit > 0 {
			remaining := daily.Remaining
			if remaining < 0 {
				remaining = 0
			}
			if remaining > daily.Limit {
				remaining = daily.Limit
			}
			used := daily.Used
			if used < 0 {
				used = 0
			}
			if used > daily.Limit {
				used = daily.Limit
			}
			// Remaining is the value OpenRouter uses for enforcement. If a
			// response's used and remaining fields briefly disagree, preserve
			// the stricter interpretation instead of over-admitting a request.
			derivedUsed := daily.Limit - remaining
			if derivedUsed > used {
				used = derivedUsed
			}
			percentUsed := used / daily.Limit
			if percentUsed > 1 {
				percentUsed = 1
			}
			reset := nextOpenrouterUTCMidnight(time.Now().UTC())
			qi.Windows["free_model_daily"] = Window{
				Used:         used,
				Total:        daily.Limit,
				PercentUsed:  percentUsed,
				LimitReached: remaining <= 0 || used >= daily.Limit,
				ResetAt:      &reset,
			}
			qi.Extra["free_model_daily_used"] = used
			qi.Extra["free_model_daily_limit"] = daily.Limit
			qi.Extra["free_model_daily_remaining"] = remaining
			// Free-model routing is request-count based. Always project the
			// daily request window to the primary fields, while retaining a
			// separately observable USD cap. An exhausted USD cap still blocks
			// the credential even when the daily request bucket has room.
			usdCapReached := qi.LimitReached
			qi.Used = used
			qi.Total = daily.Limit
			qi.PrimaryKnown = true
			qi.PercentUsed = percentUsed
			qi.ResetAt = &reset
			qi.LimitReached = usdCapReached || remaining <= 0 || used >= daily.Limit
		}
	}
	return qi
}

func isOpenrouterFreeModel(model string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(model)), ":free")
}

func nextOpenrouterUTCMidnight(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
}

// getJSON does a GET with bearer auth and returns (body, statusCode, ok).
// ok=false on any transport error or non-200. Body is capped at 64KB.
func (f *openrouterFetcher) getJSON(ctx context.Context, url, apiKey string) ([]byte, int, bool) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, false
	}
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := f.hc.Do(httpReq)
	if err != nil {
		slog.Debug("quotafetcher: openrouter get failed", "url", url, "error", err.Error())
		return nil, 0, false
	}
	body, bodyErr := httputil.ReadPrefixAndDrain(resp.Body, 64*1024)
	if bodyErr != nil {
		return nil, resp.StatusCode, false
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, false
	}
	return body, resp.StatusCode, true
}
