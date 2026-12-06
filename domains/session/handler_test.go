package session

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
)

type stubVerifier struct {
	enabled bool
	verify  func(ctx context.Context, rawKey string) (KeyInfo, error)
}

func (s *stubVerifier) Enabled() bool { return s.enabled }
func (s *stubVerifier) Verify(ctx context.Context, rawKey string) (KeyInfo, error) {
	return s.verify(ctx, rawKey)
}

func newOwnedPendingHandler(t *testing.T, store PendingStore) (*Handler, *Session) {
	t.Helper()
	mgr, _ := newTestManager(t)
	sess, err := mgr.Create(context.Background(), 1, "default", "device")
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	h := NewHandler(mgr)
	h.SetPendingStore(store)
	return h, sess
}

func ownedPendingRequest(sessionID string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/v1/sessions/"+sessionID+"/pending-response", nil)
	return r.WithContext(SetTenantID(SetAPIKeyID(r.Context(), 1), "default"))
}

func TestNewHandler(t *testing.T) {
	mgr := &Manager{}
	h := NewHandler(mgr)
	if h == nil || h.manager != mgr {
		t.Fatal("NewHandler did not set manager")
	}
}

func TestHandler_SetAuth(t *testing.T) {
	h := NewHandler(nil)
	kv := &stubVerifier{enabled: true}
	h.SetAuth(kv)
	if h.keyVerifier != kv {
		t.Fatal("SetAuth did not install verifier")
	}
}

func TestHandler_SetPendingStore(t *testing.T) {
	h := NewHandler(nil)
	// 调用 SetPendingStore 确保方法可达
	_ = h.SetPendingStore
}

func TestExtractBearerToken(t *testing.T) {
	tests := []struct {
		name   string
		auth   string
		apiKey string
		want   string
	}{
		{"empty", "", "", ""},
		{"bearer upper", "Bearer sk-abc", "", "sk-abc"},
		{"bearer lower", "bearer sk-abc", "", "sk-abc"},
		{"x-api-key", "", "sk-xyz", "sk-xyz"},
		{"auth wins", "Bearer sk-a", "sk-b", "sk-a"},
		{"other scheme", "Basic abc", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := http.NewRequest("GET", "/", nil)
			if tt.auth != "" {
				r.Header.Set("Authorization", tt.auth)
			}
			if tt.apiKey != "" {
				r.Header.Set("x-api-key", tt.apiKey)
			}
			if got := extractBearerToken(r); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHandler_authenticate_Disabled(t *testing.T) {
	h := NewHandler(nil)
	h.SetAuth(&stubVerifier{enabled: false})
	r, _ := http.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	ctx, ok := h.authenticate(w, r)
	if !ok {
		t.Fatal("disabled verifier should allow through")
	}
	if ctx == nil {
		t.Fatal("ctx should not be nil")
	}
}

func TestHandler_authenticate_MissingKey(t *testing.T) {
	h := NewHandler(nil)
	h.SetAuth(&stubVerifier{enabled: true})
	r, _ := http.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	_, ok := h.authenticate(w, r)
	if ok {
		t.Fatal("missing key should be rejected")
	}
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

// TestHandler_authenticate_InvalidKey 测试生产路径的 InvalidKeyError 行为。
// 2026-08-19 修正: 使用跨包 authentication.InvalidKeyError (生产场景),
// 不是本地 session.InvalidKeyError (后者与 verifier 实际返回的类型不匹配,
// 触发 NEW  403 历史 bug)。
func TestHandler_authenticate_InvalidKey(t *testing.T) {
	h := NewHandler(nil)
	h.SetAuth(&stubVerifier{
		enabled: true,
		verify: func(ctx context.Context, rawKey string) (KeyInfo, error) {
			return KeyInfo{}, &authentication.InvalidKeyError{Message: "bad"}
		},
	})
	r, _ := http.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer sk-x")
	w := httptest.NewRecorder()
	_, ok := h.authenticate(w, r)
	if ok {
		t.Fatal("invalid key should be rejected")
	}
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

// TestHandler_authenticate_InvalidKey_CrossPackage 回归测试: 模拟真实生产
// 路径 (sessionAuthAdapter 包装 authentication.KeyVerifier,返回跨包类型
// authentication.InvalidKeyError)。2026-08-19 fix: handler 必须断言
// authentication.InvalidKeyError 而不是 session.InvalidKeyError — 同名不同包
// 类型断言永不匹配,会导致所有 bearer 错误路径返回 503。
func TestHandler_authenticate_InvalidKey_CrossPackage(t *testing.T) {
	h := NewHandler(nil)
	h.SetAuth(&stubVerifier{
		enabled: true,
		verify: func(ctx context.Context, rawKey string) (KeyInfo, error) {
			// 模拟真实 production: verifier 返回跨包 authentication.InvalidKeyError
			return KeyInfo{}, &authentication.InvalidKeyError{Message: "bad"}
		},
	})
	r, _ := http.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer sk-x")
	w := httptest.NewRecorder()
	_, ok := h.authenticate(w, r)
	if ok {
		t.Fatal("invalid key should be rejected")
	}
	// 关键断言: 跨包 InvalidKeyError 必须被识别为 401 INVALID_KEY,不是 503
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 INVALID_KEY (not 503 AUTH_UNAVAILABLE) — handler.go:122 cross-package type assertion regression", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "INVALID_KEY") {
		t.Fatalf("body = %q, want code=INVALID_KEY", body)
	}
	if strings.Contains(body, "AUTH_UNAVAILABLE") {
		t.Fatalf("body = %q, leaked AUTH_UNAVAILABLE on InvalidKeyError path", body)
	}
}

func TestHandler_authenticate_OtherError(t *testing.T) {
	h := NewHandler(nil)
	h.SetAuth(&stubVerifier{
		enabled: true,
		verify: func(ctx context.Context, rawKey string) (KeyInfo, error) {
			return KeyInfo{}, errors.New("redis down")
		},
	})
	r, _ := http.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer sk-x")
	w := httptest.NewRecorder()
	_, ok := h.authenticate(w, r)
	if ok {
		t.Fatal("non-InvalidKey error should be rejected")
	}
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}

func TestHandler_authenticate_Success(t *testing.T) {
	h := NewHandler(nil)
	h.SetAuth(&stubVerifier{
		enabled: true,
		verify: func(ctx context.Context, rawKey string) (KeyInfo, error) {
			return KeyInfo{ID: 42, TenantID: "tenant-z"}, nil
		},
	})
	r, _ := http.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer sk-x")
	w := httptest.NewRecorder()
	ctx, ok := h.authenticate(w, r)
	if !ok {
		t.Fatal("valid key should pass")
	}
	if GetAPIKeyIDFromContext(ctx) != 42 {
		t.Fatalf("api key id = %d, want 42", GetAPIKeyIDFromContext(ctx))
	}
	if GetTenantIDFromContext(ctx) != "tenant-z" {
		t.Fatalf("tenant id = %q, want tenant-z", GetTenantIDFromContext(ctx))
	}
}

func TestHandler_ServeHTTP_UnknownPath(t *testing.T) {
	h := NewHandler(nil)
	r, _ := http.NewRequest("GET", "/v1/unknown", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestHandler_ServeHTTP_MethodNotAllowed(t *testing.T) {
	h := NewHandler(nil)
	// /v1/sessions/{id} with PUT → 405 from default switch case
	r, _ := http.NewRequest("PUT", "/v1/sessions/abc", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", w.Code)
	}
}

func TestHandler_getPendingResponse_NilStore(t *testing.T) {
	h := NewHandler(nil)
	r, _ := http.NewRequest("GET", "/v1/sessions/s1/pending-response", nil)
	w := httptest.NewRecorder()
	h.getPendingResponse(w, r, "s1")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}

func TestHandler_getPendingResponse_NotFound(t *testing.T) {
	h := NewHandler(nil) // nil manager
	h.SetPendingStore(&alwaysMissStore{})
	r, _ := http.NewRequest("GET", "/v1/sessions/s1/pending-response", nil)
	w := httptest.NewRecorder()
	h.getPendingResponse(w, r, "s1")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestHandler_getPendingResponse_InProgress(t *testing.T) {
	h, sess := newOwnedPendingHandler(t, &fixedStore{entry: &PendingEntry{
		SessionID: "s1", RequestID: "r1", Status: "in_progress", TenantID: "default",
	}})
	w := httptest.NewRecorder()
	h.getPendingResponse(w, ownedPendingRequest(sess.SessionID), sess.SessionID)
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", w.Code)
	}
}

func TestHandler_getPendingResponse_Failed(t *testing.T) {
	h, sess := newOwnedPendingHandler(t, &fixedStore{entry: &PendingEntry{
		SessionID: "s1", RequestID: "r1", Status: "failed", TenantID: "default", ErrorMessage: "boom",
	}})
	w := httptest.NewRecorder()
	h.getPendingResponse(w, ownedPendingRequest(sess.SessionID), sess.SessionID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
}

func TestHandler_getPendingResponse_Completed(t *testing.T) {
	h, sess := newOwnedPendingHandler(t, &fixedStore{entry: &PendingEntry{
		SessionID: "s1", RequestID: "r1", Status: "completed", TenantID: "default", Body: "data: {}\n\n", ContentType: "text/event-stream",
		RoutedModel: "winner-b",
	}})
	w := httptest.NewRecorder()
	h.getPendingResponse(w, ownedPendingRequest(sess.SessionID), sess.SessionID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if w.Header().Get("X-Gw-Pending-Replay") != "true" {
		t.Fatal("X-Gw-Pending-Replay header missing")
	}
	if model := w.Result().Header.Get("X-Gw-Routed-Model"); model != "winner-b" {
		t.Fatalf("completed replay routed model = %q", model)
	}
}

func TestHandler_getPendingResponse_CompletedEmptyBody(t *testing.T) {
	h, sess := newOwnedPendingHandler(t, &fixedStore{entry: &PendingEntry{
		SessionID: "s1", RequestID: "r1", Status: "completed", TenantID: "default",
	}})
	w := httptest.NewRecorder()
	h.getPendingResponse(w, ownedPendingRequest(sess.SessionID), sess.SessionID)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestHandler_getPendingResponse_UnknownStatus(t *testing.T) {
	h, sess := newOwnedPendingHandler(t, &fixedStore{entry: &PendingEntry{
		SessionID: "s1", RequestID: "r1", Status: "weird", TenantID: "default",
	}})
	w := httptest.NewRecorder()
	h.getPendingResponse(w, ownedPendingRequest(sess.SessionID), sess.SessionID)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}

func TestHandler_getPendingResponse_StoreError(t *testing.T) {
	h, sess := newOwnedPendingHandler(t, &errorStore{err: errors.New("boom")})
	w := httptest.NewRecorder()
	h.getPendingResponse(w, ownedPendingRequest(sess.SessionID), sess.SessionID)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}

func TestHandler_getPendingResponse_TenantMismatch(t *testing.T) {
	mgr, _ := newTestManager(t)
	sess, err := mgr.Create(context.Background(), 1, "tenant-A", "device")
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(mgr)
	h.SetPendingStore(&fixedStore{entry: &PendingEntry{
		SessionID: sess.SessionID, RequestID: "r1", Status: "completed", Body: "x", TenantID: "tenant-other",
		RoutedModel: "winner-b",
	}})
	r := httptest.NewRequest(http.MethodGet, "/v1/sessions/"+sess.SessionID+"/pending-response", nil)
	r = r.WithContext(SetTenantID(SetAPIKeyID(r.Context(), 1), "tenant-A"))
	w := httptest.NewRecorder()
	h.getPendingResponse(w, r, sess.SessionID)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (tenant isolation)", w.Code)
	}
	if model := w.Result().Header.Get("X-Gw-Routed-Model"); model != "" {
		t.Fatalf("tenant-mismatched replay exposed routed model %q", model)
	}
}

func TestHandler_getPendingResponse_RejectsTenantlessEntry(t *testing.T) {
	h, sess := newOwnedPendingHandler(t, &fixedStore{entry: &PendingEntry{
		SessionID: "s1", RequestID: "r1", Status: "completed", Body: "x",
	}})
	w := httptest.NewRecorder()
	h.getPendingResponse(w, ownedPendingRequest(sess.SessionID), sess.SessionID)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestHandler_ServeHTTP_PendingResponseBadMethod(t *testing.T) {
	h := NewHandler(nil)
	r, _ := http.NewRequest("POST", "/v1/sessions/s1/pending-response", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", w.Code)
	}
}

func TestHandler_ServeHTTP_EmptySessionID(t *testing.T) {
	h := NewHandler(nil)
	r, _ := http.NewRequest("GET", "/v1/sessions/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandler_ServeHTTP_MissingIDInPending(t *testing.T) {
	h := NewHandler(nil)
	r, _ := http.NewRequest("GET", "/v1/sessions//pending-response", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandler_ServeHTTP_MigrateBadMethod(t *testing.T) {
	h := NewHandler(nil)
	r, _ := http.NewRequest("PUT", "/v1/sessions/migrate", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", w.Code)
	}
}

// --- Stubs ---

type alwaysMissStore struct{}

func (alwaysMissStore) Get(ctx context.Context, sid, rid string) (*PendingEntry, bool, error) {
	return nil, false, nil
}
func (alwaysMissStore) GetLatest(ctx context.Context, sid string) (*PendingEntry, string, bool, error) {
	return nil, "", false, nil
}

type fixedStore struct {
	entry *PendingEntry
}

func (f *fixedStore) Get(ctx context.Context, sid, rid string) (*PendingEntry, bool, error) {
	return f.entry, true, nil
}
func (f *fixedStore) GetLatest(ctx context.Context, sid string) (*PendingEntry, string, bool, error) {
	return f.entry, "r1", true, nil
}

type errorStore struct{ err error }

func (e *errorStore) Get(ctx context.Context, sid, rid string) (*PendingEntry, bool, error) {
	return nil, false, e.err
}
func (e *errorStore) GetLatest(ctx context.Context, sid string) (*PendingEntry, string, bool, error) {
	return nil, "", false, e.err
}

func TestHandler_CreateSession_InvalidMethod(t *testing.T) {
	h := NewHandler(nil)
	r, _ := http.NewRequest("PUT", "/v1/sessions", nil)
	w := httptest.NewRecorder()
	h.CreateSession(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestHandler_GetSessionByID_NotFound(t *testing.T) {
	mgr, _ := newTestManager(t)
	h := NewHandler(mgr)
	r, _ := http.NewRequest("GET", "/v1/sessions/nonexistent", nil)
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.GetSessionByID(w, r, "nonexistent")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestHandler_GetSessionByID_Expired(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	sess, _ := mgr.Create(ctx, 1, "t", "d")
	// 手动把 expires_at 改成过去
	_ = mgr.redis.HSet(ctx, "session:"+sess.SessionID, map[string]any{
		"expires_at": "2020-01-01T00:00:00Z",
	})
	h := NewHandler(mgr)
	r, _ := http.NewRequest("GET", "/v1/sessions/"+sess.SessionID, nil)
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.GetSessionByID(w, r, sess.SessionID)
	if w.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410", w.Code)
	}
}

func TestHandler_GetSessionByID_Forbidden(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	sess, _ := mgr.Create(ctx, 99, "t", "d")
	h := NewHandler(mgr)
	r, _ := http.NewRequest("GET", "/v1/sessions/"+sess.SessionID, nil)
	// 调用方 apiKeyID=1，与 session.APIKeyID=99 不一致
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.GetSessionByID(w, r, sess.SessionID)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
}

func TestHandler_GetSessionByID_OK(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	sess, _ := mgr.Create(ctx, 1, "t", "d")
	h := NewHandler(mgr)
	r, _ := http.NewRequest("GET", "/v1/sessions/"+sess.SessionID, nil)
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.GetSessionByID(w, r, sess.SessionID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
}

func TestHandler_DeleteSessionByID_NotFound(t *testing.T) {
	mgr, _ := newTestManager(t)
	h := NewHandler(mgr)
	r, _ := http.NewRequest("DELETE", "/v1/sessions/nope", nil)
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.DeleteSessionByID(w, r, "nope")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestHandler_DeleteSessionByID_OK(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	sess, _ := mgr.Create(ctx, 1, "t", "d")
	h := NewHandler(mgr)
	r, _ := http.NewRequest("DELETE", "/v1/sessions/"+sess.SessionID, nil)
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.DeleteSessionByID(w, r, sess.SessionID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
}

func TestHandler_DeleteSessionByID_Forbidden(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	sess, _ := mgr.Create(ctx, 99, "t", "d")
	h := NewHandler(mgr)
	r, _ := http.NewRequest("DELETE", "/v1/sessions/"+sess.SessionID, nil)
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.DeleteSessionByID(w, r, sess.SessionID)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
}

func TestHandler_MigrateSession_BadBody(t *testing.T) {
	h := NewHandler(nil)
	body := strings.NewReader("not json")
	r, _ := http.NewRequest("POST", "/v1/sessions/migrate", body)
	w := httptest.NewRecorder()
	h.MigrateSession(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestHandler_MigrateSession_MissingSessionID(t *testing.T) {
	h := NewHandler(nil)
	body := strings.NewReader(`{}`)
	r, _ := http.NewRequest("POST", "/v1/sessions/migrate", body)
	w := httptest.NewRecorder()
	h.MigrateSession(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestHandler_MigrateSession_MissingDeviceSeed(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	sess, _ := mgr.Create(ctx, 1, "t", "d")
	h := NewHandler(mgr)
	body := strings.NewReader(`{"session_id":"` + sess.SessionID + `"}`)
	r, _ := http.NewRequest("POST", "/v1/sessions/migrate", body)
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.MigrateSession(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestHandler_MigrateSession_NotFound(t *testing.T) {
	mgr, _ := newTestManager(t)
	h := NewHandler(mgr)
	body := strings.NewReader(`{"session_id":"nope"}`)
	r, _ := http.NewRequest("POST", "/v1/sessions/migrate", body)
	r.Header.Set("X-Device-Seed", "dev1")
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.MigrateSession(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestHandler_MigrateSession_Forbidden(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	sess, _ := mgr.Create(ctx, 99, "t", "d")
	h := NewHandler(mgr)
	body := strings.NewReader(`{"session_id":"` + sess.SessionID + `"}`)
	r, _ := http.NewRequest("POST", "/v1/sessions/migrate", body)
	r.Header.Set("X-Device-Seed", "dev1")
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.MigrateSession(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestHandler_MigrateSession_OK(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	sess, _ := mgr.Create(ctx, 1, "t", "d-1")
	h := NewHandler(mgr)
	body := strings.NewReader(`{"session_id":"` + sess.SessionID + `"}`)
	r, _ := http.NewRequest("POST", "/v1/sessions/migrate", body)
	r.Header.Set("X-Device-Seed", "d-2")
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	w := httptest.NewRecorder()
	h.MigrateSession(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
}

func TestHandler_CreateSession_InvalidMethodDirectCall(t *testing.T) {
	h := NewHandler(nil)
	r, _ := http.NewRequest("GET", "/v1/sessions", nil)
	w := httptest.NewRecorder()
	h.CreateSession(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestHandler_CreateSession_DeviceSeedFromMachineID(t *testing.T) {
	mgr, _ := newTestManager(t)
	h := NewHandler(mgr)
	body := strings.NewReader("{}")
	r, _ := http.NewRequest("POST", "/v1/sessions", body)
	r.Header.Set("X-Machine-Id", "mach-x")
	r = r.WithContext(SetAPIKeyID(r.Context(), 1))
	r = r.WithContext(SetTenantID(r.Context(), "t"))
	w := httptest.NewRecorder()
	h.CreateSession(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", w.Code, w.Body.String())
	}
}
