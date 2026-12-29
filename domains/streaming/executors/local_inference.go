package executors

import (
	"encoding/json"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/upstream"
)

// A direct runtime can also relay a different model. Resolve template and
// legacy overrides for each candidate, including on sibling retries.
func (p *ExecParams) allowsInferenceAttempt(c provider.Candidate) bool {
	return !p.localInference() || c.AllowedForInference(p.R.Context()) && resolveOutboundModel(p, c) == c.RawModel
}

// Protocol switches can rebuild a payload from the original client envelope.
// Bind the top-level model again on the last step before each HTTP attempt.
func (e *Executor) prepareAttemptBody(p *ExecParams, c provider.Candidate, wire string, body []byte) ([]byte, error) {
	if !p.allowsInferenceAttempt(c) {
		return nil, localDestinationChanged().Err
	}
	bound, err := p.bindAttemptModel(c, wire, body)
	if err != nil {
		return nil, err
	}
	return e.fitCandidateContextBudget(p, c, wire, bound)
}

func (p *ExecParams) bindAttemptModel(c provider.Candidate, wire string, body []byte) ([]byte, error) {
	if !p.localInference() || wire == "gemini-native" {
		// Gemini addresses the model in its URL via resolveOutboundModel.
		return body, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return nil, &upstream.Error{Kind: errorsx.KindRequestRejected, StatusCode: http.StatusBadRequest,
			Message: "local inference requires a JSON object"}
	}
	return inferencepath.MarshalWithModel(fields, c.RawModel)
}
