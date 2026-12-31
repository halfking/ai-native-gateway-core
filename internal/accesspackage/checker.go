package accesspackage

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/provider"
)

const defaultCacheTTL = 60 * time.Second

// snapshotLoader abstracts the DB read so tests can drive the Checker with a
// fake loader (failure, stale cache, invalidation).
type snapshotLoader interface {
	Load(ctx context.Context) (Snapshot, error)
}

type dbLoader struct {
	pool *pgxpool.Pool
}

func (l dbLoader) Load(ctx context.Context) (Snapshot, error) {
	var snap Snapshot

	rows, err := l.pool.Query(ctx, `
		SELECT id, code, name, COALESCE(description, ''), status, visibility,
		       base_price_cents, COALESCE(currency, 'USD'), billing_period,
		       included_usd::float8, overage_multiplier::float8,
		       effective_from, effective_to
		  FROM public.access_packages
	`)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var p Package
		if err := rows.Scan(
			&p.ID, &p.Code, &p.Name, &p.Description, &p.Status, &p.Visibility,
			&p.BasePriceCents, &p.Currency, &p.BillingPeriod,
			&p.IncludedUSD, &p.OverageMultiplier,
			&p.EffectiveFrom, &p.EffectiveTo,
		); err != nil {
			rows.Close()
			return snap, err
		}
		snap.Packages = append(snap.Packages, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return snap, err
	}

	rows, err = l.pool.Query(ctx, `
		SELECT package_id, member_type, member_id
		  FROM public.access_package_members
	`)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var m Member
		var mt string
		if err := rows.Scan(&m.PackageID, &mt, &m.MemberID); err != nil {
			rows.Close()
			return snap, err
		}
		m.MemberType = MemberType(mt)
		snap.Members = append(snap.Members, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return snap, err
	}

	rows, err = l.pool.Query(ctx, `
		SELECT id, package_id, tenant_id, status, valid_from, valid_until
		  FROM public.access_package_grants
	`)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.ID, &g.PackageID, &g.TenantID, &g.Status, &g.ValidFrom, &g.ValidUntil); err != nil {
			rows.Close()
			return snap, err
		}
		snap.Grants = append(snap.Grants, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return snap, err
	}

	rows, err = l.pool.Query(ctx, `
		SELECT id, package_id, scope, canonical_id, provider_id, credential_id,
		       price_in_per_1m::float8, price_out_per_1m::float8,
		       cache_read_price_per_1m::float8, cache_write_price_per_1m::float8,
		       COALESCE(currency, 'USD'), effective_from, effective_to
		  FROM public.access_package_prices
	`)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var pr Price
		if err := rows.Scan(
			&pr.ID, &pr.PackageID, &pr.Scope,
			&pr.CanonicalID, &pr.ProviderID, &pr.CredentialID,
			&pr.PriceInPer1M, &pr.PriceOutPer1M,
			&pr.CacheReadPricePer1M, &pr.CacheWritePricePer1M,
			&pr.Currency, &pr.EffectiveFrom, &pr.EffectiveTo,
		); err != nil {
			rows.Close()
			return snap, err
		}
		snap.Prices = append(snap.Prices, pr)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return snap, err
	}
	return snap, nil
}

// Checker caches a compiled access-package snapshot and applies the tenant
// access gate + package price resolution to routing candidates.
//
// Failure posture: fail-open. A DB error returns the last good snapshot if one
// exists; otherwise access checks allow everything and price resolution falls
// back to the existing offer price. This mirrors modelpolicy and prevents a
// package-table outage from taking the whole gateway down.
type Checker struct {
	loader snapshotLoader
	ttl    time.Duration
	now    func() time.Time

	mu       sync.RWMutex
	idx      *Index
	loadedAt time.Time
	// gen is bumped by Invalidate. A load captures gen before reading the DB
	// and only publishes its result when gen is unchanged — otherwise an
	// admin write that landed while the load was in flight would be hidden
	// behind the stale snapshot for a whole TTL.
	gen uint64

	loadMu sync.Mutex
}

// NewChecker builds a Checker over the given pgx pool with the production
// 60s cache TTL. A nil pool yields a fail-open checker.
func NewChecker(pool *pgxpool.Pool) *Checker {
	var loader snapshotLoader
	if pool != nil {
		loader = dbLoader{pool: pool}
	}
	return newCheckerWithLoader(loader, defaultCacheTTL, time.Now)
}

func newCheckerWithLoader(loader snapshotLoader, ttl time.Duration, now func() time.Time) *Checker {
	if ttl <= 0 {
		ttl = defaultCacheTTL
	}
	if now == nil {
		now = time.Now
	}
	return &Checker{loader: loader, ttl: ttl, now: now}
}

// Invalidate drops the cache freshness marker. The last good snapshot is kept
// for stale-on-error fallback; the next call reloads from the DB.
func (c *Checker) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	c.loadedAt = time.Time{}
	c.mu.Unlock()
}

func (c *Checker) index(ctx context.Context) (*Index, error) {
	if c == nil {
		return nil, nil
	}
	now := c.now()
	c.mu.RLock()
	idx := c.idx
	loadedAt := c.loadedAt
	c.mu.RUnlock()
	if idx != nil && !loadedAt.IsZero() && now.Sub(loadedAt) < c.ttl {
		return idx, nil
	}
	if c.loader == nil {
		return idx, nil
	}
	c.loadMu.Lock()
	defer c.loadMu.Unlock()
	var lastCompiled *Index
	for attempt := 0; attempt < 3; attempt++ {
		// Double-check after acquiring the load lock.
		now = c.now()
		c.mu.RLock()
		idx = c.idx
		loadedAt = c.loadedAt
		gen := c.gen
		c.mu.RUnlock()
		if idx != nil && !loadedAt.IsZero() && now.Sub(loadedAt) < c.ttl {
			return idx, nil
		}
		snap, err := c.loader.Load(ctx)
		if err != nil {
			if idx != nil {
				slog.Warn("access_package: reload failed, serving stale snapshot",
					"error", err.Error())
				return idx, nil
			}
			slog.Warn("access_package: snapshot load failed, failing open", "error", err.Error())
			return nil, err
		}
		compiled := Compile(snap)
		lastCompiled = compiled
		c.mu.Lock()
		if c.gen != gen {
			// Invalidate raced with the load: do not publish a snapshot that may
			// predate the admin write. Retry once so the caller gets fresh data.
			c.mu.Unlock()
			continue
		}
		c.idx = compiled
		c.loadedAt = now
		c.mu.Unlock()
		return compiled, nil
	}
	// Invalidation kept racing with all attempts; serve the last load to this
	// caller without caching it so the next call reloads cleanly.
	if lastCompiled != nil {
		return lastCompiled, nil
	}
	return idx, nil
}

// Check returns the access decision for one resource. DB failures fail open.
func (c *Checker) Check(ctx context.Context, tenantID string, canonicalID *int, providerID, credentialID int) Decision {
	tenantID = NormalizeTenant(tenantID)
	idx, err := c.index(ctx)
	if err != nil || idx == nil {
		return Decision{Allowed: true, Reason: "fail_open"}
	}
	return Decide(idx, tenantID, Resource{
		CanonicalID:  canonicalID,
		ProviderID:   providerID,
		CredentialID: credentialID,
	}, c.now())
}

// ResolvePrice returns the winning package price for one resource, if any.
func (c *Checker) ResolvePrice(ctx context.Context, tenantID string, canonicalID *int, providerID, credentialID int) (PriceResolution, bool) {
	tenantID = NormalizeTenant(tenantID)
	idx, err := c.index(ctx)
	if err != nil || idx == nil {
		return PriceResolution{}, false
	}
	return ResolvePrice(idx, tenantID, Resource{
		CanonicalID:  canonicalID,
		ProviderID:   providerID,
		CredentialID: credentialID,
	}, c.now())
}

// FilterCandidates is wired into provider as the global candidate access gate.
// It filters out candidates the tenant cannot access and applies the resolved
// package price to accessible candidates.
func (c *Checker) FilterCandidates(ctx context.Context, tenantID string, cands []provider.Candidate) []provider.Candidate {
	if len(cands) == 0 {
		return cands
	}
	tenant := NormalizeTenant(tenantID)
	idx, err := c.index(ctx)
	if err != nil || idx == nil {
		return cands // fail open
	}
	now := c.now()
	out := make([]provider.Candidate, 0, len(cands))
	for _, cand := range cands {
		res := Resource{
			CanonicalID:  cand.CanonicalID,
			ProviderID:   cand.ProviderID,
			CredentialID: cand.CredentialID,
		}
		dec := Decide(idx, tenant, res, now)
		if !dec.Allowed {
			slog.Debug("access_package: candidate filtered",
				"tenant", tenant,
				"credential_id", cand.CredentialID,
				"provider_id", cand.ProviderID,
				"canonical_id", cand.CanonicalID,
				"reason", dec.Reason,
				"covering_packages", dec.CoveringIDs,
			)
			continue
		}
		if resolved, ok := ResolvePrice(idx, tenant, res, now); ok {
			applyPriceOverride(&cand, resolved.Price)
		}
		out = append(out, cand)
	}
	return out
}

func applyPriceOverride(cand *provider.Candidate, p Price) {
	if cand == nil {
		return
	}
	if p.PriceInPer1M != nil {
		v := *p.PriceInPer1M
		cand.PriceInPer1M = &v
	}
	if p.PriceOutPer1M != nil {
		v := *p.PriceOutPer1M
		cand.PriceOutPer1M = &v
	}
	if p.CacheReadPricePer1M != nil {
		v := *p.CacheReadPricePer1M
		cand.CacheReadPricePer1M = &v
	}
	if p.CacheWritePricePer1M != nil {
		v := *p.CacheWritePricePer1M
		cand.CacheWritePricePer1M = &v
	}
}
