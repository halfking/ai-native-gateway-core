package streaming

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/attachments"
	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/provider"
)

func TestLocalAttachmentsStayInline(t *testing.T) {
	const data = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/w8AAgMBAFxj1p8AAAAASUVORK5CYII="
	for _, tc := range []struct{ path, body string }{
		{"/v1/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"data:image/png;base64,` + data + `"}}]}]}`},
		{"/v1/messages", `{"model":"m","max_tokens":16,"stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + data + `"}}]}]}`},
		{"/v1/responses", `{"model":"m","stream":true,"input":[{"role":"user","content":[{"type":"input_text","text":"describe"},{"type":"input_image","image_url":"data:image/png;base64,` + data + `"}]}]}`},
	} {
		for _, local := range []bool{true, false} {
			t.Run(tc.path+map[bool]string{true: "/local", false: "/protected"}[local], func(t *testing.T) {
				store, err := attachments.NewStorage(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				h := NewChatHandler(nil, nil, nil, nil, nil, nil)
				h.SetAttachmentExtractor(attachments.NewExtractor(store))
				h.setRequestKeyVerifierForTest(durableEndpointVerifier{key: &authentication.KeyInfo{ID: 42, TenantID: "default", ApplicationID: 7}})
				h.provider = writePolicyResolver{candidates: []provider.Candidate{{ProviderID: 1, CredentialID: 2, DirectLocal: local, Protocol: "openai", RawModel: "m", BaseURL: "http://localhost"}}}
				capture := &correlationCaptureExecutor{}
				h.executor = &executors.Executor{}
				h.SetRequestSurvival(func(string) bool { return true }, SurvivalOptions{})
				h.survivalAttemptExec = capture
				var handler http.Handler = h
				switch tc.path {
				case "/v1/messages":
					handler = NewMessagesHandler(h)
				case "/v1/responses":
					handler = NewResponsesHandler(h)
				}
				r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
				r.Header.Set("Authorization", "Bearer fixture")
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				n, _, _, err := store.Summary()
				if err != nil || (n > 0) == local || capture.params == nil {
					t.Fatalf("stored %d, dispatched=%v status=%d err=%v", n, capture.params != nil, w.Code, err)
				}
				p := capture.params
				if local && (len(p.AttachmentMetadata) != 0 || !strings.Contains(string(p.BodyBytes)+string(p.ResponsesBodyBytes), data)) {
					t.Fatal("local image lost or staged for URL rewriting")
				}
			})
		}
	}
}
