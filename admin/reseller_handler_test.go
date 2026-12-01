package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestListResellers(t *testing.T) {
	h := &Handler{}

	t.Run("empty list", func(t *testing.T) {
		resellerStoreMu.Lock()
		resellerStore = make(map[string]*Reseller) // 清空
		resellerStoreMu.Unlock()

		req := httptest.NewRequest(http.MethodGet, "/api/resellers", nil)
		w := httptest.NewRecorder()
		h.listResellers(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", w.Code)
		}

		var list []*Reseller
		if err := json.NewDecoder(w.Body).Decode(&list); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(list) != 0 {
			t.Errorf("want empty list, got %d items", len(list))
		}
	})

	t.Run("non-empty list", func(t *testing.T) {
		resellerStoreMu.Lock()
		resellerStore = make(map[string]*Reseller)
		resellerStore["test-id"] = &Reseller{
			ID:             "test-id",
			Name:           "Test Reseller",
			ContactEmail:   "test@example.com",
			CommissionRate: 0.15,
			Status:         "active",
		}
		resellerStoreMu.Unlock()

		req := httptest.NewRequest(http.MethodGet, "/api/resellers", nil)
		w := httptest.NewRecorder()
		h.listResellers(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", w.Code)
		}

		var list []*Reseller
		if err := json.NewDecoder(w.Body).Decode(&list); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("want 1 item, got %d", len(list))
		}
		if list[0].Name != "Test Reseller" {
			t.Errorf("want name 'Test Reseller', got %q", list[0].Name)
		}
	})
}

func TestCreateReseller(t *testing.T) {
	h := &Handler{}

	t.Run("success", func(t *testing.T) {
		resellerStoreMu.Lock()
		resellerStore = make(map[string]*Reseller)
		resellerStoreMu.Unlock()

		payload := map[string]interface{}{
			"name":            "New Reseller",
			"contact_email":   "new@example.com",
			"commission_rate": 0.2,
			"status":          "active",
		}
		body, _ := json.Marshal(payload)

		req := httptest.NewRequest(http.MethodPost, "/api/resellers", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.createReseller(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
		}

		var rs Reseller
		if err := json.NewDecoder(w.Body).Decode(&rs); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if rs.Name != "New Reseller" {
			t.Errorf("want name 'New Reseller', got %q", rs.Name)
		}
		if rs.CommissionRate != 0.2 {
			t.Errorf("want rate 0.2, got %f", rs.CommissionRate)
		}
		if rs.ID == "" {
			t.Error("want non-empty ID")
		}
	})

	t.Run("empty name", func(t *testing.T) {
		payload := map[string]interface{}{
			"name":            "",
			"contact_email":   "test@example.com",
			"commission_rate": 0.1,
		}
		body, _ := json.Marshal(payload)

		req := httptest.NewRequest(http.MethodPost, "/api/resellers", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.createReseller(w, req)

		if w.Code != http.StatusBadRequest {
			t.Errorf("want 400, got %d", w.Code)
		}
	})

	t.Run("invalid email", func(t *testing.T) {
		payload := map[string]interface{}{
			"name":            "Test",
			"contact_email":   "invalid-email",
			"commission_rate": 0.1,
		}
		body, _ := json.Marshal(payload)

		req := httptest.NewRequest(http.MethodPost, "/api/resellers", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.createReseller(w, req)

		if w.Code != http.StatusBadRequest {
			t.Errorf("want 400, got %d", w.Code)
		}
	})

	t.Run("rate out of range", func(t *testing.T) {
		payload := map[string]interface{}{
			"name":            "Test",
			"commission_rate": 1.5,
		}
		body, _ := json.Marshal(payload)

		req := httptest.NewRequest(http.MethodPost, "/api/resellers", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.createReseller(w, req)

		if w.Code != http.StatusBadRequest {
			t.Errorf("want 400, got %d", w.Code)
		}
	})

	t.Run("invalid status", func(t *testing.T) {
		payload := map[string]interface{}{
			"name":            "Test",
			"commission_rate": 0.1,
			"status":          "unknown",
		}
		body, _ := json.Marshal(payload)

		req := httptest.NewRequest(http.MethodPost, "/api/resellers", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.createReseller(w, req)

		if w.Code != http.StatusBadRequest {
			t.Errorf("want 400, got %d", w.Code)
		}
	})
}

func TestGetResellerDetail(t *testing.T) {
	h := &Handler{}

	t.Run("success", func(t *testing.T) {
		resellerStoreMu.Lock()
		resellerStore = make(map[string]*Reseller)
		resellerStore["test-id"] = &Reseller{
			ID:             "test-id",
			Name:           "Test Reseller",
			ContactEmail:   "test@example.com",
			CommissionRate: 0.15,
			Status:         "active",
		}
		resellerStoreMu.Unlock()

		req := httptest.NewRequest(http.MethodGet, "/api/resellers/test-id", nil)
		w := httptest.NewRecorder()
		h.getResellerDetail(w, req, "test-id")

		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", w.Code)
		}

		var rs Reseller
		if err := json.NewDecoder(w.Body).Decode(&rs); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if rs.Name != "Test Reseller" {
			t.Errorf("want 'Test Reseller', got %q", rs.Name)
		}
	})

	t.Run("not found", func(t *testing.T) {
		resellerStoreMu.Lock()
		resellerStore = make(map[string]*Reseller)
		resellerStoreMu.Unlock()

		req := httptest.NewRequest(http.MethodGet, "/api/resellers/nonexistent", nil)
		w := httptest.NewRecorder()
		h.getResellerDetail(w, req, "nonexistent")

		if w.Code != http.StatusNotFound {
			t.Errorf("want 404, got %d", w.Code)
		}
	})
}

func TestUpdateReseller(t *testing.T) {
	h := &Handler{}

	t.Run("success", func(t *testing.T) {
		resellerStoreMu.Lock()
		resellerStore = make(map[string]*Reseller)
		resellerStore["test-id"] = &Reseller{
			ID:             "test-id",
			Name:           "Old Name",
			ContactEmail:   "old@example.com",
			CommissionRate: 0.1,
			Status:         "active",
		}
		resellerStoreMu.Unlock()

		payload := map[string]interface{}{
			"name":            "Updated Name",
			"contact_email":   "updated@example.com",
			"commission_rate": 0.25,
			"status":          "inactive",
		}
		body, _ := json.Marshal(payload)

		req := httptest.NewRequest(http.MethodPut, "/api/resellers/test-id", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.updateReseller(w, req, "test-id")

		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
		}

		var rs Reseller
		if err := json.NewDecoder(w.Body).Decode(&rs); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if rs.Name != "Updated Name" {
			t.Errorf("want 'Updated Name', got %q", rs.Name)
		}
		if rs.CommissionRate != 0.25 {
			t.Errorf("want rate 0.25, got %f", rs.CommissionRate)
		}
		if rs.Status != "inactive" {
			t.Errorf("want status 'inactive', got %q", rs.Status)
		}
	})

	t.Run("not found", func(t *testing.T) {
		resellerStoreMu.Lock()
		resellerStore = make(map[string]*Reseller)
		resellerStoreMu.Unlock()

		payload := map[string]interface{}{
			"name":            "Test",
			"commission_rate": 0.1,
			"status":          "active",
		}
		body, _ := json.Marshal(payload)

		req := httptest.NewRequest(http.MethodPut, "/api/resellers/nonexistent", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.updateReseller(w, req, "nonexistent")

		if w.Code != http.StatusNotFound {
			t.Errorf("want 404, got %d", w.Code)
		}
	})

	t.Run("validation error", func(t *testing.T) {
		resellerStoreMu.Lock()
		resellerStore = make(map[string]*Reseller)
		resellerStore["test-id"] = &Reseller{
			ID:             "test-id",
			Name:           "Test",
			CommissionRate: 0.1,
			Status:         "active",
		}
		resellerStoreMu.Unlock()

		payload := map[string]interface{}{
			"name":            "", // 空 name 应该 400
			"commission_rate": 0.1,
			"status":          "active",
		}
		body, _ := json.Marshal(payload)

		req := httptest.NewRequest(http.MethodPut, "/api/resellers/test-id", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.updateReseller(w, req, "test-id")

		if w.Code != http.StatusBadRequest {
			t.Errorf("want 400, got %d", w.Code)
		}
	})
}
