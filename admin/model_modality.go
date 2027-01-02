package admin

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// validModalities is the canonical allow-list for models_canonical.modality.
// Mirrors the SQL CHECK constraint models_canonical_modality_check after
// migration 451 (2026-07-20) which added 'video':
//
//	CHECK (modality = ANY (ARRAY['text','vision','audio','video','multimodal','embedding']))
//
// Keep this in sync with sql/migrations/startup/451_models_canonical_modality_video.sql.
var validModalities = map[string]bool{
	"text":       true,
	"vision":     true,
	"audio":      true,
	"video":      true, // 2026-07-20: added to support video-capable models
	"multimodal": true,
	"embedding":  true,
}

// updateModelModality handles PATCH /api/models/:id/modality.
//
// Body: {"modality": "vision", "reason": "manual override"}
//
// Effect: Updates models_canonical.modality to the provided value (within
// the SQL CHECK allow-list) and records a structured audit log entry.
//
// Layer 3 of the modality-detection pipeline:
//
//	Layer 1 (modelname.InferModality): zero-cost rule-based seed.
//	Layer 2 (bg.ProbeModality):        lightweight upstream verification.
//	Layer 3 (this handler):             super_admin manual override.
//
// Use case: when rule inference + probe verification both misclassify a
// model (e.g. a new experimental model not in any pattern table), a
// super_admin can correct the modality manually.
func (h *Handler) updateModelModality(w http.ResponseWriter, r *http.Request, id int) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	// Write operations require super_admin (matches updateModel / tag handlers).
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	var req struct {
		Modality string `json:"modality"`
		Reason   string `json:"reason,omitempty"`
	}
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body: "+err.Error(), nil)
		return
	}
	if req.Modality == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "modality field required", nil)
		return
	}
	if !validModalities[req.Modality] {
		respPkg.WriteJSONError(w, http.StatusBadRequest,
			"invalid modality: must be one of text/vision/audio/video/multimodal/embedding", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Verify the model exists and capture the old modality for the audit trail.
	var oldModality string
	err := h.db.QueryRow(ctx,
		`SELECT COALESCE(modality, '') FROM models_canonical WHERE id = $1`, id).
		Scan(&oldModality)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "model not found: id="+strconv.Itoa(id), nil)
		return
	}

	// Update modality. RETURNING gives us the new value without a second round-trip.
	// R42（825 Layer 3 盖章）：manual 是迁移 825 定义的权威层，但此前
	// 无人写入 modality_source='manual'——所有守卫的 manual 臂空转，且
	// 手工设回 'text' 时 discovery 下一个 tick 按名字推断翻回。覆盖必须
	// 盖章；semantic/manual 的既有值同样由本端点显式覆盖（操作者行为）。
	var newModality string
	err = h.db.QueryRow(ctx,
		`UPDATE models_canonical
		 SET modality = $1, modality_source = 'manual', modality_verified_at = NULL
		 WHERE id = $2
		 RETURNING modality`, req.Modality, id).Scan(&newModality)
	if err != nil {
		slog.Error("update modality failed",
			"model_id", id,
			"requested_modality", req.Modality,
			"error", err)
		writeInternalWriteErr(w, "update failed", err)
		return
	}

	// ★ 2026-12-30 W4：modality 变更必须失效候选缓存 ★
	// 候选接受臂读 COALESCE(mc.modality,'text')（provider/modality_accept.go），
	// 且候选缓存键含请求模态（provider/client.go）⇒ 写完不失效 ⇒ TTL 内
	// 旧模态继续决定该模型能否入选（如 vision 改 text 后 vision 请求仍命中）。
	provider.InvalidateAllCandidateCache()

	// Structured audit log — surfaces in journald and correlates with any
	// downstream routing anomalies triggered by the change.
	slog.Info("modality override applied",
		"model_id", id,
		"old_modality", oldModality,
		"new_modality", newModality,
		"reason", req.Reason,
		"remote_addr", r.RemoteAddr)

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"id":           id,
		"modality":     newModality,
		"old_modality": oldModality,
		"reason":       req.Reason,
		"updated_at":   time.Now().UTC().Format(time.RFC3339),
	})
}
