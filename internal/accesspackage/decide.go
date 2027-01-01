package accesspackage

import (
	"sort"
	"strings"
	"time"
)

// Index is the compiled, lookup-friendly form of a Snapshot.
type Index struct {
	packages        map[int64]Package
	modelPackages   map[int64][]int64
	provPackages    map[int64][]int64
	credPackages    map[int64][]int64
	grants          map[int64]map[string]Grant
	pricesByPackage map[int64][]Price
	packageIDs      []int64 // sorted, for deterministic iteration
}

// Compile builds an Index from a Snapshot. It is safe to call repeatedly.
func Compile(snap Snapshot) *Index {
	idx := &Index{
		packages:        make(map[int64]Package, len(snap.Packages)),
		modelPackages:   make(map[int64][]int64),
		provPackages:    make(map[int64][]int64),
		credPackages:    make(map[int64][]int64),
		grants:          make(map[int64]map[string]Grant),
		pricesByPackage: make(map[int64][]Price),
	}
	seen := make(map[int64]bool, len(snap.Packages))
	for _, p := range snap.Packages {
		if _, ok := idx.packages[p.ID]; !ok {
			seen[p.ID] = true
			idx.packageIDs = append(idx.packageIDs, p.ID)
		}
		idx.packages[p.ID] = p
	}
	sort.Slice(idx.packageIDs, func(i, j int) bool { return idx.packageIDs[i] < idx.packageIDs[j] })

	addPkg := func(m map[int64][]int64, id, pkg int64) {
		for _, existing := range m[id] {
			if existing == pkg {
				return
			}
		}
		m[id] = append(m[id], pkg)
	}
	for _, m := range snap.Members {
		if _, ok := idx.packages[m.PackageID]; !ok {
			continue
		}
		switch m.MemberType {
		case MemberModel:
			addPkg(idx.modelPackages, m.MemberID, m.PackageID)
		case MemberProvider:
			addPkg(idx.provPackages, m.MemberID, m.PackageID)
		case MemberCredential:
			addPkg(idx.credPackages, m.MemberID, m.PackageID)
		}
	}
	for key, list := range idx.modelPackages {
		sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
		idx.modelPackages[key] = list
	}
	for key, list := range idx.provPackages {
		sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
		idx.provPackages[key] = list
	}
	for key, list := range idx.credPackages {
		sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
		idx.credPackages[key] = list
	}
	for _, g := range snap.Grants {
		if _, ok := idx.packages[g.PackageID]; !ok {
			continue
		}
		if idx.grants[g.PackageID] == nil {
			idx.grants[g.PackageID] = make(map[string]Grant)
		}
		// Last row wins if the DB somehow has duplicates (UNIQUE(package_id, tenant_id)
		// prevents this in practice).
		idx.grants[g.PackageID][g.TenantID] = g
	}
	for _, pr := range snap.Prices {
		if _, ok := idx.packages[pr.PackageID]; !ok {
			continue
		}
		idx.pricesByPackage[pr.PackageID] = append(idx.pricesByPackage[pr.PackageID], pr)
	}
	return idx
}

// PackageActive reports whether a package is enabled and inside its effective
// window at now.
func PackageActive(p Package, now time.Time) bool {
	if p.Status != StatusActive {
		return false
	}
	if p.EffectiveFrom != nil && now.Before(*p.EffectiveFrom) {
		return false
	}
	if p.EffectiveTo != nil && !now.Before(*p.EffectiveTo) {
		return false
	}
	return true
}

// GrantActive reports whether a grant is active and inside its validity window
// at now. A nil ValidUntil means open-ended.
func GrantActive(g Grant, now time.Time) bool {
	if g.Status != GrantStatusActive {
		return false
	}
	if g.ValidFrom != nil && now.Before(*g.ValidFrom) {
		return false
	}
	if g.ValidUntil != nil && !now.Before(*g.ValidUntil) {
		return false
	}
	return true
}

func (idx *Index) coveringPackages(res Resource, now time.Time) []int64 {
	if idx == nil {
		return nil
	}
	seen := make(map[int64]bool)
	out := make([]int64, 0, 4)
	add := func(ids []int64) {
		for _, id := range ids {
			if seen[id] {
				continue
			}
			p, ok := idx.packages[id]
			if !ok || !PackageActive(p, now) {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	if res.CanonicalID != nil {
		add(idx.modelPackages[int64(*res.CanonicalID)])
	}
	if res.ProviderID > 0 {
		add(idx.provPackages[int64(res.ProviderID)])
	}
	if res.CredentialID > 0 {
		add(idx.credPackages[int64(res.CredentialID)])
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (idx *Index) tenantGrantActive(packageID int64, tenantID string, now time.Time) bool {
	if idx == nil {
		return false
	}
	byTenant := idx.grants[packageID]
	if byTenant == nil {
		return false
	}
	g, ok := byTenant[tenantID]
	if !ok {
		return false
	}
	return GrantActive(g, now)
}

// Decide answers whether tenantID may use res at now.
//
// Rules (design §4.2):
//  1. no active package covers res => allow (not_packaged; backward compatible);
//  2. any covering package is public => allow (public_package);
//  3. tenant has an active grant on any covering package => allow (granted);
//  4. otherwise deny (no_grant).
func Decide(idx *Index, tenantID string, res Resource, now time.Time) Decision {
	covering := idx.coveringPackages(res, now)
	if len(covering) == 0 {
		return Decision{Allowed: true, Reason: "not_packaged"}
	}
	// Public wins before grants: public packages need no grant.
	for _, id := range covering {
		if idx.packages[id].Visibility == VisibilityPublic {
			return Decision{Allowed: true, Reason: "public_package", CoveringIDs: covering, PackageID: id}
		}
	}
	for _, id := range covering {
		if idx.tenantGrantActive(id, tenantID, now) {
			return Decision{Allowed: true, Reason: "granted", CoveringIDs: covering, PackageID: id}
		}
	}
	return Decision{Allowed: false, Reason: "no_grant", CoveringIDs: covering}
}

// tenantCanAccessPackage reports whether tenant may consume a package: it must
// be active and either public or granted to the tenant.
func (idx *Index) tenantCanAccessPackage(p Package, tenantID string, now time.Time) bool {
	if !PackageActive(p, now) {
		return false
	}
	if p.Visibility == VisibilityPublic {
		return true
	}
	return idx.tenantGrantActive(p.ID, tenantID, now)
}

func scopeSpecificity(scope string) int {
	switch scope {
	case ScopeCredential:
		return 4
	case ScopeProvider:
		return 3
	case ScopeModel:
		return 2
	case ScopeDefault:
		return 1
	default:
		return 0
	}
}

func priceMatchesScope(pr Price, res Resource) bool {
	switch pr.Scope {
	case ScopeCredential:
		return pr.CredentialID != nil && *pr.CredentialID == res.CredentialID
	case ScopeProvider:
		return pr.ProviderID != nil && *pr.ProviderID == res.ProviderID
	case ScopeModel:
		return res.CanonicalID != nil && pr.CanonicalID != nil && *pr.CanonicalID == *res.CanonicalID
	case ScopeDefault:
		return true
	default:
		return false
	}
}

func priceEffective(pr Price, now time.Time) bool {
	if pr.EffectiveFrom != nil && now.Before(*pr.EffectiveFrom) {
		return false
	}
	if pr.EffectiveTo != nil && !now.Before(*pr.EffectiveTo) {
		return false
	}
	return true
}

func priceNewer(a, b Price) bool {
	var at, bt time.Time
	if a.EffectiveFrom != nil {
		at = *a.EffectiveFrom
	}
	if b.EffectiveFrom != nil {
		bt = *b.EffectiveFrom
	}
	return at.After(bt)
}

// ResolvePrice returns the most specific effective package price for tenantID
// on res:
//
//	credential > provider > model > default; ties: latest effective_from,
//	then smallest package_id, then smallest price id.
//
// Only active packages that actually cover res through package membership AND
// that the tenant can access (public or actively granted) are considered. A
// package's default-scope price never leaks onto resources outside the package.
func ResolvePrice(idx *Index, tenantID string, res Resource, now time.Time) (PriceResolution, bool) {
	if idx == nil {
		return PriceResolution{}, false
	}
	var best *PriceResolution
	for _, pkgID := range idx.coveringPackages(res, now) {
		p := idx.packages[pkgID]
		if !idx.tenantCanAccessPackage(p, tenantID, now) {
			continue
		}
		for _, pr := range idx.pricesByPackage[pkgID] {
			if !priceEffective(pr, now) || !priceMatchesScope(pr, res) {
				continue
			}
			cand := PriceResolution{Price: pr, PackageID: pkgID, Scope: pr.Scope}
			if best == nil || priceResolutionBetter(cand, *best) {
				c := cand
				best = &c
			}
		}
	}
	if best == nil {
		return PriceResolution{}, false
	}
	return *best, true
}

func priceResolutionBetter(a, b PriceResolution) bool {
	sa, sb := scopeSpecificity(a.Scope), scopeSpecificity(b.Scope)
	if sa != sb {
		return sa > sb
	}
	if priceNewer(a.Price, b.Price) {
		return true
	}
	if priceNewer(b.Price, a.Price) {
		return false
	}
	if a.PackageID != b.PackageID {
		return a.PackageID < b.PackageID
	}
	return a.Price.ID < b.Price.ID
}

// Quote computes list cost, prepaid included consumption, overage and total
// usage charge for one usage slice. Base subscription fee is NOT included.
// remainingIncludedUSD is the tenant's remaining prepaid included amount for
// the period. It is clamped unconditionally to [0, includedUSD]: a negative or
// NaN value becomes 0, a value above includedUSD is capped, and when
// includedUSD == 0 the remaining amount is forced to 0 (no included quota).
func Quote(usage Usage, p Price, includedUSD, overageMultiplier, remainingIncludedUSD float64) QuoteBreakdown {
	in := mathMax0(usage.InputTokens)
	out := mathMax0(usage.OutputTokens)
	cr := mathMax0(usage.CacheReadTokens)
	cw := mathMax0(usage.CacheWriteTokens)

	list := 0.0
	if p.PriceInPer1M != nil {
		list += in / 1e6 * *p.PriceInPer1M
	}
	if p.PriceOutPer1M != nil {
		list += out / 1e6 * *p.PriceOutPer1M
	}
	if p.CacheReadPricePer1M != nil {
		list += cr / 1e6 * *p.CacheReadPricePer1M
	}
	if p.CacheWritePricePer1M != nil {
		list += cw / 1e6 * *p.CacheWritePricePer1M
	}
	if list < 0 || list != list {
		list = 0
	}
	if includedUSD < 0 || includedUSD != includedUSD {
		includedUSD = 0
	}
	if remainingIncludedUSD < 0 || remainingIncludedUSD != remainingIncludedUSD {
		remainingIncludedUSD = 0
	}
	// Remaining included can never exceed the package's included amount. This
	// also enforces remaining=0 when included_usd=0 (no included quota).
	if remainingIncludedUSD > includedUSD {
		remainingIncludedUSD = includedUSD
	}
	if overageMultiplier < 0 || overageMultiplier != overageMultiplier {
		overageMultiplier = 1.0
	}

	includedApplied := list
	if remainingIncludedUSD < includedApplied {
		includedApplied = remainingIncludedUSD
	}
	excess := list - includedApplied
	if excess < 0 {
		excess = 0
	}
	overage := excess * overageMultiplier
	return QuoteBreakdown{
		ListCostUSD:        list,
		IncludedAppliedUSD: includedApplied,
		OverageCostUSD:     overage,
		ChargeUSD:          includedApplied + overage,
		OverageTokensUSD:   overage,
	}
}

func mathMax0(v float64) float64 {
	if v < 0 || v != v {
		return 0
	}
	return v
}

// NormalizeTenant trims and lowercases a tenant id? No — tenant ids are
// case-sensitive codes in this codebase; only trim whitespace.
func NormalizeTenant(tenantID string) string {
	return strings.TrimSpace(tenantID)
}
