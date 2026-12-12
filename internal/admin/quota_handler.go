package admin

import (
	"encoding/json"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/internal/routing/quota"
)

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
