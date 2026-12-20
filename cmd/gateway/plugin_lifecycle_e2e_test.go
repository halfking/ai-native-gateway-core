package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/internal/gocache"
	"github.com/kaixuan/llm-gateway-go/internal/handlers/pluginapi"
	pluginruntime "github.com/kaixuan/llm-gateway-go/plugin-runtime"
)

const e2eDemoManifest = `{
  "schema_version": 3,
  "plugin_id": "demo-plugin",
  "display_name": "Demo Plugin",
  "plugin_version": "0.1.0",
  "build_seq": 1,
  "channel": "dev",
  "gateway_compatibility": {"min_version": "0.0.0", "max_version": "", "api_contract": "gateway-plugin-v2"},
  "api": "^1",
  "requires": [],
  "provides": ["demo.plugin"],
  "essential": false,
  "defaults": {"greeting": "hello", "times": 1},
  "settings_schema": {
    "type": "object",
    "x-order": ["greeting", "times"],
    "properties": {
      "greeting": {"type": "string", "title": "Greeting", "default": "hello"},
      "times": {"type": "integer", "title": "Times", "minimum": 1, "maximum": 3, "default": 1}
    }
  },
  "client_assets": ["web/index.html"],
  "runtime": {
    "entrypoint": "bin/demo-plugin",
    "protocol": "http-unix-socket",
    "health_path": "/plugin/healthz",
    "handshake_path": "/plugin/handshake",
    "shutdown_grace_seconds": 5
  },
  "capabilities": [],
  "pages": [
    {"path": "settings", "type": "settings", "nav": {"group": "plugins", "label_key": "plugin.demo.navSettings", "order": 900}}
  ],
  "web": {"mount": "iframe", "base_path": "/plugins/demo-plugin/", "entry": "web/index.html"},
  "activation": {"module_key": "demo-plugin", "license_required": false}
}`

const e2eDemoWebIndex = `<!doctype html>
<html>
<head><meta charset="utf-8"><title>Demo Plugin</title></head>
<body><h1 id="demo-plugin-root">Demo Plugin Loaded</h1></body>
</html>`

func e2eBuildFixture(t *testing.T, outPath string) {
	t.Helper()
	root, err := gocache.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-p", "1", "-o", outPath, "./testdata/plugin-lifecycle-fixture")
	cmd.Env = gocache.Env(root, "plugin-lifecycle-fixture")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build lifecycle fixture: %v\n%s", err, output)
	}
}

func e2eWriteDemoPlugin(t *testing.T, pluginsDir string) {
	t.Helper()
	pluginDir := filepath.Join(pluginsDir, "demo-plugin")
	e2eBuildFixture(t, filepath.Join(pluginDir, "bin", "demo-plugin"))
	if err := os.MkdirAll(filepath.Join(pluginDir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin-manifest.json"), []byte(e2eDemoManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "web", "index.html"), []byte(e2eDemoWebIndex), 0o600); err != nil {
		t.Fatal(err)
	}
}

func e2eDo(mux http.Handler, method, path, body string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func e2eUnixGet(sockPath, path string) (int, []byte, error) {
	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
			},
		},
	}
	resp, err := client.Get("http://unix" + path)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

func e2eAssertPluginRunning(t *testing.T, sup *pluginruntime.Supervisor, pluginID string) {
	t.Helper()
	sock := sup.SocketPathOf(pluginID)
	if sock == "" {
		t.Fatalf("plugin %s has no socket path (not running)", pluginID)
	}
	code, body, err := e2eUnixGet(sock, "/plugin/healthz")
	if err != nil || code != http.StatusOK {
		t.Fatalf("plugin %s healthz: code=%d err=%v body=%s", pluginID, code, err, body)
	}
	code, body, err = e2eUnixGet(sock, "/plugin/handshake")
	if err != nil || code != http.StatusOK {
		t.Fatalf("plugin %s handshake: code=%d err=%v body=%s", pluginID, code, err, body)
	}
	var hs map[string]any
	if err := json.Unmarshal(body, &hs); err != nil {
		t.Fatalf("handshake decode: %v (%s)", err, body)
	}
	if hs["plugin_id"] != pluginID || hs["status"] != "ready" || hs["api_contract"] != "gateway-plugin-v2" {
		t.Fatalf("unexpected handshake: %v", hs)
	}
}

func e2eRegistryStatus(reg *pluginruntime.Registry, pluginID string) string {
	for _, st := range reg.Snapshot() {
		if st.PluginID == pluginID {
			return st.Status
		}
	}
	return ""
}

// TestPluginLifecycleE2EIsolated exercises the full isolated plugin lifecycle
// without production infrastructure:
//
//	manifest scan → reconcile start → static iframe page → activate/deactivate
//	→ settings GET/PUT → uninstall
func TestPluginLifecycleE2EIsolated(t *testing.T) {
	skipIfNoPosixShell(t)

	lastPluginReconciler = nil
	t.Cleanup(func() { lastPluginReconciler = nil })

	baseDir := t.TempDir()
	pluginsDir := filepath.Join(baseDir, "plugins")
	e2eWriteDemoPlugin(t, pluginsDir)

	registry := pluginruntime.NewRegistry()
	manifests, err := ScanPlugins(pluginsDir, registry)
	if err != nil {
		t.Fatalf("ScanPlugins: %v", err)
	}
	if len(manifests) != 1 || manifests[0].PluginID != "demo-plugin" {
		t.Fatalf("scanned manifests = %+v", manifests)
	}
	if got := e2eRegistryStatus(registry, "demo-plugin"); got != "discovered" {
		t.Fatalf("status after scan = %q, want discovered", got)
	}

	// Unix socket paths are limited to ~104 bytes on macOS; t.TempDir() paths
	// exceed that, so keep the socket directory short like production does.
	sockDir, err := os.MkdirTemp("/tmp", "gw-socks-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sup := pluginruntime.NewSupervisor(pluginruntime.SupervisorConfig{
		SocketDir: sockDir,
	})
	t.Cleanup(func() { _ = sup.Stop("demo-plugin") })

	manifestByID := func(id string) *pluginruntime.Manifest {
		for _, m := range manifests {
			if m != nil && m.PluginID == id {
				return m
			}
		}
		return nil
	}
	apiHandler := pluginapi.NewPluginAPIHandler(pluginsDir, sup)
	mgmt := admin.NewPluginManagementHandler(registry, sup, pluginsDir)
	mgmt.SetReconcile(func() error {
		rt := reconcilePluginsFromYML(sup, registry, manifests, pluginsDir)
		if rt == nil {
			return fmt.Errorf("reconcile produced no reconciler")
		}
		return nil
	})
	mgmt.SetDesiredChangeHook(func(pluginID string, enabled bool) {
		apiHandler.SetDisabled(pluginID, !enabled)
	})

	mux := http.NewServeMux()
	registerPluginStaticRoutes(mux, pluginsDir)
	mgmt.RegisterPluginRoutes(mux, func(h http.HandlerFunc) http.HandlerFunc { return h })
	mux.Handle("GET /api/v1/plugins/{id}/settings", pluginruntime.SettingsHandler(manifestByID))
	mux.Handle("PUT /api/v1/plugins/{id}/settings", pluginruntime.SettingsSaveHandler(&pluginSettingsSaver{
		byID:       manifestByID,
		manifests:  manifests,
		pluginsDir: pluginsDir,
	}))
	mux.Handle("POST /api/v1/plugins/{id}/uninstall", makePluginUninstallHandler(resolveLifecycle(sup, pluginsDir)))

	ymlPath := pluginruntime.DefaultPluginsYMLPath(pluginsDir)
	if err := os.WriteFile(ymlPath, []byte("preset: all\nplugins:\n  - id: demo-plugin\n    enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) Startup goes through plugins.yml reconcile → SupervisorDriver.Apply →
	// process start → handshake + health readiness gate.
	bases := ScanAndStartPluginsWithRegistryDir(sup, registry, manifests, pluginsDir)
	if bases["demo-plugin"] == "" {
		t.Fatalf("plugin not started via reconcile: bases=%v status=%q", bases, e2eRegistryStatus(registry, "demo-plugin"))
	}
	if got := e2eRegistryStatus(registry, "demo-plugin"); got != "ready" {
		t.Fatalf("status after reconcile start = %q, want ready", got)
	}
	e2eAssertPluginRunning(t, sup, "demo-plugin")

	// 2) list/detail API sees the running plugin.
	rec := e2eDo(mux, http.MethodGet, "/api/v1/plugins/demo-plugin", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "demo-plugin") {
		t.Fatalf("GET detail: %d %s", rec.Code, rec.Body.String())
	}

	// 3) Plugin static page (what PluginMount's iframe loads) is served.
	for _, path := range []string{
		"/plugins/demo-plugin/index.html", // PluginStaticHandler serves <pluginsDir>/<id>/web as root
		"/plugins/demo-plugin/",
		"/plugins/demo-plugin/settings", // SPA fallback to index.html
	} {
		rec = e2eDo(mux, http.MethodGet, path, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Demo Plugin Loaded") {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
		}
	}

	// 4) Deactivate: writes plugins.yml enabled=false, reconcile disposes the process.
	rec = e2eDo(mux, http.MethodPost, "/api/v1/plugins/demo-plugin/deactivate", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("deactivate: %d %s", rec.Code, rec.Body.String())
	}
	f, exists, err := pluginruntime.LoadPluginsFile(ymlPath)
	if err != nil || !exists {
		t.Fatalf("load plugins.yml: exists=%v err=%v", exists, err)
	}
	if len(f.Plugins) != 1 || f.Plugins[0].Enabled == nil || *f.Plugins[0].Enabled {
		t.Fatalf("plugins.yml after deactivate = %+v", f.Plugins)
	}
	if sock := sup.SocketPathOf("demo-plugin"); sock != "" {
		t.Fatalf("plugin still running after deactivate: %s", sock)
	}
	if got := e2eRegistryStatus(registry, "demo-plugin"); got != "stopped" {
		t.Fatalf("registry status after deactivate = %q, want stopped", got)
	}
	if !apiHandler.IsDisabled("demo-plugin") {
		t.Fatalf("desired-state hook did not mark plugin disabled for health loop gate")
	}
	if _, _, err := e2eUnixGet(filepath.Join(sockDir, "demo-plugin.sock"), "/plugin/healthz"); err == nil {
		t.Fatalf("deactivated plugin socket still accepting requests")
	}

	// 5) Activate: flips desired state back and reconcile restarts the process.
	rec = e2eDo(mux, http.MethodPost, "/api/v1/plugins/demo-plugin/activate", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("activate: %d %s", rec.Code, rec.Body.String())
	}
	f, _, err = pluginruntime.LoadPluginsFile(ymlPath)
	if err != nil || len(f.Plugins) != 1 || f.Plugins[0].Enabled == nil || !*f.Plugins[0].Enabled {
		t.Fatalf("plugins.yml after activate = %+v err=%v", f.Plugins, err)
	}
	e2eAssertPluginRunning(t, sup, "demo-plugin")
	if apiHandler.IsDisabled("demo-plugin") {
		t.Fatalf("plugin still marked disabled after activate")
	}

	// 6) Settings: GET schema, PUT invalid rejected by schema, PUT valid persisted
	// to plugins.yml without restarting the active process.
	rec = e2eDo(mux, http.MethodGet, "/api/v1/plugins/demo-plugin/settings", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "settings_schema") || !strings.Contains(rec.Body.String(), "greeting") {
		t.Fatalf("GET settings: %d %s", rec.Code, rec.Body.String())
	}
	rec = e2eDo(mux, http.MethodPut, "/api/v1/plugins/demo-plugin/settings", `{"config":{"greeting":"hi","times":9}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT invalid settings: %d %s", rec.Code, rec.Body.String())
	}
	rec = e2eDo(mux, http.MethodPut, "/api/v1/plugins/demo-plugin/settings", `{"config":{"greeting":"hi there","times":2}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT valid settings: %d %s", rec.Code, rec.Body.String())
	}
	f, _, err = pluginruntime.LoadPluginsFile(ymlPath)
	if err != nil || len(f.Plugins) != 1 || f.Plugins[0].Config == nil {
		t.Fatalf("plugins.yml after settings save = %+v err=%v", f.Plugins, err)
	}
	if got := fmt.Sprint(f.Plugins[0].Config["greeting"]); got != "hi there" {
		t.Fatalf("persisted greeting = %q, config=%v", got, f.Plugins[0].Config)
	}
	if got := fmt.Sprint(f.Plugins[0].Config["times"]); got != "2" {
		t.Fatalf("persisted times = %q, config=%v", got, f.Plugins[0].Config)
	}
	e2eAssertPluginRunning(t, sup, "demo-plugin")

	// 7) Uninstall: stops the process and removes the plugin directory.
	rec = e2eDo(mux, http.MethodPost, "/api/v1/plugins/demo-plugin/uninstall", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"uninstalled"`) || !strings.Contains(rec.Body.String(), `"plugin_id":"demo-plugin"`) {
		t.Fatalf("uninstall: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(pluginsDir, "demo-plugin")); !os.IsNotExist(err) {
		t.Fatalf("plugin dir still exists after uninstall: %v", err)
	}
	if sock := sup.SocketPathOf("demo-plugin"); sock != "" {
		t.Fatalf("plugin still running after uninstall: %s", sock)
	}
	rec = e2eDo(mux, http.MethodGet, "/plugins/demo-plugin/index.html", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("static page after uninstall = %d, want 404", rec.Code)
	}
}

// TestPluginLifecycleLegacyStartAllDeactivateIsolated covers the transition
// from legacy start-all (no plugins.yml at startup) to yml-driven reconcile:
// the first admin deactivate creates a fresh Reconciler, which must stop the
// already-running process instead of only flipping the registry status.
func TestPluginLifecycleLegacyStartAllDeactivateIsolated(t *testing.T) {
	skipIfNoPosixShell(t)

	lastPluginReconciler = nil
	t.Cleanup(func() { lastPluginReconciler = nil })

	baseDir := t.TempDir()
	pluginsDir := filepath.Join(baseDir, "plugins")
	e2eWriteDemoPlugin(t, pluginsDir)

	registry := pluginruntime.NewRegistry()
	manifests, err := ScanPlugins(pluginsDir, registry)
	if err != nil || len(manifests) != 1 {
		t.Fatalf("ScanPlugins: manifests=%v err=%v", manifests, err)
	}
	sockDir, err := os.MkdirTemp("/tmp", "gw-socks-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sup := pluginruntime.NewSupervisor(pluginruntime.SupervisorConfig{SocketDir: sockDir})
	t.Cleanup(func() { _ = sup.Stop("demo-plugin") })

	mgmt := admin.NewPluginManagementHandler(registry, sup, pluginsDir)
	mgmt.SetReconcile(func() error {
		if rt := reconcilePluginsFromYML(sup, registry, manifests, pluginsDir); rt == nil {
			return fmt.Errorf("reconcile produced no reconciler")
		}
		return nil
	})
	mux := http.NewServeMux()
	mgmt.RegisterPluginRoutes(mux, func(h http.HandlerFunc) http.HandlerFunc { return h })

	if _, err := os.Stat(pluginruntime.DefaultPluginsYMLPath(pluginsDir)); !os.IsNotExist(err) {
		t.Fatalf("test setup expects no plugins.yml, stat err=%v", err)
	}
	bases := ScanAndStartPluginsWithRegistryDir(sup, registry, manifests, pluginsDir)
	if bases["demo-plugin"] == "" {
		t.Fatalf("legacy start-all did not start plugin: bases=%v", bases)
	}
	e2eAssertPluginRunning(t, sup, "demo-plugin")

	rec := e2eDo(mux, http.MethodPost, "/api/v1/plugins/demo-plugin/deactivate", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("deactivate: %d %s", rec.Code, rec.Body.String())
	}
	if sock := sup.SocketPathOf("demo-plugin"); sock != "" {
		t.Fatalf("legacy-started plugin still running after deactivate: %s", sock)
	}
	if got := e2eRegistryStatus(registry, "demo-plugin"); got != "stopped" {
		t.Fatalf("registry status after deactivate = %q, want stopped", got)
	}

	rec = e2eDo(mux, http.MethodPost, "/api/v1/plugins/demo-plugin/activate", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"success":true`) {
		t.Fatalf("activate: %d %s", rec.Code, rec.Body.String())
	}
	e2eAssertPluginRunning(t, sup, "demo-plugin")
}

// TestPluginLifecycleControllerStartIsolated verifies the configuration-managed
// controller path: gateway.yaml plugins.enabled → controller reconcile →
// supervisor start → readiness handshake.
func TestPluginLifecycleControllerStartIsolated(t *testing.T) {
	skipIfNoPosixShell(t)

	baseDir := t.TempDir()
	pluginsDir := filepath.Join(baseDir, "plugins")
	e2eWriteDemoPlugin(t, pluginsDir)

	cfgPath := filepath.Join(baseDir, "gateway.yaml")
	cfgYAML := fmt.Sprintf("server:\n  host: localhost\n  port: 8781\nplugins:\n  directory: %q\n  enabled: [demo-plugin]\n", pluginsDir)
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	registry := pluginruntime.NewRegistry()
	capabilities := pluginruntime.NewCapabilityRegistry()
	c, err := startPluginController(ctx, cfgPath, registry, capabilities)
	if err != nil {
		t.Fatalf("startPluginController: %v", err)
	}
	defer func() { _ = c.Close() }()

	if c.Manifest("demo-plugin") == nil {
		t.Fatalf("controller did not load demo-plugin manifest")
	}
	if c.BaseURL("demo-plugin") == "" {
		t.Fatalf("controller reports no base URL for ready plugin")
	}
	e2eAssertPluginRunning(t, c.Supervisor(), "demo-plugin")

	// The controller serves plugin HTTP through its reverse proxy.
	base := c.BaseURL("demo-plugin")
	if strings.HasPrefix(base, "unix://") {
		code, body, err := e2eUnixGet(strings.TrimPrefix(base, "unix://"), "/plugin/ping")
		if err != nil || code != http.StatusOK || string(body) != "pong" {
			t.Fatalf("controller base ping: %d %q %v", code, body, err)
		}
	}

	if err := c.Close(); err != nil {
		t.Fatalf("controller close: %v", err)
	}
	if sock := c.Supervisor().SocketPathOf("demo-plugin"); sock != "" {
		t.Fatalf("plugin still running after controller close: %s", sock)
	}
}
