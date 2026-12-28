package credential

import (
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// TestResetQuarantinedByCredential_OnlyQuarantined pins the 2026-12-22
// routing-reliability fix (R-07 live failure): a quota-exhausted credential
// is QUARANTINED (RecoveryPermanent, manual-recovery-only). When the balance
// quota probe later succeeds, the OnQuotaRecovered hook must be able to
// release the credential's quota-plane breaker so routing can switch back to
// the original node. Non-quota OPEN / HALF_OPEN breakers keep their own
// cooling/half-open ladder, and other credentials are untouched.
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

// TestResetQuarantinedByCredential_ReleasesQuotaOpenedOpen pins the
// 2026-12-25 routing-reliability fix (R-07 live failure, second defect): a
// credit-rest quota failure ("upstream said no balance" and declared no reset
// time) opens the breaker into StateOpen with a 30-minute flat cooling window
// via RecordFailureWithCreditRest — NOT StateQuarantined. When the balance
// quota probe later succeeds and fires OnQuotaRecovered, that quota-opened
// OPEN breaker must be released as well, otherwise the credential stays
// unroutable for the full 30 minutes even though the DB and probe already
// report availability=ready/quota=ok. Reset-aligned quota cooling
// (RecordFailureWithReset with an explicit reset deadline) is the same
// quota-plane class. Transient OPEN and other credentials stay untouched.
func TestResetQuarantinedByCredential_ReleasesQuotaOpenedOpen(t *testing.T) {
	m := NewManager()

	// Target credential 100, model-credit: credit-rest failure twice ->
	// StateOpen + 30m flat cooling.
	creditOpen := m.GetOrCreatePerModel(1, 100, "model-credit")
	creditOpen.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	creditOpen.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	if got := creditOpen.State(); got != StateOpen {
		t.Fatalf("setup: model-credit state = %s, want %s", got, StateOpen)
	}
	if creditOpen.Allow() {
		t.Fatal("setup: credit-rest OPEN breaker must deny Allow()")
	}
	if creditOpen.CoolingUntil().IsZero() {
		t.Fatal("setup: credit-rest OPEN must carry the 30m cooling deadline")
	}

	// Same credential, model-aligned: declared quota reset time -> StateOpen
	// aligned to the upstream reset deadline.
	alignedOpen := m.GetOrCreatePerModel(1, 100, "model-aligned")
	alignedOpen.RecordFailureWithReset(errorsx.KindQuotaPeriodic, time.Now().Add(7*time.Minute), true)
	if got := alignedOpen.State(); got != StateOpen {
		t.Fatalf("setup: model-aligned state = %s, want %s", got, StateOpen)
	}

	// Same credential, model-transient: non-quota auto-open must keep its
	// cooling ladder (negative control).
	transientOpen := m.GetOrCreatePerModel(1, 100, "model-transient")
	transientOpen.RecordFailure(KindTransient)
	transientOpen.RecordFailure(KindTransient)
	if got := transientOpen.State(); got != StateOpen {
		t.Fatalf("setup: model-transient state = %s, want %s", got, StateOpen)
	}

	// Other credential 200, quota-opened credit-rest: must not be touched.
	other := m.GetOrCreatePerModel(1, 200, "model-credit")
	other.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	other.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	if got := other.State(); got != StateOpen {
		t.Fatalf("setup: other credential state = %s, want %s", got, StateOpen)
	}

	if n := m.ResetQuarantinedByCredential(100); n != 2 {
		t.Fatalf("ResetQuarantinedByCredential(100) = %d, want 2 (credit-rest + reset-aligned)", n)
	}
	for name, b := range map[string]*Breaker{
		"model-credit":  creditOpen,
		"model-aligned": alignedOpen,
	} {
		if got := b.State(); got != StateClosed {
			t.Fatalf("%s state after reset = %s, want %s", name, got, StateClosed)
		}
		if !b.Allow() {
			t.Fatalf("%s must Allow() after probe-verified quota reset", name)
		}
		if b.RecoveredAt().IsZero() {
			t.Fatalf("%s probe-verified reset must stamp recoveredAt for the recovery ramp", name)
		}
		if cu := b.CoolingUntil(); !cu.IsZero() {
			t.Fatalf("%s leftover cooling deadline %s after quota-verified release", name, cu)
		}
	}
	if got := transientOpen.State(); got != StateOpen {
		t.Fatalf("non-quota OPEN breaker must keep cooling ladder, got %s", got)
	}
	if got := other.State(); got != StateOpen {
		t.Fatalf("other credential quota-opened state changed to %s", got)
	}

	// Idempotent: nothing releasable left for credential 100.
	if n := m.ResetQuarantinedByCredential(100); n != 0 {
		t.Fatalf("second reset = %d, want 0", n)
	}
}

// TestRecoverFromQuotaProbe_RechecksReleasableUnderLock pins the 2026-12-28
// TOCTOU guard: the manager snapshots candidates under its own RLock, then
// calls recoverFromQuotaProbe after releasing it. A non-quota OPEN (or a
// QUARANTINED breaker that has changed state in between) must not be cleared
// by a stale candidate reference.
func TestRecoverFromQuotaProbe_RechecksReleasableUnderLock(t *testing.T) {
	m := NewManager()

	// Transient OPEN is never releasable by quota recovery.
	transient := m.GetOrCreatePerModel(1, 300, "model-transient")
	transient.RecordFailure(KindTransient)
	transient.RecordFailure(KindTransient)
	if got := transient.State(); got != StateOpen {
		t.Fatalf("setup: transient state = %s, want %s", got, StateOpen)
	}
	if transient.recoverFromQuotaProbe() {
		t.Fatal("recoverFromQuotaProbe must refuse a non-quota OPEN breaker")
	}
	if got := transient.State(); got != StateOpen {
		t.Fatalf("transient state after refused recovery = %s, want %s", got, StateOpen)
	}
	if transient.CoolingUntil().IsZero() {
		t.Fatal("transient OPEN must keep its cooling deadline after refused recovery")
	}

	// CLOSED breaker is a no-op.
	closed := m.GetOrCreatePerModel(1, 301, "model-closed")
	if closed.recoverFromQuotaProbe() {
		t.Fatal("recoverFromQuotaProbe must be a no-op for an already CLOSED breaker")
	}

	// Quota-opened credit-rest OPEN releases and returns true.
	quota := m.GetOrCreatePerModel(1, 302, "model-quota")
	quota.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	quota.RecordFailureWithCreditRest(errorsx.KindQuotaPermanent)
	if !quota.recoverFromQuotaProbe() {
		t.Fatal("recoverFromQuotaProbe must release a quota-opened OPEN breaker")
	}
	if got := quota.State(); got != StateClosed {
		t.Fatalf("quota breaker state after recovery = %s, want %s", got, StateClosed)
	}
}
