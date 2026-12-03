package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// ── 2026-12-03 B 桶：Casdoor 三态连接探针钉 ──
//
// 验收标准：连接测试端点返回三类可判读结果：
//   ok / auth_failed / unreachable —— httptest 假 Casdoor 逐态钉映射。

// newProbeHandler 构造一个 registry 带有 casdoor 参数面的 handler（探针参数
// 回落 registry 的路径也要钉）。
func newProbeHandler(t *testing.T, casdoor *authplugin.CasdoorConfig) *PluginConfigHandler {
	t.Helper()
	reg := authplugin.NewRegistry(&authplugin.PluginConfig{
		AuthProvider:     "native",
		UserManager:      "native",
		TenantManager:    "native",
		ApprovalProvider: "native",
		Casdoor:          casdoor,
	})
	return NewPluginConfigHandler(reg, nil)
}

func postProbe(t *testing.T, h *PluginConfigHandler, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(http.MethodPost, "/api/admin/plugin-config/casdoor/test-connection", nil)
	} else {
		req = httptest.NewRequest(http.MethodPost, "/api/admin/plugin-config/casdoor/test-connection", strings.NewReader(body))
	}
	w := httptest.NewRecorder()
	h.HandleCasdoorTestConnection(w, req)
	return w
}

// fakeCasdoor 起一个假 Casdoor：按脚本返回 HTTP 状态码 + 业务信封。
func fakeCasdoor(t *testing.T, httpStatus int, status, msg string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 探针必须带 BasicAuth（clientId:clientSecret）——校验它真的在发。
		if r.Header.Get("Authorization") == "" {
			t.Errorf("probe request missing Authorization header")
		}
		if !strings.Contains(r.URL.Path, "/api/get-organization") {
			t.Errorf("probe hit unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(httpStatus)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": status, "msg": msg})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestCasdoorProbeOK 钉三态之 ok：HTTP 200 + status=ok ⇒ 连通+凭据有效。
func TestCasdoorProbeOK(t *testing.T) {
	srv := fakeCasdoor(t, http.StatusOK, "ok", "success")
	h := newProbeHandler(t, nil)

	body := `{"endpoint":"` + srv.URL + `","client_id":"cid","client_secret":"csecret","organization":"org1"}`
	w := postProbe(t, h, body)
	if w.Code != http.StatusOK {
		t.Fatalf("probe status = %d body=%s", w.Code, w.Body.String())
	}
	var res casdoorProbeResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("response not json: %v", err)
	}
	if res.Status != "ok" {
		t.Fatalf("probe verdict = %q (%s), want ok", res.Status, res.Detail)
	}
	if res.ParamSource != "request" {
		t.Fatalf("param source = %q, want request", res.ParamSource)
	}
	if res.HTTPStatus != http.StatusOK || res.LatencyMS < 0 {
		t.Fatalf("probe metadata wrong: %+v", res)
	}
}

// TestCasdoorProbeAuthFailed 钉三态之 auth_failed：401 ⇒ 凭据错。
func TestCasdoorProbeAuthFailed(t *testing.T) {
	srv := fakeCasdoor(t, http.StatusUnauthorized, "error", "Unauthorized client")
	h := newProbeHandler(t, nil)

	body := `{"endpoint":"` + srv.URL + `","client_id":"bad","client_secret":"bad","organization":"org1"}`
	w := postProbe(t, h, body)
	var res casdoorProbeResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.Status != "auth_failed" {
		t.Fatalf("HTTP 401 verdict = %q, want auth_failed", res.Status)
	}
}

// TestCasdoorProbeAuthFailedBusinessEnvelope 钉三态之 auth_failed 的业务信封
// 形态：HTTP 200 但 status=error（Casdoor 把部分凭据错以信封形式返回）。
func TestCasdoorProbeAuthFailedBusinessEnvelope(t *testing.T) {
	srv := fakeCasdoor(t, http.StatusOK, "error", "application not found")
	h := newProbeHandler(t, nil)

	body := `{"endpoint":"` + srv.URL + `","client_id":"cid","client_secret":"cs","organization":"nope"}`
	w := postProbe(t, h, body)
	var res casdoorProbeResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.Status != "auth_failed" {
		t.Fatalf("envelope error verdict = %q, want auth_failed", res.Status)
	}
	if !strings.Contains(res.CasdoorMsg, "application not found") {
		t.Fatalf("casdoor_msg not surfaced: %q", res.CasdoorMsg)
	}
}

// TestCasdoorProbeUnreachable 钉三态之 unreachable：连不上（端口黑洞）。
func TestCasdoorProbeUnreachable(t *testing.T) {
	h := newProbeHandler(t, nil)

	// 关闭的本地端口 ⇒ TCP 连接拒绝 ⇒ network error 分支
	body := `{"endpoint":"http://127.0.0.1:1","client_id":"cid","client_secret":"cs","organization":"org1"}`
	w := postProbe(t, h, body)
	var res casdoorProbeResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.Status != "unreachable" {
		t.Fatalf("closed-port verdict = %q (%s), want unreachable", res.Status, res.Detail)
	}
	if res.HTTPStatus != 0 {
		t.Fatalf("unreachable should have http_status=0, got %d", res.HTTPStatus)
	}
}

// TestCasdoorProbeUnreachable5xx 钉 unreachable 的服务端错误形态：HTTP 500。
func TestCasdoorProbeUnreachable5xx(t *testing.T) {
	srv := fakeCasdoor(t, http.StatusInternalServerError, "error", "boom")
	h := newProbeHandler(t, nil)

	body := `{"endpoint":"` + srv.URL + `","client_id":"cid","client_secret":"cs","organization":"org1"}`
	w := postProbe(t, h, body)
	var res casdoorProbeResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.Status != "unreachable" {
		t.Fatalf("HTTP 500 verdict = %q, want unreachable (server-side failure)", res.Status)
	}
}

// TestCasdoorProbeFallsBackToRegistry 钉参数回落：请求只给 endpoint，
// 其余字段回落 registry 当前合并参数。
func TestCasdoorProbeFallsBackToRegistry(t *testing.T) {
	srv := fakeCasdoor(t, http.StatusOK, "ok", "success")
	h := newProbeHandler(t, &authplugin.CasdoorConfig{
		Endpoint:     srv.URL,
		ClientID:     "reg-id",
		ClientSecret: "registry-secret",
		Organization: "reg-org",
		Application:  "reg-app",
	})

	w := postProbe(t, h, "") // 空 body ⇒ 全部走 registry
	var res casdoorProbeResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if res.Status != "ok" {
		t.Fatalf("registry-fallback verdict = %q (%s), want ok", res.Status, res.Detail)
	}
	if res.ParamSource != "registry" {
		t.Fatalf("param source = %q, want registry", res.ParamSource)
	}
}

// TestCasdoorProbeMissingParamsRejected 钉 400：两边都缺必填字段 ⇒ 指路保存。
func TestCasdoorProbeMissingParamsRejected(t *testing.T) {
	h := newProbeHandler(t, nil)                                 // registry 无 casdoor 参数
	w := postProbe(t, h, `{"endpoint":"https://x.example.com"}`) // 缺 id/secret/org
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing-params probe status = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "client_id") {
		t.Fatalf("error should name missing fields: %s", w.Body.String())
	}
}

// TestCasdoorProbeMethodGuard 钉方法守卫：GET ⇒ 405。
func TestCasdoorProbeMethodGuard(t *testing.T) {
	h := newProbeHandler(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/plugin-config/casdoor/test-connection", nil)
	w := httptest.NewRecorder()
	h.HandleCasdoorTestConnection(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET probe status = %d, want 405", w.Code)
	}
	_ = context.Background()
}
