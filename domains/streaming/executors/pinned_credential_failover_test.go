package executors_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/identity"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/provider"
)

func TestPinnedCredentialFailoverAfter503(t *testing.T) {
	for _, test := range []struct {
		name            string
		local, approved bool
	}{
		{"approved_local", true, true},
		{"unapproved_same_origin", true, false},
		{"external", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			var auth []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				auth = append(auth, r.Header.Get("Authorization"))
				attempt := len(auth)
				mu.Unlock()
				if attempt == 1 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = fmt.Fprint(w, `{"error":{"message":"upstream unavailable"}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"}}]}\n\n")
				_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
				_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()

			exec := newProtocolFailoverExecutor(t)
			pipeline := exec.NewDispatchPipeline(nil)
			cfg := dispatch.DefaultConfig()
			cfg.RetryPerCredential = 0
			pipeline.Reload(cfg)
			pipeline.Start()
			defer pipeline.Stop()
			exec.SetDispatchPipeline(pipeline)

			first := protocolCandidate(server.URL, "openai-completions", "openai", "budget-model", "budget-a", 401, 4001)
			second := protocolCandidate(server.URL, "openai-completions", "openai", "budget-model", "budget-b", 402, 4002)

			first.DirectLocal = true
			second.DirectLocal = test.local
			if !test.local {
				trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					t.Error("unexpected sibling request")
					w.WriteHeader(400)
				}))
				defer trap.Close()
				second.BaseURL = trap.URL
			}
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}"))
			approved := []provider.Candidate{first}
			if test.approved {
				approved = append(approved, second)
			}
			request = request.WithContext(provider.PinLocalInference(request.Context(), approved))
			if !inferencepath.Local(request.Context()) {
				t.Fatal("not pinned")
			}
			rec := httptest.NewRecorder()
			result, err := exec.Execute(&executors.ExecParams{
				W:                           rec,
				R:                           request,
				BodyBytes:                   []byte(`{"model":"budget-model","messages":[],"stream":true}`),
				Model:                       "budget-model",
				ClientModel:                 "budget-model",
				ClientProtocol:              "openai-completions",
				IsStream:                    true,
				ClientID:                    identity.ClientIdentity{IdentityHash: "dispatch-retry-budget-config"},
				Candidates:                  []provider.Candidate{first, second},
				Policy:                      &provider.Policy{TierFallbackMax: 4},
				DispatchAllowProviderChange: true,
			})
			if !test.approved {
				mu.Lock()
				defer mu.Unlock()
				if err == nil || len(auth) != 1 || auth[0] != "Bearer budget-a" {
					t.Fatalf("failed closed? err=%v calls=%v", err, auth)
				}
				t.Log("blocked unapproved sibling after first 503")
				return
			}
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if result == nil || result.Response == nil || result.Candidate.CredentialID != second.CredentialID {
				t.Fatal("expected a successful failover result")
			}
			mu.Lock()
			got := append([]string(nil), auth...)
			mu.Unlock()
			defer result.Response.Body.Close()
			body, readErr := io.ReadAll(result.Response.Body)
			if !slices.Equal(got, []string{"Bearer budget-a", "Bearer budget-b"}) ||
				readErr != nil || result.Response.StatusCode != http.StatusOK || !strings.Contains(string(body), `"content":"ok"`) {
				t.Fatalf("calls=%v status=%d body=%q err=%v", got, result.Response.StatusCode, body, readErr)
			}
		})
	}
}
