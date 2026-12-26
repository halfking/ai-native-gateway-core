package executors

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/reconciliation"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/provider"
)

type localLogProbe struct{ writes int }

func (p *localLogProbe) LogRequest(string, string, []byte) error        { p.writes++; return nil }
func (p *localLogProbe) LogResponse(string, string, []byte, bool) error { p.writes++; return nil }

func TestLocalExecutorSkipsOutputRedactionAndRawDiagnosticWrites(t *testing.T) {
	raw := &localLogProbe{}
	e := &Executor{RawDataLogger: raw, RedactBodyFn: func([]byte, string, string) []byte { return []byte("masked") }}
	body := []byte("local")
	for _, local := range []bool{true, false} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		if local {
			r = r.WithContext(inferencepath.Pin(r.Context(), []inferencepath.Target{{ProviderID: 2, BaseURL: "http://localhost"}}))
		}
		params := &ExecParams{R: r}
		e.logUpstreamResponse(params, "openai", body)
		if (raw.writes == 0) != local || (string(e.redactClientResponse(params, body)) == "local") != local {
			t.Fatalf("incorrect log or redaction for local=%v, writes=%d", local, raw.writes)
		}
	}
}

func TestLocalDispatchCannotWidenOnRetry(t *testing.T) {
	local := provider.Candidate{DirectLocal: true, BaseURL: "http://localhost:11434", ProviderID: 2, RawModel: "m"}
	cloud := provider.Candidate{BaseURL: "https://example.org", ProviderID: 3, RawModel: "m"}
	detached := context.Background()
	ctx := provider.PinLocalInference(detached, []provider.Candidate{local})
	r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	params := &ExecParams{R: r}
	d := &dispatchCtx{initialModel: "m", params: params, candidates: []provider.Candidate{cloud, local}}
	e := &Executor{}
	got := e.dispatchCandidatesForModel(detached, d, "m")
	if len(got) != 1 || got[0].ProviderID != 2 || len(e.dispatchCandidatesForModel(detached, d, "other")) != 0 {
		t.Fatal("unexpected local-only retry list")
	}
	out := e.forwardForDispatch(d, cloud, "attempt", nil, nil, detached)
	if out.HTTPStatus != http.StatusServiceUnavailable || out.Err == nil {
		t.Fatal("alternate origin not rejected before dispatch")
	}
	req, _ := http.NewRequest(http.MethodPost, local.BaseURL, nil)
	req, _ = e.observeProviderCalls(req, params, local, reconciliation.Attempt{})
	if !inferencepath.Local(req.Context()) {
		t.Fatal("lost the ingress scope without an observer")
	}
}
