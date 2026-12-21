package freeresource

import (
	"testing"
	"time"
)

func TestParseRetryAfterRelativeCompositeDuration(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	cases := []struct {
		header string
		want   time.Duration
	}{
		{header: "2m59.56s", want: 179*time.Second + 560*time.Millisecond},
		{header: "7.66s", want: 7*time.Second + 660*time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.header, func(t *testing.T) {
			got, ok := parseRetryAfterRelativeDuration(tc.header)
			if !ok {
				t.Fatalf("parseRetryAfterRelative(%q) rejected a valid composite duration", tc.header)
			}
			if got != tc.want {
				t.Fatalf("parseRetryAfterRelative(%q) = %v, want %v", tc.header, got, tc.want)
			}
			_, reset := parseRetryAfter(now, map[string]string{"Retry-After": tc.header})
			if !reset.Equal(now.Add(tc.want)) {
				t.Fatalf("reset for %q = %v, want %v", tc.header, reset, now.Add(tc.want))
			}
		})
	}
}

func TestParseRetryAfterAcceptsMillisecondsAndGroqResetDuration(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	if _, reset := parseRetryAfter(now, map[string]string{"X-RateLimit-Reset": "1700000120123"}); !reset.Equal(time.UnixMilli(1700000120123).UTC()) {
		t.Fatalf("millisecond reset = %v", reset)
	}
	want := now.Add(2*time.Minute + 59*time.Second + 560*time.Millisecond)
	if _, reset := parseRetryAfter(now, map[string]string{"X-RateLimit-Reset": "2m59.56s"}); !reset.Equal(want) {
		t.Fatalf("Groq duration reset = %v, want %v", reset, want)
	}
}

func TestGoogleQuotaResetFromBodyUsesRetryInfo(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	body := []byte(`{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"5.5s"}]}}`)
	got, ok := googleQuotaResetFromBody(body, now)
	if !ok {
		t.Fatal("expected RetryInfo retryDelay to produce a reset")
	}
	want := now.Add(5500 * time.Millisecond)
	if !got.Equal(want) {
		t.Fatalf("google reset = %v, want %v", got, want)
	}
}

func TestGoogleQuotaResetFromBodyUsesPacificDailyReset(t *testing.T) {
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC)
	body := []byte(`{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.QuotaFailure","violations":[{"quotaId":"GenerateRequestsPerDayPerProject"}]}]}}`)
	got, ok := googleQuotaResetFromBody(body, now)
	if !ok {
		t.Fatal("expected per-day Google quota to produce a reset")
	}
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	localNow := now.In(loc)
	want := time.Date(localNow.Year(), localNow.Month(), localNow.Day()+1, 0, 0, 0, 0, loc).UTC()
	if !got.Equal(want) {
		t.Fatalf("google daily reset = %v, want %v", got, want)
	}
}
