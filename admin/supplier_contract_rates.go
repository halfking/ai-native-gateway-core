package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/kaixuan/llm-gateway-go/domains/reconciliation"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

func (h *Handler) handleSupplierContractRates(w http.ResponseWriter, r *http.Request) {
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "supplier contract rates require platform access", nil)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), usageAggregateTimeout)
	defer cancel()
	if r.Method == http.MethodGet {
		h.listSupplierContractRates(ctx, w, r)
		return
	}
	var input reconciliation.SupplierRateInput
	if err := readJSONRequired(r, &input); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid supplier rate JSON", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	out, err := reconciliation.ImportSupplierRate(ctx, h.db, input, platformEvidenceActor(r))
	switch {
	case errors.Is(err, reconciliation.ErrInvalidSupplierRate):
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
	case errors.Is(err, reconciliation.ErrSupplierRateConflict):
		respPkg.WriteJSONError(w, http.StatusConflict, err.Error(), nil)
	case err != nil:
		slog.ErrorContext(ctx, "supplier contract rate import failed", "provider_id", input.ProviderID, "error", err)
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "supplier rate import unavailable", nil)
	case out.Created:
		respPkg.WriteJSON(w, http.StatusCreated, out)
	default:
		respPkg.WriteJSON(w, http.StatusOK, out)
	}
}

func (h *Handler) listSupplierContractRates(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query()
	provider, providerErr := strconv.ParseInt(p.Get("provider_id"), 10, 64)
	credential, credentialErr := strconv.ParseInt(p.Get("credential_id"), 10, 64)
	model := p.Get("model")
	limit, offset := 100, 0
	if p.Has("limit") {
		limit, _ = strconv.Atoi(p.Get("limit"))
	}
	if p.Has("offset") {
		var err error
		offset, err = strconv.Atoi(p.Get("offset"))
		if err != nil {
			offset = -1
		}
	}
	if providerErr != nil || credentialErr != nil || provider <= 0 || credential <= 0 || model == "" || limit < 1 || limit > 500 || offset < 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "positive provider_id, credential_id, model and valid paging are required", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	items, err := reconciliation.ListSupplierRates(ctx, h.db, provider, credential, model, limit, offset)
	if errors.Is(err, reconciliation.ErrInvalidSupplierRate) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
	} else if err != nil {
		slog.ErrorContext(ctx, "supplier contract rate list failed", "provider_id", provider, "error", err)
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "supplier rate list unavailable", nil)
	} else {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit, "offset": offset})
	}
}
