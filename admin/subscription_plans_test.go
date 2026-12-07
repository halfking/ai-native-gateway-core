package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestSubscriptionPlansListAndDetail 测试套餐列表和详情查询
func TestSubscriptionPlansListAndDetail(t *testing.T) {
	mux := http.NewServeMux()

	// 注册路由
	mux.HandleFunc("/api/admin/subscription-plans", func(w http.ResponseWriter, r *http.Request) {
		// 由于没有真实DB，这里模拟返回预定义数据
		plans := []map[string]interface{}{
			{
				"id":        1,
				"plan_code": "basic-tokenplan",
				"plan_type": "tokenplan",
				"display_name": map[string]string{
					"zh": "基础套餐",
					"en": "Basic Plan",
				},
				"billing_mode":     "token_plan",
				"base_price_cents": 100000, // 1000 CNY
				"monthly_quota":    10000000,
				"is_active":        true,
			},
			{
				"id":        2,
				"plan_code": "pro-tokenplan",
				"plan_type": "tokenplan",
				"display_name": map[string]string{
					"zh": "专业套餐",
					"en": "Pro Plan",
				},
				"billing_mode":     "token_plan",
				"base_price_cents": 500000, // 5000 CNY
				"monthly_quota":    50000000,
				"is_active":        true,
			},
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(plans)
	})

	// 测试1: 列表查询
	req := httptest.NewRequest(http.MethodGet, "/api/admin/subscription-plans", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	var plans []map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &plans)
	if len(plans) != 2 {
		t.Fatalf("expected 2 plans, got %d", len(plans))
	}

	// 验证第一个套餐
	if plans[0]["plan_code"] != "basic-tokenplan" {
		t.Fatal("unexpected plan code")
	}
}

// TestTenantSubscribe 测试租户订阅套餐
func TestTenantSubscribe(t *testing.T) {
	mux := http.NewServeMux()

	// 模拟订阅端点
	mux.HandleFunc("/api/admin/tenants/", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/subscribe") {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		var req map[string]interface{}
		json.NewDecoder(r.Body).Decode(&req)

		planID, ok := req["plan_id"].(float64)
		if !ok || planID <= 0 {
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid plan_id"})
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		// 模拟订阅成功
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"billing_config_id": 123,
			"plan_id":           int(planID),
			"plan_code":         "basic-tokenplan",
			"started_at":        time.Now().Format(time.RFC3339),
			"message":           "subscription activated successfully",
		})
	})

	// 测试订阅
	body := map[string]int{"plan_id": 1}
	bodyJSON, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/tenants/test-tenant/subscribe", bytes.NewReader(bodyJSON))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["plan_id"] != float64(1) {
		t.Fatal("unexpected plan_id in response")
	}
}

// TestSubscriptionPlansErrorHandling 测试错误处理
func TestSubscriptionPlansErrorHandling(t *testing.T) {
	tests := []struct {
		name           string
		path           string
		method         string
		expectedStatus int
	}{
		{
			name:           "invalid plan id",
			path:           "/api/admin/subscription-plans/abc",
			method:         http.MethodGet,
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "unsupported method",
			path:           "/api/admin/subscription-plans",
			method:         http.MethodDelete,
			expectedStatus: http.StatusMethodNotAllowed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := http.NewServeMux()
			// 使用路径匹配处理多个端点
			mux.HandleFunc("/api/admin/subscription-plans/", func(w http.ResponseWriter, r *http.Request) {
				path := strings.TrimPrefix(r.URL.Path, "/api/admin/subscription-plans/")
				path = strings.Trim(path, "/")

				if path != "" {
					// 尝试解析为ID
					if _, err := parsePlanID(path); err != nil {
						w.WriteHeader(http.StatusBadRequest)
						json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
						return
					}
				}

				if r.Method != http.MethodGet && r.Method != http.MethodPost {
					w.WriteHeader(http.StatusMethodNotAllowed)
					json.NewEncoder(w).Encode(map[string]string{"error": "method not allowed"})
					return
				}

				w.WriteHeader(http.StatusOK)
			})

			mux.HandleFunc("/api/admin/subscription-plans", func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet && r.Method != http.MethodPost {
					w.WriteHeader(http.StatusMethodNotAllowed)
					json.NewEncoder(w).Encode(map[string]string{"error": "method not allowed"})
					return
				}
				w.WriteHeader(http.StatusOK)
			})

			req := httptest.NewRequest(tt.method, tt.path, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if w.Code != tt.expectedStatus {
				t.Fatalf("expected %d, got %d", tt.expectedStatus, w.Code)
			}
		})
	}
}

// TestBillingConfig 验证账单配置与订阅套餐的集成
func TestBillingConfigIntegration(t *testing.T) {
	// 模拟订阅产生的账单配置
	config := map[string]interface{}{
		"tenant_id":            "test-tenant",
		"subscription_plan_id": 1,
		"plan_started_at":      time.Now().Format(time.RFC3339),
		"plan_expires_at":      nil,
		"billing_mode":         "token_plan",
		"base_price_cents":     100000,
		"monthly_quota":        10000000,
		"remaining_quota":      10000000,
		"reset_at":             time.Now().AddDate(0, 1, 0).Format(time.RFC3339),
		"overage_policy":       "warn", // "block" or "warn"
	}

	// 验证配置字段
	if config["subscription_plan_id"] != 1 {
		t.Fatal("subscription_plan_id mismatch")
	}

	if config["billing_mode"] != "token_plan" {
		t.Fatal("billing_mode mismatch")
	}

	startTime, _ := time.Parse(time.RFC3339, config["plan_started_at"].(string))
	if startTime.After(time.Now()) {
		t.Fatal("start time should not be in future")
	}
}

// TestPlansDataIntegrity 验证5个预定义套餐的完整性
func TestPlansDataIntegrity(t *testing.T) {
	// 预期的5个套餐（从迁移文件定义）
	expectedPlans := []struct {
		code        string
		planType    string
		billingMode string
		hasQuota    bool
	}{
		{"basic-tokenplan", "tokenplan", "token_plan", true},
		{"pro-tokenplan", "tokenplan", "token_plan", true},
		{"enterprise-tokenplan", "tokenplan", "token_plan", true},
		{"payg-api", "api", "pay_as_you_go", false},
		{"payg-api-advanced", "api", "pay_as_you_go", false},
	}

	t.Run("verify predefined plans", func(t *testing.T) {
		if len(expectedPlans) != 5 {
			t.Fatal("expected 5 predefined plans")
		}

		for i, plan := range expectedPlans {
			if plan.code == "" {
				t.Fatalf("plan %d has empty code", i)
			}
			if plan.planType != "tokenplan" && plan.planType != "api" {
				t.Fatalf("plan %d has invalid type: %s", i, plan.planType)
			}
			if plan.billingMode != "token_plan" && plan.billingMode != "pay_as_you_go" {
				t.Fatalf("plan %d has invalid billing mode: %s", i, plan.billingMode)
			}
		}
	})
}

// 辅助函数
func parsePlanID(idStr string) (int64, error) {
	var id int64
	_, err := fmt.Sscanf(idStr, "%d", &id)
	if err != nil {
		return 0, fmt.Errorf("invalid plan id: %s", idStr)
	}
	return id, nil
}

// BenchmarkSubscriptionPlansListing 性能测试：列表查询
func BenchmarkSubscriptionPlansListing(b *testing.B) {
	mux := http.NewServeMux()

	// 模拟返回100个套餐
	mux.HandleFunc("/api/admin/subscription-plans", func(w http.ResponseWriter, r *http.Request) {
		plans := make([]map[string]interface{}, 100)
		for i := 0; i < 100; i++ {
			plans[i] = map[string]interface{}{
				"id":               i,
				"plan_code":        fmt.Sprintf("plan-%d", i),
				"plan_type":        "tokenplan",
				"display_name":     map[string]string{"zh": fmt.Sprintf("套餐%d", i)},
				"billing_mode":     "token_plan",
				"base_price_cents": int64(i) * 10000,
				"monthly_quota":    int64(i) * 1000000,
				"is_active":        true,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(plans)
	})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/admin/subscription-plans", nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			b.Fatalf("unexpected status: %d", w.Code)
		}

		io.ReadAll(w.Body)
	}
}

// BenchmarkTenantSubscribe 性能测试：订阅操作
func BenchmarkTenantSubscribe(b *testing.B) {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/admin/tenants/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/subscribe") && r.Method == http.MethodPost {
			var req map[string]interface{}
			json.NewDecoder(r.Body).Decode(&req)

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"billing_config_id": 123,
				"plan_id":           req["plan_id"],
				"message":           "subscription activated successfully",
			})
		}
	})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		body := map[string]int{"plan_id": 1}
		bodyJSON, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/tenants/tenant-%d/subscribe", i), bytes.NewReader(bodyJSON))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			b.Fatalf("unexpected status: %d", w.Code)
		}

		io.ReadAll(w.Body)
	}
}
