package admin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/internal/omnifree"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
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

func (h *Handler) handleRegisteredFreeProbe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider string `json:"provider_code"`
		Model    string `json:"model_id"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || body.Provider == "" || body.Model == "" {
		respPkg.WriteJSONError(w, 400, "invalid free model", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	fail := func() { respPkg.WriteJSONError(w, 503, "free probe unavailable", nil) }
	if h.db == nil {
		fail()
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback(ctx)
	tenant := GetTenantID(r)
	if _, err = tx.Exec(ctx, "SELECT set_config('app.current_tenant', $1, true)", tenant); err != nil {
		fail()
		return
	}
	var base, protocol, kind, outbound string
	var secret []byte
	err = tx.QueryRow(ctx, omnifree.RegisteredProbeSQL, tenant, body.Provider, body.Model).Scan(&base, &protocol, &kind, &secret, &outbound)
	if errors.Is(err, pgx.ErrNoRows) {
		respPkg.WriteJSONError(w, 404, "free model unavailable", nil)
		return
	}
	if err != nil || tx.Commit(ctx) != nil {
		fail()
		return
	}
	protocol, _ = providercatalog.NormalizeProviderProtocol(protocol)
	switch protocol {
	case providercatalog.ProtocolOpenAICompletions, providercatalog.ProtocolOpenAIResponses, providercatalog.ProtocolAnthropicMessages:
	default:
		respPkg.WriteJSON(w, 200, map[string]any{"ok": false, "status": 0, "latency_ms": 0, "unsupported": true})
		return
	}
	key, err := h.decryptCredStrForProviderKind(string(secret), kind)
	if err != nil {
		fail()
		return
	}
	url, probe := credentialProbeDispatch(protocol, base)
	start := time.Now()
	result, err := probe(ctx, url, key, outbound)
	status := 0
	if err == nil && result != nil {
		status = result.statusCode
	}
	respPkg.WriteJSON(w, 200, map[string]any{"ok": err == nil && result != nil && result.validCompletion, "latency_ms": time.Since(start).Milliseconds(), "status": status})
}
