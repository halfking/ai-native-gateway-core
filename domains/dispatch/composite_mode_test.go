package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// TestSelectLimitForModeComposite pins the limit derivation for the
// composite mode. For rpm_and_concurrent the canonical GovernorSpec.Limit
// is the CONCURRENCY cap (that is what the redis_enforce lease enforces);
// the RPM cap travels in the mirror field RPMLimit and is consumed by the
// composite governor's sliding-window leg.
func TestSelectLimitForModeComposite(t *testing.T) {
	tests := []struct {
		name        string
		mode        string
		concurrency int
		rpm         int
		tpm         int
		want        int
	}{
		{"composite returns concurrency limit", ModeRPMAndConcurrent, 10, 40, 0, 10},
		{"rpm returns rpm limit", ModeRPM, 10, 40, 0, 40},
		{"tpm returns tpm limit", ModeTPM, 10, 40, 500, 500},
		{"concurrency returns concurrency limit", ModeConcurrency, 10, 40, 500, 10},
		{"disabled returns zero", ModeDisabled, 10, 40, 500, 0},
		{"unknown defaults to concurrency", "weird_mode", 7, 40, 500, 7},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectLimitForMode(tt.mode, tt.concurrency, tt.rpm, tt.tpm)
			if got != tt.want {
				t.Errorf("selectLimitForMode(%q, %d, %d, %d) = %d, want %d",
					tt.mode, tt.concurrency, tt.rpm, tt.tpm, got, tt.want)
			}
		})
	}
}

// TestNormalizeConcurrencyModeComposite verifies the composite mode
// survives the publisher's normalization (it must not be coerced to the
// default 'concurrency').
func TestNormalizeConcurrencyModeComposite(t *testing.T) {
	if got := normalizeConcurrencyMode(ModeRPMAndConcurrent); got != ModeRPMAndConcurrent {
		t.Errorf("normalizeConcurrencyMode(%q) = %q, want unchanged",
			ModeRPMAndConcurrent, got)
	}
	if got := normalizeConcurrencyMode(""); got != ModeConcurrency {
		t.Errorf("normalizeConcurrencyMode(\"\") = %q, want %q", got, ModeConcurrency)
	}
}

// TestSpecToCredentialRefComposite verifies that a composite GovernorSpec
// reconstructs a CredentialRef carrying BOTH limits, so the governor
// factory can build the two-legged composite governor.
func TestSpecToCredentialRefComposite(t *testing.T) {
	spec := GovernorSpec{
		CredentialID: 42,
		ProviderID:   7,
		Mode:         ModeRPMAndConcurrent,
		Limit:        10, // concurrency cap
		RPMLimit:     40, // rpm cap
	}

	cred := specToCredentialRef(spec)

	if cred.ConcurrencyMode != ModeRPMAndConcurrent {
		t.Errorf("ConcurrencyMode = %q, want %q", cred.ConcurrencyMode, ModeRPMAndConcurrent)
	}
	if cred.ConcurrencyLimit != 10 {
		t.Errorf("ConcurrencyLimit = %d, want 10", cred.ConcurrencyLimit)
	}
	if cred.RPMLimit != 40 {
		t.Errorf("RPMLimit = %d, want 40", cred.RPMLimit)
	}
	if cred.CredentialID != 42 || cred.ProviderID != 7 {
		t.Errorf("identity not preserved: cred=%+v", cred)
	}
}

// TestSpecToCredentialRefCompositeKeepsSmallerRPM 钉住 2026-12-28 第二轮审计修复：
// 并发上限大于 RPM 上限时不得把 RPM 抬到并发值（超配额）。
func TestSpecToCredentialRefCompositeKeepsSmallerRPM(t *testing.T) {
	cred := specToCredentialRef(GovernorSpec{
		CredentialID: 42,
		ProviderID:   7,
		Mode:         ModeRPMAndConcurrent,
		Limit:        50, // concurrency cap
		RPMLimit:     40, // rpm cap (smaller than concurrency)
	})
	if cred.ConcurrencyLimit != 50 {
		t.Errorf("ConcurrencyLimit = %d, want 50", cred.ConcurrencyLimit)
	}
	if cred.RPMLimit != 40 {
		t.Errorf("RPMLimit = %d, want 40 (must not be raised to concurrency cap)", cred.RPMLimit)
	}
}

// TestGovernorForCredentialCompositeRequiresRedis proves the composite
// mode is fail-closed when the Redis enforce backend is absent. Without
// cross-instance coordination, N instances would each enforce the limits
// independently, multiplying the effective quota by N -- exactly the
// silent over-limit failure the composite mode exists to prevent.
func TestGovernorForCredentialCompositeRequiresRedis(t *testing.T) {
	p := &Pipeline{}

	cred := CredentialRef{
		CredentialID:     1,
		ProviderID:       1,
		ConcurrencyMode:  ModeRPMAndConcurrent,
		ConcurrencyLimit: 10,
		RPMLimit:         40,
	}

	gov, err := p.governorForCredential(cred, 1)
	if err == nil {
		t.Fatalf("expected error without redis backend, got governor %v", gov)
	}
	if gov != nil {
		t.Errorf("expected nil governor on error, got %v", gov)
	}
}

// TestGovernorForCredentialCompositeValidatesLimits proves a composite
// credential missing either limit is rejected rather than silently
// degrading to a single dimension.
func TestGovernorForCredentialCompositeValidatesLimits(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()

	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer client.Close()

	backend := NewRedisEnforceBackend(client, "test")
	p := &Pipeline{}
	p.SetGovernorBackend(backend)

	cases := []struct {
		name        string
		rpm         int
		concurrency int
	}{
		{"missing rpm limit", 0, 10},
		{"missing concurrency limit", 40, 0},
		{"both missing", 0, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cred := CredentialRef{
				CredentialID:     1,
				ProviderID:       1,
				ConcurrencyMode:  ModeRPMAndConcurrent,
				ConcurrencyLimit: tc.concurrency,
				RPMLimit:         tc.rpm,
			}
			gov, err := p.governorForCredential(cred, 1)
			if err == nil {
				t.Fatalf("expected validation error, got governor %v", gov)
			}
		})
	}
}

// TestGovernorForCredentialCompositeBuildsComposite proves the happy path
// produces a composite governor whose two legs are wired to the right
// limits.
func TestGovernorForCredentialCompositeBuildsComposite(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()

	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer client.Close()

	backend := NewRedisEnforceBackend(client, "test")
	p := &Pipeline{}
	p.SetGovernorBackend(backend)

	cred := CredentialRef{
		CredentialID:     99,
		ProviderID:       3,
		ConcurrencyMode:  ModeRPMAndConcurrent,
		ConcurrencyLimit: 7,
		RPMLimit:         33,
	}

	gov, err := p.governorForCredential(cred, 1)
	if err != nil {
		t.Fatalf("governorForCredential: %v", err)
	}
	if gov == nil {
		t.Fatal("expected non-nil governor")
	}
	if got := gov.Mode(); got != ModeRPMAndConcurrent {
		t.Errorf("Mode() = %q, want %q", got, ModeRPMAndConcurrent)
	}

	comp, ok := gov.(*compositeGovernor)
	if !ok {
		t.Fatalf("expected *compositeGovernor, got %T", gov)
	}
	if comp.rpm == nil || comp.concurrent == nil {
		t.Fatal("composite governor has a nil leg")
	}

	// The RPM leg must be the sliding-window governor bound to the
	// credential's own key, so two credentials do not share a window.
	sw, ok := comp.rpm.(*redisSlidingWindowGovernor)
	if !ok {
		t.Fatalf("expected sliding window rpm leg, got %T", comp.rpm)
	}
	if sw.limit != 33 {
		t.Errorf("rpm leg limit = %d, want 33", sw.limit)
	}
	if sw.key != "llmgw:rpm:3:99" {
		t.Errorf("rpm leg key = %q, want llmgw:rpm:3:99", sw.key)
	}

	// The concurrency leg must be the redis enforce lease governor.
	if _, ok := comp.concurrent.(*redisEnforceGovernor); !ok {
		t.Errorf("expected redis enforce concurrent leg, got %T", comp.concurrent)
	}

	// The composite governor must forward the LeaseRenewer capability so
	// long streams keep their cluster slot.
	if _, ok := gov.(LeaseRenewer); !ok {
		t.Error("composite governor must implement LeaseRenewer")
	}
}

// TestCompositeGovernorReleasesSlotOnRPMSaturation proves that when the RPM
// leg rejects, the concurrency slot acquired moments earlier is released
// rather than leaked. A leaked slot would silently shrink the credential's
// effective concurrency for the rest of the process lifetime.
func TestCompositeGovernorReleasesSlotOnRPMSaturation(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()

	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer client.Close()

	// RPM limit of 1 so the second acquire saturates.
	rpmGov := newRedisSlidingWindowGovernor(client, "test:composite:release", 1)
	concGov := newConcurrencyGovernor(4)
	comp := newCompositeGovernor(concGov, rpmGov)

	ctx := context.Background()

	// First acquire consumes the single RPM token.
	qr1 := &QueuedRequest{}
	if err := comp.Acquire(ctx, qr1, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	comp.Release(qr1)

	// Second acquire: the RPM leg is saturated (the window still holds the
	// first token), so it must fail AND the concurrency slot must be given
	// back.
	qr2 := &QueuedRequest{}
	err := comp.Acquire(ctx, qr2, time.Now().Add(time.Second))
	if err == nil {
		t.Fatal("expected rpm saturation error")
	}

	if used := concGov.used.Load(); used != 0 {
		t.Errorf("concurrency slots leaked: used=%d, want 0", used)
	}
}
