package pluginruntime

import (
	"encoding/json"
	"net/http"
	"strings"
)

// SettingsSaver wires the settings save path to the gateway's reconciler.
// main.go provides the impl; the handler stays plugin-runtime-side so the
// read (settings_api.go) and write endpoints live together.
type SettingsSaver interface {
	// SaveAndReconcile validates config against the plugin's effective schema,
	// writes the plugins.yml row, and re-reconciles. Returns HTTP status + message.
	SaveAndReconcile(pluginID string, config map[string]any) (int, string)
}

// SettingsSaveHandler exposes PUT /api/v1/plugins/{id}/settings — schema-
// validated write-back to plugins.yml + reconcile trigger. Mounted behind the
// same admin auth as the read side (settings_api.go).
//
// Apply semantics: the write refreshes the in-process desired state, but
// Reconcile skips re-apply for already-Active plugins (reconcile.go), so a
// running plugin picks up new config on its next restart/re-mount — no
// surprise restarts from a settings save.
func SettingsSaveHandler(saver SettingsSaver) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/plugins/")
		id = strings.TrimSuffix(id, "/settings")
		id = strings.Trim(id, "/")
		if id == "" || strings.Contains(id, "/") {
			http.Error(w, "plugin id required", http.StatusBadRequest)
			return
		}
		var body struct {
			Config map[string]any `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if body.Config == nil {
			http.Error(w, "config required", http.StatusBadRequest)
			return
		}
		status, msg := saver.SaveAndReconcile(id, body.Config)
		if status != http.StatusOK {
			http.Error(w, msg, status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plugin_id": id,
			"config":    body.Config,
			"message":   msg,
		})
	})
}
