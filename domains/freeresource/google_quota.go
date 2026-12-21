package freeresource

import (
	"encoding/json"
	"strings"
	"time"
)

// googleQuotaError is deliberately limited to the fields Google documents in
// RESOURCE_EXHAUSTED responses. AI Studio does not expose a supported
// remaining-quota REST endpoint, so the 429 body is the authoritative signal
// available to the gateway.
type googleQuotaError struct {
	Error struct {
		Details []struct {
			Type       string            `json:"@type"`
			RetryDelay string            `json:"retryDelay"`
			Metadata   map[string]string `json:"metadata"`
			Violations []struct {
				QuotaID     string `json:"quotaId"`
				QuotaMetric string `json:"quotaMetric"`
			} `json:"violations"`
		} `json:"details"`
	} `json:"error"`
}

// googleQuotaResetFromBody returns the most specific recovery time present in
// a Gemini/AI Studio quota error. RetryInfo wins because it is an explicit
// provider delay. A per-day QuotaFailure falls back to the next midnight in
// America/Los_Angeles, matching AI Studio's documented RPD reset boundary.
func googleQuotaResetFromBody(body []byte, now time.Time) (time.Time, bool) {
	var envelope googleQuotaError
	if err := json.Unmarshal(body, &envelope); err != nil {
		return time.Time{}, false
	}
	now = now.UTC()
	perDay := false
	for _, detail := range envelope.Error.Details {
		if strings.Contains(strings.ToLower(detail.Type), "retryinfo") && detail.RetryDelay != "" {
			if d, ok := parseRetryAfterRelativeDuration(detail.RetryDelay); ok && d > 0 {
				return now.Add(d), true
			}
		}
		for key, value := range detail.Metadata {
			if strings.Contains(strings.ToLower(key), "reset") && value != "" {
				if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
					return parsed.UTC(), true
				}
			}
		}
		for _, violation := range detail.Violations {
			joined := strings.ToLower(violation.QuotaID + " " + violation.QuotaMetric)
			if strings.Contains(joined, "perday") || strings.Contains(joined, "per_day") || strings.Contains(joined, "daily") {
				perDay = true
			}
		}
	}
	if !perDay {
		return time.Time{}, false
	}
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return time.Time{}, false
	}
	localNow := now.In(loc)
	next := time.Date(localNow.Year(), localNow.Month(), localNow.Day()+1, 0, 0, 0, 0, loc)
	return next.UTC(), true
}
