package accesspackage

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/provider"
)

func f64(v float64) *float64      { return &v }
func iptr(v int) *int             { return &v }
func tptr(v time.Time) *time.Time { return &v }

func baseSnapshot() Snapshot {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	return Snapshot{
		Packages: []Package{
			{
				ID: 1, Code: "starter", Name: "Starter",
				Status: StatusActive, Visibility: VisibilityRestricted,
				BasePriceCents: 9900, Currency: "USD", BillingPeriod: "monthly",
				IncludedUSD: 5, OverageMultiplier: 1.5,
				EffectiveFrom: tptr(now.Add(-24 * time.Hour)),
			},
		},
		Members: []Member{
			{PackageID: 1, MemberType: MemberModel, MemberID: 100},
			{PackageID: 1, MemberType: MemberProvider, MemberID: 7},
		},
		Grants: []Grant{
			{ID: 11, PackageID: 1, TenantID: "tenant-1", Status: GrantStatusActive, ValidFrom: tptr(now.Add(-time.Hour))},
		},
		Prices: []Price{
			{ID: 101, PackageID: 1, Scope: ScopeModel, CanonicalID: iptr(100), PriceInPer1M: f64(2), PriceOutPer1M: f64(8)},
			{ID: 102, PackageID: 1, Scope: ScopeProvider, ProviderID: iptr(7), PriceInPer1M: f64(3), PriceOutPer1M: f64(10)},
		},
	}
}

func TestScenario5AccessAndPricing(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	idx := Compile(baseSnapshot())
	res := Resource{CanonicalID: iptr(100), ProviderID: 7, CredentialID: 55}

	if dec := Decide(idx, "tenant-1", res, now); !dec.Allowed || dec.Reason != "granted" || dec.PackageID != 1 {
		t.Fatalf("T1 should be allowed by grant, got %+v", dec)
	}
	if dec := Decide(idx, "tenant-2", res, now); dec.Allowed || dec.Reason != "no_grant" {
		t.Fatalf("T2 should be denied, got %+v", dec)
	}

	resolved, ok := ResolvePrice(idx, "tenant-1", res, now)
	if !ok {
		t.Fatal("expected a resolved package price")
	}
	if resolved.Scope != ScopeProvider || *resolved.Price.PriceInPer1M != 3 || *resolved.Price.PriceOutPer1M != 10 {
		t.Fatalf("provider scope should beat model scope, got %+v", resolved)
	}
	if _, ok := ResolvePrice(idx, "tenant-2", res, now); ok {
		t.Fatal("tenant without grant must not see package price")
	}

	q := Quote(Usage{InputTokens: 2_000_000, OutputTokens: 500_000}, resolved.Price, 5, 1.5, 5)
	if q.ListCostUSD != 11 {
		t.Fatalf("list cost = %v, want 11", q.ListCostUSD)
	}
	if q.IncludedAppliedUSD != 5 {
		t.Fatalf("included applied = %v, want 5", q.IncludedAppliedUSD)
	}
	if q.OverageCostUSD != 9 {
		t.Fatalf("overage = %v, want 9", q.OverageCostUSD)
	}
	if q.ChargeUSD != 14 {
		t.Fatalf("charge = %v, want 14", q.ChargeUSD)
	}
}

func TestUnpackagedResourceAllowed(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	idx := Compile(baseSnapshot())
	res := Resource{CanonicalID: iptr(200), ProviderID: 9, CredentialID: 500}
	if dec := Decide(idx, "anyone", res, now); !dec.Allowed || dec.Reason != "not_packaged" {
		t.Fatalf("unpackaged resource must stay allowed, got %+v", dec)
	}
}

func TestGrantExpiredOrFutureDenied(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	snap := baseSnapshot()
	snap.Grants = []Grant{
		{ID: 1, PackageID: 1, TenantID: "expired", Status: GrantStatusActive, ValidUntil: tptr(now.Add(-time.Minute))},
		{ID: 2, PackageID: 1, TenantID: "future", Status: GrantStatusActive, ValidFrom: tptr(now.Add(time.Minute))},
		{ID: 3, PackageID: 1, TenantID: "revoked", Status: GrantStatusRevoked},
		{ID: 4, PackageID: 1, TenantID: "suspended", Status: GrantStatusSuspended},
	}
	idx := Compile(snap)
	res := Resource{CanonicalID: iptr(100), ProviderID: 7, CredentialID: 55}
	for _, tenant := range []string{"expired", "future", "revoked", "suspended"} {
		if dec := Decide(idx, tenant, res, now); dec.Allowed {
			t.Errorf("tenant %s must be denied, got %+v", tenant, dec)
		}
	}
}

func TestPublicPackageAllowsEveryone(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	snap := baseSnapshot()
	snap.Packages[0].Visibility = VisibilityPublic
	snap.Grants = nil
	idx := Compile(snap)
	res := Resource{CanonicalID: iptr(100), ProviderID: 7, CredentialID: 55}
	for _, tenant := range []string{"tenant-1", "tenant-2", "unknown"} {
		dec := Decide(idx, tenant, res, now)
		if !dec.Allowed || dec.Reason != "public_package" {
			t.Errorf("public package should allow %s, got %+v", tenant, dec)
		}
	}
	if _, ok := ResolvePrice(idx, "tenant-2", res, now); !ok {
		t.Fatal("public package price should be visible to any tenant")
	}
}

func TestMultipleCoveringPackagesOrSemantics(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	snap := baseSnapshot()
	// Add a second package covering the same provider but restricted to other tenants.
	snap.Packages = append(snap.Packages, Package{
		ID: 2, Code: "vip", Name: "VIP", Status: StatusActive, Visibility: VisibilityRestricted,
	})
	snap.Members = append(snap.Members, Member{PackageID: 2, MemberType: MemberProvider, MemberID: 7})
	snap.Grants = append(snap.Grants, Grant{ID: 22, PackageID: 2, TenantID: "tenant-2", Status: GrantStatusActive})
	snap.Prices = append(snap.Prices,
		Price{ID: 201, PackageID: 2, Scope: ScopeCredential, CredentialID: iptr(55), PriceInPer1M: f64(1), PriceOutPer1M: f64(1)},
	)
	idx := Compile(snap)
	res := Resource{CanonicalID: iptr(100), ProviderID: 7, CredentialID: 55}

	// Tenant-2 only has P2; OR semantics grants access, and its credential-scope
	// price from P2 wins over P1's provider-scope price (not accessible anyway).
	if dec := Decide(idx, "tenant-2", res, now); !dec.Allowed || dec.PackageID != 2 {
		t.Fatalf("tenant-2 should be allowed through P2, got %+v", dec)
	}
	resolved, ok := ResolvePrice(idx, "tenant-2", res, now)
	if !ok || resolved.PackageID != 2 || resolved.Scope != ScopeCredential {
		t.Fatalf("tenant-2 price should come from P2 credential scope, got %+v", resolved)
	}
	// Tenant-3 has neither grant -> denied.
	if dec := Decide(idx, "tenant-3", res, now); dec.Allowed {
		t.Fatalf("tenant-3 should be denied, got %+v", dec)
	}
}

func TestPriceSpecificityAndTieBreaks(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	snap := Snapshot{
		Packages: []Package{
			{ID: 1, Code: "a", Status: StatusActive, Visibility: VisibilityPublic},
			{ID: 2, Code: "b", Status: StatusActive, Visibility: VisibilityPublic},
		},
		Members: []Member{
			{PackageID: 1, MemberType: MemberModel, MemberID: 100},
			{PackageID: 2, MemberType: MemberModel, MemberID: 100},
			{PackageID: 2, MemberType: MemberProvider, MemberID: 7},
		},
		Prices: []Price{
			{ID: 1, PackageID: 1, Scope: ScopeDefault, PriceInPer1M: f64(9)},
			{ID: 2, PackageID: 1, Scope: ScopeModel, CanonicalID: iptr(100), PriceInPer1M: f64(5), EffectiveFrom: tptr(now.Add(-2 * time.Hour))},
			{ID: 3, PackageID: 2, Scope: ScopeModel, CanonicalID: iptr(100), PriceInPer1M: f64(4), EffectiveFrom: tptr(now.Add(-1 * time.Hour))},
			{ID: 4, PackageID: 2, Scope: ScopeProvider, ProviderID: iptr(7), PriceInPer1M: f64(3), EffectiveFrom: tptr(now.Add(-3 * time.Hour))},
		},
	}
	idx := Compile(snap)
	res := Resource{CanonicalID: iptr(100), ProviderID: 7, CredentialID: 55}
	resolved, ok := ResolvePrice(idx, "any", res, now)
	if !ok || resolved.Scope != ScopeProvider || *resolved.Price.PriceInPer1M != 3 {
		t.Fatalf("provider scope must win regardless of effective_from, got %+v", resolved)
	}

	// Drop provider scope: same model scope, newer effective_from wins.
	snap.Prices = snap.Prices[:3]
	idx = Compile(snap)
	resolved, ok = ResolvePrice(idx, "any", res, now)
	if !ok || resolved.PackageID != 2 || *resolved.Price.PriceInPer1M != 4 {
		t.Fatalf("newer model-scope price should win, got %+v", resolved)
	}

	// Same effective_from: smaller package id wins.
	snap.Prices[1].EffectiveFrom = tptr(now.Add(-time.Hour))
	snap.Prices[2].EffectiveFrom = tptr(now.Add(-time.Hour))
	idx = Compile(snap)
	resolved, ok = ResolvePrice(idx, "any", res, now)
	if !ok || resolved.PackageID != 1 || *resolved.Price.PriceInPer1M != 5 {
		t.Fatalf("smaller package id should win ties, got %+v", resolved)
	}

	// Inactive/effective-window packages have no prices.
	snap.Prices = []Price{{ID: 10, PackageID: 2, Scope: ScopeDefault, PriceInPer1M: f64(1), EffectiveFrom: tptr(now.Add(time.Hour))}}
	idx = Compile(snap)
	if _, ok := ResolvePrice(idx, "any", res, now); ok {
		t.Fatal("future-effective price must not resolve")
	}
}

// TestPackagePriceDoesNotLeakToUnpackagedResource pins the membership gate on
// ResolvePrice: a package's default-scope price must only apply to resources
// the package actually includes via access_package_members.
func TestPackagePriceDoesNotLeakToUnpackagedResource(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	snap := baseSnapshot()
	snap.Packages[0].Visibility = VisibilityPublic
	snap.Prices = []Price{
		{ID: 301, PackageID: 1, Scope: ScopeDefault, PriceInPer1M: f64(9), PriceOutPer1M: f64(27)},
	}
	idx := Compile(snap)

	packaged := Resource{CanonicalID: iptr(100), ProviderID: 7, CredentialID: 55}
	if resolved, ok := ResolvePrice(idx, "tenant-2", packaged, now); !ok || *resolved.Price.PriceInPer1M != 9 {
		t.Fatalf("packaged resource should receive default-scope package price, got %+v ok=%v", resolved, ok)
	}
	unpackaged := Resource{CanonicalID: iptr(200), ProviderID: 9, CredentialID: 500}
	if resolved, ok := ResolvePrice(idx, "tenant-2", unpackaged, now); ok {
		t.Fatalf("unpackaged resource must not inherit package price, got %+v", resolved)
	}
}

func TestInactiveOrOutOfWindowPackageDoesNotCover(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for name, mutate := range map[string]func(*Package){
		"disabled": func(p *Package) { p.Status = StatusDisabled },
		"future":   func(p *Package) { p.EffectiveFrom = tptr(now.Add(time.Hour)) },
		"expired":  func(p *Package) { p.EffectiveTo = tptr(now.Add(-time.Minute)) },
	} {
		snap := baseSnapshot()
		mutate(&snap.Packages[0])
		idx := Compile(snap)
		dec := Decide(idx, "no-grant", Resource{CanonicalID: iptr(100), ProviderID: 7, CredentialID: 55}, now)
		if !dec.Allowed || dec.Reason != "not_packaged" {
			t.Errorf("%s package should not cover, got %+v", name, dec)
		}
	}
}

type fakeLoader struct {
	snap  Snapshot
	err   error
	calls int32
}

func (f *fakeLoader) Load(ctx context.Context) (Snapshot, error) {
	atomic.AddInt32(&f.calls, 1)
	if f.err != nil {
		return Snapshot{}, f.err
	}
	return f.snap, nil
}

func TestCheckerCachingInvalidateAndFailOpen(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock := now
	loader := &fakeLoader{snap: baseSnapshot()}
	checker := newCheckerWithLoader(loader, time.Minute, func() time.Time { return clock })

	res := Resource{CanonicalID: iptr(100), ProviderID: 7, CredentialID: 55}
	if dec := checker.Check(context.Background(), "tenant-2", res.CanonicalID, res.ProviderID, res.CredentialID); dec.Allowed {
		t.Fatalf("expected deny, got %+v", dec)
	}
	if atomic.LoadInt32(&loader.calls) != 1 {
		t.Fatalf("expected one load, got %d", loader.calls)
	}
	checker.Check(context.Background(), "tenant-2", res.CanonicalID, res.ProviderID, res.CredentialID)
	if atomic.LoadInt32(&loader.calls) != 1 {
		t.Fatalf("expected cache hit, loads=%d", loader.calls)
	}

	// Admin adds a grant and invalidates.
	loader.snap.Grants = append(loader.snap.Grants, Grant{ID: 99, PackageID: 1, TenantID: "tenant-2", Status: GrantStatusActive})
	checker.Invalidate()
	if dec := checker.Check(context.Background(), "tenant-2", res.CanonicalID, res.ProviderID, res.CredentialID); !dec.Allowed {
		t.Fatalf("after invalidate tenant-2 should be allowed, got %+v", dec)
	}
	if atomic.LoadInt32(&loader.calls) != 2 {
		t.Fatalf("expected reload after invalidate, loads=%d", loader.calls)
	}

	// TTL expiry triggers reload.
	clock = clock.Add(2 * time.Minute)
	checker.Check(context.Background(), "tenant-2", res.CanonicalID, res.ProviderID, res.CredentialID)
	if atomic.LoadInt32(&loader.calls) != 3 {
		t.Fatalf("expected reload after TTL, loads=%d", loader.calls)
	}

	// DB failure with cached snapshot => stale snapshot serves.
	loader.err = errors.New("boom")
	checker.Invalidate()
	if dec := checker.Check(context.Background(), "tenant-2", res.CanonicalID, res.ProviderID, res.CredentialID); !dec.Allowed {
		t.Fatalf("expected stale cache to allow tenant-2, got %+v", dec)
	}

	// DB failure with no cached snapshot => fail-open.
	fresh := newCheckerWithLoader(&fakeLoader{err: errors.New("down")}, time.Minute, func() time.Time { return clock })
	if dec := fresh.Check(context.Background(), "tenant-2", res.CanonicalID, res.ProviderID, res.CredentialID); !dec.Allowed || dec.Reason != "fail_open" {
		t.Fatalf("expected fail-open allow, got %+v", dec)
	}
	if _, ok := fresh.ResolvePrice(context.Background(), "tenant-1", res.CanonicalID, res.ProviderID, res.CredentialID); ok {
		t.Fatal("fail-open must not invent a package price")
	}
}

func TestCheckerFilterCandidatesAppliesAccessAndPrice(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	checker := newCheckerWithLoader(&fakeLoader{snap: baseSnapshot()}, time.Minute, func() time.Time { return now })

	cands := []provider.Candidate{
		{CredentialID: 55, ProviderID: 7, CanonicalID: iptr(100), PriceInPer1M: f64(99), PriceOutPer1M: f64(99)},
		{CredentialID: 56, ProviderID: 8, CanonicalID: iptr(200), PriceInPer1M: f64(1.5)},
	}
	outT1 := checker.FilterCandidates(context.Background(), "tenant-1", cands)
	if len(outT1) != 2 {
		t.Fatalf("tenant-1 should keep both candidates, got %d", len(outT1))
	}
	if *outT1[0].PriceInPer1M != 3 || *outT1[0].PriceOutPer1M != 10 {
		t.Fatalf("packaged candidate price should be overridden, got in=%v out=%v", *outT1[0].PriceInPer1M, *outT1[0].PriceOutPer1M)
	}
	if *outT1[1].PriceInPer1M != 1.5 {
		t.Fatalf("unpackaged candidate price must be untouched, got %v", *outT1[1].PriceInPer1M)
	}

	outT2 := checker.FilterCandidates(context.Background(), "tenant-2", cands)
	if len(outT2) != 1 || outT2[0].CredentialID != 56 {
		t.Fatalf("tenant-2 should only keep the unpackaged candidate, got %+v", outT2)
	}
}

// TestQuoteZeroIncludedDoesNotApplyRemaining pins the included cap: when a
// package has included_usd=0, a stray remainingIncludedUSD cannot discount
// the list cost.
func TestQuoteZeroIncludedDoesNotApplyRemaining(t *testing.T) {
	q := Quote(Usage{InputTokens: 1_000_000}, Price{PriceInPer1M: f64(2)}, 0, 2.0, 5)
	if q.ListCostUSD != 2 || q.IncludedAppliedUSD != 0 || q.OverageCostUSD != 4 || q.ChargeUSD != 4 {
		t.Fatalf("zero included must not apply remaining, got %+v", q)
	}
}

// racingInvalidatingLoader simulates an admin write (Invalidate) landing while
// the first DB load is still in flight: the first Load returns the stale
// snapshot (tenant-2 has no grant), the second returns the post-write one.
type racingInvalidatingLoader struct {
	checker *Checker
	calls   int32
}

func (l *racingInvalidatingLoader) Load(ctx context.Context) (Snapshot, error) {
	n := atomic.AddInt32(&l.calls, 1)
	if n == 1 {
		l.checker.Invalidate()
		return baseSnapshot(), nil
	}
	snap := baseSnapshot()
	snap.Grants = append(snap.Grants, Grant{
		ID: 99, PackageID: 1, TenantID: "tenant-2", Status: GrantStatusActive,
	})
	return snap, nil
}

// TestCheckerInvalidateDuringLoadDoesNotPublishStaleSnapshot pins the
// generation guard: a reload that raced with Invalidate must not be cached,
// otherwise a revoked/granted change stays hidden for a full TTL.
func TestCheckerInvalidateDuringLoadDoesNotPublishStaleSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	loader := &racingInvalidatingLoader{}
	checker := newCheckerWithLoader(loader, time.Minute, func() time.Time { return now })
	loader.checker = checker

	dec := checker.Check(context.Background(), "tenant-2", iptr(100), 7, 55)
	if !dec.Allowed {
		t.Fatalf("caller must observe the post-invalidate snapshot, got %+v", dec)
	}
	if got := atomic.LoadInt32(&loader.calls); got != 2 {
		t.Fatalf("expected retry after racing invalidate (2 loads), got %d", got)
	}
}

func TestNilPoolCheckerFailsOpen(t *testing.T) {
	checker := NewChecker(nil)
	dec := checker.Check(context.Background(), "anyone", iptr(100), 7, 55)
	if !dec.Allowed || dec.Reason != "fail_open" {
		t.Fatalf("nil pool must fail open, got %+v", dec)
	}
}

// persistentRacingLoader keeps invalidating on every Load for the first
// `racing` calls. After retries are exhausted the Checker must return the last
// snapshot it loaded to this caller without caching it, so a later call still
// reloads and admin writes are never hidden behind the uncached result.
type persistentRacingLoader struct {
	checker *Checker
	calls   int32
	racing  int32
}

func (l *persistentRacingLoader) Load(ctx context.Context) (Snapshot, error) {
	n := atomic.AddInt32(&l.calls, 1)
	snap := baseSnapshot()
	if n > 1 {
		snap.Grants = append(snap.Grants, Grant{
			ID: 99, PackageID: 1, TenantID: "tenant-2", Status: GrantStatusActive,
		})
	}
	if n <= atomic.LoadInt32(&l.racing) {
		l.checker.Invalidate()
	}
	return snap, nil
}

// TestCheckerPersistentInvalidateRaceReturnsUncached pins the retry-exhaustion
// path: three racing attempts return the last loaded snapshot to the caller
// but never publish it to the cache.
func TestCheckerPersistentInvalidateRaceReturnsUncached(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	loader := &persistentRacingLoader{racing: 3}
	checker := newCheckerWithLoader(loader, time.Minute, func() time.Time { return now })
	loader.checker = checker

	dec := checker.Check(context.Background(), "tenant-2", iptr(100), 7, 55)
	if !dec.Allowed {
		t.Fatalf("caller should see the last loaded snapshot (granted), got %+v", dec)
	}
	if got := atomic.LoadInt32(&loader.calls); got != 3 {
		t.Fatalf("expected 3 attempts then give up, got %d loads", got)
	}
	checker.mu.RLock()
	loadedAt := checker.loadedAt
	idx := checker.idx
	checker.mu.RUnlock()
	if idx != nil || !loadedAt.IsZero() {
		t.Fatalf("uncached result after racing invalidations must not be published: idx=%v loadedAt=%v", idx, loadedAt)
	}

	// Next call (no longer racing) must reload and publish; a third call hits cache.
	if dec := checker.Check(context.Background(), "tenant-2", iptr(100), 7, 55); !dec.Allowed {
		t.Fatalf("subsequent call should reload and allow, got %+v", dec)
	}
	if got := atomic.LoadInt32(&loader.calls); got != 4 {
		t.Fatalf("expected clean reload after race stopped, got %d loads", got)
	}
	if dec := checker.Check(context.Background(), "tenant-2", iptr(100), 7, 55); !dec.Allowed {
		t.Fatalf("cached call should allow, got %+v", dec)
	}
	if got := atomic.LoadInt32(&loader.calls); got != 4 {
		t.Fatalf("expected cache hit after successful publish, got %d loads", got)
	}
}
