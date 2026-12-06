package streaming

// /v1/account 与 /v1/users/me 的鉴权与形状契约（2026-12-07 Claude Code CLI
// 账户探活轮）。
//
// 判据写法沿用 models_auth_test.go 的纪律：断言「没被鉴权放过」，并额外断言
// 「校验器确实被调用过」，排除「401 来自别处 / 压根没走到鉴权」这两种假绿。
//
// 形状契约：200 响应必须恰好是 {"id","type","email"} 三字段（handoff 给定的
// Anthropic 账户对象最小子集）——CLI 只读这三个字段做存在性验证；多给字段无
// 消费者，少给字段会让 CLI unmarshal 失败。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
)

type accountAuthStub struct {
	enabled bool
	valid   map[string]bool
	calls   int
	seen    []string
}

func (s *accountAuthStub) Enabled() bool { return s.enabled }

func (s *accountAuthStub) Verify(_ context.Context, rawKey string) (*authentication.KeyInfo, error) {
	s.calls++
	s.seen = append(s.seen, rawKey)
	if s.valid[rawKey] {
		return &authentication.KeyInfo{ID: 1, Status: "active"}, nil
	}
	return nil, context.Canceled // 任意非 nil error 都算校验失败
}

func (s *accountAuthStub) VerifyByID(context.Context, int) (*authentication.KeyInfo, error) {
	return nil, nil
}
func (s *accountAuthStub) CheckBudget(context.Context, int) error { return nil }
func (s *accountAuthStub) LookupKeyMeta(context.Context, string) (*authentication.KeyLookupMeta, error) {
	return nil, nil
}

// setKeyVerifierForTest 与 models_auth_test.go 的同名注入点同构：测试文件内
// 定义，同包可见。
func (h *AccountHandler) setKeyVerifierForTest(v requestKeyVerifier) { h.keyVerifier = v }
func (h *UsersMeHandler) setKeyVerifierForTest(v requestKeyVerifier) { h.keyVerifier = v }

// probeAccount 打两个端点中 path 指定的那个，返回响应。
func probeAccount(t *testing.T, v requestKeyVerifier, path, bearer, method string) *httptest.ResponseRecorder {
	t.Helper()
	var handler http.Handler
	switch path {
	case "/v1/account":
		h := NewAccountHandler()
		h.setKeyVerifierForTest(v)
		handler = h
	case "/v1/users/me":
		h := NewUsersMeHandler()
		h.setKeyVerifierForTest(v)
		handler = h
	default:
		t.Fatalf("unknown path %q", path)
	}
	if method == "" {
		method = http.MethodGet
	}
	req := httptest.NewRequest(method, path, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func accountPaths() []string { return []string{"/v1/account", "/v1/users/me"} }

// TestAccountEndpointsRejectUnverifiedKeys：中间件放行的 sk-* 形态，两个端点
// 都必须自己验。
func TestAccountEndpointsRejectUnverifiedKeys(t *testing.T) {
	for _, path := range accountPaths() {
		for _, bearer := range []string{
			"sk-totally-bogus",
			"sk-",
			"sk-revoked-but-well-formed",
		} {
			stub := &accountAuthStub{enabled: true, valid: map[string]bool{}}
			rec := probeAccount(t, stub, path, bearer, "")

			// 前提仍在场：校验器必须真的被调用过。
			found := false
			for _, got := range stub.seen {
				if got == bearer {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: KeyVerifier 未被调用，判据失去意义: bearer=%q", path, bearer)
			}
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s: 伪造 key 未被拒绝（HTTP %d）: bearer=%q", path, rec.Code, bearer)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Errorf("%s: 缺少 WWW-Authenticate 头: bearer=%q got=%q", path, bearer, got)
			}
		}
	}
}

// TestAccountEndpointsRejectMissingBearer 固化缺凭据时的响应。
func TestAccountEndpointsRejectMissingBearer(t *testing.T) {
	for _, path := range accountPaths() {
		stub := &accountAuthStub{enabled: true, valid: map[string]bool{}}
		rec := probeAccount(t, stub, path, "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: 无凭据应 401，得到 %d", path, rec.Code)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: 响应不是 JSON: %v", path, err)
		}
		errObj, ok := body["error"].(map[string]any)
		if !ok {
			t.Fatalf("%s: 响应缺少 error 对象: %s", path, rec.Body.String())
		}
		if errObj["code"] != "missing_key" {
			t.Errorf("%s: missing key 的 code 应为 missing_key，得到 %v", path, errObj["code"])
		}
	}
}

// TestAccountEndpointsAcceptValidKeyAndShape：有效 key 拿 200，且形状恰好是
// {"id","type","email"}（handoff 契约，逐字段断言）。
func TestAccountEndpointsAcceptValidKeyAndShape(t *testing.T) {
	for _, path := range accountPaths() {
		stub := &accountAuthStub{enabled: true, valid: map[string]bool{"sk-live-valid": true}}
		rec := probeAccount(t, stub, path, "sk-live-valid", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: 有效 key 应 200，得到 %d（body=%s）", path, rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: 响应不是 JSON: %v", path, err)
		}
		// 恰好三字段：多一个少一个都是形状漂移。
		if len(body) != 3 {
			t.Errorf("%s: 形状漂移——期望恰好 3 字段，得到 %d: %v", path, len(body), body)
		}
		if body["id"] != "user_mock_id" {
			t.Errorf("%s: id 应为 user_mock_id，得到 %v", path, body["id"])
		}
		if body["type"] != "user" {
			t.Errorf("%s: type 应为 user，得到 %v", path, body["type"])
		}
		email, ok := body["email"].(string)
		if !ok || email == "" {
			t.Errorf("%s: email 必须是非空字符串，得到 %v", path, body["email"])
		}
	}
}

// TestAccountEndpointsDisabledVerifierPassesThrough：lite / 本地模式（校验器
// 未启用）沿用旧行为直接放行——与 ModelsHandler.authenticate 的豁免一致。
func TestAccountEndpointsDisabledVerifierPassesThrough(t *testing.T) {
	for _, path := range accountPaths() {
		stub := &accountAuthStub{enabled: false}
		rec := probeAccount(t, stub, path, "", "")
		if rec.Code != http.StatusOK {
			t.Errorf("%s: 校验器未启用时应放行 200，得到 %d", path, rec.Code)
		}
		if stub.calls != 0 {
			t.Errorf("%s: 校验器未启用时不应被调用，实际 %d 次", path, stub.calls)
		}
	}
}

// TestAccountEndpointsRejectNonGet：非 GET/HEAD 必须 405，防止mux 注册面上
// 该路径被其它方法占用后静默吞掉写请求。
func TestAccountEndpointsRejectNonGet(t *testing.T) {
	for _, path := range accountPaths() {
		for _, method := range []string{http.MethodPost, http.MethodDelete} {
			stub := &accountAuthStub{enabled: false}
			rec := probeAccount(t, stub, path, "", method)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: 应 405，得到 %d", path, method, rec.Code)
			}
		}
	}
}
