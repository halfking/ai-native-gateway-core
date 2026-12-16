package middleware

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// TestSecurityHeadersPluginFrameExemption（P2-4，2026-12-06）
// 钉住插件 iframe 宿主的 frame 头豁免面：
//   - /plugins/*（HTML）⇒ X-Frame-Options: SAMEORIGIN + frame-ancestors 'self'
//     （同源自宿主必须放行，见 docs/architecture/plugin-ui-runtime.md）
//   - 其余 HTML 路径（/、/admin）维持 DENY + 'none' —— 豁免面不得扩大；
//   - 非 HTML 响应不带 CSP（既有契约）。
func TestSecurityHeadersPluginFrameExemption(t *testing.T) {
	mw := NewSecurityHeadersMiddleware()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// PluginStaticHandler 对 index.html 与无扩展 SPA 路径发 text/html；
		// 其余保持缺省（JSON/资产）。中间件按响应 Content-Type 判 CSP。
		p := r.URL.Path
		if strings.HasPrefix(p, "/plugins/") && !strings.Contains(filepath.Base(p), ".") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
		w.WriteHeader(http.StatusOK)
	})
	handler := mw.Wrap(next)

	cases := []struct {
		path      string
		wantFrame string
		wantCSP   string // 空串 = 不应出现 CSP 头
	}{
		{"/plugins/asm/index.html", "SAMEORIGIN", "frame-ancestors 'self'"},
		{"/plugins/asm/sessions", "SAMEORIGIN", "frame-ancestors 'self'"},
		{"/plugins/asm/app.js", "SAMEORIGIN", ""}, // 资产：无 CSP，frame 头仍 SAMEORIGIN（前缀面）
		{"/", "DENY", "frame-ancestors 'none'"},
		{"/admin/plugin-settings", "DENY", "frame-ancestors 'none'"},
		{"/api/v1/plugins", "DENY", ""}, // 非 HTML：无 CSP；frame 头仍 DENY
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if got := rec.Header().Get("X-Frame-Options"); got != tc.wantFrame {
			t.Errorf("%s: X-Frame-Options = %q, want %q", tc.path, got, tc.wantFrame)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if tc.wantCSP == "" {
			if csp != "" {
				t.Errorf("%s: unexpected CSP %q", tc.path, csp)
			}
		} else if !strings.Contains(csp, tc.wantCSP) {
			t.Errorf("%s: CSP %q missing %q", tc.path, csp, tc.wantCSP)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options = %q, want nosniff", tc.path, got)
		}
	}
}

// TestSecurityHeadersPermissionsPolicySyntax 钉住 Permissions-Policy 的
// Structured Fields 语法：每个指令必须是 feature=()，缺 "=" 会让 Chromium
// 报 "Parse of permissions policy failed because of errors reported by
// structured header parser" 并整条策略失效。
func TestSecurityHeadersPermissionsPolicySyntax(t *testing.T) {
	mw := NewSecurityHeadersMiddleware()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	mw.Wrap(next).ServeHTTP(rec, req)

	got := rec.Header().Get("Permissions-Policy")
	if got == "" {
		t.Fatal("Permissions-Policy header missing")
	}
	parts := strings.Split(got, ",")
	if len(parts) == 0 {
		t.Fatal("Permissions-Policy header has no directives")
	}
	for _, raw := range parts {
		d := strings.TrimSpace(raw)
		if !strings.HasSuffix(d, "=()") {
			t.Errorf("malformed Permissions-Policy directive %q in %q", d, got)
		}
		if strings.Count(d, "=") != 1 {
			t.Errorf("directive %q must contain exactly one '=' in %q", d, got)
		}
	}
	wantSuffix := "accelerometer=()"
	if !strings.HasSuffix(got, wantSuffix) {
		t.Errorf("Permissions-Policy = %q, want suffix %q", got, wantSuffix)
	}
}
