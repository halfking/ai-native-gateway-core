// Package accesspackage implements tenant-scoped access packages and unified
// package pricing on top of the four tables created by migration 1017:
// access_packages / access_package_members / access_package_grants /
// access_package_prices.
//
// The package splits into two layers:
//   - pure decision/pricing functions (Compile / Decide / ResolvePrice / Quote)
//     that take a Snapshot and a clock, so tests can simulate any plan; and
//   - Checker, which caches a compiled Snapshot from Postgres (TTL 60s),
//     exposes Invalidate for admin writes, and fails open on DB errors — the
//     same failure posture as modelpolicy.
package accesspackage

import "time"

// MemberType identifies what a package member points at.
type MemberType string

const (
	MemberModel      MemberType = "model"      // models_canonical.id
	MemberProvider   MemberType = "provider"   // providers.id
	MemberCredential MemberType = "credential" // credentials.id (a node is a credential)
)

// Package status / visibility / billing period values.
const (
	StatusActive   = "active"
	StatusDisabled = "disabled"

	VisibilityRestricted = "restricted"
	VisibilityPublic     = "public"

	GrantStatusActive    = "active"
	GrantStatusSuspended = "suspended"
	GrantStatusRevoked   = "revoked"

	ScopeDefault    = "default"
	ScopeModel      = "model"
	ScopeProvider   = "provider"
	ScopeCredential = "credential"
)

// Package is one row of access_packages.
type Package struct {
	ID                int64
	Code              string
	Name              string
	Description       string
	Status            string
	Visibility        string
	BasePriceCents    int64
	Currency          string
	BillingPeriod     string
	IncludedUSD       float64
	OverageMultiplier float64
	EffectiveFrom     *time.Time
	EffectiveTo       *time.Time
}

// Member is one row of access_package_members.
type Member struct {
	PackageID  int64
	MemberType MemberType
	MemberID   int64
}

// Grant is one row of access_package_grants.
type Grant struct {
	ID         int64
	PackageID  int64
	TenantID   string
	Status     string
	ValidFrom  *time.Time
	ValidUntil *time.Time
}

// Price is one row of access_package_prices. A nil pointer means "not set by
// this row"; callers keep the existing offer price for that component.
type Price struct {
	ID                   int64
	PackageID            int64
	Scope                string
	CanonicalID          *int
	ProviderID           *int
	CredentialID         *int
	PriceInPer1M         *float64
	PriceOutPer1M        *float64
	CacheReadPricePer1M  *float64
	CacheWritePricePer1M *float64
	Currency             string
	EffectiveFrom        *time.Time
	EffectiveTo          *time.Time
}

// Resource is the candidate resource being judged.
type Resource struct {
	CanonicalID  *int
	ProviderID   int
	CredentialID int
}

// Snapshot is the raw DB-visible state of the access-package tables.
type Snapshot struct {
	Packages []Package
	Members  []Member
	Grants   []Grant
	Prices   []Price
}

// Decision is the result of Decide.
type Decision struct {
	Allowed     bool
	Reason      string // not_packaged | public_package | granted | no_grant | fail_open
	CoveringIDs []int64
	PackageID   int64 // package that granted access (public or grant), 0 if not applicable
}

// PriceResolution is the winning package price row for a resource.
type PriceResolution struct {
	Price     Price
	PackageID int64
	Scope     string
}

// Usage is token usage for Quote.
type Usage struct {
	InputTokens      float64
	OutputTokens     float64
	CacheReadTokens  float64
	CacheWriteTokens float64
}

// QuoteBreakdown is the package charge calculation for one usage slice.
type QuoteBreakdown struct {
	ListCostUSD        float64
	IncludedAppliedUSD float64
	OverageCostUSD     float64
	ChargeUSD          float64 // IncludedAppliedUSD + OverageCostUSD (base fee excluded)
	OverageTokensUSD   float64 // alias of OverageCostUSD kept for clarity in logs
}
