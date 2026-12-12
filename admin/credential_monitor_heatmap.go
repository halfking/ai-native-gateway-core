package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/bg"
	"github.com/kaixuan/llm-gateway-go/db"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// HeatmapBucket represents a single time bucket in the heatmap.
type HeatmapBucket struct {
	TimeBucket        string         `json:"time_bucket"`
	Status            string         `json:"status"`
	TotalRequests     int            `json:"total_requests"`
	SuccessCount      int            `json:"success_count"`
	FailedCount       int            `json:"failed_count"`
	SuccessRate       float64        `json:"success_rate"`
	AvgLatencyMs      *int           `json:"avg_latency_ms"`
	P95LatencyMs      *int           `json:"p95_latency_ms"`
	ErrorDistribution map[string]int `json:"error_distribution"`
	SampleRequestIDs  []string       `json:"sample_request_ids"`
}

// HeatmapModel represents a model's heatmap data.
type HeatmapModel struct {
	RawModelName string          `json:"raw_model_name"`
	Buckets      []HeatmapBucket `json:"buckets"`
	// NodeStatus 是该 (credential, model) 节点的当前探测状态(单一事实源
	// node_probe_state),2026-09-17 起随热力图一并返回:探测更新节点状态,
	// 路由消费节点状态,请求结果回写节点状态,热力图如实展示节点状态。
	NodeStatus *HeatmapNodeStatus `json:"node_status,omitempty"`
}

// HeatmapNodeStatus mirrors the current node_probe_state row for a
// (credential, model) node. State uses the same derived vocabulary as
// v_node_probe_state_compat: healthy_confirmed | broken_confirmed |
// suspicious | probing | unknown(手动下线) | unprobed(尚无状态行)。
type HeatmapNodeStatus struct {
	State              string  `json:"state"`
	Routable           bool    `json:"routable"`
	LastDirectOK       *bool   `json:"last_direct_ok"`
	LastErrCode        *string `json:"last_err_code,omitempty"`
	LastAttemptAt      *string `json:"last_attempt_at,omitempty"`
	NextRetryAt        *string `json:"next_retry_at,omitempty"`
	ConsecutiveFails   int     `json:"consecutive_failures"`
	ConsecutiveSuccess int     `json:"consecutive_successes"`
	Paused             bool    `json:"paused"`
}

// HeatmapCredential represents a credential's heatmap data.
type HeatmapCredential struct {
	CredentialID int            `json:"credential_id"`
	Label        string         `json:"label"`
	ProviderName string         `json:"provider_name"`
	Models       []HeatmapModel `json:"models"`
}

// HeatmapResponse is the response for the heatmap API.
type HeatmapResponse struct {
	Meta struct {
		TimeStart   string `json:"time_start"`
		TimeEnd     string `json:"time_end"`
		Granularity string `json:"granularity"`
		BucketCount int    `json:"bucket_count"`
		CacheHit    bool   `json:"cache_hit"`
		GeneratedAt string `json:"generated_at"`
		ExpiresAt   string `json:"expires_at"`
		DurationMs  int64  `json:"duration_ms"`
	} `json:"meta"`
	Credentials []HeatmapCredential `json:"credentials"`
}

// handleCredentialHeatmap returns time-series heatmap data for credentials.
// GET /api/credentials/heatmap?time_start=...&time_end=...&granularity=1m&exclude_self_test=true
//
// Query parameters:
//   - time_start: RFC3339 timestamp (required)
//   - time_end: RFC3339 timestamp (required)
//   - granularity: 1m, 5m, 15m, 1h, 1d (default: 1m)
//   - credential_ids: comma-separated list of credential IDs (optional)
//   - models: comma-separated list of model names (optional, case-insensitive)
//   - exclude_self_test: exclude self-test requests (default: true)
//
// parseExcludeSelfTest 解析 exclude_self_test 查询参数。
//
// 缺省 true（与本文件上方文档及 FEATURE-REQ §4.2 一致）：此前直接用
// queryBool，缺省返回 false，裸 API 调用方会把自检流量计入服务质量统计。
//
// 刻意**不**并入 queryBool —— queryBool 的缺省语义在别处是 false
// （它是通用解析器），单独抽出来才能让「缺省」这件事有独立判据。
//
// 已知且刻意的 fail-open：参数**在场但不可解析**（`?exclude_self_test=`
// 空值、或 `=yes` 这类非 true/1 写法）时，`Has()` 为真走 queryBool，
// queryBool 只认 "true"/"1"，因此落到 false —— 即自检流量被计入。
// 这是「过滤器」的天然方向（宁可多算不可漏算），已在
// docs/deployment/credential-monitor-heatmap-deployment-guide.md §6.1 记载。
func parseExcludeSelfTest(r *http.Request) bool {
	if !r.URL.Query().Has("exclude_self_test") {
		return true
	}
	return queryBool(r, "exclude_self_test")
}

func (m *CredentialMonitorHandlers) handleCredentialHeatmap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if m.h == nil || m.h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	// Parse and validate parameters
	timeStartStr := queryString(r, "time_start")
	timeEndStr := queryString(r, "time_end")
	granularity := queryString(r, "granularity")
	excludeSelfTest := parseExcludeSelfTest(r)

	if timeStartStr == "" || timeEndStr == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "time_start and time_end are required", nil)
		return
	}

	timeStart, err := time.Parse(time.RFC3339, timeStartStr)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid time_start format (use RFC3339)", nil)
		return
	}

	timeEnd, err := time.Parse(time.RFC3339, timeEndStr)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid time_end format (use RFC3339)", nil)
		return
	}

	if timeEnd.Before(timeStart) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "time_end must be after time_start", nil)
		return
	}

	// 窗口与桶数上限：无界窗口（如 1970 起、1m 粒度）会触发全表扫描 +
	// 千万级桶聚合，30s ctx 才能救回来（2026-09-07 审计 P2）。
	const maxHeatmapWindow = 7 * 24 * time.Hour
	if timeEnd.Sub(timeStart) > maxHeatmapWindow {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "time range exceeds maximum of 7d", nil)
		return
	}

	// Validate and normalize granularity
	if granularity == "" {
		granularity = "1m"
	}
	bucketSeconds, err := granularitySeconds(granularity)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}

	// 桶数上限：窗口 ≤7d 之下再兜一层，防止极细粒度 × 长窗口组合
	// （7d × 1m = 10080 桶）把响应与前端时间轴撑爆。
	const maxHeatmapBuckets = 5000
	if n := int(timeEnd.Sub(timeStart) / (time.Duration(bucketSeconds) * time.Second)); n > maxHeatmapBuckets {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "bucket count exceeds maximum of 5000, use a coarser granularity", nil)
		return
	}

	// Parse optional filters
	var credentialIDs []int
	if credIDsStr := queryString(r, "credential_ids"); credIDsStr != "" {
		for _, idStr := range strings.Split(credIDsStr, ",") {
			if id := parseIntParam(strings.TrimSpace(idStr), 0); id > 0 {
				credentialIDs = append(credentialIDs, id)
			}
		}
	}

	var models []string
	if modelsStr := queryString(r, "models"); modelsStr != "" {
		for _, model := range strings.Split(modelsStr, ",") {
			if m := strings.TrimSpace(model); m != "" {
				models = append(models, strings.ToLower(m))
			}
		}
	}

	// Tenant scoping
	tenantID := ""
	if IsTenantAdmin(r) {
		tenantID = GetTenantID(r)
	}

	startedAt := time.Now()

	// Execute heatmap query
	credentials, err := runHeatmapQuery(ctx, m.h.db, heatmapQueryParams{
		TimeStart:       timeStart,
		TimeEnd:         timeEnd,
		BucketSeconds:   bucketSeconds,
		CredentialIDs:   credentialIDs,
		Models:          models,
		ExcludeSelfTest: excludeSelfTest,
		TenantID:        tenantID,
	})
	queryDurationMs := time.Since(startedAt).Milliseconds()

	if err != nil {
		slog.Error("heatmap query failed", "error", err.Error(), "duration_ms", queryDurationMs)
		// 不回传内部 SQL 错误细节（表名/约束名），只留 trace 线索给日志。
		writeInternalErr(w, "heatmap query failed", err)
		// 监控打点：失败查询
		recordHeatmapQueryMetrics(false, queryDurationMs, len(credentialIDs), granularity)
		return
	}

	// 附带当前节点状态(node_probe_state 单一事实源)。失败仅降级:
	// node_status 缺省,热力图历史桶照常返回。
	applyNodeStatus(ctx, m.h.db, credentials)

	// 监控打点：成功查询
	totalBuckets := 0
	for _, cred := range credentials {
		for _, model := range cred.Models {
			totalBuckets += len(model.Buckets)
		}
	}
	recordHeatmapQueryMetrics(true, queryDurationMs, totalBuckets, granularity)
	slog.Info("heatmap query completed",
		"duration_ms", queryDurationMs,
		"credentials", len(credentials),
		"total_buckets", totalBuckets,
		"granularity", granularity)

	// Build response
	resp := HeatmapResponse{
		Credentials: credentials,
	}
	resp.Meta.TimeStart = timeStart.Format(time.RFC3339)
	resp.Meta.TimeEnd = timeEnd.Format(time.RFC3339)
	resp.Meta.Granularity = granularity
	resp.Meta.BucketCount = int(timeEnd.Sub(timeStart) / parseDuration(granularity))
	// cache_hit 现由缓存层控制；无缓存层时恒为 false（实时查询）
	resp.Meta.CacheHit = false
	resp.Meta.GeneratedAt = time.Now().Format(time.RFC3339)
	resp.Meta.ExpiresAt = time.Now().Add(1 * time.Minute).Format(time.RFC3339)
	resp.Meta.DurationMs = time.Since(startedAt).Milliseconds()

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// recordHeatmapQueryMetrics 记录热图查询的可观测性指标。
// 接入既有 slog 结构化日志体系，后续可迁移至 OpenTelemetry metrics。
func recordHeatmapQueryMetrics(success bool, durationMs int64, dataPoints int, granularity string) {
	status := "success"
	if !success {
		status = "failed"
	}

	// 结构化日志打点：调用量、成功率、延迟分布
	slog.Info("heatmap_query_metric",
		"status", status,
		"duration_ms", durationMs,
		"data_points", dataPoints,
		"granularity", granularity,
		"slow_query", durationMs > 5000, // 慢查询阈值 5s
	)
}

type heatmapQueryParams struct {
	TimeStart       time.Time
	TimeEnd         time.Time
	BucketSeconds   int // bucket width in seconds (epoch-aligned)
	CredentialIDs   []int
	Models          []string
	ExcludeSelfTest bool
	TenantID        string
}

// runHeatmapQuery executes the time-series aggregation query for the heatmap.
// The aggregation is split into CTEs on purpose: error distribution needs
// COUNT per (bucket, error_kind) BEFORE jsonb_object_agg folds it into one
// map — PostgreSQL rejects aggregate calls nested inside another aggregate
// (SQLSTATE 42803). Failed-request samples reuse the same per-bucket grouping.
func buildHeatmapSQL(p heatmapQueryParams) (string, []any) {
	// Build WHERE clauses for the base CTE
	whereClauses := []string{
		"rl.ts >= $1",
		"rl.ts < $2",
		"rl.credential_id IS NOT NULL",
	}
	args := []any{p.TimeStart, p.TimeEnd}
	argIdx := 3

	if p.ExcludeSelfTest {
		// Probe/self-test exclusion — the read face here is
		// request_logs_with_current_month (see the FROM below), i.e. the
		// canonical view, NOT the physical _request_logs tables. That
		// distinction is load-bearing in both directions:
		//
		//  1. The predicate must be spelled in the VIEW's column vocabulary.
		//     R50 inlined the *physical-table* predicate here, which 42703'd
		//     on every call — and ExcludeSelfTest defaults to true, so every
		//     default heatmap call 500'd. The concrete column that broke it
		//     at the time was origin_stage, which was outside the view
		//     contract back then; **that is no longer true** (see the
		//     2026-10-02 correction below), but the *rule* survives: a
		//     column that is in _request_logs / _hot is not thereby in the
		//     view. Verify against the live view before inlining anything.
		//  2. The old hand-rolled second arm `NOT ('probe' = ANY(quality_flags))`
		//     has no COALESCE: for the NULL flags the session arm is
		//     NULL-padded with, `'probe' = ANY(NULL)` is NULL and
		//     `NOT NULL` is not TRUE, so those rows are silently dropped —
		//     measured 40,225 of 40,275 session-branch rows in 7d. Fixing
		//     only the column reference would have made the heatmap return
		//     200 while blind to the entire migrated dataset.
		//
		// 2026-10-02 修正（§9.27）：本段曾断言「origin_stage 不在视图契约内，
		// 真库 information_schema 0 列、视图是冻结 113 列」。两条**都已被推翻**：
		// 真库该视图现为 **118 列**（冻结 113 + 738 credits_rate_multiplier +
		// 740 client_ip + 815 origin_stage/token_band/client_forwarded_for），
		// 且 origin_stage 有值 1,591,290 / 2,333,495 行；trace_events 才是**刻意
		// 未投影**的那一列（镜像从不写，投影即净数据损失）。
		// 留着旧断言比没有注释更坏：它会让人以为这列仍然越列，而实际上
		// **代码用的是共享谓词、始终正确**——错的只是这段描述。
		// 教训：注释里「真库实测」的数字是**有时间戳的断言**，迁移一动就过期；
		// 读注释的人不会去看它是否还成立。
		//
		// So this must use the shared frozen-view spelling owned by bg, not a
		// local copy — R49 already established that invariant and R50's
		// inlining is what let it regress. admin already imports bg (no
		// import cycle); the "avoid an admin→bg import" rationale in the old
		// comment was never true.
		whereClauses = append(whereClauses,
			fmt.Sprintf(bg.ProbeTrafficExclusionPredicateView, "rl", "rl", "rl"))
	}

	if p.TenantID != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("c.tenant_id = $%d", argIdx))
		args = append(args, p.TenantID)
		argIdx++
	}

	if len(p.CredentialIDs) > 0 {
		whereClauses = append(whereClauses, fmt.Sprintf("rl.credential_id = ANY($%d)", argIdx))
		args = append(args, p.CredentialIDs)
		argIdx++
	}

	if len(p.Models) > 0 {
		whereClauses = append(whereClauses, fmt.Sprintf("lower(COALESCE(rl.outbound_model, rl.client_model)) = ANY($%d)", argIdx))
		args = append(args, p.Models)
		argIdx++
	}

	whereClause := strings.Join(whereClauses, " AND ")

	query := fmt.Sprintf(`
		WITH base AS (
			SELECT
				rl.credential_id,
				lower(COALESCE(rl.outbound_model, rl.client_model)) AS raw_model_name,
				to_timestamp(floor(EXTRACT(EPOCH FROM rl.ts) / %[1]d) * %[1]d) AS time_bucket,
				rl.success,
				rl.latency_ms,
				rl.error_kind,
				rl.request_id,
				rl.ts
			FROM request_logs_with_current_month rl
			JOIN credentials c ON c.id = rl.credential_id
			WHERE %[2]s
		),
		bucket_stats AS (
			SELECT
				credential_id,
				raw_model_name,
				time_bucket,
				COUNT(*) AS total_requests,
				COUNT(*) FILTER (WHERE success) AS success_count,
				COUNT(*) FILTER (WHERE NOT success) AS failed_count,
				ROUND(CAST(COUNT(*) FILTER (WHERE success) AS numeric) / NULLIF(COUNT(*), 0), 4) AS success_rate,
				ROUND(AVG(latency_ms))::int AS avg_latency_ms,
				percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms)::int AS p95_latency_ms
			FROM base
			GROUP BY credential_id, raw_model_name, time_bucket
		),
		error_counts AS (
			SELECT
				credential_id,
				raw_model_name,
				time_bucket,
				error_kind,
				COUNT(*) AS error_count
			FROM base
			WHERE NOT success AND error_kind IS NOT NULL
			GROUP BY credential_id, raw_model_name, time_bucket, error_kind
		),
		error_agg AS (
			SELECT
				credential_id,
				raw_model_name,
				time_bucket,
				jsonb_object_agg(error_kind, error_count) AS error_distribution
			FROM error_counts
			GROUP BY credential_id, raw_model_name, time_bucket
		),
		failed_samples AS (
			SELECT
				credential_id,
				raw_model_name,
				time_bucket,
				ARRAY(
					SELECT request_id
					FROM base b2
					WHERE b2.credential_id = b.credential_id
					  AND b2.raw_model_name = b.raw_model_name
					  AND b2.time_bucket = b.time_bucket
					  AND NOT b2.success
					ORDER BY b2.ts DESC
					LIMIT 10
				) AS sample_request_ids
			FROM base b
			WHERE NOT success
			GROUP BY credential_id, raw_model_name, time_bucket
		)
		SELECT
			c.id AS credential_id,
			COALESCE(c.label, '') AS label,
			COALESCE(p.display_name, p.catalog_code, '') AS provider_name,
			bs.raw_model_name,
			bs.time_bucket,
			bs.total_requests,
			bs.success_count,
			bs.failed_count,
			bs.success_rate,
			bs.avg_latency_ms,
			bs.p95_latency_ms,
			COALESCE(ea.error_distribution, '{}'::jsonb) AS error_distribution,
			COALESCE(fs.sample_request_ids, ARRAY[]::text[]) AS sample_request_ids
		FROM bucket_stats bs
		JOIN credentials c ON c.id = bs.credential_id
		LEFT JOIN providers p ON p.id = c.provider_id
		LEFT JOIN error_agg ea
			ON ea.credential_id = bs.credential_id
			AND ea.raw_model_name = bs.raw_model_name
			AND ea.time_bucket = bs.time_bucket
		LEFT JOIN failed_samples fs
			ON fs.credential_id = bs.credential_id
			AND fs.raw_model_name = bs.raw_model_name
			AND fs.time_bucket = bs.time_bucket
		ORDER BY c.id, bs.raw_model_name, bs.time_bucket
	`, int(p.BucketSeconds), whereClause)

	return query, args
}

// runHeatmapQuery executes the time-series aggregation query for the heatmap.
//
// The aggregation is split into CTEs on purpose:
//   - error distribution needs COUNT per (bucket, error_kind) BEFORE
//     jsonb_object_agg folds it into one map — PostgreSQL rejects aggregate
//     calls nested inside another aggregate (SQLSTATE 42803);
//   - failed-request samples reuse the same per-bucket grouping.
//
// Buckets are epoch-aligned via to_timestamp(floor(epoch/N)*N) because
// date_trunc only accepts fixed field names, not '5 minutes'.
func runHeatmapQuery(ctx context.Context, db pgxQueryer, p heatmapQueryParams) ([]HeatmapCredential, error) {
	query, args := buildHeatmapSQL(p)

	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query failed: %w", err)
	}
	defer rows.Close()

	// Parse results and group by credential -> model
	credMap := make(map[int]*HeatmapCredential)
	modelIndex := make(map[string]int) // key: "credID:modelName" -> index in cred.Models

	for rows.Next() {
		var (
			credentialID     int
			label            string
			providerName     string
			rawModelName     string
			timeBucket       time.Time
			totalRequests    int
			successCount     int
			failedCount      int
			successRate      float64
			avgLatencyMs     *int
			p95LatencyMs     *int
			errorDistJSON    []byte
			sampleRequestIDs []string
		)

		if err := rows.Scan(
			&credentialID, &label, &providerName, &rawModelName,
			&timeBucket, &totalRequests, &successCount, &failedCount,
			&successRate, &avgLatencyMs, &p95LatencyMs,
			&errorDistJSON, &sampleRequestIDs,
		); err != nil {
			slog.Warn("heatmap row scan failed", "error", err.Error())
			continue
		}

		// Parse error distribution
		errorDist := make(map[string]int)
		if len(errorDistJSON) > 0 {
			if err := json.Unmarshal(errorDistJSON, &errorDist); err != nil {
				slog.Warn("error parsing error_distribution", "error", err.Error())
			}
		}

		// Derive status from success rate
		status := deriveStatusFromRate(successRate, totalRequests)

		bucket := HeatmapBucket{
			TimeBucket:        timeBucket.Format(time.RFC3339),
			Status:            status,
			TotalRequests:     totalRequests,
			SuccessCount:      successCount,
			FailedCount:       failedCount,
			SuccessRate:       successRate,
			AvgLatencyMs:      avgLatencyMs,
			P95LatencyMs:      p95LatencyMs,
			ErrorDistribution: errorDist,
			SampleRequestIDs:  sampleRequestIDs,
		}

		// Get or create credential
		cred, ok := credMap[credentialID]
		if !ok {
			cred = &HeatmapCredential{
				CredentialID: credentialID,
				Label:        label,
				ProviderName: providerName,
				Models:       []HeatmapModel{},
			}
			credMap[credentialID] = cred
		}

		// Get or create model row (rows arrive ordered by credential, model, bucket)
		modelKey := fmt.Sprintf("%d:%s", credentialID, rawModelName)
		idx, ok := modelIndex[modelKey]
		if !ok {
			cred.Models = append(cred.Models, HeatmapModel{
				RawModelName: rawModelName,
				Buckets:      []HeatmapBucket{},
			})
			idx = len(cred.Models) - 1
			modelIndex[modelKey] = idx
		}
		cred.Models[idx].Buckets = append(cred.Models[idx].Buckets, bucket)
	}

	if rows.Err() != nil {
		return nil, fmt.Errorf("rows iteration failed: %w", rows.Err())
	}

	// Convert map to slice
	result := make([]HeatmapCredential, 0, len(credMap))
	for _, cred := range credMap {
		result = append(result, *cred)
	}

	return result, nil
}

// deriveStatusFromRate maps success rate to status color.
func deriveStatusFromRate(successRate float64, totalRequests int) string {
	if totalRequests == 0 {
		return "no_data"
	}
	if successRate >= 0.9 {
		return "ready"
	}
	if successRate >= 0.5 {
		return "degraded"
	}
	return "unreachable"
}

// nodeStatusStateSQL 与 v_node_probe_state_compat 的 state 派生一致 —— 两者都
// 调用 db.NodeProbeStateCaseSQL("nps") 这个单一事实源,保证同源。
var nodeStatusStateSQL = db.NodeProbeStateCaseSQL("nps")

// applyNodeStatus enriches each heatmap model row with the current
// node_probe_state row for its (credential, model) pair. Best-effort: on
// query error the enrichment is skipped (node_status stays nil) and the
// historical buckets are still returned.
func applyNodeStatus(ctx context.Context, db pgxQueryer, credentials []HeatmapCredential) {
	type pairKey [2]string // {credential_id, raw_model_name}

	seen := map[pairKey]bool{}
	var creds []string
	var models []string
	for _, cred := range credentials {
		for _, model := range cred.Models {
			k := pairKey{fmt.Sprint(cred.CredentialID), model.RawModelName}
			if !seen[k] {
				seen[k] = true
				creds = append(creds, k[0])
				models = append(models, k[1])
			}
		}
	}
	if len(creds) == 0 {
		return
	}

	rows, err := db.Query(ctx, `
		SELECT nps.credential_id::text, nps.raw_model_name,
		       `+nodeStatusStateSQL+`,
		       -- routable 与路由判定一致: last_direct_ok=false 且未到重试时间 → 剔除
		       NOT (COALESCE(nps.last_direct_ok, TRUE) = FALSE AND nps.next_retry_at > NOW()),
		       nps.last_direct_ok, nps.last_err_code,
		       nps.last_attempt_at, nps.next_retry_at,
		       nps.consecutive_failures, nps.consecutive_successes, nps.paused
		FROM node_probe_state nps
		WHERE (nps.credential_id::text, nps.raw_model_name) IN (
		    SELECT unnest($1::text[]), unnest($2::text[])
		)
	`, creds, models)
	if err != nil {
		slog.Warn("heatmap node_status enrichment failed", "error", err.Error())
		return
	}
	defer rows.Close()

	statusByKey := map[pairKey]*HeatmapNodeStatus{}
	for rows.Next() {
		var (
			credID, model, state string
			st                   HeatmapNodeStatus
			lastAttempt, retry   *time.Time
		)
		if err := rows.Scan(
			&credID, &model, &state, &st.Routable,
			&st.LastDirectOK, &st.LastErrCode,
			&lastAttempt, &retry,
			&st.ConsecutiveFails, &st.ConsecutiveSuccess, &st.Paused,
		); err != nil {
			continue
		}
		st.State = state
		if lastAttempt != nil {
			s := lastAttempt.UTC().Format(time.RFC3339)
			st.LastAttemptAt = &s
		}
		if retry != nil {
			s := retry.UTC().Format(time.RFC3339)
			st.NextRetryAt = &s
		}
		statusByKey[pairKey{credID, model}] = &st
	}
	if rows.Err() != nil {
		slog.Warn("heatmap node_status enrichment rows error", "error", rows.Err().Error())
		return
	}

	for ci := range credentials {
		for mi := range credentials[ci].Models {
			key := pairKey{fmt.Sprint(credentials[ci].CredentialID), credentials[ci].Models[mi].RawModelName}
			if st, ok := statusByKey[key]; ok {
				credentials[ci].Models[mi].NodeStatus = st
			} else {
				credentials[ci].Models[mi].NodeStatus = &HeatmapNodeStatus{State: "unprobed", Routable: true}
			}
		}
	}
}

// granularitySeconds converts a granularity label to its bucket width in
// seconds. Buckets are epoch-aligned, so every granularity is representable —
// unlike date_trunc which only accepts fixed field names.
func granularitySeconds(granularity string) (int, error) {
	switch granularity {
	case "1m":
		return 60, nil
	case "5m":
		return 5 * 60, nil
	case "15m":
		return 15 * 60, nil
	case "1h":
		return 60 * 60, nil
	case "1d":
		return 24 * 60 * 60, nil
	default:
		return 0, fmt.Errorf("invalid granularity: must be one of 1m, 5m, 15m, 1h, 1d")
	}
}

// parseDuration converts granularity string to time.Duration for bucket count calculation.
func parseDuration(granularity string) time.Duration {
	switch granularity {
	case "1m":
		return time.Minute
	case "5m":
		return 5 * time.Minute
	case "15m":
		return 15 * time.Minute
	case "1h":
		return time.Hour
	case "1d":
		return 24 * time.Hour
	default:
		return time.Minute
	}
}
