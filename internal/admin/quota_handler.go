package admin

import (
	"encoding/json"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/internal/routing/quota"
)

// maxQuotaRequestBodyBytes 是 quota 端点请求体的上限（★ 2026-12-13 12h 审计轮 F9 · P2 ★）。
//
// ★ 此前 `json.NewDecoder(r.Body).Decode(…)` **无上限** ⇒ 请求体可以无限大
// ⇒ 一次性 POST 就能把网关进程的内存吃满（★ 请求数据转换面 ★）。
// ⇒ 处置：按仓内既有约定（admin/handler.go 的 maxAdminBodySize 等）加 MaxBytesReader。
const maxQuotaRequestBodyBytes = 1 << 20 // 1 MiB

// GetSupplierQuotasHandler returns an HTTP handler for GET /api/admin/quota/suppliers.
//
// This endpoint returns the quota status for all suppliers associated with a tenant.
//
// Query parameters:
//   - tenant_id (required): The tenant identifier
//
// Response (200 OK):
//
//	{
//	  "suppliers": [
//	    {
//	      "supplier_id": "openai",
//	      "tenant_id": "tenant-001",
//	      "billing_mode": "tokenplan",
//	      "monthly_quota": 1000000,
//	      "used_quota": 500000,
//	      "remaining_quota": 500000,
//	      "overage_rate": 1.5,
//	      "is_over_quota": false,
//	      "last_updated": "2024-12-11T..."
//	    }
//	  ]
//	}
//
// Error responses:
//   - 400 Bad Request: Missing tenant_id parameter
//   - 500 Internal Server Error: Failed to query quota statuses
func GetSupplierQuotasHandler(aggregator quota.SupplierQuotaAggregator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Extract tenant_id from query parameters
		tenantID := r.URL.Query().Get("tenant_id")
		if tenantID == "" {
			http.Error(w, "tenant_id query parameter is required", http.StatusBadRequest)
			return
		}

		// Query quota statuses from aggregator
		statuses, err := aggregator.GetQuotaStatuses(r.Context(), tenantID)
		if err != nil {
			http.Error(w, "failed to query quota statuses: "+err.Error(), http.StatusInternalServerError)
			return
		}

		// Build response JSON
		response := map[string]interface{}{
			"suppliers": statuses,
		}

		// Write JSON response
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			http.Error(w, "failed to encode response: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
}

// SimulateRoutingHandler returns an HTTP handler for POST /api/admin/quota/simulate.
//
// This endpoint simulates routing decisions based on quota awareness, showing
// how suppliers would be scored and prioritized for a given tenant.
//
// Request body (JSON):
//
//	{
//	  "tenant_id": "tenant-001",
//	  "candidates": ["openai", "anthropic", "deepseek"]
//	}
//
// Response (200 OK):
//
//	{
//	  "scored_suppliers": [
//	    {
//	      "supplier_id": "openai",
//	      "score": 0.95,
//	      "quota_status": { ... },
//	      "reason": "tokenplan with 50% quota remaining"
//	    }
//	  ]
//	}
//
// Error responses:
//   - 400 Bad Request: Invalid JSON or missing required fields
//   - 500 Internal Server Error: Failed to simulate routing
func SimulateRoutingHandler(router quota.QuotaAwareRouter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Parse request body
		var req struct {
			TenantID   string   `json:"tenant_id"`
			Candidates []string `json:"candidates"`
		}

		// ★ 请求体上限（★ 2026-12-13 12h 审计轮 F9 · P2 ★）：此前无上限 ⇒
		// 一个超大 body 就能把网关进程的内存吃满。
		r.Body = http.MaxBytesReader(w, r.Body, maxQuotaRequestBodyBytes)

		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}

		// Validate required fields
		if req.TenantID == "" {
			http.Error(w, "tenant_id is required", http.StatusBadRequest)
			return
		}

		if len(req.Candidates) == 0 {
			http.Error(w, "candidates array is required and cannot be empty", http.StatusBadRequest)
			return
		}

		// Simulate routing by calling router.ScoreSuppliers
		scored, err := router.ScoreSuppliers(r.Context(), req.TenantID, req.Candidates)
		if err != nil {
			http.Error(w, "failed to simulate routing: "+err.Error(), http.StatusInternalServerError)
			return
		}

		// Build response JSON
		response := map[string]interface{}{
			"scored_suppliers": scored,
		}

		// Write JSON response
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			http.Error(w, "failed to encode response: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
}
