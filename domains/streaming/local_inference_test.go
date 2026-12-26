package streaming

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
)

func TestDirectLocalInputBoundary(t *testing.T) {
	s, err := sanitize.NewSanitizer(sanitize.NewPatternDetector())
	if err != nil {
		t.Fatal(err)
	}
	mw, err := sanitize.NewSanitizeInputMiddleware(s, nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	local := provider.Candidate{ProviderID: 1, CredentialID: 2, Protocol: "openai", DirectLocal: true, BaseURL: "http://127.0.0.1:11434", RawModel: "m"}
	cloud := local
	cloud.DirectLocal = false
	cloud.ProviderID = 3
	cloud.CredentialID = 4
	for _, tc := range []struct {
		name, path, body string
		pool             []provider.Candidate
		local            bool
	}{
		{"chat", "/v1/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":"call 13800138000"}]}`, []provider.Candidate{local}, true},
		{"completions", "/v1/completions", `{"model":"m","stream":true,"prompt":"call 13800138000","messages":[{"role":"user","content":"hi"}]}`, []provider.Candidate{local}, true},
		{"messages", "/v1/messages", `{"model":"m","stream":true,"max_tokens":16,"messages":[{"role":"user","content":"call 13800138000"}]}`, []provider.Candidate{local}, true},
		{"responses", "/v1/responses", `{"model":"m","stream":true,"input":"call 13800138000"}`, []provider.Candidate{local}, true},
		{"cloud", "/v1/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":"call 13800138000"}]}`, []provider.Candidate{cloud}, false},
		{"cloud completion messages", "/v1/completions", `{"model":"m","stream":true,"prompt":"safe","messages":[{"role":"user","content":"call 13800138000"}]}`, []provider.Candidate{cloud}, false},
		{"mixed", "/v1/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":"call 13800138000"}]}`, []provider.Candidate{local, cloud}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capture := &correlationCaptureExecutor{}
			h := NewChatHandler(nil, nil, nil, nil, nil, nil)
			h.SetSanitizeInputMiddleware(mw.Wrap)
			verifier := &countingSanitizeVerifier{durableEndpointVerifier: durableEndpointVerifier{key: &authentication.KeyInfo{ID: 42, TenantID: "default", ApplicationID: 7}}}
			h.setRequestKeyVerifierForTest(verifier)
			h.provider = writePolicyResolver{candidates: tc.pool}
			h.executor = &executors.Executor{}
			h.SetRequestSurvival(func(string) bool { return true }, SurvivalOptions{})
			h.survivalAttemptExec = capture
			pi := &stubPromptInjectionGuard{}
			h.SetPromptInjectionGuard(pi)
			var handler http.Handler = h
			switch tc.path {
			case "/v1/messages":
				handler = NewMessagesHandler(h)
			case "/v1/responses":
				handler = NewResponsesHandler(h)
			}
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Authorization", "Bearer test")
			r.Header.Set("X-LLM-Gateway-Route-Local-Model", "m")
			r.Header.Set("X-Provider-Kind", "local")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			if capture.params == nil || verifier.calls != 1 {
				t.Fatalf("dispatch=%v status=%d verify=%d", capture.params != nil, rec.Code, verifier.calls)
			}
			p := capture.params
			if got := strings.Contains(string(p.BodyBytes), "13800138000"); got != tc.local {
				t.Errorf("raw content reached executor = %v, want %v", got, tc.local)
			}
			if _, ok := sanitize.SanitizeMutationSummaryFromContext(p.R.Context()); ok == tc.local {
				t.Errorf("unexpected sanitizer invocation = %v", ok)
			}
			if tc.path == "/v1/chat/completions" && (pi.callCount() == 0) != tc.local {
				t.Errorf("prompt checks = %d", pi.callCount())
			}
		})
	}
}

func TestTrustedCredentialPinNarrowsMixedInference(t *testing.T) {
	local := provider.Candidate{ProviderID: 1, CredentialID: 2, DirectLocal: true, BaseURL: "http://127.0.0.1:11434", RawModel: "m"}
	cloud := provider.Candidate{ProviderID: 3, CredentialID: 4, BaseURL: "https://example.org", RawModel: "m"}
	other := local
	other.CredentialID++
	pool := []provider.Candidate{local, cloud, other}
	h := NewChatHandler(nil, nil, nil, nil, nil, nil)
	h.provider = writePolicyResolver{candidates: pool}
	h.SetAdminAPIKey("test-admin")
	for _, tc := range []struct {
		name, preferred, token, systemPin string
		system, direct                    bool
	}{
		{"preferred", "2", "test-admin", "", false, true},
		{"invalid admin", "2", "wrong", "", false, false},
		{"unknown ID", "99", "test-admin", "", false, false},
		{"pinned cloud", "4", "test-admin", "", false, false},
		{"system probe", "", "", "2", true, true},
		{"untrusted header", "", "", "2", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/v1/chat/completions", nil)
			r.Header.Set(PreferredCredentialHeader, tc.preferred)
			r.Header.Set(PreferredCredentialAdminTokenHeader, tc.token)
			r.Header.Set("X-LLM-Pin-Credential", tc.systemPin)
			r = r.WithContext(WithVerifiedKeyInfoForTest(r.Context(), &authentication.KeyInfo{ID: 42, TenantID: "default", IsSystem: tc.system}))
			ctx := h.inferenceContext(r, []byte(`{"model":"m"}`), "")
			got := provider.RestrictInference(ctx, pool)
			if tc.direct && (len(got) != 1 || got[0].CredentialID != 2) || !tc.direct && len(got) != len(pool) {
				t.Errorf("unexpected target count %d", len(got))
			}
		})
	}
}
