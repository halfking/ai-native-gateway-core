package streaming

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/internal/largebody"
	"github.com/kaixuan/llm-gateway-go/provider"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

func TestLocalIngressPinsBeforePipelineAndHistory(t *testing.T) {
	store, err := largebody.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	local := provider.Candidate{ProviderID: 1, DirectLocal: true, BaseURL: "http://localhost", RawModel: "m"}
	h := NewChatHandler(nil, nil, nil, nil, nil, nil)
	h.provider = writePolicyResolver{candidates: []provider.Candidate{local}}
	guarded := false
	h.SetHistoryGuardFactory(func(context.Context) func(context.Context, func() io.Reader) (bool, error) {
		return func(context.Context, func() io.Reader) (bool, error) { guarded = true; return true, nil }
	})
	for _, tc := range []struct {
		name, model string
		big, want   bool
	}{
		{"small", "m", false, true}, {"gemini", "m", false, true},
		{"late model", "m", true, true}, {"unknown", "", false, false},
		{"auto", "auto", false, false}, {"combo", "auto/free", false, false},
		{"bank", "m", false, false}, {"durable", "m", false, false}, {"protected history", "auto", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guarded = false
			path := "/v1/chat/completions"
			messages := `{"role":"user","content":"hi"}`
			if tc.big {
				messages = strings.Repeat(`{"role":"user","content":"old request"},{"role":"assistant","content":"old answer"},`, 3300) + messages
			}
			body := `{"messages":[` + messages + `],"model":"` + tc.model + `"}`
			if tc.name == "gemini" {
				path = "/v1beta/models/m:generateContent"
				body = `{"contents":[{"parts":[{"text":"hi"}]}]}`
			}
			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			if tc.name == "bank" {
				r = r.WithContext(seckernel.WithRequestSnapshot(r.Context(), &seckernel.RequestSnapshot{Profile: seckernel.ProfileBank}))
			}
			if tc.name == "durable" {
				r.Header.Set(GatewayCapabilitiesHeader, string(CapabilityDurableRecovery))
			}
			w := httptest.NewRecorder()
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				if got := inferencepath.Local(r.Context()); got != tc.want {
					t.Errorf("local = %v, want %v", got, tc.want)
				}
			})
			NewLargeIngress(h, store, LargeIngressConfig{ContextBytes: 16384}).Wrap(next).ServeHTTP(w, r)
			if !called || guarded != (tc.big && !tc.want) {
				t.Fatalf("called=%v guarded=%v status=%d body=%s", called, guarded, w.Code, w.Body.String())
			}
		})
	}
}

func TestArrivalReportsOnlyPinnedInference(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r.Header.Set("X-Local-Inference", "true")
	if arrivalDetail(r)["local_inference"] != "" {
		t.Fatal("client headers cannot attest local inference")
	}
	ctx := inferencepath.Pin(r.Context(), []inferencepath.Target{{ProviderID: 1}})
	if arrivalDetail(r.WithContext(ctx))["local_inference"] != "true" {
		t.Fatal("missing local scope in arrival event")
	}
}
