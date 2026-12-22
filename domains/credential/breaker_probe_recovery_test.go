package credential

import "testing"

// TestResetQuarantinedByCredential_OnlyQuarantined pins the 2026-12-22
// routing-reliability fix (R-07 live failure): a quota-exhausted credential
// is QUARANTINED (RecoveryPermanent, manual-recovery-only). When the balance
// quota probe later succeeds, the OnQuotaRecovered hook must be able to
// release only the quarantined breaker for that credential so routing can
// switch back to the original node. OPEN / HALF_OPEN breakers keep their
// own cooling/half-open ladder, and other credentials are untouched.
func TestResetQuarantinedByCredential_OnlyQuarantined(t *testing.T) {
	m := NewManager()

	// Target credential 100, model-a: quota failure twice -> QUARANTINED.
	quarantined := m.GetOrCreatePerModel(1, 100, "model-a")
	quarantined.RecordFailure(KindQuota)
	quarantined.RecordFailure(KindQuota)
	if got := quarantined.State(); got != StateQuarantined {
		t.Fatalf("setup: model-a state = %s, want %s", got, StateQuarantined)
	}
	if quarantined.Allow() {
		t.Fatal("setup: QUARANTINED breaker must deny Allow()")
	}

	// Same credential, model-open: transient failure twice -> OPEN (auto).
	open := m.GetOrCreatePerModel(1, 100, "model-open")
	open.RecordFailure(KindTransient)
	open.RecordFailure(KindTransient)
	if got := open.State(); got != StateOpen {
		t.Fatalf("setup: model-open state = %s, want %s", got, StateOpen)
	}

	// Other credential 200: also quarantined, must not be touched.
	other := m.GetOrCreatePerModel(1, 200, "model-a")
	other.RecordFailure(KindQuota)
	other.RecordFailure(KindQuota)
	if got := other.State(); got != StateQuarantined {
		t.Fatalf("setup: other credential state = %s, want %s", got, StateQuarantined)
	}

	if n := m.ResetQuarantinedByCredential(100); n != 1 {
		t.Fatalf("ResetQuarantinedByCredential(100) = %d, want 1", n)
	}
	if got := quarantined.State(); got != StateClosed {
		t.Fatalf("target state after reset = %s, want %s", got, StateClosed)
	}
	if !quarantined.Allow() {
		t.Fatal("target must Allow() after probe-verified reset")
	}
	if quarantined.RecoveredAt().IsZero() {
		t.Fatal("probe-verified reset must stamp recoveredAt for the recovery ramp")
	}
	if got := open.State(); got != StateOpen {
		t.Fatalf("OPEN breaker must keep cooling ladder, got %s", got)
	}
	if got := other.State(); got != StateQuarantined {
		t.Fatalf("other credential quarantined state changed to %s", got)
	}

	// Idempotent: nothing quarantined left for credential 100.
	if n := m.ResetQuarantinedByCredential(100); n != 0 {
		t.Fatalf("second reset = %d, want 0", n)
	}
	// Invalid credential IDs are a no-op.
	if n := m.ResetQuarantinedByCredential(0); n != 0 {
		t.Fatalf("reset(0) = %d, want 0", n)
	}
	if n := m.ResetQuarantinedByCredential(-3); n != 0 {
		t.Fatalf("reset(-3) = %d, want 0", n)
	}
}
