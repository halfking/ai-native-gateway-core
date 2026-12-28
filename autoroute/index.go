package autoroute

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/settings"
)

// Index is the in-memory cache of the credential_model_index 5-min rolled-up
// snapshot. Refreshed every 5 minutes by bg/auto_index_refresher.go.
//
// The cache is read-mostly: Recommend() is the hot path called on every
// model=auto request. Refresh() is called from the background worker.
//
// Concurrency:
//   - mu protects the entries + lastRefresh fields
//   - recommend snapshots the entries pointer under RLock so concurrent
//     requests don't block on a refresh
type Index struct {
	mu          sync.RWMutex
	entries     []Candidate // flat list of all candidates from last refresh
	byCanonical map[int][]*Candidate
	lastRefresh time.Time

	// hotCanonicalCache caches the 48h hot Top 3 canonicals to reduce
	// _request_logs scans. Protected by hotCanonicalMu. TTL: 2 minutes.
	hotCanonicalMu   sync.RWMutex
	hotCanonicals    []int
	hotCanonicalsTS  time.Time
	hotCanonicalsTTL time.Duration

	// reselectPoolMu guards the cached **wide reselect ladder** (see
	// reselect.go). The ladder is produced by a live availability query, so
	// it must not run on every auto request — but it may safely lag by its
	// TTL: the reselect path re-verifies each candidate against the provider
	// side before adopting it.
	reselectPoolMu    sync.Mutex
	reselectPool      []string
	reselectPoolTS    time.Time
	reselectPoolLimit int

	// correctionLoader allows tests and alternate implementations to
	// override how last-task correction is loaded for RecommendV2.
	correctionLoader func(context.Context, *pgxpool.Pool, string, int, TaskType) (map[string]float64, error)

	// availabilityFilter allows tests and alternate implementations to
	// override the live availability check used by RecommendV2.
	availabilityFilter func(context.Context, *pgxpool.Pool, []Candidate) ([]Candidate, error)

	// modelBindingsLoader overrides the live binding lookup used by
	// LiveRoutableModel (test seam; production reads the DB directly).
	modelBindingsLoader func(ctx context.Context, canonicalName string) ([]Candidate, error)

	// affinityStore, when set, supplies the learned task→model affinity used as
	// the 5th scoring dimension in RecommendV2. nil (or mode=off) degrades to
	// the 4-dimension channel-quality path with no behaviour change — affinity
	// is purely additive and never gates a candidate.
	affinityStore *AffinityStore

	// affinityTenantResolver maps an API key id to a tenant code, so affinity
	// can be looked up tenant-scoped. nil ⇒ platform-level only.
	affinityTenantResolver func(int) string

	// tenantIQPolicy holds the per-tenant MinStandardIQ thresholds (RT-1),
	// loaded best-effort from routing_policy.weights_json -> min_standard_iq
	// on each Refresh. A tenant entry > 0 enables the gate for that tenant;
	// an explicit 0 disables it; no entry falls back to the global flag.
	tenantIQPolicy map[string]float64

	// featuredModels (RT-3) is the canonical-name set from
	// routing_policy.featured_models, reloaded best-effort on each Refresh.
	// Only consulted when UsePopularityWeight is on.
	featuredModels map[string]struct{}

	// Pool is the optional PG pool for on-demand refresh when the cache
	// is stale (older than staleThreshold). nil disables on-demand refresh.
	pool *pgxpool.Pool

	// staleThreshold controls when on-demand refresh kicks in.
	// Default: 10 minutes (2x the refresh interval).
	staleThreshold time.Duration
}

// NewIndex constructs an empty index. Call Refresh once before first use.
func NewIndex() *Index {
	return &Index{
		byCanonical:      make(map[int][]*Candidate),
		staleThreshold:   10 * time.Minute,
		hotCanonicalsTTL: 2 * time.Minute,
	}
}

// SetPool wires the PG pool used by on-demand refresh.
func (idx *Index) SetPool(pool *pgxpool.Pool) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.pool = pool
}

// SetTenantIQPolicyForTest overrides the per-tenant MinStandardIQ thresholds
// (RT-1) without standing up the Refresh/DB machinery.
func (idx *Index) SetTenantIQPolicyForTest(policy map[string]float64) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.tenantIQPolicy = policy
}

// SetFeaturedModelsForTest overrides the featured canonical-name set (RT-3)
// without standing up the Refresh/DB machinery.
func (idx *Index) SetFeaturedModelsForTest(models []string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	set := make(map[string]struct{}, len(models))
	for _, m := range models {
		set[m] = struct{}{}
	}
	idx.featuredModels = set
}

// SetAffinityStore wires the learned task→model affinity into the index. nil or
// mode=off makes RecommendV2 fall back to the 4-dimension path unchanged.
func (idx *Index) SetAffinityStore(store *AffinityStore, tenantResolver func(int) string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.affinityStore = store
	idx.affinityTenantResolver = tenantResolver
}

// LastRefresh returns the time of the last successful refresh (zero if
// never refreshed). Used by admin API and tests.
func (idx *Index) LastRefresh() time.Time {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.lastRefresh
}

// loadFeaturedModelsSnapshot returns the current featured set (RT-3) under
// the read lock.
func (idx *Index) loadFeaturedModelsSnapshot() map[string]struct{} {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.featuredModels
}

// Snapshot returns a defensive copy of the current candidates.
// Used by admin API to render the current index state.
func (idx *Index) Snapshot() []Candidate {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]Candidate, len(idx.entries))
	copy(out, idx.entries)
	return out
}

// HasRoutableModel reports whether the canonical model has at least one
// candidate with UnavailableReason == "" in the **cached index snapshot**.
//
// ⚠ This is the 5-minute refresh snapshot, NOT a live availability answer:
// refreshIndexSQL drops unavailable rows at refresh time, so a model can be
// absent while actually recovered, or still present while actually dead.
// Request-path failback probing must use LiveRoutableModel (model_routable.go),
// which applies the same live availability SQL as the decision path.
//
// Why a dedicated method instead of Snapshot(): Snapshot copies the whole
// entry list on every call; this one stays O(1) in allocations.
func (idx *Index) HasRoutableModel(canonicalName string) bool {
	if idx == nil || canonicalName == "" {
		return false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for i := range idx.entries {
		c := idx.entries[i]
		if c.CanonicalName == canonicalName && c.UnavailableReason == "" {
			return true
		}
	}
	return false
}

// Recommend returns the top-N candidates for the given task type, scored
// against the given profile. Uses a 3-tier funnel (需求 #6):
//
// L1: Hot pool (tier=primary) + popularity sort → top 20
// L2: 8-dim scoring + composite sort → top N (default 3)
// L3: Fallback (tier=secondary/fallback) if L1 < 3 →补充到 3 个
//
// Cohort-level baselines (price P75, speed P95) are computed from the
// L1 hot pool so per-candidate scoring is apples-to-apples.
//
// Filtering:
//   - Only routable candidates (unavailable_reason == "")
//   - L1: only tier=primary, sorted by popularity_score desc, top 20
//   - L2: 8-dim scoring on L1 results
//   - L3: if L2 results < 3, add tier=secondary/fallback to reach 3
//
// If the cohort is empty after filtering, returns nil (caller should
// fall back to the default model).
func (idx *Index) Recommend(task TaskType, sigs ClassificationSignals, profile Profile, topN int) []ScoredCandidate {
	idx.mu.RLock()
	all := idx.entries
	idx.mu.RUnlock()

	if topN <= 0 {
		topN = 3
	}
	var reqLevel ComplexityLevel
	flags := GetFeatureFlags()
	if flags.UseComplexityScore {
		reqLevel = EstimateComplexity(sigs, task, DefaultComplexityThresholds())
	}
	// RT-1 MinStandardIQ gate (platform-level; the legacy path has no tenant
	// hints and no FilterNotes channel, so exclusions here are not audited in
	// decision metadata — production traffic runs DecideV2 which audits).
	// Same fail-open semantics as the V2 path.
	iqThreshold := resolveStandardIQThreshold(nil, "", flags)

	// L1: 热门池过滤（tier=primary）
	primaryPool := make([]Candidate, 0, len(all))
	secondaryPool := make([]Candidate, 0, len(all))
	fallbackPool := make([]Candidate, 0, len(all))

	for i := range all {
		c := all[i]
		// 跳过不可路由的候选
		if c.UnavailableReason != "" {
			continue
		}
		if reqLevel != "" && !ComplexityMatch(reqLevel, c.ComplexityCeiling, c.MinComplexity) {
			continue
		}
		if iqThreshold > 0 {
			if passes, _, _ := StandardIQMatch(c.CanonicalName, iqThreshold); !passes {
				continue
			}
		}

		// 计算 TaskMatchScore（用于后续评分）
		c.TaskMatchScore = TaskMatchScore(task, c.Tags)

		// 按 tier 分池（需求 #6：三级路由）
		switch c.Tier {
		case "primary":
			primaryPool = append(primaryPool, c)
		case "secondary":
			secondaryPool = append(secondaryPool, c)
		case "fallback":
			fallbackPool = append(fallbackPool, c)
		default:
			// 未设置 tier → 默认归入 secondary
			secondaryPool = append(secondaryPool, c)
		}
	}

	// L1: 热门池按 popularity_score 排序，取 top 20
	sort.SliceStable(primaryPool, func(i, j int) bool {
		return primaryPool[i].PopularityScore > primaryPool[j].PopularityScore
	})
	hotPoolSize := 20
	if len(primaryPool) > hotPoolSize {
		primaryPool = primaryPool[:hotPoolSize]
	}

	// 如果热门池为空，降级到 secondary + fallback 全量
	if len(primaryPool) == 0 {
		primaryPool = append(secondaryPool, fallbackPool...)
	}

	if len(primaryPool) == 0 {
		return nil // 无候选可路由
	}

	// L2: 8 维评分（在热门池上计算）
	costCtx := computeCostContext(primaryPool)
	scored := make([]ScoredCandidate, 0, len(primaryPool))
	for _, c := range primaryPool {
		bd := Score(c, sigs, task, profile, costCtx)
		scored = append(scored, ScoredCandidate{Candidate: c, Breakdown: bd})
	}

	// RT-3: popularity/featured ordering weight (default off — no-op).
	applyPopularityWeighting(scored, idx.loadFeaturedModelsSnapshot(), flags)

	// 按 composite 降序排序
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].Breakdown.Composite > scored[j].Breakdown.Composite
	})

	// 取 top-N
	if len(scored) > topN {
		scored = scored[:topN]
	}

	// L3: 兜底机制 - 如果 L2 结果 < 3，从 secondary/fallback 补充
	if len(scored) < 3 {
		fallbackCands := append(secondaryPool, fallbackPool...)
		// 过滤掉已在 scored 中的候选（避免重复）
		existingIDs := make(map[int64]bool)
		for _, sc := range scored {
			existingIDs[sc.Candidate.CredentialID] = true
		}

		fallbackFiltered := make([]Candidate, 0, len(fallbackCands))
		for _, c := range fallbackCands {
			if !existingIDs[c.CredentialID] {
				// 2026-07-17 (audit H2): apply the same complexity filter
				// the L1 build loop uses (line ~131). Without this, models
				// that were filtered out as over-/under-powered re-enter
				// the candidate set whenever L2 returned < 3, silently
				// defeating UseComplexityScore.
				if reqLevel != "" && !ComplexityMatch(reqLevel, c.ComplexityCeiling, c.MinComplexity) {
					continue
				}
				if iqThreshold > 0 {
					if passes, _, _ := StandardIQMatch(c.CanonicalName, iqThreshold); !passes {
						continue
					}
				}
				c.TaskMatchScore = TaskMatchScore(task, c.Tags)
				fallbackFiltered = append(fallbackFiltered, c)
			}
		}

		// 评分 fallback 候选
		if len(fallbackFiltered) > 0 {
			fbCostCtx := computeCostContext(fallbackFiltered)
			for _, c := range fallbackFiltered {
				bd := Score(c, sigs, task, profile, fbCostCtx)
				scored = append(scored, ScoredCandidate{Candidate: c, Breakdown: bd})
			}
			// 重新排序（包含 fallback）
			sort.SliceStable(scored, func(i, j int) bool {
				return scored[i].Breakdown.Composite > scored[j].Breakdown.Composite
			})
			// 保留 top-3
			if len(scored) > 3 {
				scored = scored[:3]
			}
		}
	}

	return scored
}

// computeCostContext derives the cohort baselines used for normalisation.
//
// PriceP75: 75th-percentile blended price (1:1 input:output assumption)
//   - We use a hand-rolled percentile since the cohort is tiny (<= 50)
//   - Zero-cost candidates are excluded from the percentile so free
//     models don't drag the baseline to 0.
//   - P1-C (audit 2026-10-28 §4): CNY offers are folded to USD via
//     settings.CNYScoreFX() BEFORE the percentile — previously a mixed
//     cohort read CNY numerals as USD and the true price gap was amplified
//     ~7.2× (a ¥20/1M CNY offer out-ranked a $200/1M USD offer while
//     actually being cheaper). HasMixedPrices flips when the fold applied.
//
// SpeedP95: maximum P95 latency across the cohort (worst case)
//   - Used as the "ceiling" so faster candidates score higher.
func computeCostContext(cands []Candidate) CostContext {
	prices := make([]float64, 0, len(cands))
	speeds := make([]int, 0, len(cands))
	mixed := false
	for _, c := range cands {
		blended := c.UnitPriceInPer1M + c.UnitPriceOutPer1M
		if blended > 0 {
			if strings.EqualFold(strings.TrimSpace(c.Currency), "CNY") {
				blended /= settings.CNYScoreFX()
				mixed = true
			}
			prices = append(prices, blended)
		}
		if c.P95LatencyMs > 0 {
			speeds = append(speeds, c.P95LatencyMs)
		}
	}
	ctx := CostContext{}
	if len(prices) > 0 {
		sort.Float64s(prices)
		ctx.PriceP75 = percentile(prices, 0.75)
	}
	ctx.HasMixedPrices = mixed
	if len(speeds) > 0 {
		sort.Ints(speeds)
		ctx.SpeedP95 = float64(speeds[len(speeds)-1]) // max
	}
	return ctx
}

// percentile returns the p-th percentile (0-1) of a sorted slice.
// Uses nearest-rank method with ceil (rounds up so p=0.5 of 10 items
// returns the 5th item, which is the standard interpretation).
// Caller must pre-sort.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}
	// ceil(n * p)
	n := float64(len(sorted))
	rank := int(n*p + 0.999999)
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

// Refresh reloads the entire credential_model_index snapshot from the
// most recent 5-min bucket. Called by bg/auto_index_refresher.go every
// 5 minutes and by SetPool on first start.
//
// Failure handling: returns the error but leaves the old snapshot in
// place (don't fail-closed on a transient DB blip).
//
// Implementation note: uses a single SQL query joining credentials,
// models_canonical, and credential_model_index. Returns a flat list
// of Candidate structs. Tags are parsed from JSONB.
func (idx *Index) Refresh(ctx context.Context) (err error) {
	// 2026-07-27 concurrency fix: read idx.pool under RLock. SetPool writes
	// it under the write lock; reading it unlocked here was an unsynchronised
	// pointer read. Snapshot the pointer, release the lock, then do the
	// (potentially slow) DB query off-lock.
	idx.mu.RLock()
	pool := idx.pool
	idx.mu.RUnlock()

	// 2026-08-11: observability — record refresh outcome (entries, drift,
	// error) for every attempt via deferred closure so all return paths
	// publish metrics without duplication.
	entries := 0
	leakedEntries := -1
	defer func() {
		recordRefreshOutcome(entries, leakedEntries, err)
	}()

	if pool == nil {
		return fmt.Errorf("autoroute index: PG pool not set")
	}
	rows, err := pool.Query(ctx, refreshIndexSQL)
	if err != nil {
		return fmt.Errorf("query credential_model_index: %w", err)
	}
	defer rows.Close()

	out := make([]Candidate, 0, 64)
	for rows.Next() {
		c, scanErr := scanIndexRow(rows)
		if scanErr != nil {
			// Skip the bad row but keep going — partial refresh
			// is better than no refresh.
			continue
		}
		out = append(out, c)
	}
	if rows.Err() != nil {
		return fmt.Errorf("iterate credential_model_index: %w", rows.Err())
	}

	// Build byCanonical lookup
	byCanon := make(map[int][]*Candidate, 16)
	for i := range out {
		c := &out[i]
		byCanon[c.CanonicalID] = append(byCanon[c.CanonicalID], c)
	}

	idx.mu.Lock()
	idx.entries = out
	idx.byCanonical = byCanon
	idx.lastRefresh = time.Now()
	idx.mu.Unlock()
	entries = len(out)

	// RT-1: best-effort reload of the per-tenant MinStandardIQ policy from
	// routing_policy.weights_json -> min_standard_iq. Failure keeps the
	// previous policy (don't fail-closed on a transient DB blip).
	if policy, perr := loadTenantIQPolicies(ctx, pool); perr == nil {
		idx.mu.Lock()
		idx.tenantIQPolicy = policy
		idx.mu.Unlock()
	} else {
		slog.Warn("autoroute index: load tenant IQ policy failed, keeping previous",
			"error", perr.Error())
	}

	// RT-3: best-effort reload of routing_policy.featured_models. Failure
	// keeps the previous set.
	if featured, ferr := loadFeaturedModels(ctx, pool); ferr == nil {
		idx.mu.Lock()
		idx.featuredModels = featured
		idx.mu.Unlock()
	} else {
		slog.Warn("autoroute index: load featured models failed, keeping previous",
			"error", ferr.Error())
	}

	// 2026-08-11: best-effort drift probe against the authoritative
	// v_routable_credential_models view. This publishes the leaked-entry
	// count (index entries that are not currently routable in the view), not
	// entries - view_count. The view includes static routable bindings that
	// may not have recent 5-minute rollup rows, so a total-count delta would
	// be noisy and often negative without indicating a routing bug.
	//
	// Short timeout so a slow probe can't eat the refresh budget; any probe
	// error skips drift publishing (leakedEntries stays -1).
	leakProbeCtx, leakProbeCancel := context.WithTimeout(ctx, 2*time.Second)
	leakKeys := make([]string, 0, len(out))
	for i := range out {
		leakKeys = append(leakKeys, fmt.Sprintf("%d:%s", out[i].CredentialID, out[i].RawModel))
	}
	if qerr := pool.QueryRow(leakProbeCtx, `
		WITH refreshed(key) AS (
			SELECT unnest($1::text[])
		)
		SELECT COUNT(*)
		FROM refreshed r
		WHERE NOT EXISTS (
			SELECT 1
			FROM v_routable_credential_models v
			WHERE v.is_routable
			  AND (v.credential_id::text || ':' || v.raw_model_name) = r.key
		)
	`, leakKeys).Scan(&leakedEntries); qerr != nil {
		leakedEntries = -1
	}
	leakProbeCancel()

	if leakedEntries > 0 {
		slog.Warn("autoroute index contains non-routable entries",
			"entries", entries,
			"leaked_entries", leakedEntries,
		)
	}
	return nil
}

// refreshIndexSQL is the single query that materialises the index snapshot.
//
// Source tables:
//   - credential_model_index_with_current_month : union view of the hot table
//     (credential_model_index_hot, ≤7d live data) and the cold partitioned
//     parent (credential_model_index, promoted rows). Reading the view is
//     required because bg.AutoIndexRefresher writes the hot table while the
//     promote function only migrates rows aged past the 24h retention — so
//     the freshest 5-min rollup lives ONLY in _hot and is invisible to a
//     plain SELECT against the cold parent. (migration 347 decoupled the two
//     tables; the view was created precisely for cross-table reads.)
//   - models_canonical       : canonical model attributes (tags, context_window)
//   - credentials            : provider_id, label, lifecycle
//
// Filter:
//   - Only the most recent bucket per (credential_id, raw_model)
//   - Skip disabled credentials / suspended lifecycle
//   - Skip zero-context models (likely misconfigured)
//
// P1-C (audit 2026-10-28 §4): the query now projects COALESCE(cmb.currency,
// 'USD') as price_currency (the TODO's "placeholder" is done) —
// computeCostContext folds CNY to USD via settings.CNYScoreFX() before the
// P75, so mixed cohorts normalize on one ruler.
const refreshIndexSQL = `
WITH latest_bucket AS (
    SELECT credential_id, raw_model, MAX(bucket) AS bucket
    FROM credential_model_index_with_current_month
    GROUP BY credential_id, raw_model
)
SELECT
    cmi.credential_id,
    cmi.raw_model,
    cmi.canonical_id,
    mc.canonical_name,
    mc.tags,
    mc.context_window,
    cmi.billing_mode,
    cmi.unit_price_in_per_1m,
    cmi.unit_price_out_per_1m,
    -- P1-C (audit 2026-10-28 §4): currency needed so computeCostContext can
    -- fold CNY offers to USD before the P75 — otherwise a mixed cohort reads
    -- CNY prices as USD and the CNY/USD price gap is amplified ~7.2×.
    COALESCE(cmb.currency, 'USD') AS price_currency,
    cmi.success_rate,
    cmi.p95_latency_ms,
    cmi.active_sessions,
    cmi.concurrency_limit,
    cmb.routing_tier,
    CASE
      WHEN cmb.available IS NOT TRUE THEN COALESCE(cmb.unavailable_reason, 'binding_unavailable')
      WHEN pm.available IS NOT TRUE THEN COALESCE(pm.unavailable_reason, 'provider_model_unavailable')
      ELSE COALESCE(cmb.unavailable_reason, pm.unavailable_reason, '')
    END AS unavailable_reason,
    -- CHANNEL_QUALITY_ROUTING: 通道质量路由所需字段
    --
    -- 加载 providers.category / providers.kind，用于驱动
    -- scoreChannelQuality。JOIN 路径：credentials → providers。
    -- cr.provider_id 必存在（NOT NULL FK），所以是 INNER JOIN；但
    -- 保留 LEFT 是为了兼容历史脏数据。
    COALESCE(p.category, '')  AS provider_category,
    COALESCE(p.kind, 'cloud') AS provider_kind,
    -- IsFree 派生（941 轮 AF-15 语义收窄，与 deriveIsFree() 一致）：
    --   - billing_mode 在 free 类
    --   - cost_tier='free'（来自 models_canonical）
    --   ★ 旧第三臂「价格为 0 ⇒ 免费」已删：round-2 按量候选的 0/0 更可能
    --     是价未知（实测 141 条空价绑定）⇒ 标 is_free 会让它白拿免费通道
    --     优惠。真免费收敛到 billing_mode / cost_tier 两个有出处的信号。
    CASE
      WHEN LOWER(COALESCE(cmi.billing_mode, '')) IN ('free','token_plan','code_plan','agent_plan','monthly')
        OR LOWER(COALESCE(mc.cost_tier, '')) = 'free'
      THEN TRUE ELSE FALSE
    END AS is_free,
    -- CHANNEL_QUALITY_ROUTING: models_canonical.cost_tier 也单独加载
    -- 让 deriveIsFree() 的 CostTier 分支在 Go 侧能正确生效。
    mc.cost_tier AS cost_tier,
    mc.complexity_ceiling AS complexity_ceiling,
    mc.min_complexity     AS min_complexity,
    COALESCE(mc.modality, 'text') AS modality
FROM credential_model_index_with_current_month cmi
JOIN latest_bucket lb
  ON lb.credential_id = cmi.credential_id
 AND lb.raw_model     = cmi.raw_model
 AND lb.bucket        = cmi.bucket
JOIN credentials cr ON cr.id = cmi.credential_id
LEFT JOIN providers p ON p.id = cr.provider_id
LEFT JOIN provider_models pm
  ON pm.provider_id = cr.provider_id
 AND pm.raw_model_name = cmi.raw_model
LEFT JOIN credential_model_bindings cmb
  ON cmb.credential_id = cmi.credential_id
 AND cmb.provider_model_id = pm.id
LEFT JOIN models_canonical mc ON mc.id = cmi.canonical_id
WHERE COALESCE(cr.lifecycle_status, 'active') = 'active'
  AND COALESCE(cr.status, 'active') = 'active'
  AND COALESCE(cr.manual_disabled, false) = false
  AND COALESCE(cr.availability_state, 'ready') = 'ready'
  AND COALESCE(cr.quota_state, 'ok') <> ALL (ARRAY['permanently_exhausted','balance_exhausted','periodic_exhausted'])
  AND COALESCE(cr.health_status, 'unknown') IN ('healthy', 'unknown')
  AND COALESCE(p.enabled, true) = true
  AND COALESCE(p.manual_disabled, false) = false
  AND cmb.available = TRUE
  AND pm.available = TRUE
  AND (cmb.unavailable_reason IS NULL OR cmb.unavailable_reason NOT LIKE 'manual%')
  AND (pm.unavailable_reason IS NULL OR pm.unavailable_reason NOT LIKE 'manual%')
  AND NOT EXISTS (
    SELECT 1 FROM node_probe_state nps
    WHERE nps.credential_id = cmi.credential_id
      AND nps.raw_model_name = cmi.raw_model
      AND nps.last_direct_ok = false
      AND nps.next_retry_at > now()
  )
ORDER BY cmi.canonical_id, cmi.score_smart DESC
`

// scanIndexRow decodes one row from the refresh query into a Candidate.
// Uses string-typed SQL scanning then parses tags and computes
// pressure_ratio from active_sessions / concurrency_limit.
//
// Tags handling: models_canonical.tags is a TEXT[] (PostgreSQL array,
// OID 1009). pgx returns it as []string when the destination is []string
// (or pgtype array). We use a []string destination and skip the
// JSONB parser — TEXT[] is not JSONB.
func scanIndexRow(rows interface {
	Scan(dest ...any) error
}) (Candidate, error) {
	var c Candidate
	var tags []string
	var ctxWindow *int
	// v2.0.4 fix: unit_price / success_rate / canonical_id / canonical_name /
	// billing_mode can be NULL in credential_model_index when the source
	// rows have no matching model_offers entry. Use pointers to allow NULL.
	var canonicalID *int
	var canonicalName *string
	var billingMode *string
	var priceIn, priceOut, successRate *float64
	var priceCurrency *string
	var routingTier *int16
	var unavailableReason *string
	// 2026-09-10 fix: credentials with no concurrency_limit roll up as NULL
	// into the hot table (half-2 cold-start baseline). Scan via pointer and
	// default to 0 — the pressure formula below already treats 0 as
	// "unknown → no penalty".
	var concurrencyLimit *int
	// CHANNEL_QUALITY_ROUTING: 新增字段用 *string/*bool 以允许 NULL
	// （早期迁移期间 providers 关联缺失时不会让整个 refresh 失败）。
	var providerCategory *string
	var providerKind *string
	var isFree *bool
	var costTier *string
	var complexityCeiling *string
	var minComplexity *string
	var modality *string
	if err := rows.Scan(
		&c.CredentialID, &c.RawModel, &canonicalID,
		&canonicalName, &tags, &ctxWindow,
		&billingMode,
		&priceIn, &priceOut,
		&priceCurrency,
		&successRate, &c.P95LatencyMs,
		&c.ActiveSessions, &concurrencyLimit,
		&routingTier, &unavailableReason,
		&providerCategory, &providerKind, &isFree,
		&costTier,
		&complexityCeiling, &minComplexity,
		&modality,
	); err != nil {
		return c, err
	}
	if ctxWindow != nil {
		c.ContextWindow = *ctxWindow
	}
	if canonicalID != nil {
		c.CanonicalID = *canonicalID
	}
	if canonicalName != nil {
		c.CanonicalName = *canonicalName
	}
	if billingMode != nil {
		c.BillingMode = *billingMode
	}
	if priceIn != nil {
		c.UnitPriceInPer1M = *priceIn
	}
	if priceOut != nil {
		c.UnitPriceOutPer1M = *priceOut
	}
	// P1-C: carry the offer currency so scoring can normalize before P75.
	if priceCurrency != nil && *priceCurrency != "" {
		c.Currency = *priceCurrency
	} else {
		c.Currency = "USD"
	}
	if successRate != nil {
		c.SuccessRate = *successRate
	}
	if concurrencyLimit != nil {
		c.ConcurrencyLimit = *concurrencyLimit
	}
	if routingTier != nil {
		switch {
		case *routingTier <= 1:
			c.Tier = "primary"
		case *routingTier <= 3:
			c.Tier = "secondary"
		default:
			c.Tier = "fallback"
		}
		c.PopularityScore = 100 - float64(*routingTier)
		if c.PopularityScore < 0 {
			c.PopularityScore = 0
		}
		if c.PopularityScore > 100 {
			c.PopularityScore = 100
		}
		if c.Tier == "primary" {
			c.PopularityScore += c.SuccessRate * 10
		}
		if c.PopularityScore > 100 {
			c.PopularityScore = 100
		}
		if c.PopularityScore < 0 {
			c.PopularityScore = 0
		}
		if c.PopularityScore > 100 {
			c.PopularityScore = 100
		}
	}
	if unavailableReason != nil {
		c.UnavailableReason = strings.TrimSpace(*unavailableReason)
	}
	// CHANNEL_QUALITY_ROUTING: 加载 provider category / kind / is_free
	//
	// 三者均为可空：providers LEFT JOIN 在 cr.provider_id 异常时会
	// 返回 NULL row；此时回退到中性的"unknown"语义，scoreChannelQuality
	// 会给出 base=40，避免拉黑候选。
	if providerCategory != nil {
		c.ProviderCategory = strings.TrimSpace(*providerCategory)
	}
	if providerKind != nil {
		c.ProviderKind = strings.TrimSpace(*providerKind)
	}
	if isFree != nil {
		c.IsFree = *isFree
	}
	if costTier != nil {
		c.CostTier = strings.TrimSpace(*costTier)
	}
	if complexityCeiling != nil {
		c.ComplexityCeiling = strings.TrimSpace(*complexityCeiling)
	}
	if minComplexity != nil {
		c.MinComplexity = strings.TrimSpace(*minComplexity)
	}
	if modality != nil {
		c.Modality = strings.TrimSpace(*modality)
	}
	c.Tags = tags
	// PressureRatio: 0 when concurrency_limit is 0 (unknown → no penalty)
	if c.ConcurrencyLimit > 0 {
		c.PressureRatio = float64(c.ActiveSessions) / float64(c.ConcurrencyLimit)
	}
	return c, nil
}

// parseTagsJSONB parses a PostgreSQL JSONB array literal of strings
// into a []string. Returns nil on parse error or empty input.
//
// Example input: `["reasoning","code","agent"]`
// Example input: `null` → returns nil
//
// Uses encoding/json (canonical, robust to escape sequences).
func parseTagsJSONB(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" || s == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil
	}
	return out
}
