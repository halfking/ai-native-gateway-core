package pluginruntime

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func boolPtr(b bool) *bool { return &b }

func TestSavePluginsFileAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plugins.yml")
	// 不存在 → 创建
	f := PluginsFile{Preset: PresetAll, Plugins: []PluginsRow{{ID: "hello", Config: map[string]any{"a": 1}}}}
	if err := SavePluginsFile(path, f); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, there, err := LoadPluginsFile(path)
	if err != nil || !there {
		t.Fatalf("reload: there=%v err=%v", there, err)
	}
	if got.Preset != PresetAll || len(got.Plugins) != 1 || got.Plugins[0].ID != "hello" {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	// 无 tmp 残留
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("tmp file left behind")
	}
}

func TestUpsertPluginConfigPreservesOtherRows(t *testing.T) {
	f := PluginsFile{
		Preset: PresetEssentials,
		Plugins: []PluginsRow{
			{ID: "a", Enabled: boolPtr(false), Config: map[string]any{"k": "v"}},
			{ID: "b"},
		},
	}
	UpsertPluginConfig(&f, "b", map[string]any{"x": 2})
	UpsertPluginConfig(&f, "c", map[string]any{"y": 3})
	if len(f.Plugins) != 3 {
		t.Fatalf("rows: %+v", f.Plugins)
	}
	if f.Preset != PresetEssentials {
		t.Fatalf("preset clobbered: %s", f.Preset)
	}
	if f.Plugins[0].ID != "a" || f.Plugins[0].Enabled == nil || *f.Plugins[0].Enabled {
		t.Fatalf("row a damaged: %+v", f.Plugins[0])
	}
	if f.Plugins[1].Config["x"] != 2 {
		t.Fatalf("row b not updated: %+v", f.Plugins[1])
	}
	if f.Plugins[2].ID != "c" || f.Plugins[2].Config["y"] != 3 {
		t.Fatalf("row c not appended: %+v", f.Plugins[2])
	}
}

func TestResolvePluginsYMLPath(t *testing.T) {
	dir := t.TempDir()
	// 都不存在 → beside 优先
	if got := ResolvePluginsYMLPath(dir); got != DefaultPluginsYMLPath(dir) {
		t.Fatalf("default: %s", got)
	}
	// beside 存在 → beside
	beside := DefaultPluginsYMLPath(dir)
	if err := SavePluginsFile(beside, PluginsFile{}); err != nil {
		t.Fatal(err)
	}
	if got := ResolvePluginsYMLPath(dir); got != beside {
		t.Fatalf("beside: %s", got)
	}
	// 仅 inside 存在 → inside
	if err := os.Remove(beside); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(dir, "plugins.yml")
	if err := SavePluginsFile(inside, PluginsFile{}); err != nil {
		t.Fatal(err)
	}
	if got := ResolvePluginsYMLPath(dir); got != inside {
		t.Fatalf("inside: %s", got)
	}
}

func TestSettingsSaveHandlerMethodAndPath(t *testing.T) {
	h := SettingsSaveHandler(&fakeSaver{})
	// GET 被拒
	req := httptest.NewRequest(http.MethodGet, "/api/v1/plugins/demo/settings", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", rec.Code)
	}
	// 无 id 被拒
	req = httptest.NewRequest(http.MethodPut, "/api/v1/plugins//settings", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty id: %d", rec.Code)
	}
	// 缺 config 被拒
	req = httptest.NewRequest(http.MethodPut, "/api/v1/plugins/demo/settings", strings.NewReader("{}"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("no config: %d", rec.Code)
	}
}

func TestSettingsSaveHandlerHappyPath(t *testing.T) {
	saver := &fakeSaver{}
	h := SettingsSaveHandler(saver)
	body := `{"config":{"enabled":true,"page":2}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/plugins/demo/settings", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code: %d body: %s", rec.Code, rec.Body.String())
	}
	if saver.gotID != "demo" {
		t.Fatalf("id: %s", saver.gotID)
	}
	if saver.gotConfig["enabled"] != true || saver.gotConfig["page"] != float64(2) {
		t.Fatalf("config: %+v", saver.gotConfig)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("resp: %v", err)
	}
	if resp["plugin_id"] != "demo" {
		t.Fatalf("resp: %+v", resp)
	}
}

func TestSettingsSaveHandlerSaverErrorPassthrough(t *testing.T) {
	h := SettingsSaveHandler(&fakeSaver{status: http.StatusBadRequest, msg: "config rejected by schema: no setting \"x\""})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/plugins/demo/settings", strings.NewReader(`{"config":{"x":1}}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || rec.Body.String() == "" {
		t.Fatalf("passthrough: %d %s", rec.Code, rec.Body.String())
	}
}

type fakeSaver struct {
	gotID     string
	gotConfig map[string]any
	status    int
	msg       string
}

func (f *fakeSaver) SaveAndReconcile(id string, config map[string]any) (int, string) {
	if f.status != 0 && f.status != http.StatusOK {
		return f.status, f.msg
	}
	f.gotID = id
	f.gotConfig = config
	return http.StatusOK, "saved (applies on next plugin restart)"
}
