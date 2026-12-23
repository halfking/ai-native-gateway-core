package maas

import (
	"errors"
	"testing"
	"time"
)

func TestPeriodWindow(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 4, 5, 0, time.UTC) // Wednesday
	cases := []struct {
		period string
		start  string
		end    string
		ok     bool
	}{
		{"daily", "2026-12-23T00:00:00Z", "2026-12-24T00:00:00Z", true},
		// Monday of that week = 2026-12-21
		{"weekly", "2026-12-21T00:00:00Z", "2026-12-28T00:00:00Z", true},
		{"monthly", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z", true},
		{"hourly", "", "", false},
	}
	for _, tc := range cases {
		start, end, ok := PeriodWindow(tc.period, now)
		if ok != tc.ok {
			t.Fatalf("%s ok=%v want %v", tc.period, ok, tc.ok)
		}
		if !ok {
			continue
		}
		if start.Format(time.RFC3339) != tc.start || end.Format(time.RFC3339) != tc.end {
			t.Fatalf("%s window = [%s, %s), want [%s, %s)",
				tc.period, start.Format(time.RFC3339), end.Format(time.RFC3339), tc.start, tc.end)
		}
	}

	// Sunday edge belongs to the week starting previous Monday.
	sunday := time.Date(2026, 12, 27, 23, 59, 0, 0, time.UTC)
	s, _, ok := PeriodWindow("weekly", sunday)
	if !ok || s.Format(time.RFC3339) != "2026-12-21T00:00:00Z" {
		t.Fatalf("weekly Sunday start = %s, want 2026-12-21T00:00:00Z", s.Format(time.RFC3339))
	}
}

func TestPeriodQuotaRuleEnabledPeriod(t *testing.T) {
	for _, p := range []string{"daily", "weekly", "monthly"} {
		if !(periodQuotaRule{Period: p}).enabledPeriod() {
			t.Fatalf("%s should be enabled", p)
		}
	}
	if (periodQuotaRule{Period: "yearly"}).enabledPeriod() {
		t.Fatal("unknown period must be disabled")
	}
}

func TestIsUndefinedTableErr(t *testing.T) {
	if isUndefinedTableErr(nil) {
		t.Fatal("nil error must be false")
	}
	if !isUndefinedTableErr(errors.New(`ERROR: relation "period_quota_policies" does not exist (SQLSTATE 42P01)`)) {
		t.Fatal("42P01 must be detected")
	}
	if isUndefinedTableErr(errors.New("connection refused")) {
		t.Fatal("unrelated error must not be treated as missing table")
	}
}
