package sanitize

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
)

func TestCloudProtocolAliasesProtectText(t *testing.T) {
	s, _ := NewSanitizer(NewPatternDetector())
	mw, err := NewSanitizeInputMiddleware(s, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		"/messages":            `{"system":"call 13800138000","messages":[]}`,
		"/responses":           `{"input":"call 13800138000"}`,
		"/completions":         `{"prompt":"call 13800138000"}`,
		"/v1/responses/":       `{"instructions":"call 13800138000","input":"hello"}`,
		"/v1/completions":      `{"prompt":"call 13800138000"}`,
		"/v1/completions/":     `{"prompt":"safe","messages":[{"role":"user","content":"call 13800138000"}]}`,
		"/v1/chat/completions": `{"prompt":"call 13800138000","messages":[{"role":"user","content":"hello"}]}`,
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			rec := httptest.NewRecorder()
			mw.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(w, r.Body)
			})).ServeHTTP(rec, req)
			got := rec.Body.String()
			if rec.Code != 200 || strings.Contains(got, "13800138000") || !strings.Contains(got, "call ") {
				t.Errorf("prompt unprotected or rejected, status=%d", rec.Code)
			}
		})
	}
}

func TestLocalOutputsSkipDetectionAndStaleSessionRestore(t *testing.T) {
	enableOutputMaskingForTest(t)
	s, err := NewSanitizer(NewPatternDetector())
	if err != nil {
		t.Fatal(err)
	}
	guard := NewOutputSensitiveInterceptor(s, OutputBlock)
	restore, err := NewSanitizeRestoreInterceptor(s, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	cloud := WithSanitizeMap(context.Background(), SanitizeMap{"{SENSITIVE:phone:1}": "13800138000"})
	local := inferencepath.Pin(cloud, []inferencepath.Target{{ProviderID: 42, Model: "m", BaseURL: "http://localhost"}})
	for _, tc := range []struct {
		name    string
		hook    response.ResponseInterceptor
		content string
	}{
		{"output", guard, "password=FreshSecret!"},
		{"restore", restore, "{SENSITIVE:phone:1}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &response.InterceptRequest{SessionID: "gw_output01", TenantID: "default", ResponseBody: []byte(`{"choices":[{"message":{"content":"` + tc.content + `"}}]}`)}
			if result, err := tc.hook.InterceptNonStream(cloud, req); err != nil || result == nil {
				t.Fatalf("cloud hook did not run: %v", err)
			}
			if result, err := tc.hook.InterceptNonStream(local, req); err != nil || result != nil {
				t.Errorf("local response processed: %v", err)
			}
			meta := &response.StreamMeta{SessionID: req.SessionID, TenantID: req.TenantID, ResponseBody: req.ResponseBody, State: response.NewStreamState()}
			frame := []byte(`data: {"choices":[{"delta":{"content":"` + tc.content + `"}}]}` + "\n\n")
			if result, err := tc.hook.InterceptStreamChunk(local, frame, meta); err != nil || result != nil {
				t.Errorf("local SSE processed: %v", err)
			}
			if pending, err := guard.FlushStreamPending(local, meta); err != nil || len(pending) != 0 {
				t.Errorf("local SSE buffered: %v", err)
			}
			if result, err := tc.hook.InterceptStreamEnd(local, meta); err != nil || result != nil {
				t.Errorf("local stream end processed: %v", err)
			}
		})
	}
}
