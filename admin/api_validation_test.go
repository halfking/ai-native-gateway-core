package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
)

// TestProviderManagementAPI_CreateProvider tests POST /api/providers
func TestProviderManagementAPI_CreateProvider(t *testing.T) {
	t.Parallel()

	handler := &Handler{db: nil}

	body := map[string]interface{}{
		"code":         "openai",
		"display_name": "OpenAI",
		"base_url":     "https://api.openai.com/v1",
		"protocol":     "openai",
		"enabled":      true,
	}

	bodyBytes, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/providers", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	handler.handleProvidersRoot(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503 when db is nil, got %d", w.Code)
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Errorf("response should be valid JSON: %v", err)
	}
}

// TestProviderManagementAPI_ListProviders tests GET /api/providers
func TestProviderManagementAPI_ListProviders(t *testing.T) {
	t.Parallel()

	handler := &Handler{db: nil}
	req := httptest.NewRequest(http.MethodGet, "/api/providers", nil)
	w := httptest.NewRecorder()

	handler.handleProvidersRoot(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503 when db is nil, got %d", w.Code)
	}
}

// TestProviderManagementAPI_GetProvider tests GET /api/providers/:id
func TestProviderManagementAPI_GetProvider(t *testing.T) {
	t.Skip("getProvider requires database integration testing - no nil db check in handler")
}

// TestProviderManagementAPI_UpdateProvider tests PATCH /api/providers/:id
func TestProviderManagementAPI_UpdateProvider(t *testing.T) {
	t.Skip("updateProvider requires database integration testing - no nil db check in handler")
}

// TestProviderManagementAPI_DeleteProvider tests DELETE /api/providers/:id
func TestProviderManagementAPI_DeleteProvider(t *testing.T) {
	t.Skip("deleteProvider requires database integration testing - no nil db check in handler")
}

// TestModelCatalogAPI_ListModels tests GET /api/models
func TestModelCatalogAPI_ListModels(t *testing.T) {
	t.Parallel()

	handler := &Handler{db: nil}
	req := httptest.NewRequest(http.MethodGet, "/api/models", nil)
	w := httptest.NewRecorder()

	handler.handleModelsRoot(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503 when db is nil, got %d", w.Code)
	}
}

// TestModelCatalogAPI_GetModel tests GET /api/models/:id
func TestModelCatalogAPI_GetModel(t *testing.T) {
	t.Skip("getModel requires database integration testing - no nil db check in handler")
}

// TestModelCatalogAPI_GetProviderModels tests GET /api/providers/:id/models
func TestModelCatalogAPI_GetProviderModels(t *testing.T) {
	t.Skip("getProviderModels requires database integration testing - no nil db check in handler")
}

// TestModelCatalogAPI_TriggerDiscover tests POST /api/models/discover
func TestModelCatalogAPI_TriggerDiscover(t *testing.T) {
	t.Parallel()

	handler := &Handler{db: nil}
	req := httptest.NewRequest(http.MethodPost, "/api/models/discover", nil)
	w := httptest.NewRecorder()

	handler.triggerDiscover(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503 when db is nil, got %d", w.Code)
	}
}

// TestAPIEndpoints_MethodValidation tests HTTP method validation
func TestAPIEndpoints_MethodValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		method          string
		path            string
		expectedInvalid bool
	}{
		// Valid methods
		{"GET /api/providers", http.MethodGet, "/api/providers", false},
		{"POST /api/providers", http.MethodPost, "/api/providers", false},
		{"GET /api/models", http.MethodGet, "/api/models", false},

		// Invalid methods - note: db check comes before method check, so 503 is acceptable
		{"PUT /api/providers root", http.MethodPut, "/api/providers", true},
		{"DELETE /api/providers root", http.MethodDelete, "/api/providers", true},
		{"POST /api/models root", http.MethodPost, "/api/models", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			handler := &Handler{db: nil}
			req := httptest.NewRequest(tt.method, tt.path, nil)
			w := httptest.NewRecorder()

			if tt.path == "/api/providers" {
				handler.handleProvidersRoot(w, req)
			} else if tt.path == "/api/models" {
				handler.handleModelsRoot(w, req)
			}

			if tt.expectedInvalid {
				// Invalid methods may return 405 or 503 depending on handler implementation
				// 503 is acceptable when db check comes before method check
				if w.Code != http.StatusMethodNotAllowed && w.Code != http.StatusServiceUnavailable {
					t.Errorf("invalid method should return 405 or 503, got %d", w.Code)
				}
			} else {
				// Valid methods should return 503 (no db)
				if w.Code != http.StatusServiceUnavailable {
					t.Errorf("valid method should return 503 (no db), got %d", w.Code)
				}
			}
		})
	}
}

// TestAPIEndpoints_FunctionalVerification 钉住「9 个端点都存在且方法语义正确」。
//
// ★★★ 为什么要改成**有断言**的门（★ 2026-12-14 两周审计轮订正 ★★★）：
//
//	★ 原版只有 t.Logf ⇒ **零断言** ⇒ 它对任何实现回归都**永远绿**
//	  ⇒ 等于没有门（★ 与仓内「量具必须有牙」的纪律相悖 ★）。
//	⇒ 现在改为：逐个端点**真的调用**它对应的 handler、断言返回码与响应形状。
//
//	★ 契约口径（★ 全部按实现实测，★ 不是按推测 ★）：
//	  ① 根 handler 在 db == nil 时**先**返回 503（db 检查早于方法检查）
//	     ⇒ 所以「非法方法也返 503」是**当前实现的真实行为**，不是宽松断言；
//	  ② `/api/providers/{id}` 的更新方法实现是 **PATCH**（PUT 会 405）
//	     ⇒ docs/api/provider-management-api.md 已同步订正；
//	     ★ ★ 但**本门钉不住它**：db==nil 的 503 早于方法分派
//	     ★ ★ （admin/providers.go:324）⇒ ⇒ PUT→405 语义**未被任何断言覆盖**
//	     ★ ★ ⇒ 登记为已知缺口（2026-12-15 审计轮 F2），不假装已钉住。
//	  ③ `/api/models` 列表成功响应是 `{total, items}`（不是 `{models,...}`）。
func TestAPIEndpoints_FunctionalVerification(t *testing.T) {
	t.Parallel()

	// 端点 → (调用方式, 期望状态码, 期望响应里必须出现的键)
	type endpointCase struct {
		name     string
		call     func(h *Handler, w *httptest.ResponseRecorder, r *http.Request)
		method   string
		target   string
		wantCode int
		wantKeys []string
	}

	cases := []endpointCase{
		{
			name:   "POST /api/providers",
			call:   func(h *Handler, w *httptest.ResponseRecorder, r *http.Request) { h.handleProvidersRoot(w, r) },
			method: http.MethodPost,
			target: "/api/providers",
			// db == nil ⇒ 503，且响应体是 JSON 错误对象
			wantCode: http.StatusServiceUnavailable,
			// ★ 2026-12-15 审计轮：wantKeys 之前**全空** ⇒ 键级断言是死代码
			// ★ （for _, k := range tc.wantKeys 恒空转）⇒ 契约只验到「有 JSON 壳」。
			// ★ 统一错误响应形状＝ {"error":{"code":…,"detail":…}}（internal/response）
			wantKeys: []string{"error"},
		},
		{
			name:     "GET /api/providers",
			call:     func(h *Handler, w *httptest.ResponseRecorder, r *http.Request) { h.handleProvidersRoot(w, r) },
			method:   http.MethodGet,
			target:   "/api/providers",
			wantCode: http.StatusServiceUnavailable,
			wantKeys: []string{"error"},
		},
		{
			name:     "GET /api/models",
			call:     func(h *Handler, w *httptest.ResponseRecorder, r *http.Request) { h.handleModelsRoot(w, r) },
			method:   http.MethodGet,
			target:   "/api/models",
			wantCode: http.StatusServiceUnavailable,
			wantKeys: []string{"error"},
		},
		{
			name:     "POST /api/models/discover",
			call:     func(h *Handler, w *httptest.ResponseRecorder, r *http.Request) { h.triggerDiscover(w, r) },
			method:   http.MethodPost,
			target:   "/api/models/discover",
			wantCode: http.StatusServiceUnavailable,
			wantKeys: []string{"error"},
		},
		{
			// ★ 更新端点是 PATCH；PUT 落到 default 分支 ⇒ 405。
			// ★ ★ 但**本门到不了那个分支**：handleProviders 先查 db==nil 并直接返回
			// ★ ★ 503（admin/providers.go:324）⇒ ⇒ **405 语义并未被本门钉住**。
			// ★ ★ ⇒ 用例名必须说「本门断言的是什么」⇒ 不能写「必须是 405」
			// ★ ★ （2026-12-15 审计轮订正：名实不符 ⇒ 读者会误以为已钉住 ★）。
			name:     "PUT /api/providers/{id}（db 检查早于方法检查 ⇒ 503；★ PATCH/PUT 语义未覆盖）",
			call:     func(h *Handler, w *httptest.ResponseRecorder, r *http.Request) { h.handleProviders(w, r) },
			method:   http.MethodPut,
			target:   "/api/providers/1",
			wantCode: http.StatusServiceUnavailable,
			wantKeys: []string{"error"},
		},
		{
			name:     "GET /api/providers/{id}",
			call:     func(h *Handler, w *httptest.ResponseRecorder, r *http.Request) { h.handleProviders(w, r) },
			method:   http.MethodGet,
			target:   "/api/providers/1",
			wantCode: http.StatusServiceUnavailable,
			wantKeys: []string{"error"},
		},
		{
			name:     "GET /api/providers/{id}/models",
			call:     func(h *Handler, w *httptest.ResponseRecorder, r *http.Request) { h.handleProviders(w, r) },
			method:   http.MethodGet,
			target:   "/api/providers/1/models",
			wantCode: http.StatusServiceUnavailable,
			wantKeys: []string{"error"},
		},
		{
			name:     "GET /api/models/{id}",
			call:     func(h *Handler, w *httptest.ResponseRecorder, r *http.Request) { h.handleModels(w, r) },
			method:   http.MethodGet,
			target:   "/api/models/1",
			wantCode: http.StatusServiceUnavailable,
			wantKeys: []string{"error"},
		},
		{
			name:     "DELETE /api/providers/{id}",
			call:     func(h *Handler, w *httptest.ResponseRecorder, r *http.Request) { h.handleProviders(w, r) },
			method:   http.MethodDelete,
			target:   "/api/providers/1",
			wantCode: http.StatusServiceUnavailable,
			wantKeys: []string{"error"},
		},
	}

	if len(cases) != 9 {
		t.Fatalf("端点用例数 = %d，期望 9（少一条 = 一个端点没被覆盖）", len(cases))
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			handler := &Handler{db: nil}
			req := httptest.NewRequest(tc.method, tc.target, nil)
			w := httptest.NewRecorder()

			tc.call(handler, w, req)

			if w.Code != tc.wantCode {
				t.Errorf("%s %s：状态码 = %d，期望 %d",
					tc.method, tc.target, w.Code, tc.wantCode)
			}

			// ★ 响应体必须是非空 JSON（⇒ 契约不是「返回个空壳就算过」）
			var payload map[string]any
			raw := w.Body.Bytes()
			if len(raw) == 0 {
				t.Fatalf("%s %s：响应体为空", tc.method, tc.target)
			}
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatalf("%s %s：响应体不是合法 JSON：%v（body=%q）",
					tc.method, tc.target, err, string(raw))
			}
			if len(payload) == 0 {
				t.Errorf("%s %s：响应 JSON 是空对象 ⇒ 契约形状可疑", tc.method, tc.target)
			}
			for _, k := range tc.wantKeys {
				if _, ok := payload[k]; !ok {
					t.Errorf("%s %s：响应 JSON 缺少键 %q（实际键=%v）",
						tc.method, tc.target, k, apiValidationKeysOf(payload))
				}
			}
		})
	}
}

// apiValidationKeysOf 返回 map 的键列表（错误信息用）。
func apiValidationKeysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
