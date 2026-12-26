package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/plugin-runtime"
)

// writeTestManifest writes a minimal valid manifest for pluginID/version at
// path. The manifest passes pluginruntime.LoadManifest validate (non-empty
// handshake/health paths, api_contract=gateway-plugin-v1).
func writeTestManifest(t *testing.T, path, pluginID, version string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	doc := map[string]any{
		"schema_version": 1,
		"plugin_id":      pluginID,
		"plugin_version": version,
		"gateway_compatibility": map[string]any{
			"api_contract": "gateway-plugin-v1",
		},
		"runtime": map[string]any{
			"entrypoint":             "bin/" + pluginID,
			"protocol":               "http-unix-socket",
			"health_path":            "/plugin/healthz",
			"handshake_path":         "/plugin/handshake",
			"shutdown_grace_seconds": 5,
		},
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestScanPlugins_PopulatesRegistry(t *testing.T) {
	dir := t.TempDir()
	data, _ := os.ReadFile(filepath.Join("..", "..", "plugin-runtime", "testdata", "ai-session-manager.json"))
	os.MkdirAll(filepath.Join(dir, "ai-session-manager"), 0755)
	os.WriteFile(filepath.Join(dir, "ai-session-manager", "plugin-manifest.json"), data, 0644)

	reg := pluginruntime.NewRegistry()
	manifests, err := ScanPlugins(dir, reg)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(manifests) < 1 {
		t.Fatalf("expected at least 1 manifest, got %d", len(manifests))
	}
	entries := reg.NavEntries(pluginruntime.ViewerOpts{IsSuper: true})
	if len(entries) != 0 {
		t.Fatalf("discovered plugin must not expose nav before readiness gate, got %d entries", len(entries))
	}
}

func TestNavHandler_Wired(t *testing.T) {
	reg := pluginruntime.NewRegistry()
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p", PluginVersion: "1", Status: "ready"})
	reg.SetNav("p", "1", []pluginruntime.Page{{Path: "s", Type: "data", Nav: &pluginruntime.Nav{Group: "g", LabelKey: "k"}}})
	h := pluginruntime.NavHandler(reg, func(*http.Request) pluginruntime.ViewerOpts {
		return pluginruntime.ViewerOpts{IsSuper: true}
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/plugin-nav", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
}

// TestPluginNavAuthGate verifies that /api/v1/plugin-nav is auth-gated:
// an unauthenticated request must be rejected (401), and a request with
// a valid super-admin JWT must reach NavHandler and return role-filtered nav.
// This is the P1 regression test for the auth-gate (P0 returned 200 to everyone).
func TestPluginNavAuthGate(t *testing.T) {
	// Wire the real extractor (admin.AuthContext → pluginruntime.AuthInfo).
	wirePluginAuthExtractor()

	reg := pluginruntime.NewRegistry()
	reg.SetPlugin(&pluginruntime.PluginState{PluginID: "p", PluginVersion: "1", Status: "ready"})
	reg.SetNav("p", "1", []pluginruntime.Page{{
		Path: "s", Type: "data",
		Nav: &pluginruntime.Nav{Group: "g", LabelKey: "k", Super: true},
	}})

	// Wrap NavHandler with admin.AdminMiddleware exactly as main.go does.
	const secret = "test-secret"
	handler := admin.AdminMiddleware(
		func(w http.ResponseWriter, r *http.Request) {
			pluginruntime.NavHandler(reg, pluginruntime.ViewerFromRequest).ServeHTTP(w, r)
		},
		nil, secret, // db=nil: AdminMiddleware only needs it for downstream lookups; auth check itself doesn't touch db
	)

	// 1) No auth → 401 (the regression fix).
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugin-nav", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no-auth: expected 401, got %d (body=%s)", rec.Code, rec.Body.String())
	}

	// 2) Valid super-admin JWT → 200 with nav items.
	tok, _, err := admin.SignToken(1, "default", "super", "super_admin", secret, false)
	if err != nil {
		t.Fatalf("SignToken: %v", err)
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/plugin-nav", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("super-admin: expected 200, got %d (body=%s)", rec.Code, rec.Body.String())
	}
}

// TestScanPluginsPrefersCurrentSymlink verifies that ScanPlugins prefers the
// P12 versioned layout <id>/current/plugin-manifest.json (symlink →
// <id>/<version>) over the legacy flat <id>/plugin-manifest.json, while still
// picking up flat-layout plugins that lack a current/ symlink. This is the
// regression test for P12 restart-after-install.
func TestScanPluginsPrefersCurrentSymlink(t *testing.T) {
	// ★ Windows 建 symlink 需 SeCreateSymbolicLinkPrivilege（或开发者模式）⇒
	// ★ **实测能力**、而不是按平台名跳过 ⇒ ★ 开了开发者模式的 Windows 照跑。
	skipIfWindowsSymlinkUnavailable(t)

	dir := t.TempDir()

	// Versioned: asm 0.2.0 reached through a `current` symlink.
	writeTestManifest(t, filepath.Join(dir, "asm", "0.2.0", "plugin-manifest.json"), "asm", "0.2.0")
	if err := os.Symlink(filepath.Join(dir, "asm", "0.2.0"), filepath.Join(dir, "asm", "current")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	// Legacy flat layout (P0–P8 manual installs): manifest directly under <id>/.
	writeTestManifest(t, filepath.Join(dir, "legacy", "plugin-manifest.json"), "legacy", "0.1.0")

	reg := pluginruntime.NewRegistry()
	manifests, err := ScanPlugins(dir, reg)
	if err != nil {
		t.Fatalf("ScanPlugins: %v", err)
	}

	byVersion := map[string]string{}
	pathByID := map[string]string{}
	for _, m := range manifests {
		byVersion[m.PluginID] = m.PluginVersion
		pathByID[m.PluginID] = m.ManifestPath
	}
	if byVersion["asm"] != "0.2.0" {
		t.Errorf("asm version = %q, want 0.2.0 (via current symlink)", byVersion["asm"])
	}
	if byVersion["legacy"] != "0.1.0" {
		t.Errorf("legacy version = %q, want 0.1.0 (flat fallback)", byVersion["legacy"])
	}
	if !strings.Contains(pathByID["asm"], "current") {
		t.Errorf("asm manifest path = %q, should be under current/ so entrypoint resolves against the active version", pathByID["asm"])
	}
	if strings.Contains(pathByID["legacy"], "current") {
		t.Errorf("legacy manifest path = %q, should NOT be under current/ (flat layout)", pathByID["legacy"])
	}
}

// TestScanPluginsCurrentShadowsFlat ensures that when BOTH a current/ symlink
// and a flat manifest exist for the same plugin, the versioned current/ one
// wins (it is the source of truth after an installer-managed upgrade).
func TestScanPluginsCurrentShadowsFlat(t *testing.T) {
	// ★ 同上：★ symlink 能力探测、★ 不按平台名跳过。
	skipIfWindowsSymlinkUnavailable(t)

	dir := t.TempDir()

	// Flat layout says 0.1.0, but current/ symlink points at 0.3.0.
	writeTestManifest(t, filepath.Join(dir, "asm", "plugin-manifest.json"), "asm", "0.1.0")
	writeTestManifest(t, filepath.Join(dir, "asm", "0.3.0", "plugin-manifest.json"), "asm", "0.3.0")
	if err := os.Symlink(filepath.Join(dir, "asm", "0.3.0"), filepath.Join(dir, "asm", "current")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	reg := pluginruntime.NewRegistry()
	manifests, err := ScanPlugins(dir, reg)
	if err != nil {
		t.Fatalf("ScanPlugins: %v", err)
	}
	if len(manifests) != 1 {
		t.Fatalf("expected exactly 1 manifest (no double-counting), got %d", len(manifests))
	}
	if manifests[0].PluginVersion != "0.3.0" {
		t.Errorf("version = %q, want 0.3.0 (current/ must shadow flat)", manifests[0].PluginVersion)
	}
}

// Q4-b T-07 启动拒启闸（2026-12-26）：scanPluginsWithReport 如实报告候选清单数；
// Bank 下缺签名公钥时逐插件拒载（manifests 为空）但候选数仍 > 0 ⇒ 启动闸拒绝启动；
// default 画像同一目录照常加载（既有行为零变更）。
func TestScanPluginsWithReport_CandidatesCountedUnderBankRejection(t *testing.T) {
	dir := t.TempDir()
	writeTestManifest(t, filepath.Join(dir, "demo-a", "plugin-manifest.json"), "demo-a", "0.1.0")
	writeTestManifest(t, filepath.Join(dir, "demo-b", "plugin-manifest.json"), "demo-b", "0.1.0")

	t.Run("default profile loads both", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
		manifests, report, err := scanPluginsWithReport(dir, pluginruntime.NewRegistry())
		if err != nil {
			t.Fatalf("scan: %v", err)
		}
		if report.Candidates != 2 {
			t.Fatalf("candidates = %d, want 2", report.Candidates)
		}
		if len(manifests) != 2 {
			t.Fatalf("loaded manifests = %d, want 2", len(manifests))
		}
	})

	t.Run("bank profile without signing pubkey rejects plugins but reports candidates", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
		t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
		t.Setenv(pluginruntime.PluginSigningPubkeyEnvKey, "")
		manifests, report, err := scanPluginsWithReport(dir, pluginruntime.NewRegistry())
		if err != nil {
			t.Fatalf("scan: %v", err)
		}
		if report.Candidates != 2 {
			t.Fatalf("candidates = %d, want 2", report.Candidates)
		}
		if len(manifests) != 0 {
			t.Fatalf("loaded manifests = %d, want 0 (bank without pubkey rejects per plugin)", len(manifests))
		}
		if err := bankPluginSignatureStartupError(os.LookupEnv, nil, report.Candidates, os.Getenv(pluginruntime.PluginSigningPubkeyEnvKey)); err == nil {
			t.Fatalf("expected startup refusal under bank + candidates + missing signing pubkey")
		}
	})
}

// TestScanPluginsCountsSymlinkedPluginDir —— ★ 2026-12-26（12h 修订审计轮 G-1，P1）★
//
//	**符号链接目录必须计入候选**：启动扫描（`os.ReadDir` ＋ `DirEntry.IsDir()`）
//	与 controller 的加载路径（`filepath.Join(dir,id)` ＋ `EvalSymlinks`）
//	必须看到**同一批**插件目录。
//
//	★ 修复前：符号链接目录被启动扫描**跳过**（`IsDir()` 对符号链接返回 false）
//	⇒ 候选数 0 ⇒ Bank 画像 + 缺签名公钥时，T-07「有候选却没装配签名门禁
//	⇒ 拒绝启动」**被绕过**（网关照常启动）。
//	★ 边界：插件本身仍会被验签拒载 ⇒ 不会执行未签名代码；
//	  被修复的是「拒启」这一层。
func TestScanPluginsCountsSymlinkedPluginDir(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real-plugin")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatalf("mkdir real plugin dir: %v", err)
	}
	manifest := filepath.Join(real, "plugin-manifest.json")
	writeTestManifest(t, manifest, "demo-a", "0.1.0")

	root := filepath.Join(base, "plugins")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir plugins root: %v", err)
	}
	// 插件根目录下放一个**指向真实目录的符号链接**。
	if err := os.Symlink(real, filepath.Join(root, "linked-plugin")); err != nil {
		t.Skipf("symlink unsupported on this platform: %v", err)
	}

	_, report, err := scanPluginsWithReport(root, pluginruntime.NewRegistry())
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if report.Candidates != 1 {
		t.Fatalf("candidates = %d, want 1（符号链接目录必须计入候选，⇒ 否则 T-07 启动拒启可被绕过）", report.Candidates)
	}
	// ★ 端到端：候选数 > 0 且缺签名公钥 ⇒ 启动闸必须**拒绝启动**。
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
	t.Setenv(pluginruntime.PluginSigningPubkeyEnvKey, "")
	if err := bankPluginSignatureStartupError(os.LookupEnv, nil, report.Candidates, os.Getenv(pluginruntime.PluginSigningPubkeyEnvKey)); err == nil {
		t.Fatalf("符号链接插件目录 + 缺签名公钥 ⇒ 必须拒绝启动，却放行了")
	}
}
