package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	pluginruntime "github.com/kaixuan/llm-gateway-go/plugin-runtime"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// startFakeSecurityPlugin 起一个真的 unix socket 插件进程（http server），
// 实现 /v1/security/evaluate 契约。
//
// ★ 用真 socket 而不是假 evaluator：只有真跑一遍 unix socket 往返，才能证明
//
//	「外置插件的裁决真的会驱动内核」而不是「注册了一个永远不被调用的绑定」。
//
// ★ socket 路径必须短：unix socket 路径长度有 ~104 字节的上限，t.TempDir()
//
//	在 macOS 上会带一长串测试名 ⇒ 直接用 os.MkdirTemp 的短目录。
func startFakeSecurityPlugin(t *testing.T, action string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sec")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "p.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != pluginruntime.SecurityEvaluatePath {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var req pluginruntime.SecurityEvaluateRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"action":        action,
				"rule_ids":      []string{"test.rule"},
				"severity":      3,
				"reason":        "fake security plugin",
				"capability_id": req.CapabilityID,
				"plugin_id":     req.PluginID,
			})
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

// writeExternalSecurityManifest 写一份带 security.json 的插件清单（供桥接读取）。
//
// sign=true 时用 priv 对清单字节签名并写 <manifest>.sig —— Bank 画像下
// LoadManifest 会强制验签，没签名就根本加载不出来。
func writeExternalSecurityManifest(
	t *testing.T,
	pluginID, capabilityID string,
	overridesBuiltin bool,
	priv ed25519.PrivateKey,
) *pluginruntime.Manifest {
	t.Helper()
	dir := t.TempDir()
	manifest := `{
  "schema_version": 3,
  "plugin_id": "` + pluginID + `",
  "display_name": "External Security Plugin",
  "plugin_version": "1.0.0",
  "build_seq": 1,
  "channel": "dev",
  "gateway_compatibility": {"min_version": "2.5.0", "max_version": "", "api_contract": "gateway-plugin-v2"},
  "api": "^1.0",
  "requires": ["gateway"],
  "provides": ["` + capabilityID + `"],
  "bindings": [],
  "essential": false,
  "runtime": {"entrypoint": "bin/plugin", "protocol": "http-unix-socket", "health_path": "/plugin/healthz", "handshake_path": "/plugin/handshake", "shutdown_grace_seconds": 5},
  "activation": {"module_key": "` + pluginID + `", "license_required": false}
}`
	manifestPath := filepath.Join(dir, "plugin-manifest.json")
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if priv != nil {
		sig := ed25519.Sign(priv, []byte(manifest))
		if err := os.WriteFile(manifestPath+".sig", sig, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	security := `{
  "schema_version": 1,
  "plugin_id": "` + pluginID + `",
  "capability_id": "` + capabilityID + `",
  "overrides_builtin": ` + map[bool]string{true: "true", false: "false"}[overridesBuiltin] + `,
  "security_class": true,
  "kind": "redactor",
  "points": ["P3"],
  "data_access": "plaintext",
  "trust_domain": "same_host",
  "network_egress": [],
  "timeout_ms": 300,
  "failure_policy": "fallback_builtin",
  "bank_profile_failure_policy": "fail_closed",
  "default_profile_fallback_to_builtin": true
}`
	if err := os.WriteFile(filepath.Join(dir, "security.json"), []byte(security), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := pluginruntime.LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	return m
}

func newBridgeKernel(t *testing.T, mode seckernel.Mode, bank bool) *seckernel.Kernel {
	t.Helper()
	cfg := seckernel.DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = mode
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[seckernel.EnforcementPoint]bool{seckernel.P3InputSanitize: true}
	cfg.BankProfileEnabled = bank
	return seckernel.New(cfg)
}

// TestRegisterExternalSecurityPluginsCallsThePlugin —— 外置注册桥接必须
// **真的**经 unix socket 调用插件，且插件的裁决真的驱动内核。
func TestRegisterExternalSecurityPluginsCallsThePlugin(t *testing.T) {
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")

	sock := startFakeSecurityPlugin(t, "block")
	m := writeExternalSecurityManifest(t, "ext.dlp.fake", "sec.redactor.default", true, nil)

	k := newBridgeKernel(t, seckernel.ModeActive, false)
	registered := registerExternalSecurityPlugins(k, []*pluginruntime.Manifest{m}, func(string) string {
		return "unix://" + sock
	})
	if len(registered) != 1 || registered[0] != "ext.dlp.fake" {
		t.Fatalf("expected the external plugin to be registered, got %v", registered)
	}

	snap := k.PinRequest(seckernel.RequestMeta{RequestID: "r1", TenantID: "t1"})
	verdict, err := k.Evaluate(context.Background(), snap, seckernel.EvalRequest{
		Meta:  seckernel.RequestMeta{RequestID: "r1", TenantID: "t1"},
		Point: seckernel.P3InputSanitize,
	}, nil)
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if verdict.Action != seckernel.ActionBlock {
		t.Fatalf("expected the external plugin's block verdict to reach the kernel, got %+v", verdict)
	}
	if len(verdict.RuleIDs) != 1 || verdict.RuleIDs[0] != "test.rule" {
		t.Fatalf("expected the plugin rule ids to be carried over, got %+v", verdict)
	}
}

// TestRegisterExternalSecurityPluginsUnderBankFailsClosed —— Bank 画像下：
// ① 清单没签名 ⇒ LoadManifest 直接拒载（加载链门禁）；
// ② 签名有效但插件调不通 ⇒ 评估 fail-closed（不得当成放行）。
func TestRegisterExternalSecurityPluginsUnderBankFailsClosed(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "true")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")
	t.Setenv("LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY", hex.EncodeToString(pub))

	t.Run("unsigned manifest is refused at load time", func(t *testing.T) {
		// 清单本身没签名 ⇒ 加载链就拒了，桥接层根本看不到它。
		dir := t.TempDir()
		manifest := `{
  "schema_version": 3,
  "plugin_id": "ext.dlp.unsigned",
  "display_name": "Unsigned",
  "plugin_version": "1.0.0",
  "build_seq": 1,
  "channel": "dev",
  "gateway_compatibility": {"min_version": "2.5.0", "max_version": "", "api_contract": "gateway-plugin-v2"},
  "api": "^1.0",
  "requires": ["gateway"],
  "provides": [],
  "bindings": [],
  "essential": false,
  "runtime": {"entrypoint": "bin/plugin", "protocol": "http-unix-socket", "health_path": "/plugin/healthz", "handshake_path": "/plugin/handshake", "shutdown_grace_seconds": 5},
  "activation": {"module_key": "ext.dlp.unsigned", "license_required": false}
}`
		path := filepath.Join(dir, "plugin-manifest.json")
		if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := pluginruntime.LoadManifest(path); err == nil ||
			!strings.Contains(err.Error(), "signature") {
			t.Fatalf("expected the unsigned manifest to be refused under bank profile, got %v", err)
		}
	})

	t.Run("signed manifest with a dead plugin fails closed", func(t *testing.T) {
		m := writeExternalSecurityManifest(t, "ext.dlp.dead", "sec.redactor.default", true, priv)
		k := newBridgeKernel(t, seckernel.ModeActive, true)
		registered := registerExternalSecurityPlugins(k, []*pluginruntime.Manifest{m}, func(string) string {
			return "unix://" + filepath.Join(t.TempDir(), "missing.sock")
		})
		if len(registered) != 1 {
			t.Fatalf("expected the signed external plugin to be registered, got %v", registered)
		}
		snap := k.PinRequest(seckernel.RequestMeta{RequestID: "r2", TenantID: "t1"})
		verdict, err := k.Evaluate(context.Background(), snap, seckernel.EvalRequest{
			Meta:  seckernel.RequestMeta{RequestID: "r2", TenantID: "t1"},
			Point: seckernel.P3InputSanitize,
		}, nil)
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if verdict.Action != seckernel.ActionBlock {
			t.Fatalf("a dead external plugin must fail closed under bank profile, got %+v", verdict)
		}
	})
}

// TestRegisterExternalSecurityPluginsSkipsWhenNotRunning —— 插件进程没起来时
// 不注册（否则注册进去的只是一个永远调不通的绑定）。
func TestRegisterExternalSecurityPluginsSkipsWhenNotRunning(t *testing.T) {
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_PROFILE", "")
	t.Setenv("LLM_GATEWAY_BANK_SECURITY_TENANTS", "")

	m := writeExternalSecurityManifest(t, "ext.dlp.stopped", "sec.redactor.default", true, nil)
	k := newBridgeKernel(t, seckernel.ModeActive, false)
	registered := registerExternalSecurityPlugins(k, []*pluginruntime.Manifest{m}, func(string) string {
		return ""
	})
	if len(registered) != 0 {
		t.Fatalf("expected no registration for a stopped plugin, got %v", registered)
	}
}

// TestDisableUnwiredSecurityKernelPoints —— 未接线的执行点必须被**显式关掉**
// （而不是留着让 Bank 画像下凭空 fail-closed）。
func TestDisableUnwiredSecurityKernelPoints(t *testing.T) {
	cfg := seckernel.DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = seckernel.ModeShadow
	cfg.EnabledPoints = map[seckernel.EnforcementPoint]bool{}
	for _, p := range seckernel.AllEnforcementPoints() {
		cfg.EnabledPoints[p] = true
	}
	disabled := disableUnwiredSecurityKernelPoints(&cfg)
	names := make([]string, 0, len(disabled))
	for _, p := range disabled {
		names = append(names, string(p))
	}
	sort.Strings(names)
	if got := strings.Join(names, ","); got != "P0,P1,P2,P7" {
		t.Fatalf("expected P0,P1,P2,P7 to be disabled, got %s", got)
	}
	for _, p := range []seckernel.EnforcementPoint{seckernel.P0Auth, seckernel.P1Profile, seckernel.P2Classify, seckernel.P7Restore} {
		if cfg.EnabledPoints[p] {
			t.Fatalf("%s must be disabled", p)
		}
	}
	for _, p := range []seckernel.EnforcementPoint{seckernel.P3InputSanitize, seckernel.P4PolicyDecide, seckernel.P5EgressGate, seckernel.P6OutputGuard} {
		if !cfg.EnabledPoints[p] {
			t.Fatalf("%s is wired and must stay enabled", p)
		}
	}
}

// TestSecurityKernelObservabilityHandler —— 可观测端点必须给出真实内核配置
// 与已注册插件清单（含租户名单），且只含元数据。
func TestSecurityKernelObservabilityHandler(t *testing.T) {
	cfg := seckernel.DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = seckernel.ModeActive
	cfg.Tenants = map[string]bool{"tenant-a": true}
	cfg.EnabledPoints = map[seckernel.EnforcementPoint]bool{seckernel.P3InputSanitize: true}
	cfg.BankProfileEnabled = true
	k := seckernel.New(cfg)

	h := securityKernelObservabilityHandler(k)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/security/kernel", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`"tenant-a"`, `"bank_profile":true`, `"P3"`, `"mode":"active"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("observability payload missing %s: %s", want, body)
		}
	}
}
