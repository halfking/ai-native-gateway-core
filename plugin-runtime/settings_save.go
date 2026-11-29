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
// maxSettingsBodyBytes 插件设置保存的请求体上限（12h 审计轮 D-12）。
//
// ★ 依据：插件设置是「配置」而不是「数据」——正常体积在 KB 级；1 MiB 已经
//
//	宽松到能装下任何合理配置，同时把「一个超大 JSON 吃满内存」的面关掉。
const maxSettingsBodyBytes = 1 << 20 // 1 MiB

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
		// ★ 12h 审计轮 D-12（子项）：请求体**无上限**。
		//   D-1 把该路由挂上后，这个端点**首次对外可达** ⇒ 无上限的请求体
		//   变成最容易被外部触发的点（一个超大 JSON 就能让网关吃满内存）。
		//   ★ 只加「体量上限」这一半 —— 「是否允许未知顶层字段」是**对外
		//   兼容策略**（属 owner 决策，本轮不动）。
		r.Body = http.MaxBytesReader(w, r.Body, maxSettingsBodyBytes)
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
