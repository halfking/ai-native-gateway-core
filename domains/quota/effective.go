package quota

import (
	"fmt"
	"math"
	"sort"
)

// Dimension identifies the normalized unit axis of a quota or budget constraint.
type Dimension string

const (
	DimensionUSDCents Dimension = "usd_cents"
	DimensionTokens   Dimension = "tokens"
	DimensionRequests Dimension = "requests"
)

// ConstraintSource identifies which quota/budget subsystem originated a bound.
type ConstraintSource string

const (
	SourceWalletCredits ConstraintSource = "wallet_credits"
	SourcePeriodQuota   ConstraintSource = "period_quota"
	SourceTenantBudget  ConstraintSource = "tenant_budget"
	SourceAPIKeyBudget  ConstraintSource = "api_key_budget"
	SourceWindowQuota   ConstraintSource = "window_quota"
	SourceTeamBudget    ConstraintSource = "team_budget"
)

// WalletCreditsInput describes a prepaid wallet credit balance.
// CreditsPerUSDCent defaults to 1.0 when <= 0 (1 credit = 1 USD cent).
type WalletCreditsInput struct {
	Scope             string  // e.g. "tenant", "org", "user"
	Name              string  // optional wallet identifier
	BalanceCredits    float64 // current available credits (<= 0 means exhausted)
	CreditsPerUSDCent float64 // conversion rate: credits per 1 USD cent
}

// PeriodQuotaInput describes a periodic quota policy (daily/monthly/etc.).
type PeriodQuotaInput struct {
	Name      string
	Scope     string
	Period    string
	Dimension Dimension
	Limit     int64
	Used      int64
}

// TenantBudgetInput describes a tenant-level USD cents budget.
type TenantBudgetInput struct {
	TenantID      string
	LimitUSDCents int64
	UsedUSDCents  int64
}

// APIKeyBudgetInput describes an API-key-level USD budget (e.g. api_keys.budget_usd).
type APIKeyBudgetInput struct {
	APIKeyID string
	LimitUSD float64
	UsedUSD  float64
}

// WindowQuotaInput describes a rolling or fixed time-window quota (e.g. 5h, 7d).
type WindowQuotaInput struct {
	Window    string
	Scope     string
	Dimension Dimension
	Limit     int64
	Used      int64
}

// TeamBudgetInput describes a team-level USD cents budget.
type TeamBudgetInput struct {
	TeamID        string
	LimitUSDCents int64
	UsedUSDCents  int64
}

// SubjectInput aggregates all read-only quota/budget inputs for one subject.
// Passing zero/nil fields simply omits those constraints.
type SubjectInput struct {
	SubjectID    string
	TenantID     string
	Wallets      []WalletCreditsInput
	PeriodQuotas []PeriodQuotaInput
	TenantBudget *TenantBudgetInput
	APIKeyBudget *APIKeyBudgetInput
	WindowQuotas []WindowQuotaInput
	TeamBudget   *TeamBudgetInput
}

// ConstraintResult is one normalized, read-only quota evaluation.
type ConstraintResult struct {
	Source    ConstraintSource `json:"source"`
	Scope     string           `json:"scope,omitempty"`
	Name      string           `json:"name,omitempty"`
	Dimension Dimension        `json:"dimension"`
	Unit      string           `json:"unit"`
	Limit     int64            `json:"limit"`
	Used      int64            `json:"used"`
	Remaining int64            `json:"remaining"`
	Exhausted bool             `json:"exhausted"`
	Reason    string           `json:"reason"`
}

// EffectiveQuota is the read-only aggregated result of Effective(in).
// It has no side effects and does not mutate any billing or quota state.
type EffectiveQuota struct {
	SubjectID         string                         `json:"subject_id,omitempty"`
	TenantID          string                         `json:"tenant_id,omitempty"`
	Allowed           bool                           `json:"allowed"`
	Unbounded         bool                           `json:"unbounded"`
	BindingConstraint *ConstraintResult              `json:"binding_constraint,omitempty"`
	ByDimension       map[Dimension]ConstraintResult `json:"by_dimension,omitempty"`
	Constraints       []ConstraintResult             `json:"constraints,omitempty"`
}

// Effective evaluates all provided quota/budget constraints in a pure, read-only
// manner, normalizing units and selecting the tightest constraint per dimension
// as well as the overall binding constraint.
func Effective(in SubjectInput) EffectiveQuota {
	out := EffectiveQuota{
		SubjectID: in.SubjectID,
		TenantID:  in.TenantID,
		Allowed:   true,
	}

	constraints := make([]ConstraintResult, 0,
		len(in.Wallets)+len(in.PeriodQuotas)+len(in.WindowQuotas)+3)

	for _, w := range in.Wallets {
		constraints = append(constraints, evalWallet(w))
	}
	for _, p := range in.PeriodQuotas {
		constraints = append(constraints, evalBound(
			SourcePeriodQuota,
			p.Scope,
			joinNonEmpty(p.Name, p.Period),
			normalizeDimension(p.Dimension),
			p.Limit,
			p.Used,
		))
	}
	if in.TenantBudget != nil {
		constraints = append(constraints, evalBound(
			SourceTenantBudget,
			"tenant",
			in.TenantBudget.TenantID,
			DimensionUSDCents,
			in.TenantBudget.LimitUSDCents,
			in.TenantBudget.UsedUSDCents,
		))
	}
	if in.APIKeyBudget != nil {
		limitCents := usdToLimitCents(in.APIKeyBudget.LimitUSD)
		usedCents := usdToUsedCents(in.APIKeyBudget.UsedUSD)
		constraints = append(constraints, evalBound(
			SourceAPIKeyBudget,
			"api_key",
			in.APIKeyBudget.APIKeyID,
			DimensionUSDCents,
			limitCents,
			usedCents,
		))
	}
	for _, wq := range in.WindowQuotas {
		constraints = append(constraints, evalBound(
			SourceWindowQuota,
			wq.Scope,
			wq.Window,
			normalizeDimension(wq.Dimension),
			wq.Limit,
			wq.Used,
		))
	}
	if in.TeamBudget != nil {
		constraints = append(constraints, evalBound(
			SourceTeamBudget,
			"team",
			in.TeamBudget.TeamID,
			DimensionUSDCents,
			in.TeamBudget.LimitUSDCents,
			in.TeamBudget.UsedUSDCents,
		))
	}

	if len(constraints) == 0 {
		out.Unbounded = true
		return out
	}

	// Deterministic sort: exhausted first, then dimension priority, then smallest remaining.
	sort.SliceStable(constraints, func(i, j int) bool {
		return constraintLess(constraints[i], constraints[j])
	})

	byDim := make(map[Dimension]ConstraintResult, 3)
	for _, c := range constraints {
		if c.Exhausted {
			out.Allowed = false
		}
		cur, exists := byDim[c.Dimension]
		if !exists || isTighterSameDimension(c, cur) {
			byDim[c.Dimension] = c
		}
	}

	binding := pickOverallBinding(constraints)
	out.BindingConstraint = &binding
	out.ByDimension = byDim
	out.Constraints = constraints
	return out
}

func evalWallet(w WalletCreditsInput) ConstraintResult {
	rate := w.CreditsPerUSDCent
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		rate = 1.0
	}
	scope := w.Scope
	if scope == "" {
		scope = "wallet"
	}
	res := ConstraintResult{
		Source:    SourceWalletCredits,
		Scope:     scope,
		Name:      w.Name,
		Dimension: DimensionUSDCents,
		Unit:      unitForDimension(DimensionUSDCents),
	}
	if math.IsNaN(w.BalanceCredits) || w.BalanceCredits <= 0 {
		res.Limit = 0
		res.Used = 0
		res.Remaining = 0
		res.Exhausted = true
		if w.BalanceCredits < 0 {
			res.Reason = fmt.Sprintf("%s wallet credits negative (%.2f credits)", scope, w.BalanceCredits)
		} else {
			res.Reason = fmt.Sprintf("%s wallet credits exhausted (0 remaining)", scope)
		}
		return res
	}
	remCents := int64(math.Floor((w.BalanceCredits / rate) + 1e-9))
	res.Limit = remCents
	res.Used = 0
	res.Remaining = remCents
	if remCents <= 0 {
		res.Exhausted = true
		res.Reason = fmt.Sprintf("%s wallet credits below 1 usd_cent (%.4f credits)", scope, w.BalanceCredits)
	} else {
		res.Reason = fmt.Sprintf("%s wallet has %d usd_cents remaining", scope, remCents)
	}
	return res
}

func evalBound(source ConstraintSource, scope, name string, dim Dimension, limit, used int64) ConstraintResult {
	unit := unitForDimension(dim)
	normUsed := used
	if normUsed < 0 {
		normUsed = 0
	}
	res := ConstraintResult{
		Source:    source,
		Scope:     scope,
		Name:      name,
		Dimension: dim,
		Unit:      unit,
		Limit:     limit,
		Used:      normUsed,
	}
	if limit <= 0 {
		res.Remaining = 0
		res.Exhausted = true
		res.Reason = fmt.Sprintf("%s has non-positive limit (%d %s)", source, limit, unit)
		return res
	}
	rem := limit - normUsed
	if rem <= 0 {
		res.Remaining = 0
		res.Exhausted = true
		res.Reason = fmt.Sprintf("%s exhausted (%d/%d %s used)", source, normUsed, limit, unit)
		return res
	}
	res.Remaining = rem
	res.Reason = fmt.Sprintf("%s has %d/%d %s remaining", source, rem, limit, unit)
	return res
}

// usdToLimitCents converts a USD limit conservatively downward (floor) to USD cents.
func usdToLimitCents(usd float64) int64 {
	if math.IsNaN(usd) || usd <= 0 {
		return int64(math.Floor(usd * 100))
	}
	return int64(math.Floor(usd*100 + 1e-9))
}

// usdToUsedCents converts USD spend conservatively upward (ceil) to USD cents.
func usdToUsedCents(usd float64) int64 {
	if math.IsNaN(usd) || usd <= 0 {
		return 0
	}
	return int64(math.Ceil(usd*100 - 1e-9))
}

func normalizeDimension(d Dimension) Dimension {
	switch d {
	case DimensionUSDCents, DimensionTokens, DimensionRequests:
		return d
	default:
		return DimensionTokens
	}
}

func unitForDimension(d Dimension) string {
	switch d {
	case DimensionUSDCents:
		return "usd_cents"
	case DimensionRequests:
		return "requests"
	default:
		return "tokens"
	}
}

func dimensionRank(d Dimension) int {
	switch d {
	case DimensionUSDCents:
		return 0
	case DimensionTokens:
		return 1
	case DimensionRequests:
		return 2
	default:
		return 3
	}
}

func isTighterSameDimension(a, b ConstraintResult) bool {
	if a.Exhausted != b.Exhausted {
		return a.Exhausted
	}
	if a.Remaining != b.Remaining {
		return a.Remaining < b.Remaining
	}
	if a.Limit != b.Limit {
		return a.Limit < b.Limit
	}
	if a.Source != b.Source {
		return a.Source < b.Source
	}
	if a.Scope != b.Scope {
		return a.Scope < b.Scope
	}
	return a.Name < b.Name
}

func constraintLess(a, b ConstraintResult) bool {
	if a.Exhausted != b.Exhausted {
		return a.Exhausted
	}
	if dimensionRank(a.Dimension) != dimensionRank(b.Dimension) {
		return dimensionRank(a.Dimension) < dimensionRank(b.Dimension)
	}
	return isTighterSameDimension(a, b)
}

func remainingRatio(c ConstraintResult) float64 {
	if c.Exhausted || c.Limit <= 0 {
		return 0
	}
	return float64(c.Remaining) / float64(c.Limit)
}

func pickOverallBinding(sorted []ConstraintResult) ConstraintResult {
	best := sorted[0]
	for _, c := range sorted[1:] {
		if c.Exhausted != best.Exhausted {
			if c.Exhausted {
				best = c
			}
			continue
		}
		if c.Exhausted && best.Exhausted {
			if constraintLess(c, best) {
				best = c
			}
			continue
		}
		rC := remainingRatio(c)
		rB := remainingRatio(best)
		if math.Abs(rC-rB) > 1e-9 {
			if rC < rB {
				best = c
			}
			continue
		}
		if constraintLess(c, best) {
			best = c
		}
	}
	return best
}

func joinNonEmpty(a, b string) string {
	switch {
	case a != "" && b != "":
		return a + ":" + b
	case a != "":
		return a
	default:
		return b
	}
}
