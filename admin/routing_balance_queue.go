package admin

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/balancenorm"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// routingBalanceQueueQuery 读取全部凭据×模型绑定并归一化排入余额队列。
//
// 注意：providers 表没有 name 列（展示列是 display_name，回退 code）。
// 2026-12-21 211 真机验证：首版写 p.name 导致 GET /api/routing/balance-queue
// 直接 500（column p.name does not exist）—— 与 domains/metrics/query.go
// 里记录过的同款陷阱一致。改列名请同步 TestRoutingBalanceQueueQueryPinsProviderColumns。
const routingBalanceQueueQuery = `
		WITH spend AS (
			SELECT (CASE WHEN credential_id ~ '^[0-9]+$' THEN credential_id::bigint ELSE NULL::bigint END) AS cid,
			       AVG(cost_usd) FILTER (WHERE cost_usd > 0)::float8 AS avg_cost,
			       COALESCE(SUM(cost_usd) FILTER (WHERE cost_usd > 0), 0)::float8 AS daily_spend
			  FROM public.session_turns_hot
			 WHERE ts >= NOW() - INTERVAL '24 hours'
			   AND success IS TRUE
			   AND cost_usd IS NOT NULL AND cost_usd > 0
			 GROUP BY 1
		)
		SELECT c.id,
		       p.id,
		       COALESCE(NULLIF(p.display_name, ''), p.code, ''),
		       COALESCE(c.label, ''),
		       pm.canonical_id,
		       COALESCE(pm.raw_model_name, ''),
		       COALESCE(cmb.manual_priority, 0) <> 0,
		       COALESCE(cmb.manual_priority, 99)::int,
		       COALESCE(cmb.routing_tier, 2)::int,
		       COALESCE(c.quota_state, 'ok'),
		       COALESCE(cmb.billing_mode, c.plan_type, 'per_token'),
		       c.balance_usd::float8,
		       c.balance_expiring_usd::float8,
		       c.balance_expires_at,
		       c.balance_period_value_usd::float8,
		       COALESCE(c.balance_spend_mode, 'balanced'),
		       c.plan_quota_used_percent::float8,
		       COALESCE(c.plan_quota_windows::text, ''),
		       spend.avg_cost,
		       COALESCE(spend.daily_spend, 0)::float8
		  FROM public.credential_model_bindings cmb
		  JOIN public.credentials c ON c.id = cmb.credential_id
		  JOIN public.providers p ON p.id = c.provider_id
		  JOIN public.provider_models pm ON pm.id = cmb.provider_model_id
		  LEFT JOIN spend ON spend.cid = c.id
		 WHERE c.status <> 'deleted'
		   AND COALESCE(c.manual_disabled, FALSE) = FALSE
		   AND COALESCE(p.manual_disabled, FALSE) = FALSE
		 ORDER BY c.id, pm.id
		 LIMIT 5000
	`

// handleRoutingBalanceQueue serves GET /api/routing/balance-queue.
//
// It is a read-only operator view: every credential×model binding is normalized
// with the same balancenorm math the router uses, then ordered by
// balancenorm.BuildQueue (priority level first — balance NEVER crosses a
// priority level — then non-exhausted, penalty, urgency, estimated requests).
func (h *Handler) handleRoutingBalanceQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database unavailable", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	rows, err := h.db.Query(ctx, routingBalanceQueueQuery)
	if err != nil {
		writeInternalErr(w, "balance queue query failed", err)
		return
	}
	defer rows.Close()

	items := make([]balancenorm.QueueItem, 0, 128)
	for rows.Next() {
		var (
			credID, providerID      int
			providerName, credLabel string
			canonicalID             *int
			model                   string
			priorityFlag            bool
			manualPriority, tier    int
			quotaState, billingMode string
			balanceUSD              *float64
			expiringUSD             *float64
			expiresAt               *time.Time
			periodValueUSD          *float64
			spendMode               string
			planUsedPercent         *float64
			windowsRaw              string
			avgCost                 *float64
			dailySpend              float64
		)
		if scanErr := rows.Scan(
			&credID, &providerID, &providerName, &credLabel,
			&canonicalID, &model,
			&priorityFlag, &manualPriority, &tier,
			&quotaState, &billingMode,
			&balanceUSD, &expiringUSD, &expiresAt, &periodValueUSD,
			&spendMode, &planUsedPercent, &windowsRaw,
			&avgCost, &dailySpend,
		); scanErr != nil {
			writeInternalErr(w, "balance queue scan failed", scanErr)
			return
		}
		priorityBucket := priorityFlag && (quotaState == "" || quotaState == "ok")
		snap := balancenorm.Snapshot{
			TotalUSD:      balanceUSD,
			ExpiringUSD:   expiringUSD,
			ExpiresAt:     expiresAt,
			PlanValueUSD:  periodValueUSD,
			PercentUsed:   planUsedPercent,
			Windows:       parseBalancePlanWindows(windowsRaw),
			AvgRequestUSD: avgCost,
			BillingMode:   billingMode,
			SpendMode:     spendMode,
		}
		if dailySpend > 0 {
			v := dailySpend
			snap.DailySpendUSD = &v
		}
		items = append(items, balancenorm.QueueItem{
			CredentialID:    credID,
			ProviderID:      providerID,
			ProviderName:    providerName,
			CredentialLabel: credLabel,
			CanonicalID:     canonicalID,
			Model:           model,
			Priority: balancenorm.PriorityKey{
				PriorityBucket: priorityBucket,
				BillingRound:   provider.BillingRound(billingMode),
				ManualPriority: manualPriority,
				Tier:           tier,
			},
			Snapshot: snap,
		})
	}
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "balance queue rows failed", err)
		return
	}

	now := time.Now()
	queue := balancenorm.BuildQueue(items, balancenorm.DefaultOptions(now))
	type queueRow struct {
		CredentialID      int        `json:"credential_id"`
		ProviderID        int        `json:"provider_id"`
		ProviderName      string     `json:"provider_name"`
		CredentialLabel   string     `json:"credential_label"`
		CanonicalID       *int       `json:"canonical_id,omitempty"`
		Model             string     `json:"model"`
		PriorityBucket    bool       `json:"priority_bucket"`
		BillingRound      int        `json:"billing_round"`
		ManualPriority    int        `json:"manual_priority"`
		Tier              int        `json:"tier"`
		RankInGroup       int        `json:"rank_in_group"`
		Mode              string     `json:"mode"`
		Known             bool       `json:"known"`
		UsableUSD         float64    `json:"usable_usd"`
		PermanentUSD      float64    `json:"permanent_usd"`
		ExpiringUSD       float64    `json:"expiring_usd"`
		AtRiskUSD         float64    `json:"at_risk_usd"`
		PlanRemainingUSD  float64    `json:"plan_remaining_usd"`
		Deadline          *time.Time `json:"deadline,omitempty"`
		HoursToDeadline   float64    `json:"hours_to_deadline"`
		AvgRequestCostUSD float64    `json:"avg_request_cost_usd"`
		EstimatedRequests float64    `json:"estimated_requests"`
		RequiredDailyBurn float64    `json:"required_daily_burn_usd"`
		NaturalDailyBurn  float64    `json:"natural_daily_burn_usd"`
		Urgency           float64    `json:"urgency"`
		Risk              float64    `json:"risk"`
		Exhausted         bool       `json:"exhausted"`
		SpendMode         string     `json:"spend_mode"`
		Penalty           float64    `json:"penalty"`
	}
	out := make([]queueRow, 0, len(queue))
	groupRank := 0
	var prevKey balancenorm.PriorityKey
	for i, it := range queue {
		if i == 0 || it.Priority != prevKey {
			groupRank = 0
			prevKey = it.Priority
		}
		groupRank++
		n := it.Normalized
		out = append(out, queueRow{
			CredentialID:      it.CredentialID,
			ProviderID:        it.ProviderID,
			ProviderName:      it.ProviderName,
			CredentialLabel:   it.CredentialLabel,
			CanonicalID:       it.CanonicalID,
			Model:             it.Model,
			PriorityBucket:    it.Priority.PriorityBucket,
			BillingRound:      it.Priority.BillingRound,
			ManualPriority:    it.Priority.ManualPriority,
			Tier:              it.Priority.Tier,
			RankInGroup:       groupRank,
			Mode:              n.Mode,
			Known:             n.Known,
			UsableUSD:         n.UsableUSD,
			PermanentUSD:      n.PermanentUSD,
			ExpiringUSD:       n.ExpiringUSD,
			AtRiskUSD:         n.AtRiskUSD,
			PlanRemainingUSD:  n.PlanRemainingUSD,
			Deadline:          n.Deadline,
			HoursToDeadline:   n.HoursToDeadline,
			AvgRequestCostUSD: n.AvgRequestCostUSD,
			EstimatedRequests: n.EstimatedRequests,
			RequiredDailyBurn: n.RequiredDailyBurnUSD,
			NaturalDailyBurn:  n.NaturalDailyBurnUSD,
			Urgency:           n.Urgency,
			Risk:              n.Risk,
			Exhausted:         n.Exhausted,
			SpendMode:         n.SpendMode,
			Penalty:           n.Penalty,
		})
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"generated_at": now.UTC().Format(time.RFC3339),
		"total":        len(out),
		"items":        out,
		"note":         "Priority level is the highest ordering dimension; balance only orders within a level. Penalty range is [-0.25, 1], lower is preferred.",
	})
}

// parseBalancePlanWindows accepts both balance_floor_guard's object wrapper
// ({"windows":[...]}) and a bare array.
func parseBalancePlanWindows(raw string) []balancenorm.PlanWindow {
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
	slog.Debug("balance queue: plan_quota_windows not parseable", "raw_len", len(raw))
	return nil
}
