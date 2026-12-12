package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
