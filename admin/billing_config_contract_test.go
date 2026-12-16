package admin

// 计费配置端点契约门（2026-12-16 多级额度核实修复）。
//
// 钉住前端（windowQuota.ts#getBillingConfig / updateWindowQuotasConfig）与后端
// /api/admin/billing/configs/{tenant} 的契约：
//  1. GET 返回顶层 snake_case 扁平对象（tenant_id/billing_mode/plan_id/engine_config），
//     不是 Go 字段名、也不是包在 {"config":…} 里；
//  2. PATCH 与 PUT 都可达业务层（不再 405）；
//  3. 其它方法 405 且带 Allow: GET, PUT, PATCH。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/maas/billing"
)

type stubBillingConfigLoader struct {
	cfg *billing.BillingConfig
}

func (s *stubBillingConfigLoader) LoadByAPIKey(ctx context.Context, apiKey string) (*billing.BillingConfig, error) {
	return nil, nil
}
func (s *stubBillingConfigLoader) LoadByTenantID(ctx context.Context, tenantID string) (*billing.BillingConfig, error) {
	if s.cfg != nil && s.cfg.TenantID == tenantID {
		return s.cfg, nil
	}
	return nil, nil
}
func (s *stubBillingConfigLoader) LoadByUserID(ctx context.Context, userID string) (*billing.BillingConfig, error) {
	return nil, nil
}
func (s *stubBillingConfigLoader) PreloadHotConfigs(ctx context.Context, limit int) error { return nil }
func (s *stubBillingConfigLoader) InvalidateCache(ctx context.Context, tenantID string) error {
	return nil
}

func newBillingConfigTestHandler(t *testing.T) (*Handler, *stubBillingConfigLoader) {
	t.Helper()
	plan := int64(3)
	loader := &stubBillingConfigLoader{cfg: &billing.BillingConfig{
		TenantID:    "tenant_x",
		BillingMode: billing.ModeTokenPlan,
		PlanID:      &plan,
		EngineConfig: map[string]interface{}{
			"monthly_quota": float64(1000),
			"base_price":    float64(100),
			"overage_rate":  float64(0.5),
			"window_quotas": map[string]interface{}{
				"five_hour": map[string]interface{}{"limit_credits": float64(100), "overage_policy": "warn"},
			},
		},
		CacheHint: billing.CacheHint{Priority: 5, TTL: 300 * time.Second},
	}}
	h := &Handler{}
	h.SetBillingAdmin(billing.NewAdminAPI(nil, loader, nil, nil, nil, billing.NewBillingEngineFactory()))
	return h, loader
}

func TestBillingConfigGet_FlatSnakeCaseShape(t *testing.T) {
	h, _ := newBillingConfigTestHandler(t)
	rec := httptest.NewRecorder()
	h.handleBillingConfig(rec, httptest.NewRequest(http.MethodGet, "/api/admin/billing/configs/tenant_x", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET must 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response must be JSON: %v", err)
	}
	if body["tenant_id"] != "tenant_x" {
		t.Fatalf("top-level tenant_id missing, body=%s", rec.Body.String())
	}
	if body["billing_mode"] != "token_plan" {
		t.Fatalf("top-level billing_mode missing, body=%s", rec.Body.String())
	}
	ec, ok := body["engine_config"].(map[string]any)
	if !ok {
		t.Fatalf("top-level engine_config missing, body=%s", rec.Body.String())
	}
	if _, ok := ec["window_quotas"]; !ok {
		t.Fatalf("engine_config.window_quotas must round-trip, body=%s", rec.Body.String())
	}
	// 旧形状（Go 字段名 / 包壳）不得出现
	if strings.Contains(rec.Body.String(), `"config":`) || strings.Contains(rec.Body.String(), `"EngineConfig"`) {
		t.Fatalf("response must not leak legacy wrapped/Go-field shape: %s", rec.Body.String())
	}
	if body["cache_priority"].(float64) != 5 {
		t.Fatalf("cache_priority must be exposed, body=%s", rec.Body.String())
	}
	if body["cache_ttl_seconds"].(float64) != 300 {
		t.Fatalf("cache_ttl_seconds must be exposed, body=%s", rec.Body.String())
	}
}

func TestBillingConfigPatch_PutReachBusinessLayer(t *testing.T) {
	h, _ := newBillingConfigTestHandler(t)
	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		rec := httptest.NewRecorder()
		body := `{"engine_config":{"window_quotas":{"five_hour":{"limit_credits":200,"overage_policy":"block"}}}}`
		h.handleBillingConfig(rec, httptest.NewRequest(method, "/api/admin/billing/configs/tenant_x", strings.NewReader(body)))
		if rec.Code == http.StatusMethodNotAllowed {
			t.Fatalf("%s must not 405 anymore, body=%s", method, rec.Body.String())
		}
		// 本测试的 AdminAPI 无 DB 池 ⇒ 会走到 UpdateBillingConfig 并报 400 database not configured；
		// 关键是「已越过 405 的方法闸、进入业务层」。
		if !strings.Contains(rec.Body.String(), "database not configured") {
			t.Fatalf("%s must reach UpdateBillingConfig business layer, got %d body=%s", method, rec.Code, rec.Body.String())
		}
	}
}

func TestBillingConfigDelete_405WithAllow(t *testing.T) {
	h, _ := newBillingConfigTestHandler(t)
	rec := httptest.NewRecorder()
	h.handleBillingConfig(rec, httptest.NewRequest(http.MethodDelete, "/api/admin/billing/configs/tenant_x", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE must 405, got %d", rec.Code)
	}
	if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "PATCH") || !strings.Contains(allow, "PUT") {
		t.Fatalf("405 must advertise Allow: GET, PUT, PATCH; got %q", allow)
	}
}
