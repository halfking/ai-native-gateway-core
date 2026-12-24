package admin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/omnifree"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

func (h *Handler) handleFreeMode(w http.ResponseWriter, r *http.Request) {
	const key = "omnifree.routing_mode"
	mode := settings.GetPlatformString(key, "standard")
	if r.Method == http.MethodPut {
		var body struct {
			Mode string `json:"mode"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || settings.FreeRoutingSpec().Validate(body.Mode) != nil {
			respPkg.WriteJSONError(w, 400, "invalid routing mode", nil)
			return
		}
		store, ok := h.dbSettingsStore()
		if !ok || settings.Global == nil {
			respPkg.WriteJSONError(w, 503, "settings unavailable", nil)
			return
		}
		old, err := store.Set(settings.ScopePlatform, key, body.Mode)
		if err != nil {
			respPkg.WriteJSONError(w, 500, "could not save routing mode", nil)
			return
		}
		mode = body.Mode
		user, role, ip := authIdentity(r)
		val, _ := json.Marshal(mode)
		settings.WriteAudit(r.Context(), h.db, settings.AuditEntry{SettingKey: key, Action: "update", OldValue: old, NewValue: val, OperatorUser: user, OperatorRole: role, ClientIP: ip})
	}
	respPkg.WriteJSON(w, 200, map[string]any{"mode": mode, "enabled": os.Getenv("OMNIFREE_ENABLED") == "true"})
}

type registeredFreeModel struct {
	Provider string `json:"provider_code"`
	Model    string `json:"model_id"`
	FreeType string `json:"free_type"`
	Tos      string `json:"tos_verdict"`
	Trains   *bool  `json:"trains_on_prompts"`
	Enabled  bool   `json:"enabled"`
}

func (h *Handler) handleRegisteredFreeModels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	fail := func() { respPkg.WriteJSONError(w, 503, "free catalog unavailable", nil) }
	if h.db == nil {
		fail()
		return
	}
	tenant := GetTenantID(r)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT set_config('app.current_tenant', $1, true)", tenant); err != nil {
		fail()
		return
	}
	rows, err := tx.Query(ctx, omnifree.RegisteredModelsSQL, tenant)
	if err != nil {
		fail()
		return
	}
	defer rows.Close()
	models := []registeredFreeModel{}
	for rows.Next() {
		var m registeredFreeModel
		if rows.Scan(&m.Provider, &m.Model, &m.FreeType, &m.Tos, &m.Trains, &m.Enabled) != nil {
			fail()
			return
		}
		models = append(models, m)
	}
	if rows.Err() != nil || tx.Commit(ctx) != nil {
		fail()
		return
	}
	respPkg.WriteJSON(w, 200, map[string]any{"models": models})
}
