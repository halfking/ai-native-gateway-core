// Package routeeconomics estimates supplier costs from completed gateway requests.
package routeeconomics

import (
	"context"
	"math"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/internal/probekind"
	"github.com/kaixuan/llm-gateway-go/settings"
)

const (
	DefaultWindow   = 3 * time.Hour
	RefreshInterval = 5 * time.Minute
	MinSamples      = 10
)

type Key struct {
	ProviderID   int    `json:"provider_id,omitempty"`
	CredentialID int    `json:"credential_id,omitempty"`
	Model        string `json:"model"`
	BillingMode  string `json:"billing_mode,omitempty"`
}

type Stats struct {
	Key
	Requests             int     `json:"requests"`
	SuccessRate          float64 `json:"success_rate"`
	LatencySamples       int     `json:"latency_samples"`
	P95LatencyMS         float64 `json:"p95_latency_ms"`
	CostSamples          int     `json:"cost_samples"`
	TokenCostSamples     int     `json:"token_cost_samples"`
	ReportedCostSamples  int     `json:"reported_cost_samples"`
	ContractCostSamples  int     `json:"contract_cost_samples"`
	ReferenceCostSamples int     `json:"reference_cost_samples"`
	AverageUSDPerRequest float64 `json:"average_usd_per_request"`
	P95USDPerRequest     float64 `json:"p95_usd_per_request"`
	AverageUSDPerMillion float64 `json:"average_usd_per_1m_tokens"`
	P95USDPerMillion     float64 `json:"p95_usd_per_1m_tokens"`
}

type RequestCost struct {
	RequestID string `json:"request_id"`
	Key
	Tokens              int64   `json:"tokens"`
	USD                 float64 `json:"cost_usd"`
	USDPerMillion       float64 `json:"cost_usd_per_1m_tokens"`
	CostSource          string  `json:"cost_source"`
	CostScope           string  `json:"cost_scope"`
	TokenCostKnown      bool    `json:"token_cost_known"`
	RecordedAttempts    int     `json:"recorded_attempts"`
	PricedAttempts      int     `json:"priced_attempts"`
	RecordedAttemptsUSD float64 `json:"recorded_attempts_usd"`
}

type DB interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

func openHistory(ctx context.Context, db DB) (pgx.Tx, bool, error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, false, err
	}
	// This data is used by the system router and a platform operator command.
	// The role setting is transaction-local and cannot leak to the next pool user.
	if _, err := tx.Exec(ctx, "SELECT set_config('app.bypass_rls', 'true', true)"); err != nil {
		_ = tx.Rollback(ctx)
		return nil, false, err
	}
	var attempts bool
	err = tx.QueryRow(ctx, "SELECT COALESCE(has_table_privilege(to_regclass('provider_call_attempts'), 'SELECT'), false)").Scan(&attempts)
	if err != nil {
		_ = tx.Rollback(ctx)
		return nil, false, err
	}
	return tx, attempts, nil
}

// Snapshot is published atomically after a successful refresh. Routers reuse
// one immutable snapshot throughout a routing decision.
type Snapshot struct {
	From, To time.Time
	Routes   map[Key]Stats
}

type History struct {
	current atomic.Pointer[Snapshot]
}

func (h *History) Latest(now time.Time) *Snapshot {
	if h == nil {
		return nil
	}
	snapshot := h.current.Load()
	if snapshot == nil || now.Sub(snapshot.To) > 2*RefreshInterval {
		return nil
	}
	return snapshot
}

func (h *History) Refresh(ctx context.Context, db DB, window time.Duration) error {
	to := time.Now()
	from := to.Add(-window)
	stats, err := LoadStats(ctx, db, from, to, false)
	if err != nil {
		return err
	}
	snapshot := &Snapshot{From: from, To: to, Routes: make(map[Key]Stats, len(stats))}
	for _, entry := range stats {
		snapshot.Routes[entry.Key] = entry
	}
	h.current.Store(snapshot)
	return nil
}

func LoadStats(ctx context.Context, db DB, from, to time.Time, includeModels bool) ([]Stats, error) {
	tx, evidence, err := openHistory(ctx, db)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	query := costFactsSQL("", evidence)
	if includeModels {
		query += perRequestSQL + routeStatsSelect + modelStatsSelect
	} else {
		query += routeStatsSelect
	}
	rows, err := tx.Query(ctx, query, from, to, exchangeRates())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Stats{}
	for rows.Next() {
		var s Stats
		if err := rows.Scan(&s.ProviderID, &s.CredentialID, &s.Model, &s.BillingMode,
			&s.Requests, &s.SuccessRate, &s.LatencySamples, &s.P95LatencyMS,
			&s.CostSamples, &s.TokenCostSamples, &s.ReportedCostSamples, &s.ContractCostSamples, &s.ReferenceCostSamples,
			&s.AverageUSDPerRequest, &s.P95USDPerRequest,
			&s.AverageUSDPerMillion, &s.P95USDPerMillion); err != nil {
			return nil, err
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

func LoadRequest(ctx context.Context, db DB, from, to time.Time, id string) (RequestCost, error) {
	tx, evidence, err := openHistory(ctx, db)
	if err != nil {
		return RequestCost{}, err
	}
	defer tx.Rollback(ctx)
	// Apply the ID before cost aggregation and take the last terminal record.
	query := costFactsSQL("AND r.request_id = $4", evidence) + perRequestSQL + `
		SELECT request_id, provider_id, credential_id, model, billing_mode, tokens,
		       COALESCE(usd, 0), COALESCE(usd * 1000000 / NULLIF(tokens, 0), 0),
		       cost_source, cost_scope, usd IS NOT NULL AND tokens > 0,
		       attempts, priced, recorded_usd
		FROM per_request ORDER BY ts DESC LIMIT 1`
	var c RequestCost
	err = tx.QueryRow(ctx, query, from, to, exchangeRates(), id).Scan(&c.RequestID,
		&c.ProviderID, &c.CredentialID, &c.Model, &c.BillingMode, &c.Tokens, &c.USD,
		&c.USDPerMillion, &c.CostSource, &c.CostScope, &c.TokenCostKnown, &c.RecordedAttempts, &c.PricedAttempts, &c.RecordedAttemptsUSD)
	return c, err
}

func exchangeRates() map[string]float64 {
	rates := map[string]float64{}
	for _, currency := range settings.SupportedCurrencies() {
		rate, err := settings.GetExchangeRateToUSD(currency)
		if err == nil && rate > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0) {
			rates[currency] = rate
		}
	}
	return rates
}

// PlanUsage reports the measured usage available to amortize one shared
// credential's subscription. The caller supplies the actual billing dates.
type PlanUsage struct {
	CredentialID     int   `json:"credential_id"`
	SuccessfulCalls  int64 `json:"successful_requests"`
	MeasuredRequests int64 `json:"requests_with_measured_tokens"`
	MeasuredTokens   int64 `json:"measured_tokens"`
}

func LoadPlanUsage(ctx context.Context, db DB, from, to time.Time, credentialID int) (PlanUsage, error) {
	tx, _, err := openHistory(ctx, db)
	if err != nil {
		return PlanUsage{}, err
	}
	defer tx.Rollback(ctx)
	query := recentFactsSQL + probekind.SQLActorList() + `)
	  AND r.credential_id = $3
	)
	SELECT COUNT(*) FILTER (WHERE success), COUNT(*) FILTER (WHERE tokens > 0),
	       COALESCE(SUM(tokens), 0)::bigint
	FROM recent`
	usage := PlanUsage{CredentialID: credentialID}
	err = tx.QueryRow(ctx, query, from, to, credentialID).Scan(&usage.SuccessfulCalls, &usage.MeasuredRequests, &usage.MeasuredTokens)
	return usage, err
}
