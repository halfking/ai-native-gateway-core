package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kaixuan/llm-gateway-go/catalog"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/internal/runctx"
	"github.com/kaixuan/llm-gateway-go/modelname"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// Alias create/bulk-import statements. 2026-09-12: both used to arbitrate on
// the expression (raw_name, COALESCE(quantization,”), COALESCE(surface,”)),
// but model_aliases has no such unique index — only
// uq_model_aliases_canonical_raw (canonical_id, raw_name) — so every create
// failed with 42P10 since 2cef36255 introduced them. Rewritten onto the real
// pair arbiter, plus an explicit demote of cross-canonical competitors: the
// original DO UPDATE carried canonical_id = EXCLUDED (repoint the raw_name to
// the model being edited), which the pair constraint cannot express for a
// row owned by another canonical — demotion to 'disabled' is the
// pair-compatible equivalent, matching the taxonomy sync semantics.
// Unlike the automatic sync paths, the admin upsert reactivates a
// 'disabled' target unconditionally: the API call itself is the operator's
// explicit decision.
const aliasUpsertSQL = `
	INSERT INTO model_aliases (canonical_id, raw_name, quantization, surface, notes, client_profiles, status, updated_at)
	VALUES ($1, $2, $3, $4, $5, $6, 'active', NOW())
	ON CONFLICT (canonical_id, raw_name) DO UPDATE SET
		quantization = EXCLUDED.quantization,
		surface = EXCLUDED.surface,
		notes = EXCLUDED.notes,
		client_profiles = COALESCE(EXCLUDED.client_profiles, model_aliases.client_profiles),
		status = 'active',
		updated_at = NOW()
	RETURNING id
`

// aliasDemoteCompetitorsSQL retires every OTHER canonical's active alias for
// the same raw_name, so the operator's mapping is the only one that routes.
// Already non-active rows are left untouched (no label churn).
const aliasDemoteCompetitorsSQL = `
	UPDATE model_aliases
	SET status = 'disabled', updated_at = NOW()
	WHERE raw_name = $1 AND canonical_id <> $2 AND status = 'active'
`

// validModelResidencies is the closed residency vocabulary shared with the
// security kernel P5 egress gate (security/kernel/egress.go). Stored rows
// default to 'unknown', which the gate treats as restricted under Bank
// Profile (fail-closed) — never silently allow an unlabelled model.
var validModelResidencies = map[string]bool{
	"local":          true,
	"domestic_cloud": true,
	"overseas":       true,
	"unknown":        true,
}

// normalizeModelResidency trims/lowercases raw input and validates it against
// the closed vocabulary. Unrecognized values are rejected at the admin write
// boundary instead of being silently coerced to 'unknown'.
func normalizeModelResidency(raw string) (string, bool) {
	r := strings.ToLower(strings.TrimSpace(raw))
	if !validModelResidencies[r] {
		return "", false
	}
	return r, true
}

func (h *Handler) handleModels(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	// Block write operations for tenant_admin
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	remaining := r.URL.Path[len("/api/models/"):]

	if remaining == "" {
		switch r.Method {
		case http.MethodGet:
			h.listModels(w, r)
		case http.MethodPost:
			h.createModel(w, r)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
		return
	}

	idStr := remaining
	subPath := ""
	for i, c := range remaining {
		if c == '/' {
			idStr = remaining[:i]
			subPath = remaining[i+1:]
			break
		}
	}

	id, err := strconv.Atoi(idStr)
	if err != nil {
		switch idStr {
		case "families":
			h.listModelFamilies(w, r)
		case "by-tag-matrix":
			h.getTagMatrix(w, r)
		case "discover":
			if subPath == "status" {
				h.getDiscoverStatus(w, r)
			} else if r.Method == http.MethodPost {
				h.triggerDiscover(w, r)
			} else {
				respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			}
		default:
			http.NotFound(w, r)
		}
		return
	}

	switch {
	case subPath == "":
		switch r.Method {
		case http.MethodGet:
			h.getModel(w, r, id)
		case http.MethodPatch:
			h.updateModel(w, r, id)
		case http.MethodDelete:
			h.deleteModel(w, r, id)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case subPath == "aliases":
		if r.Method == http.MethodPost {
			h.handleModelAliases(w, r, id)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case subPath == "aliases/bulk":
		if r.Method == http.MethodPost {
			h.createAliasesBulk(w, r, id)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case len(subPath) > 8 && subPath[:8] == "aliases/":
		aliasRemaining := subPath[8:]
		h.handleAliasSubPath(w, r, id, aliasRemaining)
	case subPath == "tags":
		if r.Method == http.MethodPatch {
			h.updateModelTags(w, r, id)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case subPath == "tags/reset":
		if r.Method == http.MethodPost {
			h.resetModelTags(w, r, id)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case subPath == "modality":
		if r.Method == http.MethodPatch {
			h.updateModelModality(w, r, id)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) handleModelsRoot(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	// Block write operations for tenant_admin
	if RequireSuperAdminForWrite(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.listModels(w, r)
	case http.MethodPost:
		h.createModel(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) listModels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	where := []string{"1=1"}
	args := []any{}
	argIdx := 1
	if status := queryString(r, "status"); status != "" {
		where = append(where, fmt.Sprintf("mc.status = $%d", argIdx))
		args = append(args, status)
		argIdx++
	}
	if family := queryString(r, "family"); family != "" {
		where = append(where, fmt.Sprintf("mc.family = $%d", argIdx))
		args = append(args, family)
		argIdx++
	}
	if modality := queryString(r, "modality"); modality != "" {
		where = append(where, fmt.Sprintf("mc.modality = $%d", argIdx))
		args = append(args, modality)
	}

	rows, err := h.db.Query(ctx, fmt.Sprintf(`
		SELECT mc.id,
		       mc.canonical_name,
		       COALESCE(NULLIF(TRIM(mc.display_name), ''), mc.canonical_name),
		       mc.family,
		       COALESCE(NULLIF(TRIM(mc.modality), ''), 'text'),
		       mc.context_window,
		       mc.parameters_b,
		       mc.notes,
		       COALESCE(mc.status, 'active'),
		       mc.disabled_reason,
		       mc.source,
		       mc.tags,
		       COALESCE(mc.tags_locked, FALSE),
		       mc.tags_updated_at,
		       mc.updated_at,
		       COALESCE(NULLIF(TRIM(mf.vendor), ''), ''),
		       COALESCE(alias_counts.cnt, 0),
		       COALESCE(offer_counts.cnt, 0),
		       mc.released_at,
		       mc.strengths,
		       mc.version_rank,
		       mc.cost_tier,
		       mc.standard_iq::float8,
		       COALESCE(mc.modality_source, ''),
		       COALESCE(mc.residency, 'unknown')
		FROM models_canonical mc
		-- model_families.id 无唯一约束（历史数据存在同 id 多行）⇒ 直接 LEFT JOIN
		-- 会把每个 canonical 模型按重复行数放大（211 实测 2211 行被放大成 4611 行，
		-- 前端 v-for :key=m.id 出现重复键）。这里只取同一 family 最新一条 active 行。
		LEFT JOIN LATERAL (
			SELECT mf.vendor
			FROM model_families mf
			WHERE mf.id = mc.family AND COALESCE(mf.status, 'active') = 'active'
			ORDER BY mf.updated_at DESC
			LIMIT 1
		) mf ON TRUE
		LEFT JOIN LATERAL (
			SELECT COUNT(*)::int AS cnt
			FROM model_aliases ma
			WHERE ma.canonical_id = mc.id AND COALESCE(ma.status, 'active') = 'active'
		) alias_counts ON TRUE
		LEFT JOIN LATERAL (
			SELECT COUNT(*)::int AS cnt
			FROM model_offers mo
			WHERE mo.canonical_id = mc.id AND mo.available = TRUE
		) offer_counts ON TRUE
		WHERE %s
		ORDER BY mc.family NULLS LAST, mc.status, mc.canonical_name
	`, strings.Join(where, " AND ")), args...)
	if err != nil {
		// ★ 2026-11-30 12h 审计轮 B-2 收口：原实现回 **200 + 空数组** ⇒
		//   查询失败（尤其 5s 预算超时）与「目录为空」不可区分 ⇒ 真机那次
		//   models.list 事故里移动端的「加载失败」横幅永不触发（它拿到的是
		//   一个合法的空目录）。现改走与聚合读面同口径的分类器：
		//   取消⇒499 / 超时⇒503 / 其余⇒500。
		writeAggQueryErr(w, r.Context(), "models.list", err)
		return
	}
	defer rows.Close()

	type model struct {
		ID             int        `json:"id"`
		CanonicalName  string     `json:"canonical_name"`
		DisplayName    string     `json:"display_name"`
		Family         *string    `json:"family"`
		Vendor         string     `json:"vendor"`
		Modality       string     `json:"modality"`
		ContextWindow  *int       `json:"context_window"`
		ParametersB    *float64   `json:"parameters_b"`
		Notes          *string    `json:"notes"`
		Status         string     `json:"status"`
		DisabledReason *string    `json:"disabled_reason"`
		Source         *string    `json:"source"`
		Tags           []string   `json:"tags"`
		TagsLocked     bool       `json:"tags_locked"`
		TagsUpdatedAt  *time.Time `json:"tags_updated_at"`
		UpdatedAt      *time.Time `json:"updated_at"`
		AliasCount     int        `json:"alias_count"`
		OfferCount     int        `json:"offer_count"`
		// 新增（需求 #3/#4）：8 维评分相关字段
		ReleasedAt  *time.Time `json:"released_at"`
		Strengths   []string   `json:"strengths"`
		VersionRank *int       `json:"version_rank"`
		CostTier    *string    `json:"cost_tier"`
		// 2026-08-11: 标准智商（来自评测站点）
		StandardIQ *float64 `json:"standard_iq"`
		// 标注出处（迁移 825）。'inferred' = 按模型名猜的，'semantic' =
		// 出网语义核实过的，'manual' = 运维手工盖的章。前两者与第三者
		// 的可信度不是一回事，列表里必须能分开看。
		ModalitySource string `json:"modality_source"`
		// Residency 是安全内核 P5 出域闸的模型归属事实（迁移 1019）：
		// local | domestic_cloud | overseas | unknown。默认 unknown ⇒ Bank
		// 画像下按受限目标处理（fail-closed）。
		Residency string `json:"residency"`
	}
	models := make([]model, 0)
	for rows.Next() {
		var m model
		var family *string
		var dbVendor string
		if err := rows.Scan(
			&m.ID, &m.CanonicalName, &m.DisplayName, &family, &m.Modality,
			&m.ContextWindow, &m.ParametersB, &m.Notes, &m.Status, &m.DisabledReason, &m.Source,
			&m.Tags, &m.TagsLocked, &m.TagsUpdatedAt, &m.UpdatedAt,
			&dbVendor, &m.AliasCount, &m.OfferCount,
			&m.ReleasedAt, &m.Strengths, &m.VersionRank, &m.CostTier,
			&m.StandardIQ, &m.ModalitySource, &m.Residency,
		); err != nil {
			warnRowSkip("models.list", err)
			continue
		}
		m.Family = family
		if m.Tags == nil {
			m.Tags = []string{}
		}
		if m.Strengths == nil {
			m.Strengths = []string{}
		}
		familyID := ""
		if family != nil {
			familyID = *family
		}
		m.Vendor = catalog.ResolveVendor(m.CanonicalName, familyID, dbVendor)
		// 出处必须一起传：否则按名推断会覆盖掉 semantic/manual 的标注
		// （catalog.EffectiveModality 的注释写了病灶）。列表里出现
		// 「库里 text、页面 multimodal」时，这一列就是判据。
		m.Modality = catalog.EffectiveModality(m.CanonicalName, m.Modality, m.ModalitySource)
		models = append(models, m)
	}
	if writeAggRowsErr(w, r.Context(), "models.list", rows.Err()) {
		return
	}
	slog.Info("listModels result", "count", len(models))
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"total": len(models),
		"items": models,
	})
}

func (h *Handler) createModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CanonicalName  string   `json:"canonical_name"`
		DisplayName    *string  `json:"display_name"`
		Modality       string   `json:"modality"`
		InputPriceCNY  *float64 `json:"input_price_cny"`
		OutputPriceCNY *float64 `json:"output_price_cny"`
		Residency      string   `json:"residency"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	canonicalName := strings.TrimSpace(req.CanonicalName)
	if canonicalName == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "canonical_name is required", nil)
		return
	}

	displayName := canonicalName
	if req.DisplayName != nil && *req.DisplayName != "" {
		displayName = *req.DisplayName
	}
	modality := "text"
	if req.Modality != "" {
		modality = req.Modality
	}
	inputPrice := 0.0
	if req.InputPriceCNY != nil {
		inputPrice = *req.InputPriceCNY
	}
	outputPrice := 0.0
	if req.OutputPriceCNY != nil {
		outputPrice = *req.OutputPriceCNY
	}
	// Residency defaults to 'unknown' (fail-closed under Bank Profile). An
	// explicit value must be in the closed vocabulary shared with the kernel.
	residency := "unknown"
	if strings.TrimSpace(req.Residency) != "" {
		normalized, ok := normalizeModelResidency(req.Residency)
		if !ok {
			respPkg.WriteJSONError(w, http.StatusBadRequest,
				"invalid residency: must be one of local, domestic_cloud, overseas, unknown", nil)
			return
		}
		residency = normalized
	}

	// Dedup gate: the only DB-level uniqueness is exact-string
	// (canonical_name), so variants that differ only by case or ./_/-/space//
	// separators would silently coexist as two "standard" models and leak
	// both spellings to clients. Reject them up front with the winner named.
	// R50 fix (2026-09-21): collapse runs of separators on both sides —
	// without it `claude--opus-5` folded to `claude__opus_5` which never
	// equaled `claude-opus-5` → `claude_opus_5`, so a single request could
	// mint a duplicate spelling (live hole, not just a race; the same
	// run-collapse is NormalizeRouteKey's dupDashPattern semantics).
	// R50 F19 收敛：谓词迁入 modelname.DedupCanonicalNameSQL 单一实现
	// （fold 链与两处回种守卫同源），本文件不再手写 SQL 谓词。
	var existing string
	err := h.db.QueryRow(ctx, modelname.DedupCanonicalNameSQL, canonicalName).Scan(&existing)
	if err == nil {
		respPkg.WriteJSONError(w, http.StatusConflict,
			"duplicate canonical model: "+canonicalName+" already exists as "+existing, nil)
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		writeInternalErr(w, "dedup check failed", err)
		return
	}

	var id int
	err = h.db.QueryRow(ctx, `
		INSERT INTO models_canonical (canonical_name, display_name, modality, status, input_price_cny, output_price_cny, residency)
		VALUES ($1, $2, $3, 'active', $4, $5, $6)
		ON CONFLICT (canonical_name) DO NOTHING
		RETURNING id
	`, canonicalName, displayName, modality, inputPrice, outputPrice, residency).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			// DB 兜底（F19）：SELECT-then-INSERT 并发窗口的胜者仲裁交给
			// 唯一约束。当前生效的是 exact-name 唯一（23505 同码）；
			// 折叠表达式唯一索引（uq_models_canonical_active_folded_name）
			// 待真库 6 组重复对数据对账后建（R51），届时本分支同样兜住
			// 折叠拼写竞态。
			respPkg.WriteJSONError(w, http.StatusConflict, "duplicate canonical model: "+canonicalName, nil)
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			// Exact-name race lost between the gate above and the insert.
			respPkg.WriteJSONError(w, http.StatusConflict, "duplicate canonical model: "+canonicalName, nil)
			return
		}
		writeInternalErr(w, "create failed", err)
		return
	}
	// 新建 canonical 行带 modality/residency/status 并对名称解析与候选查询可见
	// （canonical_id 回退/standardized_name 回退 + 模态接受臂）⇒ 写成功后失效
	// 候选缓存，避免 TTL 内仍按「无该 canonical」的旧结果服务。
	provider.InvalidateAllCandidateCache()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "message": "ok"})
}

func (h *Handler) getModel(w http.ResponseWriter, r *http.Request, id int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	type modelRow struct {
		ID             int             `json:"id"`
		CanonicalName  string          `json:"canonical_name"`
		DisplayName    string          `json:"display_name"`
		Family         *string         `json:"family"`
		Modality       string          `json:"modality"`
		ContextWindow  *int            `json:"context_window"`
		ParametersB    *float64        `json:"parameters_b"`
		Notes          *string         `json:"notes"`
		Status         string          `json:"status"`
		DisabledReason *string         `json:"disabled_reason"`
		Source         *string         `json:"source"`
		Tags           json.RawMessage `json:"tags"`
		TagsLocked     *bool           `json:"tags_locked"`
		TagsUpdatedAt  *time.Time      `json:"tags_updated_at"`
		CreatedAt      *time.Time      `json:"created_at"`
		UpdatedAt      *time.Time      `json:"updated_at"`
		InputPriceCNY  float64         `json:"input_price_cny"`
		OutputPriceCNY float64         `json:"output_price_cny"`
		// 新增（需求 #3/#4）：8 维评分相关字段
		ReleasedAt  *time.Time      `json:"released_at"`
		Strengths   json.RawMessage `json:"strengths"`
		VersionRank *int            `json:"version_rank"`
		CostTier    *string         `json:"cost_tier"`
		// ★ 标注出处与证据（迁移 825）。这三个字段此前**一个读者都没有**：
		// 写侧（核实 worker 的 rollup、人工 PATCH 覆盖）一直在认真盖章，
		// 读侧只把 modality 本身吐出去，于是
		//   - 分不出 vision 是猜的还是验的；
		//   - modality_verified_at 恒不外露 ⇒ 「定时核实到底跑没跑过、
		//     多久没更新了」在产品里无法回答 —— 而这正是需求里
		//     「能自动对未曾标注核实过的模型定时进行核实」的可观测面；
		//   - PATCH 盖了 manual 章之后没有任何出口能证明章还在。
		// 真库实测：960 行 modality_source 全是 'inferred'，
		// modality_evidence 全为 '{}'，modality_verified_at 全 NULL。
		ModalitySource     *string         `json:"modality_source"`
		ModalityVerifiedAt *time.Time      `json:"modality_verified_at"`
		ModalityEvidence   json.RawMessage `json:"modality_evidence"`
		// Residency 是 P5 出域闸的模型归属事实（迁移 1019）。
		Residency string `json:"residency"`
	}
	m := modelRow{}
	err := h.db.QueryRow(ctx, `
		SELECT id, canonical_name, COALESCE(display_name,''), family,
		       COALESCE(modality,'text'), context_window, parameters_b,
		       notes, COALESCE(status,'active'), disabled_reason, source,
		       COALESCE(array_to_json(tags)::jsonb, '[]'::jsonb), tags_locked, tags_updated_at,
		       created_at, updated_at,
		       COALESCE(input_price_cny,0), COALESCE(output_price_cny,0),
		       released_at, COALESCE(array_to_json(strengths)::jsonb, '[]'::jsonb),
		       version_rank, cost_tier,
		       modality_source, modality_verified_at, modality_evidence,
		       COALESCE(residency, 'unknown')
		FROM models_canonical WHERE id = $1
	`, id).Scan(&m.ID, &m.CanonicalName, &m.DisplayName, &m.Family, &m.Modality,
		&m.ContextWindow, &m.ParametersB, &m.Notes, &m.Status, &m.DisabledReason,
		&m.Source, &m.Tags, &m.TagsLocked, &m.TagsUpdatedAt, &m.CreatedAt,
		&m.UpdatedAt, &m.InputPriceCNY, &m.OutputPriceCNY,
		&m.ReleasedAt, &m.Strengths, &m.VersionRank, &m.CostTier,
		&m.ModalitySource, &m.ModalityVerifiedAt, &m.ModalityEvidence, &m.Residency)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "model not found", nil)
		return
	}

	type aliasRow struct {
		ID           int       `json:"id"`
		RawName      string    `json:"raw_name"`
		Quantization *string   `json:"quantization"`
		Surface      *string   `json:"surface"`
		Status       string    `json:"status"`
		Notes        *string   `json:"notes"`
		UpdatedAt    time.Time `json:"updated_at"`
	}
	aliases := make([]aliasRow, 0)
	aliasRows, err := h.db.Query(ctx, `
		SELECT id, raw_name, quantization, surface, COALESCE(status,'active'),
		       notes, COALESCE(updated_at, NOW())
		FROM model_aliases WHERE canonical_id = $1
		ORDER BY status, raw_name
	`, id)
	if err != nil {
		slog.Warn("getModel aliases query failed", "error", err, "id", id)
	} else {
		for aliasRows.Next() {
			var a aliasRow
			if err := aliasRows.Scan(&a.ID, &a.RawName, &a.Quantization, &a.Surface,
				&a.Status, &a.Notes, &a.UpdatedAt); err != nil {
				warnRowSkip("models.get.aliases", err)
				continue
			}
			aliases = append(aliases, a)
		}
		// 别名面板是 getModel 的降级子查询（查询失败只 warn）：迭代中断
		// 同口径留痕后按已取到的别名继续，不把整个模型详情打成 500。
		if rerr := aliasRows.Err(); rerr != nil {
			slog.Warn("getModel aliases iteration aborted; panel degraded", "id", id, "error", rerr)
		}
		aliasRows.Close()
	}

	type offerRow struct {
		ProviderID       int      `json:"provider_id"`
		ProviderName     string   `json:"provider_name"`
		CatalogCode      *string  `json:"catalog_code"`
		BaseURL          *string  `json:"base_url"`
		ProviderEnabled  bool     `json:"provider_enabled"`
		CredentialID     int      `json:"credential_id"`
		CredentialLabel  *string  `json:"credential_label"`
		CredentialStatus *string  `json:"credential_status"`
		HealthStatus     *string  `json:"health_status"`
		ConcurrencyLimit *int     `json:"concurrency_limit"`
		RawModelName     string   `json:"raw_model_name"`
		StandardizedName *string  `json:"standardized_name"`
		P95LatencyMs     *float64 `json:"p95_latency_ms"`
		SuccessRate      *float64 `json:"success_rate"`
		Available        *bool    `json:"available"`
		InputPrice       *float64 `json:"input_price"`
		OutputPrice      *float64 `json:"output_price"`
		CacheReadPrice   *float64 `json:"cache_read_price"`
		CacheWritePrice  *float64 `json:"cache_write_price"`
	}
	offers := make([]offerRow, 0)
	offerRows, err := h.db.Query(ctx, `
		SELECT DISTINCT
		    p.id AS provider_id,
		    COALESCE(p.display_name, '') AS provider_name,
		    p.catalog_code,
		    p.base_url,
		    COALESCE(p.enabled, FALSE) AS provider_enabled,
		    c.id AS credential_id,
		    c.label AS credential_label,
		    c.status AS credential_status,
		    c.health_status,
		    c.concurrency_limit,
		    COALESCE(mo.raw_model_name, '') AS raw_model_name,
		    mo.standardized_name,
		    mo.p95_latency_ms,
		    mo.success_rate,
		    mo.available,
		    COALESCE(mo.unit_price_in_per_1m, mc.input_price_cny) AS input_price,
		    COALESCE(mo.unit_price_out_per_1m, mc.output_price_cny) AS output_price,
		    mo.cache_read_price_per_1m,
		    mo.cache_write_price_per_1m
		FROM model_offers mo
		JOIN credentials c ON c.id = mo.credential_id
		JOIN providers   p ON p.id = c.provider_id
		LEFT JOIN models_canonical mc ON mc.id = mo.canonical_id
		WHERE mo.canonical_id = $1
		   OR mo.standardized_name IN (SELECT raw_name FROM model_aliases WHERE canonical_id = $1)
		ORDER BY provider_name, credential_id
	`, id)
	if err != nil {
		slog.Warn("getModel offers query failed", "error", err, "id", id)
	} else {
		for offerRows.Next() {
			var o offerRow
			if err := offerRows.Scan(&o.ProviderID, &o.ProviderName, &o.CatalogCode,
				&o.BaseURL, &o.ProviderEnabled, &o.CredentialID, &o.CredentialLabel,
				&o.CredentialStatus, &o.HealthStatus, &o.ConcurrencyLimit,
				&o.RawModelName, &o.StandardizedName, &o.P95LatencyMs, &o.SuccessRate,
				&o.Available, &o.InputPrice, &o.OutputPrice, &o.CacheReadPrice,
				&o.CacheWritePrice); err != nil {
				warnRowSkip("models.get.offers", err)
				continue
			}
			offers = append(offers, o)
		}
		// 同 aliases 面板：offers 失败只降级不 500。
		if rerr := offerRows.Err(); rerr != nil {
			slog.Warn("getModel offers iteration aborted; panel degraded", "id", id, "error", rerr)
		}
		offerRows.Close()
	}

	resp := map[string]any{
		"id":               m.ID,
		"canonical_name":   m.CanonicalName,
		"display_name":     m.DisplayName,
		"family":           m.Family,
		"modality":         m.Modality,
		"context_window":   m.ContextWindow,
		"parameters_b":     m.ParametersB,
		"notes":            m.Notes,
		"status":           m.Status,
		"disabled_reason":  m.DisabledReason,
		"source":           m.Source,
		"tags":             m.Tags,
		"tags_locked":      m.TagsLocked,
		"tags_updated_at":  m.TagsUpdatedAt,
		"created_at":       m.CreatedAt,
		"updated_at":       m.UpdatedAt,
		"input_price_cny":  m.InputPriceCNY,
		"output_price_cny": m.OutputPriceCNY,
		// 新增（需求 #3/#4）：8 维评分相关字段
		"released_at":  m.ReleasedAt,
		"strengths":    m.Strengths,
		"version_rank": m.VersionRank,
		"cost_tier":    m.CostTier,
		// ★ 标注出处与证据。**别只看上面那个 struct 就以为响应里有它们**：
		// getModel 拼的是**显式 map**，不是把 modelRow 整个 marshal 出去 ⇒
		// struct 上的 json tag 在这个 handler 里不生效，少写这三行就是
		// 「查了库、没告诉任何人」。2026-10-06 实测：这三列此前零读者，
		// 加上 struct 字段后第一次真库复跑仍然是「响应里没有」——是这个 map
		// 吃掉的。
		"modality_source":      m.ModalitySource,
		"modality_verified_at": m.ModalityVerifiedAt,
		"modality_evidence":    m.ModalityEvidence,
		// ★ getModel 拼的是显式 map：residency 必须在这里出现，只加 struct
		//   字段不会出现在响应体里（与上面三列同一个坑）。
		"residency": m.Residency,
		"aliases":   aliases,
		"offers":    offers,
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// validModelStatuses mirrors models_canonical_status_check
// (sql/objects/tables/models_canonical.sql: active/disabled/deprecated/hidden).
// PATCH /api/models/:id validates before any write so an invalid status is a
// clean 400 rather than a DB CHECK failure surfaced as 500.
var validModelStatuses = map[string]bool{
	"active":     true,
	"disabled":   true,
	"deprecated": true,
	"hidden":     true,
}

func (h *Handler) updateModel(w http.ResponseWriter, r *http.Request, id int) {
	var req struct {
		DisplayName *string    `json:"display_name"`
		Status      *string    `json:"status"`
		ReleasedAt  *time.Time `json:"released_at"`
		Strengths   *[]string  `json:"strengths"`
		VersionRank *int       `json:"version_rank"`
		CostTier    *string    `json:"cost_tier"`
		Residency   *string    `json:"residency"`
		// ReasoningCaps uses a value json.RawMessage (not a pointer) so the
		// handler can distinguish three client intents: field absent
		// (len==0 → leave the column untouched) vs. explicit JSON null
		// (the bytes "null" → clear the override, fall back to the
		// name-pattern table) vs. an object (→ set the override). With a
		// *json.RawMessage, both "absent" and "null" decode to a nil pointer
		// and the clear branch below is unreachable.
		ReasoningCaps json.RawMessage `json:"reasoning_caps"` // 2026-08-11: reasoncap tier-1 热更新
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Validate residency before any partial update runs.
	residency := ""
	if req.Residency != nil {
		normalized, ok := normalizeModelResidency(*req.Residency)
		if !ok {
			respPkg.WriteJSONError(w, http.StatusBadRequest,
				"invalid residency: must be one of local, domestic_cloud, overseas, unknown", nil)
			return
		}
		residency = normalized
	}

	// Validate status against the closed vocabulary before any partial update
	// runs (illegal values previously reached the DB CHECK and surfaced as 500).
	// No trimming: exact match only (" active " is rejected with 400).
	if req.Status != nil && !validModelStatuses[*req.Status] {
		respPkg.WriteJSONError(w, http.StatusBadRequest,
			"invalid status: must be one of active/disabled/deprecated/hidden", nil)
		return
	}

	// Unknown id ⇒ 404 (previously every UPDATE matched 0 rows and returned
	// 200). Runs after field validation and before any write.
	var exists bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM models_canonical WHERE id = $1)`, id).Scan(&exists); err != nil {
		slog.Error("admin updateModel existence check failed", "error", err, "id", id)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "update failed", nil)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "model not found", nil)
		return
	}

	// R52：exec 失败必须浮出——此前整链 //nolint:errcheck 裸吞，735 的
	// uq_models_canonical_active_folded_name 上线后，把 disabled 行改回
	// active 撞折叠重名唯一索引返回 23505，HTTP 仍 200 但行未启用
	// （空壳成功响应）。
	exec := func(query string, args ...any) error {
		_, err := h.db.Exec(ctx, query, args...)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return errFoldedConflict
			}
		}
		return err
	}

	// 本请求是否已触发过整库候选缓存失效：status 与 residency 都可能命中同一
	// 请求，按「首个写成功立即失效一次」收敛，避免同一请求重复广播；一旦某次
	// 写后已失效，后续分支跳过（失效仍在各自写成功之后立即发生，不等函数末尾）。
	candidatesInvalidated := false

	if req.DisplayName != nil {
		if err := exec(`UPDATE models_canonical SET display_name = $1 WHERE id = $2`, *req.DisplayName, id); err != nil {
			h.writeUpdateModelError(w, err)
			return
		}
	}
	if req.Status != nil {
		if err := exec(`UPDATE models_canonical SET status = $1 WHERE id = $2`, *req.Status, id); err != nil {
			h.writeUpdateModelError(w, err)
			return
		}
		// ★ 2026-12-30 W4：status 变更必须失效候选缓存 ★
		// 主候选查询与别名解析 SQL 都以 COALESCE(mc.status,'active') 过滤 ⇒
		// 写完不失效 ⇒ TTL 内（默认 30s）仍按旧状态路由（禁用后继续路由 /
		// 恢复后仍不可用）。与 residency 分支及 provider 族写面同口径。
		// ★ 顺序：status 写成功后立即失效，置于清哨兵 UPDATE 之前 ⇒
		// 即使清哨兵失败（已返回 500），已变更的 status 也不会配陈旧缓存。
		if !candidatesInvalidated {
			provider.InvalidateAllCandidateCache()
			candidatesInvalidated = true
		}
		// 同时：从 DELETE 软删态恢复（status 写成非 disabled 值）时清掉删除
		// 哨兵 disabled_reason，避免 active 行残留 disabled_reason，也让再次
		// DELETE 能重新产出 model.deleted 审计（幂等判据 = disabled + 哨兵）。
		if *req.Status != "disabled" {
			if err := exec(`UPDATE models_canonical SET disabled_reason = NULL WHERE id = $1 AND disabled_reason = $2`, id, modelDeletedDisabledReason); err != nil {
				h.writeUpdateModelError(w, err)
				return
			}
		}
	}
	if req.ReleasedAt != nil {
		if err := exec(`UPDATE models_canonical SET released_at = $1 WHERE id = $2`, *req.ReleasedAt, id); err != nil {
			h.writeUpdateModelError(w, err)
			return
		}
	}
	if req.Strengths != nil {
		if err := exec(`UPDATE models_canonical SET strengths = $1 WHERE id = $2`, *req.Strengths, id); err != nil {
			h.writeUpdateModelError(w, err)
			return
		}
	}
	if req.VersionRank != nil {
		if err := exec(`UPDATE models_canonical SET version_rank = $1 WHERE id = $2`, *req.VersionRank, id); err != nil {
			h.writeUpdateModelError(w, err)
			return
		}
	}
	if req.CostTier != nil {
		if err := exec(`UPDATE models_canonical SET cost_tier = $1 WHERE id = $2`, *req.CostTier, id); err != nil {
			h.writeUpdateModelError(w, err)
			return
		}
	}
	if req.Residency != nil {
		if err := exec(`UPDATE models_canonical SET residency = $1 WHERE id = $2`, residency, id); err != nil {
			h.writeUpdateModelError(w, err)
			return
		}
		// ★ 2026-12-25（12h 审计轮 FIX-2）★：**residency 变更必须失效候选缓存**。
		//
		//	为什么：候选缓存（`provider/client.go`）把 `models_canonical.residency`
		//	一并聚合进每个候选（`Candidate.Residency`），而 P5 出域闸
		//	（`provider/candidate_egress_gate.go`）**读的就是缓存里那份值**。
		//	旧实现写完 residency 后**零失效** ⇒ 缓存 TTL 内（默认 30s）
		//	闸仍按**旧标签**裁决 ⇒ 模型从 `local` 改成 `overseas` 后，
		//	请求仍按 `local` 放行 ⇒ **出域闸用陈旧事实放行**。
		//
		//	与既有写面同口径：`admin/providers.go` / `admin/provider_endpoints.go`
		//	在写 provider/endpoint 后都调 `provider.InvalidateAllCandidateCache()`
		//	（因为候选载入把该表聚合进每个候选）⇒ residency 写面**此前是漏网的**。
		//
		//	★ 只在**确实写了** residency 时失效（其它字段变更不影响候选载荷）；
		//	同请求已由 status 分支失效过则跳过（收敛为一次）。
		if !candidatesInvalidated {
			provider.InvalidateAllCandidateCache()
			candidatesInvalidated = true
		}
	}
	// 2026-08-11: reasoning_caps 热更新（reasoncap tier-1）。
	// 接受与 internal/reasoncap.Caps 相同的 JSONB 结构（不含 Source 字段）。
	// 传 null 清除覆盖，回退到名称模式表（tier-2）。
	// 示例：{"supported":true,"dialect":"anthropic","budget_min":1024,"budget_max":32000,"can_disable":true,"adaptive":true}
	if len(req.ReasoningCaps) > 0 {
		raw := req.ReasoningCaps
		if string(raw) == "null" {
			if err := exec(`UPDATE models_canonical SET reasoning_caps = NULL WHERE id = $1`, id); err != nil {
				h.writeUpdateModelError(w, err)
				return
			}
		} else {
			if err := exec(`UPDATE models_canonical SET reasoning_caps = $1 WHERE id = $2`, raw, id); err != nil {
				h.writeUpdateModelError(w, err)
				return
			}
		}
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"message": "updated"})
}

// modelDeletedDisabledReason marks a models_canonical row soft-deleted via
// DELETE /api/models/:id. models_canonical has no deleted_at column, so
// "status='disabled' AND disabled_reason=this sentinel" is the only durable
// proof that the DELETE endpoint already ran. A row merely disabled via PATCH
// is also status='disabled' but must still produce its UPDATE + model.deleted
// audit on the first DELETE (otherwise the audit trail would be missing
// exactly on the rows most likely to be deleted).
const modelDeletedDisabledReason = "deleted_via_api"

// modelDeleteDB is deleteModel's transaction + audit surface (nil ⇒ h.db).
// Handler.db is a concrete *pgxpool.Pool, so pgxmock cannot be injected
// without this narrow face; same pattern as usersDB / keyCreateDB.
type modelDeleteDB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func (h *Handler) modelDeleteQuerier() modelDeleteDB {
	if h.modelDeleteOverride != nil {
		return h.modelDeleteOverride
	}
	if h.db == nil {
		return nil
	}
	return h.db
}

// deleteModel soft-deletes a canonical model (DELETE /api/models/:id).
//
// models_canonical has no deleted_at column; delete = status='disabled' +
// disabled_reason='deleted_via_api'. Aliases/offers are intentionally left
// untouched: routing reads already exclude disabled canonicals, and
// PATCH {"status":"active"} restores routing (and clears the sentinel).
//
// Idempotent: a row already carrying the delete sentinel returns 200
// "already deleted" without UPDATE, cache invalidation or a second audit row.
// A row disabled via PATCH (empty/other disabled_reason) is NOT "already
// deleted": it still gets the UPDATE + model.deleted audit.
//
// Narrower than deleteProvider: canonical rows have no credentials/sticky
// bindings, so the only post-commit cleanup is the candidate-cache
// invalidation (alias resolution results live in the same candCache).
func (h *Handler) deleteModel(w http.ResponseWriter, r *http.Request, id int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	db := h.modelDeleteQuerier()
	if db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		writeInternalErr(w, "begin delete model failed", err)
		return
	}
	defer func() {
		if rbErr := tx.Rollback(ctx); rbErr != nil && !strings.Contains(rbErr.Error(), "tx is closed") {
			slog.Warn("deleteModel rollback failed", "model_id", id, "error", rbErr)
		}
	}()

	var currentStatus, currentReason string
	err = tx.QueryRow(ctx, `
		SELECT status, COALESCE(disabled_reason, '')
		FROM models_canonical
		WHERE id = $1
		FOR UPDATE
	`, id).Scan(&currentStatus, &currentReason)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "model not found", nil)
		} else {
			writeInternalErr(w, "load model failed", err)
		}
		return
	}

	if currentStatus == "disabled" && currentReason == modelDeletedDisabledReason {
		if err := tx.Commit(ctx); err != nil {
			slog.Warn("deleteModel commit (already deleted) failed", "model_id", id, "error", err)
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"message":         "already deleted",
			"model_id":        id,
			"status":          currentStatus,
			"disabled_reason": modelDeletedDisabledReason,
		})
		return
	}

	now := time.Now().UTC()
	tag, err := tx.Exec(ctx, `
		UPDATE models_canonical
		SET status = 'disabled',
		    disabled_reason = $1,
		    updated_at = $2
		WHERE id = $3
	`, modelDeletedDisabledReason, now, id)
	if err != nil {
		writeInternalWriteErr(w, "delete model failed", err)
		return
	}
	if tag.RowsAffected() != 1 {
		writeInternalErr(w, "delete model affected unexpected row count", fmt.Errorf("rows affected = %d", tag.RowsAffected()))
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "commit delete model failed", err)
		return
	}

	// 候选缓存（含别名解析结果）必须失效：主候选/别名 SQL 均按
	// COALESCE(mc.status,'active') 过滤，否则 TTL 内仍会路由已删模型。
	// 只在提交成功后失效，且幂等分支（already deleted）不调用。
	provider.InvalidateAllCandidateCache()

	previousReason := any(nil)
	if currentReason != "" {
		previousReason = currentReason
	}
	h.writeAuditLogTo(db, r, "model.deleted", "model", id, map[string]any{
		"soft_deleted":             true,
		"previous_status":          currentStatus,
		"previous_disabled_reason": previousReason,
		"disabled_reason":          modelDeletedDisabledReason,
		"updated_at":               now,
	})

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"message":         "deleted",
		"model_id":        id,
		"status":          "disabled",
		"disabled_reason": modelDeletedDisabledReason,
		"updated_at":      now,
	})
}

// errFoldedConflict marks a 23505 on models_canonical — with 735 active this
// is the folded-name unique index rejecting a re-enable/rename that collides
// with an already-active canonical twin.
var errFoldedConflict = errors.New("folded canonical name conflict")

func (h *Handler) writeUpdateModelError(w http.ResponseWriter, err error) {
	if errors.Is(err, errFoldedConflict) {
		respPkg.WriteJSONError(w, http.StatusConflict, "duplicate canonical model: active folded-name conflict (see uq_models_canonical_active_folded_name)", nil)
		return
	}
	slog.Error("admin updateModel exec failed", "error", err)
	respPkg.WriteJSONError(w, http.StatusInternalServerError, "update failed", nil)
}

func parseModelTags(raw string) []string { //nolint:unused
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return []string{}
	}
	var tags []string
	if err := json.Unmarshal([]byte(raw), &tags); err == nil {
		return tags
	}
	return []string{}
}

var knownFamilyMetadata = map[string]struct {
	DisplayName string
	Vendor      string
}{
	"openai-gpt":       {"OpenAI GPT", "OpenAI"},
	"anthropic-claude": {"Anthropic Claude", "Anthropic"},
	"google-gemini":    {"Google Gemini", "Google"},
	"deepseek":         {"DeepSeek", "DeepSeek"},
	"qwen":             {"Qwen (通义千问)", "Alibaba"},
	"doubao":           {"Doubao (豆包)", "ByteDance"},
	"zhipu-glm":        {"Zhipu GLM", "Zhipu AI"},
	"meta-llama":       {"Meta Llama", "Meta"},
	"minimax":          {"MiniMax", "MiniMax"},
	"xiaomi-mimo":      {"Xiaomi MiMo", "小米"},
}

func familyDisplayAndVendor(familyID string) (string, string) {
	if familyID == "" {
		return "", ""
	}
	if m, ok := knownFamilyMetadata[familyID]; ok {
		return m.DisplayName, catalog.ResolveVendor("", familyID, m.Vendor)
	}
	display, vendor := catalog.FamilyDisplayAndVendor(familyID)
	if display == "" {
		display = familyID
	}
	return display, vendor
}

func titleWord(s string) string { //nolint:unused
	if s == "" {
		return s
	}
	upper := strings.ToUpper(s[:1])
	if len(s) == 1 {
		return upper
	}
	return upper + s[1:]
}

func (h *Handler) listModelFamilies(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	type family struct {
		ID          string  `json:"id"`
		DisplayName string  `json:"display_name"`
		Vendor      string  `json:"vendor"`
		Status      string  `json:"status"`
		Source      string  `json:"source"`
		Notes       *string `json:"notes"`
		ModelCount  int     `json:"model_count"`
	}
	items := make(map[string]*family)

	rows, err := h.db.Query(ctx, `
		SELECT mf.id, mf.display_name, COALESCE(mf.vendor,''),
		       COALESCE(mf.status,'active'), COALESCE(mf.source,'registered'),
		       mf.notes,
		       COUNT(DISTINCT mc.id) AS model_count
		FROM model_families mf
		LEFT JOIN models_canonical mc ON mc.family = mf.id
		GROUP BY mf.id, mf.display_name, mf.vendor, mf.status, mf.source, mf.notes
		ORDER BY mf.status, mf.display_name
	`)
	if err != nil {
		slog.Error("listModelFamilies query failed", "error", err)
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	for rows.Next() {
		var f family
		if err := rows.Scan(&f.ID, &f.DisplayName, &f.Vendor, &f.Status, &f.Source, &f.Notes, &f.ModelCount); err != nil {
			warnRowSkip("models.listFamilies", err)
			continue
		}
		if strings.TrimSpace(f.Vendor) == "" {
			_, f.Vendor = familyDisplayAndVendor(f.ID)
		}
		items[f.ID] = &f
	}
	// 主 family 列表被截断会让前端展示"就这些 family"，无法与真实全集区分。
	if writeAggRowsErr(w, r.Context(), "models.listFamilies", rows.Err()) {
		return
	}
	rows.Close()

	derivedRows, err := h.db.Query(ctx, `
		SELECT mc.family AS id, COUNT(mc.id) AS model_count
		FROM models_canonical mc
		LEFT JOIN model_families mf ON mf.id = mc.family
		WHERE mc.family IS NOT NULL
		  AND mc.family <> ''
		  AND mf.id IS NULL
		GROUP BY mc.family
	`)
	if err != nil {
		slog.Warn("listModelFamilies derived query failed", "error", err)
	} else {
		for derivedRows.Next() {
			var id string
			var modelCount int
			if err := derivedRows.Scan(&id, &modelCount); err != nil {
				warnRowSkip("models.listFamilies.derived", err)
				continue
			}
			display, vendor := familyDisplayAndVendor(id)
			if display == "" {
				display = id
			}
			items[id] = &family{
				ID:          id,
				DisplayName: display,
				Vendor:      vendor,
				Status:      "active",
				Source:      "derived",
				Notes:       nil,
				ModelCount:  modelCount,
			}
		}
		// 孤儿 family 是附加面板（查询失败只 warn）：迭代中断同口径降级。
		if rerr := derivedRows.Err(); rerr != nil {
			slog.Warn("listModelFamilies derived iteration aborted; orphan families incomplete", "error", rerr)
		}
		derivedRows.Close()
	}

	list := make([]*family, 0, len(items))
	for _, v := range items {
		list = append(list, v)
	}
	sort.Slice(list, func(i, j int) bool {
		si, sj := list[i].Status, list[j].Status
		if si != sj {
			return si < sj
		}
		di, dj := list[i].DisplayName, list[j].DisplayName
		if di == "" {
			di = list[i].ID
		}
		if dj == "" {
			dj = list[j].ID
		}
		return di < dj
	})
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (h *Handler) getTagMatrix(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	tagParam := r.URL.Query()["tag"]
	params := []any{"active", "active"}
	whereExtra := ""
	if len(tagParam) > 0 {
		whereExtra = " AND mc.tags @> $3::jsonb"
		params = append(params, tagParam[0])
	}

	query := `SELECT mc.canonical_name, COALESCE(mc.tags,'[]'::jsonb),
	                 p.id, COALESCE(p.display_name,''), COUNT(DISTINCT mo.id) AS offer_count
	          FROM models_canonical mc
		          JOIN model_aliases ma ON ma.canonical_id = mc.id
		          -- 2026-07-14: standardized_name and model_aliases.raw_name are
		          -- both persisted lowercase; compare directly.
		          JOIN model_offers mo ON mo.standardized_name = ma.raw_name
	          JOIN credentials c ON c.id = mo.credential_id
	          JOIN providers p ON p.id = c.provider_id
	          WHERE mo.available = TRUE AND c.status = 'active' AND p.enabled = TRUE
	            AND mc.status = $1 AND ma.status = 'active'` + whereExtra + `
	          GROUP BY mc.canonical_name, mc.tags, p.id, p.display_name
	          ORDER BY mc.canonical_name, p.display_name`

	rows, err := h.db.Query(ctx, query, params...)
	if err != nil {
		slog.Warn("tag matrix query failed", "error", err)
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": []any{}, "error": err.Error()})
		return
	}
	defer rows.Close()

	type providerInfo struct {
		ProviderID   int    `json:"provider_id"`
		ProviderName string `json:"provider_name"`
		OfferCount   int    `json:"offer_count"`
	}
	type matrixEntry struct {
		CanonicalName string          `json:"canonical_name"`
		Tags          json.RawMessage `json:"tags"`
		Providers     []providerInfo  `json:"providers"`
	}
	matrix := make(map[string]*matrixEntry)

	for rows.Next() {
		var cn string
		var tagsJSON []byte
		var pid int
		var pname string
		var offers int
		if err := rows.Scan(&cn, &tagsJSON, &pid, &pname, &offers); err != nil {
			warnRowSkip("models.tagMatrix", err)
			continue
		}
		if _, ok := matrix[cn]; !ok {
			matrix[cn] = &matrixEntry{CanonicalName: cn, Tags: tagsJSON}
		}
		matrix[cn].Providers = append(matrix[cn].Providers, providerInfo{
			ProviderID: pid, ProviderName: pname, OfferCount: offers,
		})
	}
	// 矩阵按 canonical 聚合：截断会让某个模型的 provider 覆盖面静默变小
	// （看起来像"就这几个 provider 提供该模型"）。
	if writeAggRowsErr(w, r.Context(), "models.tagMatrix", rows.Err()) {
		return
	}

	items := make([]*matrixEntry, 0, len(matrix))
	for _, v := range matrix {
		items = append(items, v)
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"items":      items,
		"total":      len(items),
		"by_tag":     tagParam != nil,
		"filter_tag": tagParam,
	})
}

func (h *Handler) getDiscoverStatus(w http.ResponseWriter, r *http.Request) {
	if h.discSvc != nil {
		status := h.discSvc.Status()
		respPkg.WriteJSON(w, http.StatusOK, status)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"status": "idle", "last_run": nil})
}

func (h *Handler) triggerDiscover(w http.ResponseWriter, r *http.Request) {
	if h.discSvc == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "discovery service not available", nil)
		return
	}
	go func() {
		ctx, cancel := runctx.DetachedTimeout(r.Context(), 30*time.Second)
		defer cancel()
		_ = h.discSvc.RunOnce(ctx, 0)
	}()
	respPkg.WriteJSON(w, http.StatusAccepted, map[string]string{"status": "started"})
}

func (h *Handler) handleModelAliases(w http.ResponseWriter, r *http.Request, modelID int) {
	var req struct {
		RawName      string  `json:"raw_name"`
		Quantization *string `json:"quantization"`
		Surface      *string `json:"surface"`
		Notes        *string `json:"notes"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	if req.RawName == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "raw_name required", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var exists int
	//nolint:errcheck // best-effort exec, non-critical
	h.db.QueryRow(ctx, `SELECT 1 FROM models_canonical WHERE id = $1`, modelID).Scan(&exists)

	quantization := ""
	if req.Quantization != nil {
		quantization = *req.Quantization
	}
	surface := ""
	if req.Surface != nil {
		surface = *req.Surface
	}
	notes := ""
	if req.Notes != nil {
		notes = *req.Notes
	}

	var aliasID int
	err := h.db.QueryRow(ctx, aliasUpsertSQL, modelID, req.RawName, quantization, surface, notes, nil).Scan(&aliasID)
	if err != nil {
		writeInternalWriteErr(w, "create alias failed", err)
		return
	}
	if _, err := h.db.Exec(ctx, aliasDemoteCompetitorsSQL, req.RawName, modelID); err != nil {
		writeInternalWriteErr(w, "demote competing aliases failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusCreated, map[string]any{
		"id":           aliasID,
		"canonical_id": modelID,
		"raw_name":     req.RawName,
		"quantization": quantization,
		"surface":      surface,
		"status":       "active",
		"notes":        notes,
	})
}

func (h *Handler) createAliasesBulk(w http.ResponseWriter, r *http.Request, modelID int) {
	var req struct {
		RawNames       []string `json:"raw_names"`
		Notes          *string  `json:"notes"`
		ClientProfiles []string `json:"client_profiles"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	notes := "bulk import"
	if req.Notes != nil {
		notes = *req.Notes
	}

	var created []map[string]any
	for _, name := range req.RawNames {
		if name == "" {
			continue
		}
		var aliasID int
		err := h.db.QueryRow(ctx, aliasUpsertSQL, modelID, name, nil, nil, notes, req.ClientProfiles).Scan(&aliasID)
		if err != nil {
			continue
		}
		//nolint:errcheck // best-effort demote; the upsert already succeeded
		h.db.Exec(ctx, aliasDemoteCompetitorsSQL, name, modelID)
		created = append(created, map[string]any{
			"id":              aliasID,
			"canonical_id":    modelID,
			"raw_name":        name,
			"status":          "active",
			"client_profiles": req.ClientProfiles,
			"notes":           notes,
		})
	}
	respPkg.WriteJSON(w, http.StatusCreated, map[string]any{
		"created": created,
		"count":   len(created),
	})
}

func (h *Handler) handleAliasSubPath(w http.ResponseWriter, r *http.Request, modelID int, remaining string) {
	if r.Method != http.MethodPatch {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	aliasID, err := strconv.Atoi(remaining)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid alias id", nil)
		return
	}
	h.patchAlias(w, r, modelID, aliasID)
}

func (h *Handler) patchAlias(w http.ResponseWriter, r *http.Request, canonicalID, aliasID int) {
	var req struct {
		Quantization *string `json:"quantization"`
		Surface      *string `json:"surface"`
		Status       *string `json:"status"`
		Notes        *string `json:"notes"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var id, cid int
	var rawName, quant, surf, status, notes string
	err := h.db.QueryRow(ctx, `
		UPDATE model_aliases SET updated_at = NOW(),
		       quantization = COALESCE($1, quantization),
		       surface = COALESCE($2, surface),
		       status = COALESCE($3, status),
		       notes = COALESCE($4, notes)
		WHERE id = $5 AND canonical_id = $6
		RETURNING id, canonical_id, raw_name, COALESCE(quantization,''), COALESCE(surface,''), status, COALESCE(notes,'')
	`, req.Quantization, req.Surface, req.Status, req.Notes, aliasID, canonicalID).Scan(&id, &cid, &rawName, &quant, &surf, &status, &notes)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "alias not found", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"id": id, "canonical_id": cid, "raw_name": rawName,
		"quantization": quant, "surface": surf, "status": status, "notes": notes,
	})
}

func (h *Handler) updateModelTags(w http.ResponseWriter, r *http.Request, id int) {
	var req struct {
		Tags []string `json:"tags"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	// Full-replacement endpoint: an absent/null tags field binds a nil
	// []string and would NULL the column. Require the field explicitly —
	// a genuine clear is [] (or POST tags/reset).
	if req.Tags == nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tags field is required (use [] to clear)", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// tags is TEXT[] (models_canonical): bind a []string, not the raw JSON
	// bytes. The previous json.RawMessage binding sent a bytea into a text[]
	// column, the UPDATE failed on the type mismatch, and the swallowed
	// error (nolint:errcheck) still returned 200 "updated" — every write
	// silently no-oped (2026-09-14 auto-matching audit O1′-b discovery).
	res, err := h.db.Exec(ctx,
		`UPDATE models_canonical SET tags = $1, tags_updated_at = NOW() WHERE id = $2`,
		req.Tags, id)
	if err != nil {
		slog.Warn("updateModelTags: exec failed", "id", id, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "update failed", nil)
		return
	}
	if res.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "model not found", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"message": "updated"})
}

func (h *Handler) resetModelTags(w http.ResponseWriter, r *http.Request, id int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// Same TEXT[] binding discipline as updateModelTags: the previous
	// `'[]'::jsonb` literal could not assign into a text[] column either.
	res, err := h.db.Exec(ctx,
		`UPDATE models_canonical SET tags = '{}', tags_updated_at = NOW() WHERE id = $1`, id)
	if err != nil {
		slog.Warn("resetModelTags: exec failed", "id", id, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "reset failed", nil)
		return
	}
	if res.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "model not found", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"message": "reset"})
}
