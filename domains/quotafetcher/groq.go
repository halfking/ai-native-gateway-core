package quotafetcher

import (
	"context"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/providercap"
	"github.com/kaixuan/llm-gateway-go/internal/upstreamurl"
	"github.com/kaixuan/llm-gateway-go/pkg/httputil"
)

// groqFetcher samples Groq's rate-limit headers from the models endpoint.
// Groq does not expose a separate quota/usage endpoint. The models endpoint
// is a cheap authenticated request and carries the same x-ratelimit-* headers
// as inference responses.
//
// Both request/day and token/minute windows are retained in QuotaInfo.Windows.
// The request/day window is projected to the top-level fields because the
// current tracker stores request counts in its primary day-1 window. The
// token/minute window remains secondary observability data. A missing or
// malformed header sample is unknown and fails open rather than becoming a
// fabricated zero quota.
type groqFetcher struct {
	cache    *quotaCache
	throttle *MinIntervalThrottle
	hc       *http.Client
}

const groqFetchBudget = 8 * time.Second

func newGroqFetcher(cache *quotaCache, throttle *MinIntervalThrottle) *groqFetcher {
	if cache == nil {
		cache = newQuotaCache()
	}
	if throttle == nil {
		throttle = NewMinIntervalThrottle()
	}
	return &groqFetcher{
		cache:    cache,
		throttle: throttle,
		hc:       &http.Client{Timeout: groqFetchBudget},
	}
}

func (f *groqFetcher) Fetch(ctx context.Context, req FetchRequest) (*QuotaInfo, error) {
	if req.APIKey == "" || req.BaseURL == "" {
		return nil, nil
	}
	if qi, ok := f.cache.Get(req.CredentialID); ok {
		return qi, nil
	}

	modelsURL := upstreamurl.ModelsURL(req.BaseURL)
	if modelsURL == "" {
		return nil, nil
	}
	if blocked, reason := providercap.EgressBlocked(modelsURL); blocked {
		providercap.WarnBlocked("quotafetcher.groq", modelsURL, reason)
		return nil, nil
	}

	f.throttle.Acquire(ctx)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, nil
	}
	httpReq.Header.Set("Authorization", "Bearer "+req.APIKey)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := f.hc.Do(httpReq)
	if err != nil {
		return nil, nil
	}
	if _, bodyErr := httputil.ReadPrefixAndDrain(resp.Body, 64*1024); bodyErr != nil {
		return nil, nil
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		f.cache.Invalidate(req.CredentialID)
		return nil, nil
	}
	// The successful models response and a rate-limited response are both
	// useful samples. Other failures are transient and remain fail-open.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusTooManyRequests {
		return nil, nil
	}

	qi, ok := buildGroqQuota(resp.Header, time.Now().UTC())
	if !ok {
		return nil, nil
	}
	qi.Fresh = true
	qi.HealthyEvidence = resp.StatusCode == http.StatusOK
	f.cache.Set(req.CredentialID, qi)
	return qi, nil
}

var groqDurationPattern = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]+)?(?:ms|s|m|h|d))+$`)
var groqDurationPartPattern = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)(ms|s|m|h|d)`)

// parseGroqDuration parses the duration format emitted by Groq reset headers,
// including composite and fractional values such as "2m59.56s" and "7.66s".
func parseGroqDuration(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" || !groqDurationPattern.MatchString(value) {
		return 0, false
	}

	var total time.Duration
	for _, match := range groqDurationPartPattern.FindAllStringSubmatch(value, -1) {
		n, err := strconv.ParseFloat(match[1], 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		unit := time.Second
		switch match[2] {
		case "ms":
			unit = time.Millisecond
		case "s":
			unit = time.Second
		case "m":
			unit = time.Minute
		case "h":
			unit = time.Hour
		case "d":
			unit = 24 * time.Hour
		}
		nanos := math.Round(n * float64(unit))
		if nanos < 0 || nanos > float64(math.MaxInt64)-float64(total) {
			return 0, false
		}
		total += time.Duration(nanos)
	}
	if total <= 0 {
		return 0, false
	}
	return total, true
}

func groqHeaderNumber(headers http.Header, name string) (float64, bool) {
	raw := strings.TrimSpace(headers.Get(name))
	if raw == "" {
		return 0, false
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

func groqWindow(headers http.Header, now time.Time, limitHeader, remainingHeader, resetHeader string) (Window, float64, float64, bool) {
	limit, ok := groqHeaderNumber(headers, limitHeader)
	if !ok || limit <= 0 {
		return Window{}, 0, 0, false
	}
	remaining, ok := groqHeaderNumber(headers, remainingHeader)
	if !ok {
		return Window{}, 0, 0, false
	}
	if remaining < 0 {
		remaining = 0
	}
	if remaining > limit {
		remaining = limit
	}

	window := Window{
		Used:         limit - remaining,
		Total:        limit,
		PercentUsed:  (limit - remaining) / limit,
		LimitReached: remaining <= 0,
	}
	if resetRaw := strings.TrimSpace(headers.Get(resetHeader)); resetRaw != "" {
		if reset, ok := parseGroqDuration(resetRaw); ok {
			resetAt := now.Add(reset)
			window.ResetAt = &resetAt
		}
	}
	return window, limit, remaining, true
}

// buildGroqQuota normalizes one or both independently reported Groq windows.
// A complete request or token pair is enough to retain a usable window sample.
// When the request pair is present it is projected to the top-level fields
// because the current tracker has one request-count preflight window. A
// token-only sample remains secondary data and leaves the top-level request
// quota unknown so it cannot be written as a day-1 request limit.
func buildGroqQuota(headers http.Header, now time.Time) (*QuotaInfo, bool) {
	requests, requestLimit, requestRemaining, hasRequests := groqWindow(
		headers, now,
		"X-RateLimit-Limit-Requests",
		"X-RateLimit-Remaining-Requests",
		"X-RateLimit-Reset-Requests",
	)
	tokens, tokenLimit, tokenRemaining, hasTokens := groqWindow(
		headers, now,
		"X-RateLimit-Limit-Tokens",
		"X-RateLimit-Remaining-Tokens",
		"X-RateLimit-Reset-Tokens",
	)
	if !hasRequests && !hasTokens {
		return nil, false
	}

	qi := &QuotaInfo{
		Windows: make(map[string]Window),
		Extra: map[string]any{
			"provider":    "groq",
			"quota_scope": "groq_org_project",
		},
	}
	if hasRequests {
		qi.PrimaryKnown = true
		qi.Windows["requests_per_day"] = requests
		qi.Total = requestLimit
		qi.Used = requestLimit - requestRemaining
		qi.PercentUsed = requests.PercentUsed
		qi.ResetAt = requests.ResetAt
		qi.LimitReached = requestRemaining <= 0
		qi.Extra["requests_per_day_limit"] = requestLimit
		qi.Extra["requests_per_day_remaining"] = requestRemaining
		qi.Extra["requests_per_day_limit_reached"] = requestRemaining <= 0
	}
	if hasTokens {
		qi.Windows["tokens_per_minute"] = tokens
		qi.Extra["tokens_per_minute_limit"] = tokenLimit
		qi.Extra["tokens_per_minute_remaining"] = tokenRemaining
		qi.Extra["tokens_per_minute_limit_reached"] = tokenRemaining <= 0
	}
	return qi, true
}
