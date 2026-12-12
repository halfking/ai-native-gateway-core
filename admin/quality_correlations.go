package admin

// quality_correlations.go — P8.2: request-level quality correlation
// analytics.
//
// Where P7.2's /correlations endpoint surfaces (model, task) and
// (strategy, task) breakdowns, this endpoint surfaces correlations
// between REQUEST FEATURES (prompt length, image count, tool count,
// code block presence) and OUTCOME (success, latency, quality).
//
// Endpoints:
//
//	GET /api/admin/auto-route/quality-correlations?days=7
//	GET /api/admin/auto-route/quality-correlations?by=tools
//
// The `by` parameter selects the bucket dimension:
//   - prompt_length: bucket by prompt_tokens ranges
//   - tools:         bucket by tool count in request
//   - images:        bucket by image count
//   - code_block:    bucket by code-block presence
//
// The response also includes an "insights" section that ranks
// each predictor by absolute Pearson correlation with quality_score.
//
// NOTE: All SELECTs on _request_logs in this file use buildBreakdownQuery()
// which is wrapped by the handler to inject tenantLogsClause() (see
// admin/session_tenant.go) — adds "AND tenant_id = $N" for tenant_admin
// callers on non-default tenants. Super-admin / legacy admin_key /
// default-tenant callers see all rows.

import (
	"context"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// QualityCorrelationRow is a single bucket row.
type QualityCorrelationRow struct {
	Bucket      string  `json:"bucket"`
	Samples     int     `json:"samples"`
	SuccessRate float64 `json:"success_rate"`
	AvgLatency  int     `json:"avg_latency_ms"`
	AvgQuality  float64 `json:"avg_quality"`
	AvgCost     float64 `json:"avg_cost_usd"`
}

// QualityCorrelationInsight is one row in the "what predicts failure"
// section.
type QualityCorrelationInsight struct {
	Predictor      string  `json:"predictor"` // 'prompt_length', 'tools', 'images', 'code_block'
	Buckets        int     `json:"buckets"`   // number of distinct buckets
	Samples        int     `json:"samples"`
	Correlation    float64 `json:"correlation"` // Pearson r
	AbsR           float64 `json:"abs_r"`
	Interpretation string  `json:"interpretation"` // human-readable
}

// QualityCorrelationResponse is the JSON wire format.
type QualityCorrelationResponse struct {
	WindowDays  int                         `json:"window_days"`
	By          string                      `json:"by"`
	Breakdown   []QualityCorrelationRow     `json:"breakdown"`
	Insights    []QualityCorrelationInsight `json:"insights"`
	GeneratedAt string                      `json:"generated_at"`
}

// handleQualityCorrelations: GET /auto-route/quality-correlations
func (h *AutoRouteHandlers) handleQualityCorrelations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
		return
	}

	// ★ 2026-11-23 时间范围静默改写收口轮：改用 parseStatsTimeRange 支持真实区间
	tr, err := parseStatsTimeRange(r, 7)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	by := r.URL.Query().Get("by")
	if by == "" {
		by = "prompt_length"
	}
	allowedBy := map[string]bool{
		"prompt_length": true,
		"tools":         true,
		"images":        true,
		"code_block":    true,
		"language":      true,
	}
	if !allowedBy[by] {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "by must be prompt_length|tools|images|code_block|language", nil)
		return
	}

	// Build the breakdown query based on `by`.
	breakdownQuery, _ := buildBreakdownQuery(by)
	// ★ 替换时间谓词
	predicate, predicateArgs := tr.sqlPredicate("rl.ts", 1)
	breakdownQuery = strings.Replace(breakdownQuery, "AND rl.ts >= NOW() - INTERVAL '1 day' * $1", "AND "+predicate, 1)
	tenantFrag, tenantArgs, _ := tenantLogsClause(r, len(predicateArgs)+1)
	breakdownArgs := predicateArgs
	if tenantFrag != "" {
		breakdownQuery = strings.Replace(breakdownQuery, "GROUP BY", tenantFrag+"\n\t\tGROUP BY", 1)
		breakdownArgs = append(breakdownArgs, tenantArgs...)
	}
	rows, err := h.db.Query(r.Context(), breakdownQuery, breakdownArgs...)
	if err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}
	defer rows.Close()

	// ⚠ 这里**必须**初始化成空切片而不是留 nil：Go 的 nil slice 会被 JSON 序列化成
	// `null`（不是 `[]`），而本文件下方的 `insights` 恰恰显式初始化了
	// `[]QualityCorrelationInsight{}` ⇒ 同一个响应里两个数组字段的空值形态不一致。
	//
	// 代价（2026-10-20 复核轮实测）：本地库 session_turns 里
	// `is_auto_request IS TRUE` 的行数为 0 ⇒ 查询 0 行 ⇒ breakdown 序列化成
	// `null` ⇒ 前端 `QualityCorrelationsView.vue` 的
	// `resp.value.breakdown.reduce(...)` 直接抛
	// `TypeError: Cannot read properties of null (reading 'reduce')`，
	// 同页还有两处 `resp.breakdown.length` 同样炸 ⇒ 页面在**无数据**时抛异常。
	// 「无数据」是合法业务状态，**不该**以异常的形式呈现。
	breakdown := []QualityCorrelationRow{}
	for rows.Next() {
		var row QualityCorrelationRow
		if err := rows.Scan(&row.Bucket, &row.Samples, &row.SuccessRate,
			&row.AvgLatency, &row.AvgQuality, &row.AvgCost); err != nil {
			writeAutoRouteInternalErr(w, err)
			return
		}
		breakdown = append(breakdown, row)
	}
	if err := rows.Err(); err != nil {
		writeAutoRouteInternalErr(w, err)
		return
	}

	// Compute insights by running all 4 breakdowns and ranking
	// by Pearson correlation. Skip if total samples < 30.
	insights := []QualityCorrelationInsight{}
	if totalSamples(breakdown) >= 30 {
		insights = computeAllInsights(r.Context(), h.db, r, tr)
	}
	respPkg.WriteJSON(w, http.StatusOK, QualityCorrelationResponse{
		WindowDays:  tr.Days,
		By:          by,
		Breakdown:   breakdown,
		Insights:    insights,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

// buildBreakdownQuery returns the SQL for the requested `by` dimension.
// Each query aggregates per-bucket and computes the average
// success/latency/quality/cost. The bucket definition is inlined
// in the SELECT/GROUP BY.
//
// 2026-10-13 S4 波 4：读源会话族化（退役门登记的 DROP 前置实现项）。
// turns 腿改 canonical 会话族源（is_auto_request/ts/success/latency_ms/
// quality_score/cost_usd/prompt_tokens/request_preview/tenant_id 全在
// 118 列合同内）；bodies 腿经切换层取 **outbound_body**（完整上游请求
// 对象，含 tools 键与 messages）——不能像旧实现那样读 request_body：
// 会话臂的 request_body 是 request_delta 增量数组（无 tools/messages 键），
// 机械沿用会把 tools/images 桶静默塌成 '0'/'no_image'。
// 语义边界（登记在案）：无会话头的探针行按设计不进会话族（R51），
// 分桶样本自此只含**业务 auto 流量**（旧实现对 is_auto_request=TRUE 的
// 查询无探针排除谓词、探针行混入样本——新口径更干净，属口径变更）。
// 停写前历史由 canonical 的 v1 臂继续供数（is_auto_request 在 707 加列）。
func buildBreakdownQuery(by string) (string, error) {
	var bucketExpr string
	switch by {
	case "prompt_length":
		// Bucket prompt_tokens into log-scale ranges
		bucketExpr = `
			CASE
				WHEN prompt_tokens < 500 THEN '0-500'
				WHEN prompt_tokens < 2000 THEN '500-2000'
				WHEN prompt_tokens < 8000 THEN '2000-8000'
				ELSE '8000+'
			END`
	case "tools":
		// Count tools in the JSONB outbound_body (full upstream request).
		// ⚠ jsonb_typeof 守卫（波 4 的 22023 教训）：outbound_body 缺
		// tools 键时 ->'tools' 为 NULL、COALESCE 兜 '[]'；但 tools 为
		// JSON 字面量 null 时 SQL 值非 NULL，裸 jsonb_array_length 直接
		// 22023——非 array 一律记 0。
		bucketExpr = `
			CASE
				WHEN CASE WHEN jsonb_typeof(COALESCE(rb.outbound_body->'tools', '[]'::jsonb)) = 'array'
				          THEN jsonb_array_length(rb.outbound_body->'tools')
				          ELSE 0 END = 0
					THEN '0'
				WHEN CASE WHEN jsonb_typeof(COALESCE(rb.outbound_body->'tools', '[]'::jsonb)) = 'array'
				          THEN jsonb_array_length(rb.outbound_body->'tools')
				          ELSE 0 END = 1
					THEN '1'
				ELSE '2+'
			END`
	case "images":
		// Count images in messages. outbound_body 为 JSON null 时
		// ->'messages' 得 NULL、NULL @> x 不为真 ⇒ 落 no_image（安全）。
		bucketExpr = `
			CASE
				WHEN COALESCE(rb.outbound_body, '{}'::jsonb)->'messages' @> '[{"content":[{"type":"image_url"}]}]'::jsonb
					THEN 'has_image'
				ELSE 'no_image'
			END`
	case "code_block":
		// Check for triple-backtick in any message. We use
		// chr(96) three times to avoid backticks inside the
		// raw string literal (which would terminate it).
		bucketExpr = `
			CASE
				WHEN position(chr(96) || chr(96) || chr(96) in COALESCE(rb.outbound_body, '{}'::jsonb)::text) > 0
					THEN 'has_code'
				ELSE 'no_code'
			END`
	case "language":
		// Heuristic language detection on request_preview.
		// CASE is ordered most-specific-first. The default
		// 'en' is a catch-all (most "other" Latin-script
		// prompts end up here).
		bucketExpr = `
			CASE
				WHEN request_preview ~ '[一-鿿]' THEN 'zh'
				WHEN request_preview ~ '[぀-ゟ]' THEN 'ja'
				WHEN request_preview ~ '[゠-ヿ]' THEN 'ja'
				WHEN request_preview ~ '[가-힯]' THEN 'ko'
				WHEN request_preview ~ '[Ѐ-ӿ]' THEN 'ru'
				WHEN request_preview ~ '[؀-ۿ]' THEN 'ar'
				ELSE 'en'
			END`
	default:
		return "", nil // unreachable: caller already validated
	}

	return `
		SELECT ` + bucketExpr + ` AS bucket,
		       COUNT(*) AS samples,
		       AVG(CASE WHEN rl.success THEN 1.0 ELSE 0.0 END) AS success_rate,
		       COALESCE(AVG(rl.latency_ms), 0)::int AS avg_latency,
		       COALESCE(AVG(rl.quality_score), 0) AS avg_quality,
		       COALESCE(AVG(rl.cost_usd), 0) AS avg_cost
		FROM ` + dbpkg.SessionFamilyTurnsSourceSQL() + ` rl
		LEFT JOIN ` + dbpkg.SessionBodiesSourceSQL() + ` rb
		  ON rb.request_id = rl.request_id
		WHERE rl.is_auto_request = TRUE
		  AND rl.ts >= NOW() - INTERVAL '1 day' * $1
		GROUP BY 1
		ORDER BY 1
	`, nil
}

// totalSamples sums the Samples field across all breakdown rows.
func totalSamples(rows []QualityCorrelationRow) int {
	n := 0
	for _, r := range rows {
		n += r.Samples
	}
	return n
}

// computeAllInsights runs all 4 breakdowns and ranks by Pearson
// correlation. Each query returns (bucket, samples, success, quality)
// and the function uses bucket-index as X and avg_quality as Y
// (weighted by samples). The result is sorted by |r| desc.
func computeAllInsights(ctx context.Context, db pgxQueryer, r *http.Request, tr statsTimeRange) []QualityCorrelationInsight {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	predictors := []string{"prompt_length", "tools", "images", "code_block", "language"}
	results := make([]QualityCorrelationInsight, 0, len(predictors))

	for _, p := range predictors {
		q, err := buildBreakdownQuery(p)
		if err != nil {
			continue
		}
		// ★ 替换时间谓词
		predicate, predicateArgs := tr.sqlPredicate("rl.ts", 1)
		q = strings.Replace(q, "AND rl.ts >= NOW() - INTERVAL '1 day' * $1", "AND "+predicate, 1)
		tenantFrag, tenantArgs, _ := tenantLogsClause(r, len(predicateArgs)+1)
		qArgs := predicateArgs
		if tenantFrag != "" {
			q = strings.Replace(q, "GROUP BY", tenantFrag+"\n\t\tGROUP BY", 1)
			qArgs = append(qArgs, tenantArgs...)
		}
		rows, err := db.Query(ctx, q, qArgs...)
		if err != nil {
			continue
		}
		var xs, ys, ws []float64
		for rows.Next() {
			var bucket string
			var samples int
			var successRate, avgQuality float64
			if err := rows.Scan(&bucket, &samples, &successRate,
				new(any), &avgQuality, new(any)); err != nil {
				continue
			}
			xs = append(xs, float64(bucketIndex(p, bucket)))
			ys = append(ys, avgQuality)
			ws = append(ws, float64(samples))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			continue
		}
		if len(xs) < 2 {
			continue
		}
		r := weightedPearson(xs, ys, ws)
		results = append(results, QualityCorrelationInsight{
			Predictor:      p,
			Buckets:        len(xs),
			Samples:        int(sumFloat(ws)),
			Correlation:    r,
			AbsR:           math.Abs(r),
			Interpretation: interpretCorrelation(p, r),
		})
	}
	// Sort by abs r desc (bubble sort, n is tiny)
	for i := 0; i+1 < len(results); i++ {
		for j := i + 1; j < len(results); j++ {
			if results[j].AbsR > results[i].AbsR {
				results[i], results[j] = results[j], results[i]
			}
		}
	}
	return results
}

// pgxQueryer is the minimal interface for computeAllInsights.
// Satisfied by *pgxpool.Pool and *pgx.Tx.
//
// 2026-08-18 (Agent C): QueryRow was added so dashboard helpers
// (admin/probe_dashboard.go: queryUnifiedProbeSystemHealth,
// queryUnifiedProbeQueueStats) can drive single-row aggregates
// without a separate type. *pgxpool.Pool and *pgx.Tx both expose
// QueryRow(ctx, sql, args...) pgx.Row.
type pgxQueryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// bucketIndex maps a bucket label to an ordinal index for
// correlation purposes. For ordinal predictors (prompt_length)
// this is the natural numeric order; for binary (images,
// code_block) it's 0/1; for tools it's 0/1/2+.
func bucketIndex(predictor, bucket string) int {
	switch predictor {
	case "prompt_length":
		switch bucket {
		case "0-500":
			return 0
		case "500-2000":
			return 1
		case "2000-8000":
			return 2
		}
		return 3
	case "tools":
		switch bucket {
		case "0":
			return 0
		case "1":
			return 1
		}
		return 2
	case "images":
		if bucket == "has_image" {
			return 1
		}
		return 0
	case "code_block":
		if bucket == "has_code" {
			return 1
		}
		return 0
	case "language":
		// Alphabetical order so the X axis is consistent
		switch bucket {
		case "ar":
			return 0
		case "en":
			return 1
		case "ja":
			return 2
		case "ko":
			return 3
		case "ru":
			return 4
		case "zh":
			return 5
		}
		return 6
	}
	return 0
}

// weightedPearson computes the weighted Pearson correlation
// coefficient. Returns 0 if denominator is 0 (e.g. all ys equal).
func weightedPearson(xs, ys, ws []float64) float64 {
	if len(xs) != len(ys) || len(xs) != len(ws) || len(xs) < 2 {
		return 0
	}
	// Weighted means
	var sumW, sumWX, sumWY float64
	for i := range xs {
		sumW += ws[i]
		sumWX += ws[i] * xs[i]
		sumWY += ws[i] * ys[i]
	}
	if sumW == 0 {
		return 0
	}
	meanX := sumWX / sumW
	meanY := sumWY / sumW

	// Weighted covariance and variances
	var cov, varX, varY float64
	for i := range xs {
		dx := xs[i] - meanX
		dy := ys[i] - meanY
		cov += ws[i] * dx * dy
		varX += ws[i] * dx * dx
		varY += ws[i] * dy * dy
	}
	denom := math.Sqrt(varX * varY)
	if denom == 0 {
		return 0
	}
	return cov / denom
}

// interpretCorrelation produces a human-readable explanation of
// the sign and magnitude of the correlation.
func interpretCorrelation(predictor string, r float64) string {
	var dir string
	if r > 0 {
		dir = "positively"
	} else if r < 0 {
		dir = "negatively"
	} else {
		dir = "not"
	}
	var mag string
	absR := math.Abs(r)
	switch {
	case absR >= 0.7:
		mag = "strongly"
	case absR >= 0.4:
		mag = "moderately"
	case absR >= 0.2:
		mag = "weakly"
	default:
		mag = "very weakly"
	}
	return predictor + " is " + mag + " " + dir + " correlated with quality"
}

// sumFloat sums a float64 slice.
func sumFloat(s []float64) float64 {
	n := 0.0
	for _, v := range s {
		n += v
	}
	return n
}
