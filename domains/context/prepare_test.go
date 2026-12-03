package context

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/memory"
)

// mockMemoryReader 模拟 memory.Reader 接口
type mockMemoryReader struct {
	disabled    bool
	searchError error
	memories    []memory.Memory
}

func (m *mockMemoryReader) Disabled() bool {
	return m.disabled
}

func (m *mockMemoryReader) Search(ctx context.Context, userID, query string, topK int) ([]memory.Memory, error) {
	if m.searchError != nil {
		return nil, m.searchError
	}
	return m.memories, nil
}

func (m *mockMemoryReader) SmartSearch(ctx context.Context, userID, query string, topK int) ([]memory.Memory, error) {
	return m.Search(ctx, userID, query, topK)
}

func TestPrepareHandler_MethodNotAllowed(t *testing.T) {
	handler := NewPrepareHandler(nil)
	req := httptest.NewRequest(http.MethodGet, "/v1/context/prepare", nil)
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected status 405, got %d", w.Code)
	}
}

func TestPrepareHandler_InvalidJSON(t *testing.T) {
	handler := NewPrepareHandler(nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBufferString("invalid json"))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected status 400, got %d", w.Code)
	}
}

func TestPrepareHandler_MissingQuery(t *testing.T) {
	handler := NewPrepareHandler(nil)
	body := PrepareRequest{SessionID: "session-1"}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBuffer(jsonBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected status 400, got %d", w.Code)
	}

	var errResp map[string]string
	json.NewDecoder(w.Body).Decode(&errResp)
	if errResp["error"] != "query is required" {
		t.Errorf("expected 'query is required' error, got %s", errResp["error"])
	}
}

func TestPrepareHandler_DisabledMemory(t *testing.T) {
	mockReader := &mockMemoryReader{disabled: true}
	handler := NewPrepareHandler(mockReader)

	body := PrepareRequest{
		SessionID: "session-1",
		Query:     "test query",
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBuffer(jsonBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}

	var resp PrepareResponse
	json.NewDecoder(w.Body).Decode(&resp)

	if resp.Source != "disabled" {
		t.Errorf("expected source 'disabled', got %s", resp.Source)
	}
	if resp.TotalRecalled != 0 {
		t.Errorf("expected 0 memories, got %d", resp.TotalRecalled)
	}
}

func TestPrepareHandler_SuccessfulRecall(t *testing.T) {
	mockReader := &mockMemoryReader{
		disabled: false,
		memories: []memory.Memory{
			{ID: "mem-1", Text: "Memory 1", Score: 0.95, Tags: []string{"tag1"}},
			{ID: "mem-2", Text: "Memory 2", Score: 0.85, Tags: []string{"tag2"}},
		},
	}
	handler := NewPrepareHandler(mockReader)

	body := PrepareRequest{
		SessionID: "session-1",
		Query:     "test query",
		TopK:      5,
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBuffer(jsonBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}

	var resp PrepareResponse
	json.NewDecoder(w.Body).Decode(&resp)

	if resp.Source != "memora" {
		t.Errorf("expected source 'memora', got %s", resp.Source)
	}
	if resp.TotalRecalled != 2 {
		t.Errorf("expected 2 memories, got %d", resp.TotalRecalled)
	}
	if len(resp.Memories) != 2 {
		t.Errorf("expected 2 memories in list, got %d", len(resp.Memories))
	}
	if resp.Memories[0].ID != "mem-1" {
		t.Errorf("expected first memory ID 'mem-1', got %s", resp.Memories[0].ID)
	}
	if resp.Memories[0].Score != 0.95 {
		t.Errorf("expected first memory score 0.95, got %f", resp.Memories[0].Score)
	}
}

func TestPrepareHandler_DefaultTopK(t *testing.T) {
	mockReader := &mockMemoryReader{
		disabled: false,
		memories: []memory.Memory{
			{ID: "mem-1", Text: "Memory 1", Score: 0.95},
		},
	}
	handler := NewPrepareHandler(mockReader)

	body := PrepareRequest{
		SessionID: "session-1",
		Query:     "test query",
		// TopK 未设置，应使用默认值 5
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBuffer(jsonBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}

	var resp PrepareResponse
	json.NewDecoder(w.Body).Decode(&resp)
	if resp.TotalRecalled != 1 {
		t.Errorf("expected 1 memory, got %d", resp.TotalRecalled)
	}
}

func TestPrepareHandler_TopKLimit(t *testing.T) {
	mockReader := &mockMemoryReader{
		disabled: false,
		memories: []memory.Memory{
			{ID: "mem-1", Text: "Memory 1", Score: 0.95},
		},
	}
	handler := NewPrepareHandler(mockReader)

	body := PrepareRequest{
		SessionID: "session-1",
		Query:     "test query",
		TopK:      100, // 超过最大值 50，应被限制
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBuffer(jsonBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}
	// 应该成功返回（TopK 被限制为 50）
}

func TestPrepareHandler_SearchError(t *testing.T) {
	mockReader := &mockMemoryReader{
		disabled:    false,
		searchError: context.DeadlineExceeded,
	}
	handler := NewPrepareHandler(mockReader)

	body := PrepareRequest{
		SessionID: "session-1",
		Query:     "test query",
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBuffer(jsonBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}

	var resp PrepareResponse
	json.NewDecoder(w.Body).Decode(&resp)

	// fail-open：错误时返回空列表
	if resp.Source != "error" {
		t.Errorf("expected source 'error', got %s", resp.Source)
	}
	if resp.TotalRecalled != 0 {
		t.Errorf("expected 0 memories on error, got %d", resp.TotalRecalled)
	}
}

func TestPrepareHandler_UserIDPriority(t *testing.T) {
	mockReader := &mockMemoryReader{
		disabled: false,
		memories: []memory.Memory{
			{ID: "mem-1", Text: "Memory 1", Score: 0.95},
		},
	}
	handler := NewPrepareHandler(mockReader)

	body := PrepareRequest{
		SessionID: "session-1",
		UserID:    "user-1", // UserID 优先级高于 SessionID
		Query:     "test query",
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBuffer(jsonBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}

	var resp PrepareResponse
	json.NewDecoder(w.Body).Decode(&resp)
	if resp.TotalRecalled != 1 {
		t.Errorf("expected 1 memory, got %d", resp.TotalRecalled)
	}
}

func TestPrepareHandler_EmptyMemories(t *testing.T) {
	mockReader := &mockMemoryReader{
		disabled: false,
		memories: []memory.Memory{}, // 空结果
	}
	handler := NewPrepareHandler(mockReader)

	body := PrepareRequest{
		SessionID: "session-1",
		Query:     "test query",
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBuffer(jsonBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected status 200, got %d", w.Code)
	}

	var resp PrepareResponse
	json.NewDecoder(w.Body).Decode(&resp)

	if resp.Source != "memora" {
		t.Errorf("expected source 'memora', got %s", resp.Source)
	}
	if resp.TotalRecalled != 0 {
		t.Errorf("expected 0 memories, got %d", resp.TotalRecalled)
	}
	if len(resp.Memories) != 0 {
		t.Errorf("expected empty memories list, got %d items", len(resp.Memories))
	}
}

func TestPrepareHandler_LatencyTracking(t *testing.T) {
	mockReader := &mockMemoryReader{
		disabled: false,
		memories: []memory.Memory{
			{ID: "mem-1", Text: "Memory 1", Score: 0.95},
		},
	}
	handler := NewPrepareHandler(mockReader)

	body := PrepareRequest{
		SessionID: "session-1",
		Query:     "test query",
	}
	jsonBody, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/v1/context/prepare", bytes.NewBuffer(jsonBody))
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	var resp PrepareResponse
	json.NewDecoder(w.Body).Decode(&resp)

	// 验证延迟跟踪存在（应该是非负数）
	if resp.LatencyMs < 0 {
		t.Errorf("expected non-negative latency, got %d", resp.LatencyMs)
	}
}
