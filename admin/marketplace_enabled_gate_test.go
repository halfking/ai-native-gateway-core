package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestMarketplaceMockDisabledByDefault —— mock 插件市场**缺省关**的回归钉。
//
// ★ 2026-12-14 12h 审计轮补（P0）★★
// ★ 背景：5 个 marketplace handler 返回的是硬编码 mock 数据（0 次 DB 访问），
// ★ 而路由曾被**无条件注册** ⇒ 生产上把「写死的假插件」当真实插件事实发出去。
// ★ 本用例钉住「缺省关 ⇒ 503 + 明确 code」这个行为，防止后续被顺手改回常开。
func TestMarketplaceMockDisabledByDefault(t *testing.T) {
	t.Setenv("LLM_GATEWAY_MARKETPLACE_ENABLED", "")

	cases := []struct {
		name    string
		handler http.HandlerFunc
		method  string
		body    string
	}{
		{"list", HandleListMarketplacePlugins, http.MethodGet, ""},
		{"get", HandleGetMarketplacePlugin, http.MethodGet, ""},
		{"purchase", HandlePurchasePlugin, http.MethodPost, `{"plugin_id":"c06-provider"}`},
		{"install", HandleInstallPlugin, http.MethodPost, `{"plugin_id":"c06-provider"}`},
		{"my-plugins", HandleListMyPlugins, http.MethodGet, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/v1/marketplace/x", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("缺省关时 %s 应返回 503，实际 %d（body=%s）", tc.name, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "marketplace_not_enabled") {
				t.Fatalf("503 响应里应有明确 code marketplace_not_enabled，实际 body=%s", rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "Provider Pool Plugin") {
				t.Fatalf("缺省关时不得回吐 mock 插件数据，实际 body=%s", rec.Body.String())
			}
		})
	}
}
