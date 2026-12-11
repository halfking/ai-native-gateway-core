package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	pluginruntime "github.com/kaixuan/llm-gateway-go/plugin-runtime"
)

// ★ 2026-12-12 12h 审计轮：插件管理 API 契约回归测试。
//
// ★ 覆盖本轮发现的契约断裂：
// ★   D-3 列表/详情/导航的信封（前端读 data.success / data.data）
// ★   D-4 status 词表（前端要 available|disabled|error）
// ★   D-7 enabled 语义（以 plugins.yml 期望态为准 ⇒ 停用后不弹回、可再启用）
// ★   D-8 activate/deactivate 写盘后触发 reconcile（流程闭环）

// newPluginTestHandler 造一个带 registry 与 pluginsDir 的 handler。
func newPluginTestHandler(t *testing.T, pluginsDir string) (*PluginManagementHandler, *pluginruntime.Registry) {
	t.Helper()
	reg := pluginruntime.NewRegistry()
	h := NewPluginManagementHandler(reg, nil, pluginsDir)
	return h, reg
}

func decodeJSON(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("response is not JSON: %v (body=%q)", err, w.Body.String())
	}
	return m
}

// D-3：列表必须回 {success,data,total}，前端 listPlugins() 才不会恒抛错。
func TestPluginManagement_ListUsesFrontendEnvelope(t *testing.T) {
	dir := t.TempDir()
	h, reg := newPluginTestHandler(t, dir)
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p1", PluginVersion: "1.0.0", Status: "ready"})

	w := httptest.NewRecorder()
	h.HandleListPlugins(w, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	body := decodeJSON(t, w)
	if body["success"] != true {
		t.Fatalf("success = %v, want true", body["success"])
	}
	data, ok := body["data"].([]any)
	if !ok {
		t.Fatalf("data is not an array: %T", body["data"])
	}
	if len(data) != 1 {
		t.Fatalf("data length = %d, want 1", len(data))
	}
	if _, ok := body["total"]; !ok {
		t.Fatal("missing total")
	}
}

// D-3 + D-4：详情也必须回信封，且 status 用前端的三态词表。
func TestPluginManagement_GetUsesFrontendEnvelopeAndStatusVocabulary(t *testing.T) {
	dir := t.TempDir()
	h, reg := newPluginTestHandler(t, dir)
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p1", PluginVersion: "1.0.0", Status: "ready"})
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p2", PluginVersion: "2.0.0", Status: "failed"})
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p3", PluginVersion: "3.0.0", Status: "discovered"})

	for id, want := range map[string]string{
		"p1": "available",
		"p2": "error",
		"p3": "disabled",
	} {
		w := httptest.NewRecorder()
		h.HandleGetPlugin(w, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/"+id, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", id, w.Code)
		}
		body := decodeJSON(t, w)
		if body["success"] != true {
			t.Fatalf("%s: success = %v", id, body["success"])
		}
		data, ok := body["data"].(map[string]any)
		if !ok {
			t.Fatalf("%s: data is not an object: %T", id, body["data"])
		}
		if data["status"] != want {
			t.Fatalf("%s: status = %v, want %v", id, data["status"], want)
		}
	}
}

// D-4：status 过滤按合成后的三态词表生效。
func TestPluginManagement_ListStatusFilterUsesThreeStateVocabulary(t *testing.T) {
	dir := t.TempDir()
	h, reg := newPluginTestHandler(t, dir)
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "ok", PluginVersion: "1", Status: "ready"})
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "bad", PluginVersion: "1", Status: "degraded"})

	w := httptest.NewRecorder()
	h.HandleListPlugins(w, httptest.NewRequest(http.MethodGet, "/api/v1/plugins?status=error", nil))
	body := decodeJSON(t, w)
	data := body["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("status=error returned %d plugins, want 1", len(data))
	}
	first := data[0].(map[string]any)
	if first["plugin_id"] != "bad" {
		t.Fatalf("status=error returned %v", first["plugin_id"])
	}
}

// D-7：停用写进 plugins.yml 后，列表必须显示"已停用"（不弹回），
// 且再点「启用」不得恒 409。
func TestPluginManagement_DeactivateSticksAndReactivates(t *testing.T) {
	dir := t.TempDir()
	h, reg := newPluginTestHandler(t, dir)
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p1", PluginVersion: "1.0.0", Status: "ready"})

	// 停用
	w := httptest.NewRecorder()
	h.HandleDeactivatePlugin(w, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/p1/deactivate", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("deactivate status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	if got := decodeJSON(t, w)["success"]; got != true {
		t.Fatalf("deactivate success = %v", got)
	}

	// 列表必须显示已停用
	w = httptest.NewRecorder()
	h.HandleListPlugins(w, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))
	data := decodeJSON(t, w)["data"].([]any)
	first := data[0].(map[string]any)
	if first["enabled"] != false {
		t.Fatalf("enabled = %v after deactivate, want false", first["enabled"])
	}
	if first["status"] != "disabled" {
		t.Fatalf("status = %v after deactivate, want disabled", first["status"])
	}

	// 再启用：此前按运行期状态判冲突 ⇒ 恒 409
	w = httptest.NewRecorder()
	h.HandleActivatePlugin(w, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/p1/activate", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("re-activate status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}

	// 状态回到启用
	w = httptest.NewRecorder()
	h.HandleListPlugins(w, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))
	data = decodeJSON(t, w)["data"].([]any)
	first = data[0].(map[string]any)
	if first["enabled"] != true {
		t.Fatalf("enabled = %v after re-activate, want true", first["enabled"])
	}
}

// D-7：重复停用必须 409（判据是期望态，不是运行态）。
func TestPluginManagement_DeactivateTwiceIsConflict(t *testing.T) {
	dir := t.TempDir()
	h, reg := newPluginTestHandler(t, dir)
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p1", PluginVersion: "1.0.0", Status: "ready"})

	w := httptest.NewRecorder()
	h.HandleDeactivatePlugin(w, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/p1/deactivate", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("first deactivate status = %d", w.Code)
	}

	w = httptest.NewRecorder()
	h.HandleDeactivatePlugin(w, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/p1/deactivate", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("second deactivate status = %d, want 409", w.Code)
	}
}

// D-3：导航必须回 {success,data}，前端 usePluginNav 才拿得到条目。
func TestPluginManagement_NavUsesFrontendEnvelope(t *testing.T) {
	dir := t.TempDir()
	h, reg := newPluginTestHandler(t, dir)
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p1", PluginVersion: "1.0.0", Status: "ready"})
	reg.SetNav("p1", "1.0.0", []pluginruntime.Page{
		{Path: "/x", Type: "settings", Nav: &pluginruntime.Nav{Group: "g", LabelKey: "l", Order: 1}},
	})

	w := httptest.NewRecorder()
	h.HandlePluginNav(w, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/nav", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := decodeJSON(t, w)
	if body["success"] != true {
		t.Fatalf("success = %v", body["success"])
	}
	if _, ok := body["data"]; !ok {
		t.Fatalf("nav response missing data field: %v", body)
	}
}

// D-5：plugins.yml 的落盘位置必须与加载器同一套规则（先同级、再 inside）。
func TestPluginManagement_UsesResolverPluginsYMLPath(t *testing.T) {
	base := t.TempDir()
	pluginsDir := filepath.Join(base, "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 只在 inside 放一份 ⇒ 解析必须命中 inside
	inside := filepath.Join(pluginsDir, "plugins.yml")
	if err := os.WriteFile(inside, []byte("preset: all\nplugins: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, _ := newPluginTestHandler(t, pluginsDir)
	if got := h.ymlPath(); got != inside {
		t.Fatalf("ymlPath = %q, want %q", got, inside)
	}
}

// D-20：期望态变化必须通知出去（停用 ⇒ 通知 enabled=false）⇒
// 健康检查豁免门（pluginDisabledGate）才能知道"管理员手动停用"，
// 否则 HealthLoop 会复活停用的插件。
func TestPluginManagement_NotifiesDesiredChange(t *testing.T) {
	dir := t.TempDir()
	h, reg := newPluginTestHandler(t, dir)
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p1", PluginVersion: "1.0.0", Status: "ready"})

	type change struct {
		id      string
		enabled bool
	}
	var got []change
	h.SetDesiredChangeHook(func(pluginID string, enabled bool) {
		got = append(got, change{pluginID, enabled})
	})

	w := httptest.NewRecorder()
	h.HandleDeactivatePlugin(w, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/p1/deactivate", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("deactivate status = %d", w.Code)
	}
	if len(got) != 1 || got[0].id != "p1" || got[0].enabled {
		t.Fatalf("deactivate 通知 = %+v，期望 1 条 {p1,false}", got)
	}

	w = httptest.NewRecorder()
	h.HandleActivatePlugin(w, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/p1/activate", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("activate status = %d", w.Code)
	}
	if len(got) != 2 || got[1].id != "p1" || !got[1].enabled {
		t.Fatalf("activate 通知 = %+v，期望第 2 条 {p1,true}", got)
	}
}
