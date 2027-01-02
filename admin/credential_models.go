package admin

// credential_models.go — per-credential model list / clear / create / refresh.
// Shared DTO + SQL live in credential_models_dto.go.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/discovery"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/modelcatalog"
	"github.com/kaixuan/llm-gateway-go/modelname"
	"github.com/kaixuan/llm-gateway-go/provider"
)

func (h *Handler) assertCredentialBelongs(ctx context.Context, providerID, credentialID int) error {
	var n int
	// R35-N1：err 原样上抛（含 ErrNoRows），由调用方 writeLookupErr 分类
	// ——此前这里把连接故障/缺表一并吞成 "credential not found"。
	return h.db.QueryRow(ctx, `
		SELECT 1 FROM credentials WHERE id = $1 AND provider_id = $2
	`, credentialID, providerID).Scan(&n)
}

func (h *Handler) handleCredentialModels(w http.ResponseWriter, r *http.Request, providerID, credentialID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	if err := h.assertCredentialBelongs(ctx, providerID, credentialID); err != nil {
		writeLookupErr(w, "credential not found", err)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.listCredentialModels(w, ctx, credentialID)
	case http.MethodPost:
		h.createCredentialModel(w, r, ctx, credentialID)
	case http.MethodDelete:
		h.clearCredentialModels(w, r, ctx, credentialID)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) listCredentialModels(w http.ResponseWriter, ctx context.Context, credentialID int) {
	serveListCredentialModels(w, ctx, h.db, credentialID)
}

// serveListCredentialModels is the offerQuerier seam of the credential-scoped
// model list, mirroring serveGetProviderModels — same pgxmock testability
// pattern as provider_offer_force_recover.go.
func serveListCredentialModels(w http.ResponseWriter, ctx context.Context, db offerQuerier, credentialID int) {
	rows, err := db.Query(ctx, offerListSQLFor(ctx, db)+`
		WHERE mo.credential_id = $1
		ORDER BY mo.raw_model_name
	`, credentialID)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	offers := make([]modelOfferDTO, 0)
	for rows.Next() {
		o, scanErr := scanModelOfferDTO(rows.Scan)
		if scanErr != nil {
			slog.Warn("listCredentialModels scan failed", "error", scanErr)
			continue
		}
		offers = append(offers, o)
	}
	// 2026-09-11 audit: surface mid-iteration failures instead of returning a
	// silently truncated list (same guard as getProviderModels).
	if err := rows.Err(); err != nil {
		writeInternalErr(w, "scan failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, offers)
}

func (h *Handler) clearCredentialModels(w http.ResponseWriter, r *http.Request, ctx context.Context, credentialID int) {
	includeProtected := queryString(r, "include_protected") == "1" ||
		strings.EqualFold(queryString(r, "include_protected"), "true")

	deleted, err := modelcatalog.ClearCredentialBindings(ctx, h.db, credentialID, includeProtected)
	if err != nil {
		writeInternalWriteErr(w, "clear failed", err)
		return
	}
	var protectedKept int
	_ = h.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM credential_model_bindings
		WHERE credential_id = $1 AND admin_protected = TRUE
	`, credentialID).Scan(&protectedKept)
	InvalidateAvailableModelsCache()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"message":           "ok",
		"deleted":           int(deleted),
		"include_protected": includeProtected,
		"protected_kept":    protectedKept,
	})
}

func (h *Handler) createCredentialModel(w http.ResponseWriter, r *http.Request, ctx context.Context, credentialID int) {
	var req createCredentialModelReq
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	raw := strings.TrimSpace(req.RawModelName)
	if raw == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "raw_model_name required", nil)
		return
	}

	stdName := modelname.NormalizeRouteKey(raw)
	if req.StandardizedName != nil && strings.TrimSpace(*req.StandardizedName) != "" {
		stdName = modelname.NormalizeRouteKey(strings.TrimSpace(*req.StandardizedName))
	}

	// ★ 2026-12-30 W4 ★ 非法 canonical_status 在 EnsureCanonicalAndAliases 之前
	// 早返回 400 ⇒ 不写 canonical/别名/offer，也不触发候选缓存失效。
	if err := validateCanonicalStatusPatch(req.CanonicalStatus); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest,
			"invalid canonical_status: must be one of active/disabled/deprecated/hidden", nil)
		return
	}

	canonicalID := req.CanonicalID
	if canonicalID == nil {
		id, _, err := discovery.EnsureCanonicalAndAliases(ctx, h.refreshDB(), stdName, "manual")
		if err != nil {
			writeInternalWriteErr(w, "ensure canonical failed", err)
			return
		}
		canonicalID = &id
	} else {
		var exists int
		if err := h.db.QueryRow(ctx, `SELECT 1 FROM models_canonical WHERE id = $1`, *canonicalID).Scan(&exists); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "canonical model not found", nil)
			return
		}
	}

	if err := h.patchCanonicalCaps(ctx, *canonicalID, req); err != nil {
		if errors.Is(err, errInvalidCanonicalStatus) {
			respPkg.WriteJSONError(w, http.StatusBadRequest,
				"invalid canonical_status: must be one of active/disabled/deprecated/hidden", nil)
			return
		}
		writeInternalWriteErr(w, "update canonical caps failed", err)
		return
	}

	available := true
	if req.Available != nil {
		available = *req.Available
	}
	var outbound *string
	if req.OutboundModelName != nil {
		v := strings.TrimSpace(*req.OutboundModelName)
		if v != "" {
			outbound = &v
		}
	}

	bindingID, err := modelcatalog.InsertManualCredentialModel(ctx, h.refreshDB(), modelcatalog.ManualInsertParams{
		CredentialID:      credentialID,
		RawName:           raw,
		CanonicalRawName:  modelname.CanonicalizeClientModel(raw),
		StandardizedName:  stdName,
		CanonicalID:       canonicalID,
		OutboundModelName: outbound,
		Available:         available,
		ContextWindow:     req.ContextWindow,
	})
	if err != nil {
		writeInternalWriteErr(w, "clear credential bindings failed", err)
		return
	}

	InvalidateAvailableModelsCache()
	// ★ 2026-12-30 W4 ★ 本处理器经 EnsureCanonicalAndAliases 写 canonical
	// （含 modality）/别名（canonicalID 为 nil 时）、经 patchCanonicalCaps 写
	// caps、经 InsertManualCredentialModel 写 offer ⇒ 无论请求是否携带
	// modality/canonical_status，新建/变更的行都会影响候选查询；成功返回前
	// 统一整库失效一次（patchCanonicalCaps 内分支失效可能因请求不带这两个
	// 字段而未触发；InvalidateAvailableModelsCache 只清管理面目录缓存，不
	// 清 provider 候选缓存）。
	provider.InvalidateAllCandidateCache()
	respPkg.WriteJSON(w, http.StatusCreated, map[string]any{
		"id":             bindingID,
		"credential_id":  credentialID,
		"raw_model_name": raw,
		"canonical_id":   canonicalID,
	})
}

// createProviderOffer handles POST /api/providers/{id}/models/ with
// credential_id in the body — forwards to the credential-scoped create path.
func (h *Handler) createProviderOffer(w http.ResponseWriter, r *http.Request, providerID int) {
	var peek struct {
		CredentialID *int `json:"credential_id"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	if err := json.Unmarshal(body, &peek); err != nil || peek.CredentialID == nil || *peek.CredentialID <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "credential_id required", nil)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := h.assertCredentialBelongs(ctx, providerID, *peek.CredentialID); err != nil {
		writeLookupErr(w, "credential not found", err)
		return
	}
	h.createCredentialModel(w, r, ctx, *peek.CredentialID)
}

func (h *Handler) refreshCredentialModels(w http.ResponseWriter, r *http.Request, providerID, credentialID int) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	if err := h.assertCredentialBelongs(ctx, providerID, credentialID); err != nil {
		writeLookupErr(w, "credential not found", err)
		return
	}

	target, err := h.loadCredentialRowLite(ctx, providerID, credentialID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}

	var protectedBefore int
	_ = h.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM credential_model_bindings
		WHERE credential_id = $1 AND admin_protected = TRUE
	`, credentialID).Scan(&protectedBefore)

	upserted, failed, uerr := h.discoverAndUpsertForCredential(ctx, target)

	var protectedAfter int
	_ = h.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM credential_model_bindings
		WHERE credential_id = $1 AND admin_protected = TRUE
	`, credentialID).Scan(&protectedAfter)

	InvalidateAvailableModelsCache()

	status := http.StatusOK
	msg := "ok"
	if uerr != nil && upserted == 0 {
		status = http.StatusBadGateway
		msg = uerr.Error()
	} else if uerr != nil {
		msg = "partial: " + uerr.Error()
	}

	respPkg.WriteJSON(w, status, map[string]any{
		"message":            msg,
		"models_upserted":    upserted,
		"models_failed":      failed,
		"skipped_protected":  protectedBefore,
		"protected_bindings": protectedAfter,
		"credential_id":      credentialID,
		"provider_id":        providerID,
	})
}
