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

// TestResetAuthOpenedByCredential_ReleasesProbeVerifiedAuthOpen pins the
// 2026-12-28 routing-reliability fix (R-08 live failure): a credential whose
// API key is rejected (KindAuth, 401/403) opens the per-model breaker on the
// exponential auth ladder (5m→10m→20m). writer marks the DB row
// availability_state='auth_failed' with a 15-minute availability_recover_at;
// when that elapses, credential_recovery flips the row back to ready and
// submits an immediate credential probe. A successful probe fires the
// OnQuotaRecovered hooks, which must also release the auth-opened OPEN
// breaker — otherwise the probe says "key works" (DB ready) while routing
// stays blocked until the 20-minute cooling ends (R-08: probe at 13:17:05Z,
// breaker half-open only at 13:21:41Z, max_wait=1080s deadline missed by
// ~55s ⇒ switchback 0/4).
//
// The quota-plane reset (ResetQuarantinedByCredential) must NOT release an
// auth-opened breaker (quota events carry no auth evidence), and
// transient/quota-opened OPENs, other credentials, and half-open ladders keep
// their own paths.
func TestResetAuthOpenedByCredential_ReleasesProbeVerifiedAuthOpen(t *testing.T) {
	m := NewManager()

	// Target credential 100, model-auth: auth failure twice -> OPEN (auth plane).
	authOpen := m.GetOrCreatePerModel(1, 100, "model-auth")
	authOpen.RecordFailure(KindAuth)
	authOpen.RecordFailure(KindAuth)
	if got := authOpen.State(); got != StateOpen {
		t.Fatalf("setup: model-auth state = %s, want %s", got, StateOpen)
	}
	if authOpen.Allow() {
		t.Fatal("setup: auth-opened breaker must deny Allow()")
	}
	authOpen.mu.Lock()
	firstCycle := authOpen.coolingCycle
	firstWindow := authOpen.coolingExpires.Sub(authOpen.openSince)
	authOpen.mu.Unlock()
	if firstCycle != 1 || firstWindow != 5*time.Minute {
		t.Fatalf("setup: first auth cooling = cycle %d window %v, want cycle 1 / 5m", firstCycle, firstWindow)
	}

	// Re-entry while OPEN escalates the ladder (concurrent 401s): still auth plane.
	authReentry := m.GetOrCreatePerModel(1, 100, "model-auth-reentry")
	authReentry.RecordFailure(KindAuth)
	authReentry.RecordFailure(KindAuth)
	authReentry.RecordFailure(KindAuth)
	authReentry.mu.Lock()
	reentryCycle := authReentry.coolingCycle
	reentryWindow := authReentry.coolingExpires.Sub(authReentry.openSince)
	authReentry.mu.Unlock()
	if reentryCycle != 2 || reentryWindow != 10*time.Minute {
		t.Fatalf("setup: reentry auth cooling = cycle %d window %v, want cycle 2 / 10m", reentryCycle, reentryWindow)
	}

	// Half-open failure re-opens through the same auth plane.
	halfAuth := m.GetOrCreatePerModel(1, 100, "model-halfauth")
	halfAuth.RecordFailure(KindAuth)
	halfAuth.RecordFailure(KindAuth)
	halfAuth.mu.Lock()
	halfAuth.coolingExpires = time.Now().Add(-time.Second)
	halfAuth.mu.Unlock()
	if !halfAuth.Allow() {
		t.Fatal("setup: expired auth cooling must admit a half-open probe")
	}
	if got := halfAuth.State(); got != StateHalfOpen {
		t.Fatalf("setup: model-halfauth state = %s, want %s", got, StateHalfOpen)
	}
	halfAuth.RecordFailure(KindAuth)
	if got := halfAuth.State(); got != StateOpen {
		t.Fatalf("setup: half-open auth failure must re-open, got %s", got)
	}

	// Negative control 1: transient OPEN keeps its cooling ladder.
	transientOpen := m.GetOrCreatePerModel(1, 100, "model-transient")
	transientOpen.RecordFailure(KindTransient)
	transientOpen.RecordFailure(KindTransient)
	transientOpen.RecordFailure(KindTransient)

	// Negative control 2: quota QUARANTINED is not auth plane.
	quarantined := m.GetOrCreatePerModel(1, 100, "model-quota")
	quarantined.RecordFailure(KindQuota)
	quarantined.RecordFailure(KindQuota)

	// Negative control 3: an auth-open breaker re-entered by a different kind
	// moves to that plane (auth probe success must not clear a transient OPEN).
	authThenTransient := m.GetOrCreatePerModel(1, 100, "model-auth-then-transient")
	authThenTransient.RecordFailure(KindAuth)
	authThenTransient.RecordFailure(KindAuth)
	authThenTransient.RecordFailure(KindTransient)

	// Negative control 4: other credential 200 auth-open is untouched.
	other := m.GetOrCreatePerModel(1, 200, "model-auth")
	other.RecordFailure(KindAuth)
	other.RecordFailure(KindAuth)

	// The quota-plane reset must NOT release an auth-opened breaker.
	if n := m.ResetQuarantinedByCredential(200); n != 0 {
		t.Fatalf("ResetQuarantinedByCredential(200) = %d, want 0 (auth plane is not quota plane)", n)
	}
	if got := other.State(); got != StateOpen {
		t.Fatalf("quota-plane reset must not release auth-opened breaker, got %s", got)
	}

	// Probe-verified auth reset releases the three auth-plane breakers of 100.
	if n := m.ResetAuthOpenedByCredential(100); n != 3 {
		t.Fatalf("ResetAuthOpenedByCredential(100) = %d, want 3 (auth + reentry + half-open-reopen)", n)
	}
	for name, b := range map[string]*Breaker{
		"model-auth":         authOpen,
		"model-auth-reentry": authReentry,
		"model-halfauth":     halfAuth,
	} {
		if got := b.State(); got != StateClosed {
			t.Fatalf("%s state after auth probe reset = %s, want %s", name, got, StateClosed)
		}
		if !b.Allow() {
			t.Fatalf("%s must Allow() after probe-verified auth reset", name)
		}
		if b.RecoveredAt().IsZero() {
			t.Fatalf("%s probe-verified auth reset must stamp recoveredAt for the recovery ramp", name)
		}
		if cu := b.CoolingUntil(); !cu.IsZero() {
			t.Fatalf("%s leftover cooling deadline %s after auth-verified release", name, cu)
		}
	}
	for name, b := range map[string]*Breaker{
		"model-transient":           transientOpen,
		"model-quota":               quarantined,
		"model-auth-then-transient": authThenTransient,
	} {
		if got := b.State(); got == StateClosed {
			t.Fatalf("negative control %s was released by auth probe reset", name)
		}
	}
	if got := quarantined.State(); got != StateQuarantined {
		t.Fatalf("quota breaker state = %s, want %s", got, StateQuarantined)
	}
	if got := other.State(); got != StateOpen {
		t.Fatalf("other credential auth-opened state changed to %s", got)
	}

	// Other credential is released only by its own credential ID.
	if n := m.ResetAuthOpenedByCredential(200); n != 1 {
		t.Fatalf("ResetAuthOpenedByCredential(200) = %d, want 1", n)
	}
	if got := other.State(); got != StateClosed {
		t.Fatalf("other credential state after own reset = %s, want %s", got, StateClosed)
	}

	// Idempotent: nothing auth-opened left for credential 100.
	if n := m.ResetAuthOpenedByCredential(100); n != 0 {
		t.Fatalf("second auth reset = %d, want 0", n)
	}
	// Invalid credential IDs are a no-op.
	if n := m.ResetAuthOpenedByCredential(0); n != 0 {
		t.Fatalf("auth reset(0) = %d, want 0", n)
	}
	if n := m.ResetAuthOpenedByCredential(-3); n != 0 {
		t.Fatalf("auth reset(-3) = %d, want 0", n)
	}
}
