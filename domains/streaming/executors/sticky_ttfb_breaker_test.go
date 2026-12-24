package executors

import (
	"testing"
	"time"
)

// TestPickStickyCredentialIgnoresTTFBFreshness pins the 2026-12-25 fix:
// TTFB sample freshness must NOT break stickiness. A sticky credential that
// was filtered out during an outage (rate limit / periodic quota / 5xx /
// concurrency / connection refused) stops producing successful TTFB samples;
// the old code returned nil from TTFBTracker.Get after 5 minutes and dropped
// the sticky binding, so the session migrated to a sibling and never switched
// back once the original node recovered (R-11 0/3, R-12 7/13).
func TestPickStickyCredentialIgnoresTTFBFreshness(t *testing.T) {
	e, sticky, _, params := newStickyPreserveFixture(t)
	tracker := NewTTFBTracker()
	e.TTFBTracker = tracker

	// No sticky binding yet -> nil (unchanged).
	if got := e.pickStickyCredentialID(params); got != nil {
		t.Fatalf("no binding yet: pickStickyCredentialID() = %v, want nil", *got)
	}

	// Bind the session to credential 100.
	e.recordStickySuccess(params, 100, nil)
	if res := sticky.GetMultiLevel("t1", params.AppID, params.ApiKeyID, "default", "sess1", "gpt-x"); !res.Found || res.CredentialID != 100 {
		t.Fatalf("fixture setup: binding = %+v, want credential 100", res)
	}

	// Case 1: TTFBTracker exists but has never recorded a sample for the
	// sticky credential (e.g. after a process restart, or the credential has
	// been failing since boot). Stickiness must be preserved.
	if stats := e.TTFBTracker.Get(100); stats != nil {
		t.Fatalf("fixture setup: expected nil TTFB stats, got %+v", stats)
	}
	got := e.pickStickyCredentialID(params)
	if got == nil || *got != 100 {
		t.Fatalf("no TTFB sample must not break stickiness: got %v, want 100", got)
	}

	// Case 2: TTFB sample is stale (>5 min old, the old Get() nil condition).
	tracker.Record(100, 250*time.Millisecond)
	tracker.mu.Lock()
	tracker.data[100].UpdatedAt = time.Now().Add(-10 * time.Minute)
	tracker.mu.Unlock()
	if stats := e.TTFBTracker.Get(100); stats != nil {
		t.Fatalf("fixture setup: expected Get() to report stale stats as nil, got %+v", stats)
	}
	got = e.pickStickyCredentialID(params)
	if got == nil || *got != 100 {
		t.Fatalf("stale TTFB must not break stickiness: got %v, want 100", got)
	}
}
