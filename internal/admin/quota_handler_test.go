package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/routing/quota"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetSupplierQuotasHandler_Success 验证成功返回供应商配额列表。
func TestGetSupplierQuotasHandler_Success(t *testing.T) {
	mock := quota.NewMockSupplierQuotaAggregator()
	handler := GetSupplierQuotasHandler(mock)

	req := httptest.NewRequest("GET", "/api/admin/quota/suppliers?tenant_id=test-tenant-001", nil)
	w := httptest.NewRecorder()

	handler(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	// 解析响应 JSON
	var response map[string][]quota.SupplierQuotaStatus
	err := json.NewDecoder(w.Body).Decode(&response)
	require.NoError(t, err)

	// 验证响应格式
	suppliers, ok := response["suppliers"]
	require.True(t, ok, "响应应该包含 suppliers 字段")
	assert.Len(t, suppliers, 3, "应该返回 3 个供应商")

	// 验证第一个供应商数据
	assert.Equal(t, "openai", suppliers[0].SupplierID)
	assert.Equal(t, "test-tenant-001", suppliers[0].TenantID)
	assert.Equal(t, "tokenplan", suppliers[0].BillingMode)
	assert.Equal(t, int64(1000000), suppliers[0].MonthlyQuota)
}

// TestGetSupplierQuotasHandler_MissingTenantID 验证缺少 tenant_id 时返回 400。
func TestGetSupplierQuotasHandler_MissingTenantID(t *testing.T) {
	mock := quota.NewMockSupplierQuotaAggregator()
	handler := GetSupplierQuotasHandler(mock)

	req := httptest.NewRequest("GET", "/api/admin/quota/suppliers", nil)
	w := httptest.NewRecorder()

	handler(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "tenant_id")
}

// TestGetSupplierQuotasHandler_AggregatorError 验证 aggregator 错误时返回 500。
func TestGetSupplierQuotasHandler_AggregatorError(t *testing.T) {
	mock := quota.NewMockSupplierQuotaAggregator()
	mock.Err = assert.AnError

	handler := GetSupplierQuotasHandler(mock)

	req := httptest.NewRequest("GET", "/api/admin/quota/suppliers?tenant_id=test-tenant-001", nil)
	w := httptest.NewRecorder()

	handler(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// TestGetSupplierQuotasHandler_EmptyResult 验证租户无供应商时返回空数组。
func TestGetSupplierQuotasHandler_EmptyResult(t *testing.T) {
	mock := quota.NewMockSupplierQuotaAggregator()
	mock.Statuses = []quota.SupplierQuotaStatus{} // 空列表

	handler := GetSupplierQuotasHandler(mock)

	req := httptest.NewRequest("GET", "/api/admin/quota/suppliers?tenant_id=empty-tenant", nil)
	w := httptest.NewRecorder()

	handler(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response map[string][]quota.SupplierQuotaStatus
	err := json.NewDecoder(w.Body).Decode(&response)
	require.NoError(t, err)

	suppliers := response["suppliers"]
	assert.Empty(t, suppliers, "应该返回空数组")
}

// TestSimulateRoutingHandler_Success 验证成功模拟路由决策。
func TestSimulateRoutingHandler_Success(t *testing.T) {
	mock := quota.NewMockSupplierQuotaAggregator()
	router := quota.NewDefaultQuotaAwareRouter(mock)
	handler := SimulateRoutingHandler(router)

	body := `{"tenant_id":"test-tenant-001","candidates":["openai","anthropic","deepseek"]}`
	req := httptest.NewRequest("POST", "/api/admin/quota/simulate", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	handler(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	// 解析响应
	var response map[string][]quota.ScoredSupplier
	err := json.NewDecoder(w.Body).Decode(&response)
	require.NoError(t, err)

	scored := response["scored_suppliers"]
	require.Len(t, scored, 3)

	// 验证优先级：openai > anthropic > deepseek
	assert.Equal(t, "openai", scored[0].SupplierID)
	assert.Equal(t, "anthropic", scored[1].SupplierID)
	assert.Equal(t, "deepseek", scored[2].SupplierID)
	assert.Greater(t, scored[0].Score, scored[1].Score)
}

// TestSimulateRoutingHandler_InvalidJSON 验证无效 JSON 返回 400。
func TestSimulateRoutingHandler_InvalidJSON(t *testing.T) {
	mock := quota.NewMockSupplierQuotaAggregator()
	router := quota.NewDefaultQuotaAwareRouter(mock)
	handler := SimulateRoutingHandler(router)

	req := httptest.NewRequest("POST", "/api/admin/quota/simulate", strings.NewReader("invalid json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	handler(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestSimulateRoutingHandler_MissingFields 验证缺少必需字段返回 400。
func TestSimulateRoutingHandler_MissingFields(t *testing.T) {
	mock := quota.NewMockSupplierQuotaAggregator()
	router := quota.NewDefaultQuotaAwareRouter(mock)
	handler := SimulateRoutingHandler(router)

	body := `{"candidates":["openai"]}`
	req := httptest.NewRequest("POST", "/api/admin/quota/simulate", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	handler(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "tenant_id")
}

// TestSimulateRoutingHandler_RouterError 验证 router 错误返回 500。
func TestSimulateRoutingHandler_RouterError(t *testing.T) {
	mock := quota.NewMockSupplierQuotaAggregator()
	mock.Err = assert.AnError
	router := quota.NewDefaultQuotaAwareRouter(mock)
	handler := SimulateRoutingHandler(router)

	body := `{"tenant_id":"test-tenant-001","candidates":["openai"]}`
	req := httptest.NewRequest("POST", "/api/admin/quota/simulate", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	handler(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}
