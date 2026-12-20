// Package balancenorm normalizes heterogeneous credential balance signals into
// one comparable USD-equivalent value plus an expiry-aware routing penalty.
//
// Inputs come from two families:
//   - monetary: credentials.balance_usd (total, USD-equivalent), optionally
//     split into an expiring portion (balance_expiring_usd +
//     balance_expires_at);
//   - percentage / periodic plan: credentials.plan_quota_used_percent and
//     plan_quota_windows (5h/7d windows with reset_at). A plan window is
//     converted to USD-equivalent via balance_period_value_usd, the notional
//     value of a 100% remaining window.
//
// The package is pure and deterministic (caller supplies the clock) so the
// routing penalty and the operator-facing balance queue share one math.
package balancenorm

import (
	"math"
	"strings"
	"time"
)

// Spend modes on credentials.balance_spend_mode.
const (
	SpendModeFast     = "fast"     // burn balance as fast as possible (limited-time / catch-up)
	SpendModeBalanced = "balanced" // default: match burn rate to expiry horizon
	SpendModeDeferred = "deferred" // preserve balance; use only when better options are exhausted
)

// Defaults used when a credential has no observed request cost / watermark.
const (
	DefaultRequestCostUSD = 0.02
	DefaultWatermarkUSD   = 5.0
	UrgencyHorizonDays    = 7.0

	// Penalty floor allows urgency / fast mode to express a preference stronger
	// than "healthy balanced with risk 0" — otherwise both would clamp to 0 and
	// expiring balance would never win traffic over a healthy non-expiring peer.
	MinPenalty = -0.25
)

// PlanWindow matches the JSON shape written by balance_floor_guard into
// credentials.plan_quota_windows.
type PlanWindow struct {
	Window      string     `json:"window"`
	UsedPercent float64    `json:"used_percent"`
	Remaining   *int64     `json:"remaining,omitempty"`
	ResetAt     *time.Time `json:"reset_at,omitempty"`
}

// Snapshot is the per-credential balance input.
type Snapshot struct {
	TotalUSD      *float64 // credentials.balance_usd (USD-equivalent total)
	ExpiringUSD   *float64 // limited-time portion included in TotalUSD
	ExpiresAt     *time.Time
	PlanValueUSD  *float64 // notional USD value of a full (100% remaining) plan window
	PercentUsed   *float64 // 0..100
	Windows       []PlanWindow
	AvgRequestUSD *float64 // rolling average cost per successful request
	DailySpendUSD *float64 // rolling natural daily spend
	BillingMode   string
	SpendMode     string
}

// Options configures the normalization math.
type Options struct {
	Now                   time.Time
	DefaultRequestCostUSD float64
	WatermarkUSD          float64
}

// DefaultOptions returns production defaults anchored at now.
func DefaultOptions(now time.Time) Options {
	if now.IsZero() {
		now = time.Now()
	}
	return Options{
		Now:                   now,
		DefaultRequestCostUSD: DefaultRequestCostUSD,
		WatermarkUSD:          DefaultWatermarkUSD,
	}
}

// Normalized is the comparable view of one credential's balance.
type Normalized struct {
	Known                bool // false => no usable signal, penalty fail-open 0
	Mode                 string
	UsableUSD            float64 // comparable absolute value (expired portion removed)
	PermanentUSD         float64
	ExpiringUSD          float64
	AtRiskUSD            float64
	PlanRemainingUSD     float64
	Deadline             *time.Time
	HoursToDeadline      float64
	AvgRequestCostUSD    float64
	EstimatedRequests    float64
	RequiredDailyBurnUSD float64
	NaturalDailyBurnUSD  float64
	Urgency              float64 // 0..1, expiry-burn urgency
	Risk                 float64 // 0..1, low-balance / exhaustion risk
	Exhausted            bool
	SpendMode            string
	Penalty              float64 // [MinPenalty, 1], lower = preferred
	LegacyFallback       bool
}

// HasNewMetadata reports whether any post-1017 balance metadata is present.
// When false, callers use the legacy balance penalty formula byte-for-byte.
func HasNewMetadata(s Snapshot) bool {
	return s.ExpiringUSD != nil ||
		s.ExpiresAt != nil ||
		s.PlanValueUSD != nil ||
		s.AvgRequestUSD != nil ||
		s.DailySpendUSD != nil ||
		len(s.Windows) > 0 ||
		strings.TrimSpace(s.SpendMode) != ""
}

// Normalize converts a snapshot into the comparable normalized view.
func Normalize(s Snapshot, opts Options) Normalized {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	if !(opts.DefaultRequestCostUSD > 0) || math.IsNaN(opts.DefaultRequestCostUSD) || math.IsInf(opts.DefaultRequestCostUSD, 0) {
		opts.DefaultRequestCostUSD = DefaultRequestCostUSD
	}
	if opts.WatermarkUSD <= 0 || math.IsNaN(opts.WatermarkUSD) || math.IsInf(opts.WatermarkUSD, 0) {
		opts.WatermarkUSD = DefaultWatermarkUSD
	}

	n := Normalized{
		Mode:              "unknown",
		SpendMode:         normalizeSpendMode(s.SpendMode),
		AvgRequestCostUSD: opts.DefaultRequestCostUSD,
	}
	if s.AvgRequestUSD != nil && finite(*s.AvgRequestUSD) && *s.AvgRequestUSD > 0 {
		n.AvgRequestCostUSD = *s.AvgRequestUSD
	}
	if s.DailySpendUSD != nil && finite(*s.DailySpendUSD) && *s.DailySpendUSD > 0 {
		n.NaturalDailyBurnUSD = *s.DailySpendUSD
	}

	planBilling := isPlanBilling(s.BillingMode)
	hasPercent := s.PercentUsed != nil || len(s.Windows) > 0
	useMonetary := s.TotalUSD != nil && !(planBilling && hasPercent)
	if !useMonetary && s.TotalUSD == nil && !hasPercent {
		// Nothing to normalize; fail-open.
		n.Penalty = 0
		return n
	}

	if useMonetary {
		n.Mode = "monetary"
		// ★ 2026-12-21（12h 审计轮 · F10）：**NaN 余额 ⇒「未知」，不是「耗尽」** ★
		//
		//	★ 原形态：finiteOrZero(NaN) = 0 ⇒ UsableUSD=0 ⇒ Exhausted=true、
		//	  Risk=1 ⇒ 惩罚 1 ⇒ **把未知余额当成零余额**，该凭据被踢出首跳抽签。
		//	★ 旧路径对 NaN 是**故意 fail-open** 的（router_scoring.go：
		//	  「PG float8 允许存 NaN，NaN 与任何比较均 false 会直接穿透」⇒ 显式 return 0）。
		//	★ 同文件的 plan 分支对 NaN 的处理也是「未知」（finite() 过滤）
		//	  ⇒ 现在两条分支口径一致。
		if !finite(*s.TotalUSD) {
			n.Known = false
			n.Penalty = 0
			return n
		}
		total := *s.TotalUSD
		if total < 0 {
			total = 0
		}
		expiringRaw := 0.0
		if s.ExpiringUSD != nil && finite(*s.ExpiringUSD) && *s.ExpiringUSD > 0 {
			expiringRaw = *s.ExpiringUSD
		}
		if expiringRaw > total {
			expiringRaw = total
		}
		expired := s.ExpiresAt != nil && !s.ExpiresAt.After(opts.Now)
		if expired {
			// The limited-time portion has lapsed; drop it from usable value even
			// if a stale vendor snapshot still includes it in TotalUSD.
			n.ExpiringUSD = 0
			n.PermanentUSD = total - expiringRaw
			if n.PermanentUSD < 0 {
				n.PermanentUSD = 0
			}
		} else {
			n.ExpiringUSD = expiringRaw
			n.PermanentUSD = total - expiringRaw
		}
		n.UsableUSD = n.PermanentUSD + n.ExpiringUSD
		n.AtRiskUSD = n.ExpiringUSD
		if n.AtRiskUSD > 0 && s.ExpiresAt != nil && !expired {
			deadline := *s.ExpiresAt
			n.Deadline = &deadline
		}
		n.Known = true
	} else {
		n.Mode = "plan"
		remaining := remainingFraction(s)
		notional, ok := planNotionalUSD(s)
		if !ok {
			// We know a percentage but not its monetary value: cannot produce a
			// comparable amount. Keep deadline/urgency observable, fail-open.
			n.Deadline = earliestReset(s.Windows)
			n.Known = false
			n.finalize(opts)
			n.Penalty = 0
			return n
		}
		n.PlanRemainingUSD = remaining * notional
		n.UsableUSD = n.PlanRemainingUSD
		n.AtRiskUSD = n.PlanRemainingUSD
		n.Deadline = earliestReset(s.Windows)
		n.Known = true
	}

	n.finalize(opts)
	n.Penalty = penaltyFor(n)
	return n
}

func (n *Normalized) finalize(opts Options) {
	if n.Known {
		if n.AvgRequestCostUSD > 0 {
			n.EstimatedRequests = n.UsableUSD / n.AvgRequestCostUSD
		}
		if n.UsableUSD <= 0 {
			n.Exhausted = true
			n.Risk = 1
		} else {
			n.Risk = clamp01(1 - n.UsableUSD/opts.WatermarkUSD)
		}
	}
	if n.Deadline != nil {
		hours := n.Deadline.Sub(opts.Now).Hours()
		if hours < 0 {
			hours = 0
		}
		n.HoursToDeadline = hours
		days := hours / 24
		if days < 1.0/24.0 {
			days = 1.0 / 24.0
		}
		if n.AtRiskUSD > 0 {
			n.RequiredDailyBurnUSD = n.AtRiskUSD / days
			n.Urgency = urgency(n.AtRiskUSD, days, n.NaturalDailyBurnUSD, opts.Now, *n.Deadline)
		}
	}
}

// urgency returns how urgently at-risk balance must be consumed before the
// deadline. With observed natural spend we compare projected consumption to
// at-risk balance; without it we ramp linearly over the 7-day horizon.
func urgency(atRiskUSD, days, naturalDaily float64, now time.Time, deadline time.Time) float64 {
	if atRiskUSD <= 0 {
		return 0
	}
	var u float64
	if naturalDaily > 0 {
		projected := naturalDaily * days
		shortfall := atRiskUSD - projected
		if shortfall > 0 {
			u = shortfall / atRiskUSD
		}
		if days <= 1 && u < 0.5 {
			u = 0.5
		}
	} else {
		if !deadline.After(now) {
			u = 1
		} else {
			u = 1 - days/UrgencyHorizonDays
		}
	}
	return clamp01(u)
}

func penaltyFor(n Normalized) float64 {
	if !n.Known {
		return 0
	}
	if n.Exhausted || n.UsableUSD <= 0 {
		return 1
	}
	risk := clamp01(n.Risk)
	u := clamp01(n.Urgency)
	switch n.SpendMode {
	case SpendModeFast:
		if u > 0 {
			return clampPenalty(risk*(1-0.6*u) - 0.25*u)
		}
		return clampPenalty(risk - 0.10)
	case SpendModeDeferred:
		return clampPenalty(risk + 0.25 + 0.25*u)
	default: // balanced
		return clampPenalty(risk - 0.20*u)
	}
}

// PenaltyForSnapshot is Normalize + Penalty.
func PenaltyForSnapshot(s Snapshot, opts Options) float64 {
	return Normalize(s, opts).Penalty
}

// LegacyPenalty preserves the pre-1017 formula for credentials that have no
// new balance metadata (kept here so router tests can pin equivalence).
func LegacyPenalty(balanceUSD *float64, billingMode string, watermarkUSD float64) float64 {
	if balanceUSD == nil {
		return 0
	}
	if isPlanBilling(billingMode) {
		return 0
	}
	bal := *balanceUSD
	if math.IsNaN(bal) {
		return 0
	}
	if bal <= 0 {
		return 1.0
	}
	if watermarkUSD <= 0 || bal >= watermarkUSD {
		return 0
	}
	return 1.0 - bal/watermarkUSD
}

func remainingFraction(s Snapshot) float64 {
	if len(s.Windows) > 0 {
		minRem := 1.0
		any := false
		for _, w := range s.Windows {
			if !finite(w.UsedPercent) {
				continue
			}
			rem := clamp01(1 - w.UsedPercent/100.0)
			if !any || rem < minRem {
				minRem = rem
				any = true
			}
		}
		if any {
			return minRem
		}
	}
	if s.PercentUsed != nil && finite(*s.PercentUsed) {
		return clamp01(1 - *s.PercentUsed/100.0)
	}
	return 0
}

func planNotionalUSD(s Snapshot) (float64, bool) {
	// ★ 2026-12-21（12h 审计轮 · F10）：**不得拿 TotalUSD 当计划名义值** ★
	//
	//	★ TotalUSD 是「账户货币余额」（credentials.balance_usd，USD 等值总额），
	//	  PlanValueUSD 才是「一个完整（100% 剩余）计划窗口的名义美元值」
	//	  （迁移 1017 的 balance_period_value_usd 列注释即如此定义）。
	//	★ 原形态拿 TotalUSD 兜底 ⇒ PlanRemainingUSD = 剩余比例 × 账户余额
	//	  ⇒ **量纲错配**（把「配额比例」乘到「账户余额」上）。
	//	★ 而 balance_period_value_usd **至今没有自动写入方**（只能人工 PATCH）
	//	  ⇒ 这条兜底是生产上的**唯一**生效路径 ⇒ 计划归一在生产上算的是错量。
	//	★ 现在：拿不到名义值 ⇒ Known=false、惩罚 0（fail-open），
	//	  与 TestPercentPlanWithoutNotionalFailsOpen 的既有语义一致。
	if s.PlanValueUSD != nil && finite(*s.PlanValueUSD) && *s.PlanValueUSD > 0 {
		return *s.PlanValueUSD, true
	}
	return 0, false
}

func earliestReset(windows []PlanWindow) *time.Time {
	var earliest *time.Time
	for _, w := range windows {
		if w.ResetAt == nil {
			continue
		}
		t := *w.ResetAt
		if earliest == nil || t.Before(*earliest) {
			earliest = &t
		}
	}
	return earliest
}

func normalizeSpendMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case SpendModeFast:
		return SpendModeFast
	case SpendModeDeferred:
		return SpendModeDeferred
	default:
		return SpendModeBalanced
	}
}

// ValidSpendMode reports whether mode is one of fast|balanced|deferred.
func ValidSpendMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case SpendModeFast, SpendModeBalanced, SpendModeDeferred:
		return true
	default:
		return false
	}
}

func isPlanBilling(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "free", "token_plan", "code_plan", "agent_plan", "monthly":
		return true
	default:
		return false
	}
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// ★ 2026-12-21（12h 审计轮 · F10）：finiteOrZero 已删除 ——
// ★ 它把 NaN 静默映射成 0 ⇒「未知」被当成「耗尽」。
// ★ NaN/Inf 现在一律走「未知 ⇒ fail-open（惩罚 0）」这条口径。

func clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampPenalty(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	if v < MinPenalty {
		return MinPenalty
	}
	if v > 1 {
		return 1
	}
	return v
}
