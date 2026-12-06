package autoroute

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/internal/internaltraffic"
	"github.com/kaixuan/llm-gateway-go/internal/probekind"
)

const (
	workTypeLearningSetting     = "routing.work_type_learning"
	workTypeLearningWindowDays  = 30
	workTypeLearningMinSessions = 5
	workTypeLearningMinRate     = 0.8
	workTypeLearningRefresh     = 10 * time.Minute
	workTypeLearningMaxAge      = 3 * workTypeLearningRefresh
)

type WorkTypeLearningCandidate struct {
	CanonicalName      string  `json:"canonical_name"`
	SuccessfulSessions int     `json:"successful_sessions"`
	TotalSessions      int     `json:"total_sessions"`
	SuccessRate        float64 `json:"success_rate"`
}

type WorkTypeLearningPreview struct {
	Enabled        bool                        `json:"enabled"`
	WindowDays     int                         `json:"window_days"`
	MinSessions    int                         `json:"min_sessions"`
	MinSuccessRate float64                     `json:"min_success_rate"`
	Candidates     []WorkTypeLearningCandidate `json:"candidates"`
}

// PreviewWorkTypeLearning returns qualified candidates whether or not the
// operator has enabled learning for this work type.
func PreviewWorkTypeLearning(ctx context.Context, pool *pgxpool.Pool, key string) (WorkTypeLearningPreview, error) {
	preview := WorkTypeLearningPreview{
		WindowDays: workTypeLearningWindowDays, MinSessions: workTypeLearningMinSessions,
		MinSuccessRate: workTypeLearningMinRate, Candidates: []WorkTypeLearningCandidate{},
	}
	err := pool.QueryRow(ctx, `
		SELECT COALESCE(s.value -> wt.key = 'true'::jsonb, false)
		FROM work_type_config wt
		LEFT JOIN system_settings s ON s.key = $1
		WHERE wt.key = $2
	`, workTypeLearningSetting, key).Scan(&preview.Enabled)
	if err != nil {
		return preview, err
	}
	candidates, err := loadWorkTypeLearningCandidates(ctx, pool, []string{key})
	preview.Candidates = append(preview.Candidates, candidates[key]...)
	return preview, err
}

// SetWorkTypeLearningEnabled stores a private per-work-type opt-in. The
// INSERT SELECT keeps stale or unknown keys from creating settings.
func SetWorkTypeLearningEnabled(ctx context.Context, pool *pgxpool.Pool, key string, enabled bool, actor string) error {
	var savedKey string
	return pool.QueryRow(ctx, `
		INSERT INTO system_settings (key, value, category, is_public, updated_at, updated_by)
		SELECT $1, jsonb_build_object(wt.key, $3::boolean), 'routing', false, NOW(), $4
		FROM work_type_config wt
		WHERE wt.key = $2
		ON CONFLICT (key) DO UPDATE SET
			value = system_settings.value || EXCLUDED.value, is_public = false,
			updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by
		RETURNING key
	`, workTypeLearningSetting, key, enabled, actor).Scan(&savedKey)
}

// A session casts one vote per requested model, based on its latest request
// with a verifiable upstream outcome. A successful vote requires the serving
// candidate to identify the same canonical model. A rate-limited vote requires
// an upstream 429, since the gateway can also rate limit before dispatch.
func loadWorkTypeLearningCandidates(ctx context.Context, pool *pgxpool.Pool, keys []string) (map[string][]WorkTypeLearningCandidate, error) {
	rows, err := pool.Query(ctx, `
		WITH observations AS (
			SELECT DISTINCT ON (rl.work_type, canonical.id, rl.tenant_id, rl.gw_session_id)
			       rl.work_type, canonical.id AS model_id, canonical.canonical_name, rl.ts,
			       (rl.success IS TRUE AND rl.request_status = 'success'
			        AND rl.canonical_id IS NOT DISTINCT FROM canonical.id
			        AND rl.upstream_status_code BETWEEN 200 AND 299
			        AND rl.client_timeout IS NOT TRUE AND rl.stream_interrupted IS NOT TRUE) AS completed
			FROM request_logs_with_current_month rl
			JOIN work_type_config wt ON wt.key = rl.work_type AND wt.enabled
			JOIN models_canonical canonical
			  ON canonical.canonical_name = lower(rl.client_model)
			 AND canonical.status = 'active'
			WHERE rl.work_type = ANY($1)
			  AND rl.ts >= NOW() - $2::int * INTERVAL '1 day'
			  AND rl.ts <= NOW()
			  AND rl.is_auto_request IS NOT TRUE
			  AND (rl.request_status IN ('success', 'failure')
			       OR (rl.request_status = 'rate_limited' AND rl.upstream_status_code = 429))
			  AND rl.gw_session_id <> ''
			  AND rl.api_key_id > 0
			  AND rl.credential_id > 0
			  AND rl.upstream_status_code BETWEEN 200 AND 599
			  AND COALESCE(rl.origin_stage, '') NOT IN (`+probekind.SQLStageList()+`)
			  AND COALESCE(rl.origin_actor, '') NOT IN (`+probekind.SQLActorList()+`)
			  AND NOT COALESCE('`+probekind.ProbeQualityFlag+`' = ANY(rl.quality_flags), false)
			  AND COALESCE(rl.task_type, '') <> 'probe_triggered'
			  AND rl.request_id NOT LIKE 'probe-%'
			  AND COALESCE(rl.request_type, '') NOT IN (`+internaltraffic.GeneratorRequestTypesSQLList+`)
			  AND right(COALESCE(rl.error_kind, ''), 5) <> '_mock'
			  `+SQLExcludeSyntheticActors("rl")+`
			  AND NOT EXISTS (
			      SELECT 1 FROM work_type_model_route r
			      WHERE r.work_type_key = rl.work_type
			        AND lower(trim(r.canonical_name)) = canonical.canonical_name
			  )
			ORDER BY rl.work_type, canonical.id, rl.tenant_id, rl.gw_session_id,
			         rl.ts DESC, rl.request_id DESC
		), eligible AS (
			SELECT work_type, model_id, canonical_name,
			       COUNT(*) FILTER (WHERE completed) AS successful_sessions,
			       COUNT(*) AS total_sessions,
			       COUNT(*) FILTER (WHERE completed)::double precision / COUNT(*) AS success_rate,
			       MAX(ts) FILTER (WHERE completed) AS last_success
			FROM observations
			GROUP BY work_type, model_id, canonical_name
			HAVING COUNT(*) >= $3 AND COUNT(*) FILTER (WHERE completed)::double precision / COUNT(*) >= $4
		), ranked AS (
			SELECT eligible.*, row_number() OVER (
				PARTITION BY work_type
				ORDER BY success_rate DESC, successful_sessions DESC, last_success DESC, canonical_name
			) AS rank
			FROM eligible
			WHERE EXISTS (
			    SELECT 1 FROM v_routable_credential_models v WHERE v.canonical_id = eligible.model_id AND v.is_routable
			)
		)
		SELECT work_type, canonical_name, successful_sessions, total_sessions, success_rate
		FROM ranked
		WHERE rank <= 5
		ORDER BY work_type, rank
	`, keys, workTypeLearningWindowDays, workTypeLearningMinSessions, workTypeLearningMinRate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byWorkType := make(map[string][]WorkTypeLearningCandidate)
	for rows.Next() {
		var key string
		var candidate WorkTypeLearningCandidate
		if err := rows.Scan(&key, &candidate.CanonicalName, &candidate.SuccessfulSessions,
			&candidate.TotalSessions, &candidate.SuccessRate); err != nil {
			return nil, err
		}
		byWorkType[key] = append(byWorkType[key], candidate)
	}
	return byWorkType, rows.Err()
}

type workTypeLearningSnapshot struct {
	enabledKeys []string
	candidates  map[string][]WorkTypeLearningCandidate
	attemptedAt time.Time
	loadedAt    time.Time
}

// ReloadLearning checks the opt-in flags each pass. It refreshes the heavier
// evidence query when an opt-in changes or the sample interval elapses.
func (s *WorkTypeRouteStore) ReloadLearning(ctx context.Context) error {
	if s == nil || s.pool == nil {
		return nil
	}
	s.learningMu.Lock()
	defer s.learningMu.Unlock()

	rows, err := s.pool.Query(ctx, `
		SELECT wt.key
		FROM work_type_config wt
		JOIN system_settings s ON s.key = $1 AND s.value -> wt.key = 'true'::jsonb
		WHERE wt.enabled
		ORDER BY wt.key
	`, workTypeLearningSetting)
	if err != nil {
		return err
	}
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(keys) == 0 {
		s.learning.Store(nil)
		return nil
	}

	now := time.Now()
	previous := s.learning.Load()
	if previous != nil && slices.Equal(keys, previous.enabledKeys) && now.Sub(previous.attemptedAt) < workTypeLearningRefresh {
		return nil
	}
	next := &workTypeLearningSnapshot{enabledKeys: keys, attemptedAt: now}
	if previous != nil {
		// Honor disabled keys immediately, even if the evidence query fails.
		next.candidates = make(map[string][]WorkTypeLearningCandidate, len(keys))
		for _, key := range keys {
			next.candidates[key] = previous.candidates[key]
		}
		next.loadedAt = previous.loadedAt
	}
	s.learning.Store(next)

	candidates, err := loadWorkTypeLearningCandidates(ctx, s.pool, keys)
	if err != nil {
		return err
	}
	s.learning.Store(&workTypeLearningSnapshot{
		enabledKeys: keys, candidates: candidates, attemptedAt: now, loadedAt: time.Now(),
	})
	return nil
}

// Learned routes participate only on their exact key. Keep them behind all
// configured tiers and suppress rows an operator or ACC now owns.
func (s *WorkTypeRouteStore) withLearnedRoutes(routes []WorkTypeRoute, configured map[string]struct{}, workType string) []WorkTypeRoute {
	candidates := s.learnedCandidates(workType)
	if len(candidates) == 0 {
		return routes
	}
	seen := make(map[string]struct{}, len(configured)+len(routes))
	for name := range configured {
		seen[name] = struct{}{}
	}
	for _, route := range routes {
		seen[normalizeCanonicalName(route.CanonicalName)] = struct{}{}
	}

	result := slices.Clone(routes)
	for _, candidate := range candidates {
		if _, exists := seen[normalizeCanonicalName(candidate.CanonicalName)]; !exists {
			result = append(result, WorkTypeRoute{WorkTypeKey: workType, CanonicalName: candidate.CanonicalName, Tier: "learned"})
		}
	}
	return result
}

func (s *WorkTypeRouteStore) learnedCandidates(workType string) []WorkTypeLearningCandidate {
	if s == nil || workType == "" {
		return nil
	}
	learning := s.learning.Load()
	if learning == nil || time.Since(learning.loadedAt) > workTypeLearningMaxAge {
		return nil
	}
	return learning.candidates[workType]
}
