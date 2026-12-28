package streaming

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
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
	for _, tc := range []struct {
		name, model string
		big, want   bool
	}{
		{"small", "m", false, true}, {"gemini", "m", false, true},
		{"late model", "m", true, true}, {"unknown", "", false, false},
		{"auto", "auto", false, false}, {"combo", "auto/free", false, false},
		{"bank", "m", false, false}, {"durable", "m", false, false}, {"protected history", "auto", true, false},
		{"bank history", "m", true, false}, {"unresolved history", "m", true, false},
		{"capability only", "m", false, true}, {"no durable identity", "m", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewChatHandler(nil, nil, nil, nil, nil, nil)
			h.provider = writePolicyResolver{candidates: []provider.Candidate{local}}
			if tc.name == "unresolved history" {
				h.provider = nil
			}
			h.SetDurableExecution(&fakeForegroundStore{}, func(string) bool { return true }, DurableExecutionOptions{})
			guarded, built := false, 0
			h.SetHistoryGuardFactory(func(context.Context) func(context.Context, func() io.Reader) (bool, error) {
				built++
				return func(context.Context, func() io.Reader) (bool, error) { guarded = true; return true, nil }
			})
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
			if tc.name == "bank" || tc.name == "bank history" {
				r = r.WithContext(seckernel.WithRequestSnapshot(r.Context(), &seckernel.RequestSnapshot{Profile: seckernel.ProfileBank}))
			}
			if tc.name == "durable" || tc.name == "capability only" || tc.name == "no durable identity" {
				r.Header.Set(GatewayCapabilitiesHeader, string(CapabilityDurableRecovery))
				r.Header.Set("Authorization", "Bearer fixture")
				if tc.name == "no durable identity" {
					h.SetStaticDataPlaneKey("fixture")
				} else {
					h.setRequestKeyVerifierForTest(durableEndpointVerifier{key: &authentication.KeyInfo{ID: 42, TenantID: "default"}})
				}
			}
			if tc.name == "durable" || tc.name == "no durable identity" {
				r.Header.Set("Prefer", "respond-async")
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
			wantBuilds := 0
			if tc.big && !tc.want {
				wantBuilds = 1
			}
			if !called || built != wantBuilds || guarded != (wantBuilds == 1) {
				t.Fatalf("called=%v guard builds=%d scanned=%v status=%d", called, built, guarded, w.Code)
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
