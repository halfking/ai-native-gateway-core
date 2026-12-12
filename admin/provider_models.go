package admin

// provider_models.go — extracted from providers.go (2026-06-21 audit §3
// single-file-bloat remediation, fifth cut). Owns the read side of a
// provider's model catalog plus the admin logs endpoint.

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/modelcatalog"
)

func (h *Handler) getProviderModels(w http.ResponseWriter, r *http.Request, providerID int) {
	serveGetProviderModels(w, r, h.db, providerID)
}

// serveGetProviderModels is the offerQuerier seam of the provider-wide model
// list, mirroring serveModelOfferSuggestions — same pgxmock testability
// pattern as provider_offer_force_recover.go.
func serveGetProviderModels(w http.ResponseWriter, r *http.Request, db offerQuerier, providerID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	rows, err := db.Query(ctx, `
		SELECT mo.id, mo.credential_id, COALESCE(c.label,'') AS credential_label,
		       COALESCE(mo.raw_model_name,''), COALESCE(mo.standardized_name,''),
		       mo.canonical_id, COALESCE(mo.outbound_model_name,'') AS display_name,
		       mo.available, mo.unavailable_reason, mo.unavailable_at,
		       mo.p95_latency_ms, mo.success_rate::float8,
		       mo.unit_price_in_per_1m::float8 AS input_price,
		       mo.unit_price_out_per_1m::float8 AS output_price,
		       mo.last_seen_at, COALESCE(mo.routing_tier::text,''),
		       mc.standard_iq::float8,
		       niq.overall_score::float8, niq.avg_score::float8,
		       COALESCE(niq.sample_count, 0), niq.tested_at,
		       -- 2026-09-11 audit: the trailing '' keeps a never-matched offer
		       -- (canonical_id NULL + standardized_name NULL) from NULLing this
		       -- column — scanned into a non-pointer string, that NULL errored
		       -- every subsequent Scan and silently truncated the list.
		       COALESCE(NULLIF(mc.canonical_name,''), mo.standardized_name, ''),
		       -- 522: 凭据×模型级上下文窗口。effective 为三级覆盖链结果，override
		       -- 即本 binding 上手工/发现的覆盖值（NULL=未覆盖，回落到标准目录）。
		       COALESCE(mo.context_window_override, mc.context_window_override, mc.context_window) AS context_window,
		       mo.context_window_override
		FROM model_offers mo
		JOIN credentials c ON c.id = mo.credential_id
		LEFT JOIN models_canonical mc ON mc.id = mo.canonical_id
		LEFT JOIN node_iq_latest niq
		       ON niq.credential_id = mo.credential_id
		      AND lower(niq.raw_model_name) = lower(mo.raw_model_name)
		WHERE c.provider_id = $1
		ORDER BY mo.raw_model_name
	`, providerID)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type modelOffer struct {
		ID                 int        `json:"id"`
		CredentialID       int        `json:"credential_id"`
		CredentialLabel    string     `json:"credential_label"`
		RawModelName       string     `json:"raw_model_name"`
		StandardizedName   string     `json:"standardized_name"`
		CanonicalID        *int       `json:"canonical_id"`
		DisplayName        string     `json:"display_name"`
		Available          bool       `json:"available"`
		UnavailableReason  *string    `json:"unavailable_reason"`
		UnavailableAt      *time.Time `json:"unavailable_at"`
		P95LatencyMs       *int       `json:"p95_latency_ms"`
		SuccessRate        *float64   `json:"success_rate"`
		InputPrice         *float64   `json:"input_price"`
		OutputPrice        *float64   `json:"output_price"`
		LastSeenAt         *time.Time `json:"last_seen_at"`
		RoutingTier        string     `json:"routing_tier"`
		AvailabilitySource string     `json:"availability_source"`
		// 2026-08-11: 模型智商字段。
		//   CanonicalStandardIQ — 来自 models_canonical.standard_iq（评测站点基准值）
		//   CanonicalName       — canonical_name，用于前端跳转到目录页
		//   NodeIQ              — 该节点最新一次智商（node_iq_latest.overall_score）
		//   NodeIQAvg           — 该节点历史平均智商
		//   NodeIQSampleCount   — 历史样本数
		//   NodeIQTestedAt      — 最新测试时间
		CanonicalStandardIQ *float64   `json:"canonical_standard_iq"`
		CanonicalName       string     `json:"canonical_name"`
		NodeIQ              *float64   `json:"node_iq"`
		NodeIQAvg           *float64   `json:"node_iq_avg"`
		NodeIQSampleCount   int        `json:"node_iq_sample_count"`
		NodeIQTestedAt      *time.Time `json:"node_iq_tested_at"`
		// 522: 凭据×模型级上下文窗口。ContextWindow 为生效值（三级覆盖链），
		// ContextWindowOverride 为本 binding 的覆盖值（nil=未覆盖）。
		ContextWindow         *int `json:"context_window"`
		ContextWindowOverride *int `json:"context_window_override"`
	}

	var offers []modelOffer
	for rows.Next() {
		var o modelOffer
		if err := rows.Scan(
			&o.ID, &o.CredentialID, &o.CredentialLabel,
			&o.RawModelName, &o.StandardizedName,
			&o.CanonicalID, &o.DisplayName,
			&o.Available, &o.UnavailableReason, &o.UnavailableAt,
			&o.P95LatencyMs, &o.SuccessRate,
			&o.InputPrice, &o.OutputPrice,
			&o.LastSeenAt, &o.RoutingTier,
			&o.CanonicalStandardIQ,
			&o.NodeIQ, &o.NodeIQAvg,
			&o.NodeIQSampleCount, &o.NodeIQTestedAt,
			&o.CanonicalName,
			&o.ContextWindow, &o.ContextWindowOverride,
		); err != nil {
			warnRowSkip("providerModels.list", err)
			continue
		}
		o.AvailabilitySource = classifyAvailability(o.Available, o.UnavailableReason)
		offers = append(offers, o)
	}
	if writeAggRowsErr(w, r.Context(), "providerModels.list", rows.Err()) {
		return
	}
	if offers == nil {
		offers = []modelOffer{}
	}
	// 2026-09-11 audit: a mid-iteration failure must not masquerade as a
	// complete catalog — 500 beats a silently truncated list the operator
	// cannot tell is truncated.
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "scan failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, offers)
}

// clearProviderModels hard-deletes all credential_model_bindings for a
// provider so the list is empty and the operator can re-fetch from the vendor.
// We bypass DELETE on model_offers — that view's trigger only soft-deletes
// (available=false, reason=deleted), which leaves a full disabled list.
func (h *Handler) clearProviderModels(w http.ResponseWriter, r *http.Request, providerID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var exists int
	if err := h.db.QueryRow(ctx, `
		SELECT 1 FROM providers WHERE id = $1 AND tenant_id = 'default' AND deleted_at IS NULL
	`, providerID).Scan(&exists); err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "provider not found", nil)
		return
	}

	deleted, err := modelcatalog.ClearProviderBindings(ctx, h.db, providerID)
	if err != nil {
		writeInternalWriteErr(w, "clear failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"message": "ok",
		"deleted": int(deleted),
	})
	// 2026-06-19 audit: clear-all wipes the model rows this endpoint
	// aggregates — invalidate the cache so the next page render
	// re-reads the DB instead of returning a stale list.
	InvalidateAvailableModelsCache()
}

func classifyAvailability(available bool, reason *string) string {
	if reason == nil {
		if available {
			return "auto"
		}
		return "never"
	}
	r := *reason
	if strings.HasPrefix(r, "auto_") {
		return "auto"
	}
	if strings.HasPrefix(r, "manual") {
		return "manual"
	}
	if available {
		return "auto"
	}
	return "never"
}

func (h *Handler) queryProviderModels(w http.ResponseWriter, r *http.Request, providerID int) {
	var req struct {
		Q             *string  `json:"q"`
		Available     *bool    `json:"available"`
		UnavailReason *string  `json:"unavailable_reason"`
		CredentialID  *int     `json:"credential_id"`
		MinSuccess    *float64 `json:"min_success_rate"`
		MaxP95Latency *int     `json:"max_p95_latency"`
		Page          int      `json:"page"`
		PageSize      int      `json:"page_size"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	if req.Page <= 0 {
		req.Page = 1
	}
	if req.PageSize <= 0 {
		req.PageSize = 50
	}

	conditions := []string{"c.provider_id = $1"}
	args := []any{providerID}
	argIdx := 2

	if req.Q != nil && *req.Q != "" {
		conditions = append(conditions, fmt.Sprintf("(mo.raw_model_name ILIKE $%d OR mo.standardized_name ILIKE $%d)", argIdx, argIdx))
		args = append(args, "%"+*req.Q+"%")
		argIdx++
	}
	if req.Available != nil {
		conditions = append(conditions, fmt.Sprintf("mo.available = $%d", argIdx))
		args = append(args, *req.Available)
		argIdx++
	}
	if req.UnavailReason != nil && *req.UnavailReason != "" {
		conditions = append(conditions, fmt.Sprintf("mo.unavailable_reason = $%d", argIdx))
		args = append(args, *req.UnavailReason)
		argIdx++
	}
	if req.CredentialID != nil {
		conditions = append(conditions, fmt.Sprintf("mo.credential_id = $%d", argIdx))
		args = append(args, *req.CredentialID)
		argIdx++
	}
	if req.MinSuccess != nil {
		conditions = append(conditions, fmt.Sprintf("mo.success_rate >= $%d", argIdx))
		args = append(args, *req.MinSuccess)
		argIdx++
	}
	if req.MaxP95Latency != nil {
		conditions = append(conditions, fmt.Sprintf("mo.p95_latency_ms <= $%d", argIdx))
		args = append(args, *req.MaxP95Latency)
		argIdx++
	}

	where := strings.Join(conditions, " AND ")

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var total int
	countSQL := fmt.Sprintf(`SELECT COUNT(*) FROM model_offers mo JOIN credentials c ON c.id = mo.credential_id WHERE %s`, where)
	if err := h.db.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		slog.Warn("queryProviderModels count failed", "error", err)
		total = 0
	}

	offset := (req.Page - 1) * req.PageSize
	dataSQL := fmt.Sprintf(`
		SELECT mo.id, mo.credential_id, COALESCE(c.label,'') AS credential_label,
		       COALESCE(mo.raw_model_name,''), COALESCE(mo.standardized_name,''),
		       mo.canonical_id, COALESCE(mo.outbound_model_name,'') AS display_name,
		       mo.available, mo.unavailable_reason, mo.unavailable_at,
		       mo.p95_latency_ms, mo.success_rate::float8,
		       mo.unit_price_in_per_1m::float8 AS input_price,
		       mo.unit_price_out_per_1m::float8 AS output_price,
		       mo.last_seen_at, COALESCE(mo.routing_tier::text,''),
		       mc.standard_iq::float8,
		       niq.overall_score::float8, niq.avg_score::float8,
		       COALESCE(niq.sample_count, 0), niq.tested_at,
		       -- 2026-09-11 audit: same NULL guard as getProviderModels — a
		       -- never-matched offer must not NULL this non-pointer string.
		       COALESCE(NULLIF(mc.canonical_name,''), mo.standardized_name, ''),
		       COALESCE(mo.context_window_override, mc.context_window_override, mc.context_window) AS context_window,
		       mo.context_window_override
		FROM model_offers mo
		JOIN credentials c ON c.id = mo.credential_id
		LEFT JOIN models_canonical mc ON mc.id = mo.canonical_id
		LEFT JOIN node_iq_latest niq
		       ON niq.credential_id = mo.credential_id
		      AND lower(niq.raw_model_name) = lower(mo.raw_model_name)
		WHERE %s
		ORDER BY mo.raw_model_name
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1)
	args = append(args, req.PageSize, offset)

	rows, err := h.db.Query(ctx, dataSQL, args...)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type modelOffer struct {
		ID                    int        `json:"id"`
		CredentialID          int        `json:"credential_id"`
		CredentialLabel       string     `json:"credential_label"`
		RawModelName          string     `json:"raw_model_name"`
		StandardizedName      string     `json:"standardized_name"`
		CanonicalID           *int       `json:"canonical_id"`
		DisplayName           string     `json:"display_name"`
		Available             bool       `json:"available"`
		UnavailableReason     *string    `json:"unavailable_reason"`
		UnavailableAt         *time.Time `json:"unavailable_at"`
		P95LatencyMs          *int       `json:"p95_latency_ms"`
		SuccessRate           *float64   `json:"success_rate"`
		InputPrice            *float64   `json:"input_price"`
		OutputPrice           *float64   `json:"output_price"`
		LastSeenAt            *time.Time `json:"last_seen_at"`
		RoutingTier           string     `json:"routing_tier"`
		AvailabilitySource    string     `json:"availability_source"`
		CanonicalStandardIQ   *float64   `json:"canonical_standard_iq"`
		CanonicalName         string     `json:"canonical_name"`
		NodeIQ                *float64   `json:"node_iq"`
		NodeIQAvg             *float64   `json:"node_iq_avg"`
		NodeIQSampleCount     int        `json:"node_iq_sample_count"`
		NodeIQTestedAt        *time.Time `json:"node_iq_tested_at"`
		ContextWindow         *int       `json:"context_window"`
		ContextWindowOverride *int       `json:"context_window_override"`
	}

	offers := make([]modelOffer, 0)
	for rows.Next() {
		var o modelOffer
		if err := rows.Scan(
			&o.ID, &o.CredentialID, &o.CredentialLabel,
			&o.RawModelName, &o.StandardizedName,
			&o.CanonicalID, &o.DisplayName,
			&o.Available, &o.UnavailableReason, &o.UnavailableAt,
			&o.P95LatencyMs, &o.SuccessRate,
			&o.InputPrice, &o.OutputPrice,
			&o.LastSeenAt, &o.RoutingTier,
			&o.CanonicalStandardIQ,
			&o.NodeIQ, &o.NodeIQAvg,
			&o.NodeIQSampleCount, &o.NodeIQTestedAt,
			&o.CanonicalName,
			&o.ContextWindow, &o.ContextWindowOverride,
		); err != nil {
			slog.Warn("queryProviderModels scan failed", "error", err)
			continue
		}
		o.AvailabilitySource = classifyAvailability(o.Available, o.UnavailableReason)
		offers = append(offers, o)
	}
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "scan failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"items":     offers,
		"total":     total,
		"page":      req.Page,
		"page_size": req.PageSize,
	})
}

func (h *Handler) providerLogs(w http.ResponseWriter, r *http.Request, providerID int) {
	var filter struct {
		CredentialID *int       `json:"credential_id"`
		Model        *string    `json:"model"`
		FromTS       *time.Time `json:"from_ts"`
		ToTS         *time.Time `json:"to_ts"`
		Success      *bool      `json:"success"`
		ErrorKind    *string    `json:"error_kind"`
		// CostTopPct 只保留「成本最高的那一部分」请求（0/未给 = 不过滤）。
		//
		// ★ 2026-11-30 成本可见性轮新增。口径：先在同一时间窗与同一组
		// 筛选条件下取 cost_usd 的 p95 分位作阈值，再保留 cost_usd >= 阈值
		// 的行 ⇒ 保留量 ≈ 5%（阈值恰好等于某个值时该值的行全部保留，
		// 所以实际比例可能略高于 5% —— 这是「≥ 阈值」口径的必然结果，
		// 响应里同时回传阈值与实际命中条数，页面上如实显示）。
		CostTopPct float64 `json:"cost_top_pct"`
		Page       int     `json:"page"`
		PageSize   int     `json:"page_size"`
	}

	if r.Method == http.MethodPost {
		if err := readJSON(r, &filter); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
			return
		}
	} else {
		filter.CredentialID = queryIntPtr(r, "credential_id")
		if m := queryString(r, "model"); m != "" {
			filter.Model = &m
		}
		if s := queryString(r, "success"); s != "" {
			b := s == "true" || s == "1"
			filter.Success = &b
		}
		if ek := queryString(r, "error_kind"); ek != "" {
			filter.ErrorKind = &ek
		}
		filter.CostTopPct = queryFloat(r, "cost_top_pct")
	}

	if filter.Page <= 0 {
		filter.Page = 1
	}
	if filter.PageSize <= 0 {
		filter.PageSize = 50
	}
	// 阈值比例必须落在 [0, 100]。传 0 / 负数 / >100 = 不过滤（默认行为不变）。
	if filter.CostTopPct < 0 || filter.CostTopPct > 100 {
		filter.CostTopPct = 0
	}

	conditions := []string{"rl.provider_id = $1"}
	args := []any{providerID}
	argIdx := 2

	if filter.CredentialID != nil {
		conditions = append(conditions, fmt.Sprintf("rl.credential_id = $%d", argIdx))
		args = append(args, *filter.CredentialID)
		argIdx++
	}
	if filter.Model != nil && *filter.Model != "" {
		conditions = append(conditions, fmt.Sprintf("(rl.client_model ILIKE $%d OR rl.outbound_model ILIKE $%d)", argIdx, argIdx))
		args = append(args, "%"+*filter.Model+"%")
		argIdx++
	}
	if filter.FromTS != nil {
		conditions = append(conditions, fmt.Sprintf("rl.ts >= $%d", argIdx))
		args = append(args, *filter.FromTS)
		argIdx++
	}
	if filter.ToTS != nil {
		conditions = append(conditions, fmt.Sprintf("rl.ts <= $%d", argIdx))
		args = append(args, *filter.ToTS)
		argIdx++
	}
	if filter.Success != nil {
		conditions = append(conditions, fmt.Sprintf("rl.success = $%d", argIdx))
		args = append(args, *filter.Success)
		argIdx++
	}
	if filter.ErrorKind != nil && *filter.ErrorKind != "" {
		conditions = append(conditions, fmt.Sprintf("rl.error_kind = $%d", argIdx))
		args = append(args, *filter.ErrorKind)
		argIdx++
	}

	where := strings.Join(conditions, " AND ")

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	// ── 成本分位阈值（Top-N% 过滤用）────────────────────────────────────
	//
	// ★ 口径说明：分位数在**同一 where 口径**（同 provider / 同时间窗 /
	// 同其他筛选）下取，且只统计**已计价**的行。
	//
	// ★★ 2026-12-01 真机实测修正：这里的「已计价」判据**不能**是
	// `cost_usd IS NOT NULL` —— 那是本轮改动刚上线时的写法，
	// **被 211 生产实测当场打掉**（provider 36 = Vapeur AI）：
	//
	//   实测读数（GET /api/providers/36/logs）：
	//     requests=5440  priced_requests=5440  p50=0  p95=0  max=0.0117855
	//
	//   ⇒ 5440 行**全部**被算成「已计价」，而真相是其中 5433 行是
	//     **历史行**：旧版写路径用裸 float64，把「算不出来」落成 0.00000000
	//     （本轮 C2 改成 NULL 的新语义**只对部署后新行生效**，历史 0 不回填）。
	//   ⇒ p95 = 0 ⇒ Top5% 门槛 = 0 ⇒ `cost_usd >= 0` **把 5440 行全留下**
	//     ⇒ 「只看成本最高的 5%」退化成「不过滤」（实测已复现）。
	//   ⇒ 覆盖率显示 100%，把「几乎没计价」伪装成「全部计价」。
	//
	// ★ 修正：分位与均值只在**有金额**的行（cost_usd > 0）上取：
	//   · 阈值 > 0 ⇒ Top5% 过滤真正生效；
	//   · 均值分母 = 有金额的行数 ⇒ 「平均成本」不被历史零值稀释；
	//   · 历史零值行单列 zero_cost_requests ⇒ 页面可如实解释「$0.0000 的行」。
	//   代价：真正 0 元的行（免费模型）不计入均值分母 —— 少数形态，
	//   且 zero_cost_requests 会把它报出来，不隐藏。
	//
	// ★ 没有阈值时（无可计价行 / 比例非法）⇒ 不过滤 ⇒ 与改动前逐字同行为。
	var costThreshold *float64
	if filter.CostTopPct > 0 {
		quantile := 1 - filter.CostTopPct/100
		thresholdSQL := fmt.Sprintf(`
			SELECT percentile_cont($%d) WITHIN GROUP (ORDER BY rl.cost_usd)
			FROM request_logs_with_current_month rl
			WHERE %s AND rl.cost_usd > 0
		`, argIdx, where)
		var thr *float64
		thresholdArgs := append(append([]any{}, args...), quantile)
		if err := h.db.QueryRow(ctx, thresholdSQL, thresholdArgs...).Scan(&thr); err != nil {
			slog.Warn("providerLogs cost threshold failed", "error", err)
		} else if thr != nil {
			costThreshold = thr
			conditions = append(conditions, fmt.Sprintf("rl.cost_usd >= $%d", argIdx))
			args = append(args, *thr)
			argIdx++
			where = strings.Join(conditions, " AND ")
		}
	}

	var total int
	// 2026-10-13 S3 波 2（停写切换）：count 的 FROM 从 _request_logs 母表
	// 改为 canonical 视图——原实现既漏 hot 行又漏会话臂新流量，分页 total
	// 恒低估；data 查询早在视图上，两腿源从此一致。
	countSQL := fmt.Sprintf(`SELECT COUNT(*) FROM request_logs_with_current_month rl WHERE %s`, where)
	if err := h.db.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		slog.Warn("providerLogs count failed", "error", err)
		total = 0
	}

	// ── 成本 / 积分统计（同一 where 口径，与列表同源）────────────────────
	//
	// ★ avg / p95 只对**已计价**的行有意义 ⇒ 同时回传 priced_requests 与
	// requests ⇒ 前端能把「平均成本」和「计价覆盖率」并排显示，避免
	// 「平均 $0.00」被读成「这些请求不花钱」（真相可能是「这些请求根本没计价」）。
	//
	// ★★ 「已计价」= cost_usd > 0（**不是** IS NOT NULL）—— 理由与上面的
	// 阈值口径同源：历史行的 0 是「未计价落 0」，不是「免费」。
	//   · 历史零值行单列 zero_cost_requests（不隐藏、不混进分母）。
	//   · 未计价（NULL）行同样不参与任何聚合 —— NULL 与 0 都不可比。
	//   · ★ 三段口径闭合：priced(>0) ＋ zero(=0) ＋ unpriced(NULL) ＝ requests
	//     ⇒ 页面上「有价 N ・ 零值 N ・ 未计价 N」能对上总行数，
	//     不会出现「覆盖率 0.1% 但没人说这 5433 行是什么」的读不懂。
	statsSQL := fmt.Sprintf(`
		SELECT COUNT(*) AS requests,
		       COUNT(rl.cost_usd) FILTER (WHERE rl.cost_usd > 0) AS priced_requests,
		       COUNT(rl.cost_usd) FILTER (WHERE rl.cost_usd = 0) AS zero_cost_requests,
		       -- ★ 这里必须用 COUNT(*) 而不是 COUNT(rl.cost_usd)：
		       --   COUNT(expr) **跳过 NULL** ⇒ COUNT(cost_usd) FILTER (… IS NULL)
		       --   恒为 0（本轮判据当场打红过这条：unpriced_requests = 0 ≠ 5）。
		       COUNT(*) FILTER (WHERE rl.cost_usd IS NULL) AS unpriced_requests,
		       COALESCE(SUM(rl.cost_usd), 0)::float8 AS total_cost_usd,
		       AVG(rl.cost_usd) FILTER (WHERE rl.cost_usd > 0)::float8 AS avg_cost_usd,
		       percentile_cont(0.5) WITHIN GROUP (ORDER BY rl.cost_usd) FILTER (WHERE rl.cost_usd > 0)::float8 AS p50_cost_usd,
		       percentile_cont(0.95) WITHIN GROUP (ORDER BY rl.cost_usd) FILTER (WHERE rl.cost_usd > 0)::float8 AS p95_cost_usd,
		       MAX(rl.cost_usd) FILTER (WHERE rl.cost_usd > 0)::float8 AS max_cost_usd,
		       COUNT(rl.credits_charged) AS credited_requests,
		       COALESCE(SUM(rl.credits_charged), 0)::float8 AS total_credits,
		       AVG(rl.credits_charged)::float8 AS avg_credits,
		       COALESCE(SUM(rl.cache_read_tokens), 0)::float8 AS cache_read_tokens,
		       COALESCE(SUM(rl.cache_write_tokens), 0)::float8 AS cache_write_tokens
		FROM request_logs_with_current_month rl
		WHERE %s
	`, where)
	var stats struct {
		Requests         int      `json:"requests"`
		PricedRequests   int      `json:"priced_requests"`
		ZeroCostRequests int      `json:"zero_cost_requests"`
		UnpricedRequests int      `json:"unpriced_requests"`
		TotalCostUSD     float64  `json:"total_cost_usd"`
		AvgCostUSD       *float64 `json:"avg_cost_usd"`
		P50CostUSD       *float64 `json:"p50_cost_usd"`
		P95CostUSD       *float64 `json:"p95_cost_usd"`
		MaxCostUSD       *float64 `json:"max_cost_usd"`
		CreditedRequests int      `json:"credited_requests"`
		TotalCredits     float64  `json:"total_credits"`
		AvgCredits       *float64 `json:"avg_credits"`
		CacheReadTokens  float64  `json:"cache_read_tokens"`
		CacheWriteTokens float64  `json:"cache_write_tokens"`
	}
	if err := h.db.QueryRow(ctx, statsSQL, args...).Scan(
		&stats.Requests, &stats.PricedRequests, &stats.ZeroCostRequests, &stats.UnpricedRequests,
		&stats.TotalCostUSD,
		&stats.AvgCostUSD, &stats.P50CostUSD, &stats.P95CostUSD, &stats.MaxCostUSD,
		&stats.CreditedRequests, &stats.TotalCredits, &stats.AvgCredits,
		&stats.CacheReadTokens, &stats.CacheWriteTokens,
	); err != nil {
		slog.Warn("providerLogs stats failed", "error", err)
	}

	offset := (filter.Page - 1) * filter.PageSize
	dataSQL := fmt.Sprintf(`
		SELECT rl.ts, rl.request_id, rl.credential_id,
		       rl.client_model, rl.outbound_model,
		       rl.success, rl.error_kind,
		       rl.prompt_tokens, rl.completion_tokens, rl.total_tokens,
		       rl.cost_usd::float8, rl.latency_ms,
		       rl.cache_read_tokens, rl.cache_write_tokens,
		       rl.credits_charged, rl.cost_display::float8, rl.cost_currency,
		       rl.usage_source
		FROM request_logs_with_current_month rl
		WHERE %s
		ORDER BY rl.ts DESC
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1)
	args = append(args, filter.PageSize, offset)

	rows, err := h.db.Query(ctx, dataSQL, args...)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type logEntry struct {
		Ts               *time.Time `json:"ts"`
		RequestID        *string    `json:"request_id"`
		CredentialID     *int       `json:"credential_id"`
		ClientModel      *string    `json:"client_model"`
		OutboundModel    *string    `json:"outbound_model"`
		Success          bool       `json:"success"`
		ErrorKind        *string    `json:"error_kind"`
		PromptTokens     *int       `json:"prompt_tokens"`
		CompletionTokens *int       `json:"completion_tokens"`
		TotalTokens      *int       `json:"total_tokens"`
		CostUSD          *float64   `json:"cost_usd"`
		LatencyMs        *int       `json:"latency_ms"`
		// ★ 2026-11-30 成本可见性轮：缓存与积分随行返回。
		// 缓存两列此前**根本没查** ⇒ 页面上「有 token 数、看不到缓存」；
		// 积分列同理（credits_charged 在积分面启用时才有值）。
		CacheReadTokens  *int     `json:"cache_read_tokens"`
		CacheWriteTokens *int     `json:"cache_write_tokens"`
		CreditsCharged   *int64   `json:"credits_charged"`
		CostDisplay      *float64 `json:"cost_display"`
		CostCurrency     *string  `json:"cost_currency"`
		UsageSource      *string  `json:"usage_source"`
	}

	items := make([]logEntry, 0)
	for rows.Next() {
		var l logEntry
		if err := rows.Scan(
			&l.Ts, &l.RequestID, &l.CredentialID,
			&l.ClientModel, &l.OutboundModel,
			&l.Success, &l.ErrorKind,
			&l.PromptTokens, &l.CompletionTokens, &l.TotalTokens,
			&l.CostUSD, &l.LatencyMs,
			&l.CacheReadTokens, &l.CacheWriteTokens,
			&l.CreditsCharged, &l.CostDisplay, &l.CostCurrency,
			&l.UsageSource,
		); err != nil {
			warnRowSkip("providerModels.logs", err)
			continue
		}
		items = append(items, l)
	}
	// 分页日志被截断 → 本页条数少于 page_size 而 total 仍是全量。
	if writeAggRowsErr(w, r.Context(), "providerModels.logs", rows.Err()) {
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     total,
		"page":      filter.Page,
		"page_size": filter.PageSize,
		"stats":     stats,
		// 阈值回传：页面上要显示「最高 5% 的门槛是多少」，否则用户
		// 只看到一个过滤后的列表，无法判断自己看的是不是「最贵的那些」。
		"cost_top_pct":       filter.CostTopPct,
		"cost_threshold_usd": costThreshold,
	})
}

func queryIntPtr(r *http.Request, key string) *int {
	s := r.URL.Query().Get(key)
	if s == "" {
		return nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return nil
	}
	return &v
}
