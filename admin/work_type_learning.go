package admin

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

func (h *WorkTypeHandlers) handleRouteLearning(w http.ResponseWriter, r *http.Request, key string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()

	switch r.Method {
	case http.MethodGet:
		preview, err := autoroute.PreviewWorkTypeLearning(ctx, h.db, key)
		if err != nil {
			writeWorkTypeLearningError(w, r, err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, preview)
	case http.MethodPut:
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		if err := readJSONRequired(r, &input); err != nil || input.Enabled == nil {
			writeJSONErrCtx(w, r, http.StatusBadRequest, "admin_invalid_json")
			return
		}
		actor := ""
		if auth := GetAuthContext(r); auth != nil {
			actor = auth.Username
		}
		if err := autoroute.SetWorkTypeLearningEnabled(ctx, h.db, key, *input.Enabled, actor); err != nil {
			writeWorkTypeLearningError(w, r, err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]bool{"enabled": *input.Enabled})
	default:
		writeJSONErrCtx(w, r, http.StatusMethodNotAllowed, "admin_method_not_allowed")
	}
}

func writeWorkTypeLearningError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONErrCtx(w, r, http.StatusNotFound, "admin_work_type_not_found")
		return
	}
	writeAutoRouteInternalErr(w, err)
}
