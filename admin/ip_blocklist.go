package admin

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/jsonbody"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/security/ipblocklist"
)

func (h *Handler) handleIPBlocklistCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.handleIPBlocklistList(w, r)
	case http.MethodPost:
		h.handleIPBlocklistCreate(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) handleIPBlocklistList(w http.ResponseWriter, r *http.Request) {
	if h.ipBlocklist == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "ip blocklist not configured", nil)
		return
	}
	scope := r.URL.Query().Get("scope")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	items, total, err := h.ipBlocklist.Store.List(r.Context(), scope, limit, offset)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (h *Handler) handleIPBlocklistCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.ipBlocklist == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "ip blocklist not configured", nil)
		return
	}
	var req struct {
		IPOrCIDR  string     `json:"ip_or_cidr"`
		Reason    string     `json:"reason"`
		Scope     string     `json:"scope"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := jsonbody.DecodeRequest(r, &req, 1<<16, true); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	actor := "system"
	if auth := GetAuthContext(r); auth != nil && auth.Username != "" {
		actor = auth.Username
	}
	entry, err := h.ipBlocklist.Store.Create(r.Context(), ipblocklist.CreateInput{
		IPOrCIDR:  req.IPOrCIDR,
		Reason:    req.Reason,
		Scope:     req.Scope,
		Source:    ipblocklist.SourceManual,
		ExpiresAt: req.ExpiresAt,
		CreatedBy: actor,
	})
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	h.ipBlocklist.AfterMutation(r.Context(), entry.Scope)
	respPkg.WriteJSON(w, http.StatusCreated, entry)
}

func (h *Handler) handleIPBlocklistItem(w http.ResponseWriter, r *http.Request) {
	if h.ipBlocklist == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "ip blocklist not configured", nil)
		return
	}
	idStr := strings.TrimPrefix(r.URL.Path, "/api/admin/security/ip-blocklist/")
	idStr = strings.Trim(idStr, "/")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid id", nil)
		return
	}
	switch r.Method {
	case http.MethodPatch:
		h.patchIPBlocklist(w, r, id)
	case http.MethodDelete:
		h.deleteIPBlocklist(w, r, id)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) patchIPBlocklist(w http.ResponseWriter, r *http.Request, id int64) {
	var req struct {
		Reason    *string    `json:"reason"`
		Enabled   *bool      `json:"enabled"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := jsonbody.DecodeRequest(r, &req, 1<<16, true); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json", nil)
		return
	}
	entry, err := h.ipBlocklist.Store.Update(r.Context(), id, ipblocklist.UpdateInput{
		Reason: req.Reason, Enabled: req.Enabled, ExpiresAt: req.ExpiresAt,
	})
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	h.ipBlocklist.AfterMutation(r.Context(), entry.Scope)
	respPkg.WriteJSON(w, http.StatusOK, entry)
}

func (h *Handler) deleteIPBlocklist(w http.ResponseWriter, r *http.Request, id int64) {
	cur, err := h.ipBlocklist.Store.Get(r.Context(), id)
	if err != nil {
		// PgxStore.Get 透传 pgx 错误（R35-N1）：连接故障此前一并吞成 404。
		writeLookupErr(w, "not found", err)
		return
	}
	if err := h.ipBlocklist.Store.Delete(r.Context(), id); err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	h.ipBlocklist.AfterMutation(r.Context(), cur.Scope)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleIPBlocklistReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.ipBlocklist == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "ip blocklist not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := h.ipBlocklist.Warmup(ctx); err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"status": "reloaded"})
}
