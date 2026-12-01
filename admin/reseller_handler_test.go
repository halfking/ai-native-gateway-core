package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// mockResellerDB 是测试用的内存 resellerDB 实现（W4.3 数据库重构后）。
// 模拟数据库行为但使用内存存储，让单测无需真实 PostgreSQL。
type mockResellerDB struct {
	mu    sync.RWMutex
	store map[string]*Reseller
}

func newMockResellerDB() *mockResellerDB {
	return &mockResellerDB{
		store: make(map[string]*Reseller),
	}
}

func (m *mockResellerDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// 简化实现：根据参数判断操作类型
	if len(args) > 0 {
		if id, ok := args[0].(string); ok {
			if rs, exists := m.store[id]; exists {
				return &mockRow{data: rs}
			}
			return &mockRow{err: pgx.ErrNoRows}
		}
	}
	return &mockRow{err: errors.New("invalid query")}
}

func (m *mockResellerDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	list := make([]*Reseller, 0, len(m.store))
	for _, rs := range m.store {
		// 创建副本避免并发问题
		copy := *rs
		list = append(list, &copy)
	}
	return &mockRows{data: list, index: 0}, nil
}

func (m *mockResellerDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// 简化实现：根据参数数量判断是 INSERT 还是 UPDATE
	if len(args) == 7 {
		// INSERT: id, name, email, rate, status, created, updated
		id := args[0].(string)
		m.store[id] = &Reseller{
			ID:             id,
			Name:           args[1].(string),
			ContactEmail:   args[2].(string),
			CommissionRate: args[3].(float64),
			Status:         args[4].(string),
			CreatedAt:      args[5].(time.Time),
			UpdatedAt:      args[6].(time.Time),
		}
		// 返回 INSERT 0 1 格式的 CommandTag
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	} else if len(args) == 6 {
		// UPDATE 查询: WHERE id = $1, SET name = $2, email = $3, rate = $4, status = $5, updated = $6
		// 参数顺序: id(0), name(1), email(2), rate(3), status(4), updated(5)
		id := args[0].(string)
		if rs, exists := m.store[id]; exists {
			rs.Name = args[1].(string)
			rs.ContactEmail = args[2].(string)
			rs.CommissionRate = args[3].(float64)
			rs.Status = args[4].(string)
			rs.UpdatedAt = args[5].(time.Time)
			return pgconn.NewCommandTag("UPDATE 1"), nil
		}
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}
	return pgconn.NewCommandTag(""), errors.New("invalid exec")
}

// mockRow 实现 pgx.Row 接口
type mockRow struct {
	data *Reseller
	err  error
}

func (r *mockRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if r.data == nil {
		return pgx.ErrNoRows
	}
	// 按 SELECT 顺序填充: id, name, email, rate, status, created, updated
	if len(dest) >= 7 {
		*dest[0].(*string) = r.data.ID
		*dest[1].(*string) = r.data.Name
		*dest[2].(*string) = r.data.ContactEmail
		*dest[3].(*float64) = r.data.CommissionRate
		*dest[4].(*string) = r.data.Status
		*dest[5].(*time.Time) = r.data.CreatedAt
		*dest[6].(*time.Time) = r.data.UpdatedAt
	}
	return nil
}

// mockRows 实现 pgx.Rows 接口
type mockRows struct {
	data  []*Reseller
	index int
}

func (r *mockRows) Next() bool {
	return r.index < len(r.data)
}

func (r *mockRows) Scan(dest ...any) error {
	if r.index >= len(r.data) {
		return errors.New("no more rows")
	}
	rs := r.data[r.index]
	r.index++
	if len(dest) >= 7 {
		*dest[0].(*string) = rs.ID
		*dest[1].(*string) = rs.Name
		*dest[2].(*string) = rs.ContactEmail
		*dest[3].(*float64) = rs.CommissionRate
		*dest[4].(*string) = rs.Status
		*dest[5].(*time.Time) = rs.CreatedAt
		*dest[6].(*time.Time) = rs.UpdatedAt
	}
	return nil
}

func (r *mockRows) Err() error {
	return nil
}

func (r *mockRows) Close() {
	r.index = len(r.data)
}

func (r *mockRows) CommandTag() pgconn.CommandTag {
	return pgconn.NewCommandTag("")
}

func (r *mockRows) Values() ([]any, error) {
	return nil, nil
}

func (r *mockRows) FieldDescriptions() []pgconn.FieldDescription {
	return nil
}

func (r *mockRows) RawValues() [][]byte {
	return nil
}

func (r *mockRows) Conn() *pgx.Conn {
	return nil
}

func TestListResellers(t *testing.T) {
	mockDB := newMockResellerDB()
	h := &Handler{resellerDB: mockDB}

	t.Run("empty list", func(t *testing.T) {
		// 清空 mock store
		mockDB.mu.Lock()
		mockDB.store = make(map[string]*Reseller)
		mockDB.mu.Unlock()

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
		mockDB.mu.Lock()
		mockDB.store = make(map[string]*Reseller)
		mockDB.store["test-id"] = &Reseller{
			ID:             "test-id",
			Name:           "Test Reseller",
			ContactEmail:   "test@example.com",
			CommissionRate: 0.15,
			Status:         "active",
		}
		mockDB.mu.Unlock()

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
	mockDB := newMockResellerDB()
	h := &Handler{resellerDB: mockDB}

	t.Run("success", func(t *testing.T) {
		mockDB.mu.Lock()
		mockDB.store = make(map[string]*Reseller)
		mockDB.mu.Unlock()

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
	mockDB := newMockResellerDB()
	h := &Handler{resellerDB: mockDB}

	t.Run("success", func(t *testing.T) {
		mockDB.mu.Lock()
		mockDB.store = make(map[string]*Reseller)
		mockDB.store["test-id"] = &Reseller{
			ID:             "test-id",
			Name:           "Test Reseller",
			ContactEmail:   "test@example.com",
			CommissionRate: 0.15,
			Status:         "active",
		}
		mockDB.mu.Unlock()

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
		mockDB.mu.Lock()
		mockDB.store = make(map[string]*Reseller)
		mockDB.mu.Unlock()

		req := httptest.NewRequest(http.MethodGet, "/api/resellers/nonexistent", nil)
		w := httptest.NewRecorder()
		h.getResellerDetail(w, req, "nonexistent")

		if w.Code != http.StatusNotFound {
			t.Errorf("want 404, got %d", w.Code)
		}
	})
}

func TestUpdateReseller(t *testing.T) {
	mockDB := newMockResellerDB()
	h := &Handler{resellerDB: mockDB}

	t.Run("success", func(t *testing.T) {
		mockDB.mu.Lock()
		mockDB.store = make(map[string]*Reseller)
		mockDB.store["test-id"] = &Reseller{
			ID:             "test-id",
			Name:           "Old Name",
			ContactEmail:   "old@example.com",
			CommissionRate: 0.1,
			Status:         "active",
		}
		mockDB.mu.Unlock()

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
		mockDB.mu.Lock()
		mockDB.store = make(map[string]*Reseller)
		mockDB.mu.Unlock()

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
		mockDB.mu.Lock()
		mockDB.store = make(map[string]*Reseller)
		mockDB.store["test-id"] = &Reseller{
			ID:             "test-id",
			Name:           "Test",
			CommissionRate: 0.1,
			Status:         "active",
		}
		mockDB.mu.Unlock()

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
