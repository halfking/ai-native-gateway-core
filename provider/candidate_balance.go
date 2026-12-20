package provider

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/balancenorm"
)

// credBalanceMeta is the per-credential row read by enrichCandidateBalance.
type credBalanceMeta struct {
	expiringUSD    *float64
	expiresAt      *time.Time
	periodValueUSD *float64
	spendMode      string
	windows        []balancenorm.PlanWindow
}

// enrichCandidateBalance attaches migration-1017 balance metadata plus a 24h
// rolling request-cost / spend estimate from session_turns_hot to every
// candidate (including the half-open fallback). It fails open: any query error
// leaves the candidate untouched (legacy balance fields still work).
func (c *Client) enrichCandidateBalance(ctx context.Context, cands []Candidate) {
	if len(cands) == 0 || c.dbPool == nil {
		return
	}
	seen := make(map[int64]struct{}, len(cands))
	ids := make([]int64, 0, len(cands))
	for _, cand := range cands {
		id := int64(cand.CredentialID)
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}

	meta := make(map[int64]credBalanceMeta, len(ids))
	rows, err := c.dbPool.Query(ctx, `
		SELECT id,
		       balance_expiring_usd::float8,
		       balance_expires_at,
		       balance_period_value_usd::float8,
		       COALESCE(balance_spend_mode, 'balanced'),
		       COALESCE(plan_quota_windows::text, '')
		  FROM public.credentials
		 WHERE id = ANY($1::bigint[])
	`, ids)
	if err != nil {
		// Pre-1017 schema or transient error: fail open, candidates keep the
		// legacy balance_usd / plan_quota_used_percent fields.
		slog.Warn("candidate balance enrichment skipped (credentials metadata query failed)",
			"credential_count", len(ids), "error", err.Error())
		return
	}
	for rows.Next() {
		var id int64
		var m credBalanceMeta
		var windowsRaw string
		if scanErr := rows.Scan(
			&id, &m.expiringUSD, &m.expiresAt, &m.periodValueUSD,
			&m.spendMode, &windowsRaw,
		); scanErr != nil {
			rows.Close()
			slog.Warn("candidate balance enrichment skipped (metadata scan failed)",
				"error", scanErr.Error())
			return
		}
		m.windows = parsePlanQuotaWindows(windowsRaw)
		meta[id] = m
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		slog.Warn("candidate balance enrichment skipped (metadata rows error)",
			"error", err.Error())
		return
	}

	for i := range cands {
		m, ok := meta[int64(cands[i].CredentialID)]
		if !ok {
			continue
		}
		cands[i].BalanceExpiringUSD = m.expiringUSD
		cands[i].BalanceExpiresAt = m.expiresAt
		cands[i].BalancePeriodValueUSD = m.periodValueUSD
		cands[i].BalanceSpendMode = m.spendMode
		cands[i].PlanQuotaWindows = m.windows
	}

	// Rolling 24h average request cost / daily spend from session_turns_hot.
	// Predicate shape matches idx_session_turns_hot_credential_ts expression
	// (migration 729 / 962): (CASE WHEN credential_id ~ '^[0-9]+$' THEN
	// credential_id::bigint END), ts DESC.
	rows2, err := c.dbPool.Query(ctx, `
		SELECT (CASE WHEN credential_id ~ '^[0-9]+$' THEN credential_id::bigint ELSE NULL::bigint END) AS cid,
		       AVG(cost_usd) FILTER (WHERE cost_usd > 0)::float8,
		       COALESCE(SUM(cost_usd) FILTER (WHERE cost_usd > 0), 0)::float8
		  FROM public.session_turns_hot
		 WHERE (CASE WHEN credential_id ~ '^[0-9]+$' THEN credential_id::bigint ELSE NULL::bigint END) = ANY($1::bigint[])
		   AND ts >= NOW() - INTERVAL '24 hours'
		   AND success IS TRUE
		   AND cost_usd IS NOT NULL AND cost_usd > 0
		 GROUP BY 1
	`, ids)
	if err != nil {
		slog.Warn("candidate balance enrichment: 24h spend query failed, keeping metadata only",
			"credential_count", len(ids), "error", err.Error())
		return
	}
	defer rows2.Close()
	spend := make(map[int64]struct {
		avg   *float64
		daily float64
	}, len(ids))
	for rows2.Next() {
		var cid *int64
		var avg *float64
		var daily float64
		if scanErr := rows2.Scan(&cid, &avg, &daily); scanErr != nil {
			slog.Warn("candidate balance enrichment: 24h spend scan failed", "error", scanErr.Error())
			return
		}
		if cid == nil {
			continue
		}
		spend[*cid] = struct {
			avg   *float64
			daily float64
		}{avg: avg, daily: daily}
	}
	if err := rows2.Err(); err != nil {
		slog.Warn("candidate balance enrichment: 24h spend rows error", "error", err.Error())
		return
	}
	for i := range cands {
		s, ok := spend[int64(cands[i].CredentialID)]
		if !ok {
			continue
		}
		if s.avg != nil {
			v := *s.avg
			cands[i].BalanceAvgRequestUSD = &v
		}
		if s.daily > 0 {
			v := s.daily
			cands[i].BalanceDailySpendUSD = &v
		}
	}
}

// parsePlanQuotaWindows accepts both the object wrapper written by
// balance_floor_guard ({"windows":[...]}) and a bare array.
func parsePlanQuotaWindows(raw string) []balancenorm.PlanWindow {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var wrapper struct {
		Windows []balancenorm.PlanWindow `json:"windows"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapper); err == nil && len(wrapper.Windows) > 0 {
		return wrapper.Windows
	}
	var arr []balancenorm.PlanWindow
	if err := json.Unmarshal([]byte(raw), &arr); err == nil && len(arr) > 0 {
		return arr
	}
	return nil
}

// HasBalanceMetadata reports whether the candidate carries post-1017 balance
// metadata. When false, callers must use the legacy balance formula so that
// pre-migration behavior and existing tests stay byte-identical. A default
// spend mode of "balanced" alone is not treated as new metadata because its
// penalty equals the legacy PAYG formula when no expiry/urgency signal exists.
func (c Candidate) HasBalanceMetadata() bool {
	if c.BalanceExpiringUSD != nil ||
		c.BalanceExpiresAt != nil ||
		c.BalancePeriodValueUSD != nil ||
		c.BalanceAvgRequestUSD != nil ||
		c.BalanceDailySpendUSD != nil ||
		len(c.PlanQuotaWindows) > 0 {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(c.BalanceSpendMode)) {
	case balancenorm.SpendModeFast, balancenorm.SpendModeDeferred:
		return true
	default:
		return false
	}
}

// BalanceSnapshot converts the candidate's balance fields into the pure
// balancenorm input shape.
func (c Candidate) BalanceSnapshot() balancenorm.Snapshot {
	windows := make([]balancenorm.PlanWindow, len(c.PlanQuotaWindows))
	copy(windows, c.PlanQuotaWindows)
	return balancenorm.Snapshot{
		TotalUSD:      c.BalanceUSD,
		ExpiringUSD:   c.BalanceExpiringUSD,
		ExpiresAt:     c.BalanceExpiresAt,
		PlanValueUSD:  c.BalancePeriodValueUSD,
		PercentUsed:   c.PlanQuotaUsedPercent,
		Windows:       windows,
		AvgRequestUSD: c.BalanceAvgRequestUSD,
		DailySpendUSD: c.BalanceDailySpendUSD,
		BillingMode:   c.BillingMode,
		SpendMode:     c.BalanceSpendMode,
	}
}

// BalanceNormalized returns the normalized balance view when the candidate has
// post-1017 metadata; ok=false means "no comparable balance signal".
func (c Candidate) BalanceNormalized(now time.Time) (balancenorm.Normalized, bool) {
	if !c.HasBalanceMetadata() {
		return balancenorm.Normalized{}, false
	}
	opts := balancenorm.DefaultOptions(now)
	return balancenorm.Normalize(c.BalanceSnapshot(), opts), true
}

// BalanceExhausted reports whether the normalized comparable balance is zero.
// Legacy candidates without new metadata return false (their exhaustion is
// already expressed by the legacy penalty).
func (c Candidate) BalanceExhausted(now time.Time) bool {
	n, ok := c.BalanceNormalized(now)
	return ok && n.Exhausted
}
