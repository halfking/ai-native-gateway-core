package admin

// provider_probe.go — extracted from providers.go (2026-06-21 audit §3
// single-file-bloat remediation). The probe helpers (probeURLResult +
// probeResult + chatResult types and isAcceptableStatus / doProbeRequest /
// doChatProbe functions) form a self-contained cluster: they only depend
// on stdlib (context / fmt / io / net/http / strings / time / encoding/json
// / bytes) plus internal/probeutil. Splitting them out brings
// admin/providers.go from 4555 lines down to 4305 (a 250-line cut) and
// gives the probe code its own natural home for future tests (probe logic
// is the single most-touchy area, per the v6.0 audit "ModelsTab.vue 6/21
// single-day 6 commits" finding).
//
// All unexported types (probeResult / chatResult / probeURLResult) stay in
// the admin package — they have callers in providers.go (handleProviders
// / doProbeURL / diagnoseProvider etc.) that reference them by short name.
// A future pass can move them to internal/probe if the call graph grows.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/modelresponse"
	"github.com/kaixuan/llm-gateway-go/internal/probeutil"
	"github.com/kaixuan/llm-gateway-go/internal/providercap"
	"github.com/kaixuan/llm-gateway-go/internal/upstreamurl"
	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
)

// probeURLResult is the response shape for both probe-url endpoints.
// 2026-09-02: extended with ModelsErrorKind / ModelsErrorPreview so the admin
// UI can render a tailored hint when an upstream returns HTML on /v1/models
// instead of OpenAI-compatible JSON.
type probeURLResult struct {
	Reachable          bool     `json:"reachable"`
	Protocol           string   `json:"protocol,omitempty"`
	HTTPStatus         int      `json:"http_status,omitempty"`
	ModelsCount        int      `json:"models_count,omitempty"`
	SampleModels       []string `json:"sample_models,omitempty"`
	AuthOK             bool     `json:"auth_ok,omitempty"`
	Error              string   `json:"error,omitempty"`
	ModelsErrorKind    string   `json:"models_error_kind,omitempty"`
	ModelsErrorPreview string   `json:"models_error_preview,omitempty"`
}

type probeResult struct {
	statusCode    int
	modelCount    int
	sampleModels  []string
	authOK        bool   // whether the credential is authoritative for this base
	probeURL      string // which URL candidate succeeded
	modelsErrKind string // 2026-09-02: error kind from modelresponse.ParseModelIDs ("non_json_body" / "invalid_models_format" / "")
	modelsErrText string // short, redacted snippet for diagnostics; safe for UI surfaces
}

// isAcceptableStatus mirrors the Python probe loop: 200/401/403 indicate
// the endpoint exists and responds. 401/403 are accepted (auth needed);
// the caller's apiKey presence determines whether that means "ok".
func isAcceptableStatus(code int) bool {
	return code == http.StatusOK || code == http.StatusUnauthorized || code == http.StatusForbidden
}

// doProbeRequest tries each candidate URL in turn and returns the first
// one whose response is 200/401/403. Mirrors free_pool_probe.probe_openai_compatible_base
// in the Python llm-gateway. Returns the last transport error if all
// candidates fail.
//
// authOK semantics:
//   - response 200 + non-empty apiKey         → true
//   - response 200 + empty apiKey              → true  (endpoint reachable, no auth challenge)
//   - response 401/403 + non-empty apiKey     → false (endpoint exists, but credential rejected)
//   - response 401/403 + empty apiKey         → true  (endpoint exists, requires auth)
func doProbeRequest(ctx context.Context, urls []string, apiKey string) (*probeResult, error) {
	var lastErr error
	hasKey := strings.TrimSpace(apiKey) != ""

	for _, u := range urls {
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		if hasKey {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}

		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}

		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		//nolint:errcheck // best-effort close
		resp.Body.Close()

		if !isAcceptableStatus(resp.StatusCode) {
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
			continue
		}

		result := &probeResult{
			statusCode: resp.StatusCode,
			probeURL:   u,
		}
		if resp.StatusCode == http.StatusOK {
			// 2026-09-02: do NOT swallow ParseModelIDs errors. Previously
			// the probe loop dropped the body into modelCount=0 silently,
			// which leaked "parse models response failed: invalid character
			// '<' looking for beginning of value (context: body_bytes=1726)"
			// into the admin UI health_error field when an upstream
			// (e.g. sunyun-china2) returned an HTML error page on
			// /v1/models. Capture the structured kind here so callers can
			// render a tailored hint without exposing raw HTML.
			models, parseErr := modelresponse.ParseModelIDs(body)
			switch {
			case parseErr == nil:
				result.modelCount = len(models)
				limit := min(3, len(models))
				result.sampleModels = append(result.sampleModels, models[:limit]...)
			default:
				result.modelsErrKind = modelresponse.Kind(parseErr)
				result.modelsErrText = modelresponse.Preview(parseErr)
			}
		}

		// authOK
		switch resp.StatusCode {
		case http.StatusOK:
			result.authOK = true
		case http.StatusUnauthorized, http.StatusForbidden:
			result.authOK = !hasKey // requires auth but no key supplied = expected
		}
		return result, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no candidate URLs")
	}
	return nil, lastErr
}

type chatResult struct {
	validCompletion bool
	statusCode      int
	modelInResponse string
	errorMessage    string
	// errorCode is set when the 404 body indicates the provider requires
	// an endpoint ID (outbound_model_name) rather than a raw model name.
	// The diagnose UI uses this to render a friendly hint.
	errorCode string
}

// A redirect would leave the selected endpoint and can forward provider secrets.
var modelProbeClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func doChatProbe(ctx context.Context, url, apiKey, model string) (*chatResult, error) {
	payload := map[string]any{
		"model":      model,
		"max_tokens": 5,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := modelProbeClient.Do(req)
	if err != nil {
		return nil, err
	}
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()

	return readModelProbe(resp, "choices"), nil
}

// doMessagesProbe is the Anthropic Messages counterpart of doChatProbe:
// POST <base>/v1/messages with {"model","messages","max_tokens"} and the
// x-api-key + anthropic-version auth headers instead of the OpenAI-style
// Bearer header. Header names and the version pin (2023-06-01) mirror the
// real anthropic upstream request construction in
// internal/providercap.ApplyAuthHeaders (AuthStyle "anthropic") — probing an
// anthropic-messages credential with a Bearer-only chat probe 401s and
// misreports a healthy credential as warning (2026-09-23 audit S3-F5).
//
// Failure semantics stay unchanged on purpose: the caller only inspects
// statusCode (2xx=healthy, anything else=warning) and never touches
// availability_state / auto-cool from this path.
func doMessagesProbe(ctx context.Context, url, apiKey, model string) (*chatResult, error) {
	payload := map[string]any{
		"model":      model,
		"max_tokens": 1,
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("Content-Type", "application/json")

	resp, err := modelProbeClient.Do(req)
	if err != nil {
		return nil, err
	}
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()

	return readModelProbe(resp, "content"), nil
}

// credentialProbeDispatch picks the probe endpoint and request shape from a
// credential's egress protocol — the three-way branch behind the credential
// health check (phase-2). The raw protocol is normalized first
// (providers.protocol has no CHECK constraint; legacy rows carry alias
// spellings like "openai-response" / "anthropic"), unknown values fall back
// to the chat probe, matching the pre-743 behavior for unrecognized protocols.
//
// Returns (probeURL, probeFn):
//   - openai-responses   → POST <base>/responses (Responses-API body)
//   - anthropic-messages → POST <base>/v1/messages (x-api-key auth)
//   - anything else      → POST <base>/chat/completions (Bearer, chat body)
func credentialProbeDispatch(protocol, baseURL string) (string, func(context.Context, string, string, string) (*chatResult, error)) {
	if normalized, normErr := providercatalog.NormalizeProviderProtocol(protocol); normErr == nil {
		protocol = normalized
	}
	switch protocol {
	case "openai-responses":
		return upstreamurl.ResponsesURL(baseURL), doResponsesProbe
	case "anthropic-messages":
		return upstreamurl.MessagesURL(baseURL), doMessagesProbe
	default:
		return upstreamurl.ChatCompletionsURL(baseURL), doChatProbe
	}
}

// doResponsesProbe is the OpenAI Responses-API counterpart of doChatProbe:
// POST <base>/responses with {"model","input"} instead of
// {"model","messages"}. Used by the credential health check when the
// provider's protocol is openai-responses — probing a responses-only relay
// with a chat/completions body would misreport a healthy credential as
// broken (and vice versa on chat-only relays).
func doResponsesProbe(ctx context.Context, url, apiKey, model string) (*chatResult, error) {
	// 2026-09-25：max_output_tokens 5 → 32（providercap.ResponsesProbeMaxOutput-
	// Tokens）。Responses API 下限 16，vapeur 对 5 直接 400 "Invalid
	// 'max_output_tokens': integer below minimum value. Expected >= 16"，
	// 把健康凭据误报成 warning；32 兼顾下限合规与探针成本。
	payload := map[string]any{
		"model":             model,
		"max_output_tokens": providercap.ResponsesProbeMaxOutputTokens,
		"input":             "hi",
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := modelProbeClient.Do(req)
	if err != nil {
		return nil, err
	}
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()

	return readModelProbe(resp, "output"), nil
}

// Keep HTTP diagnostics for credential health checks. A manual free-model
// test additionally requires a complete, protocol-specific inference response.
func readModelProbe(resp *http.Response, field string) *chatResult {
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	result := &chatResult{statusCode: resp.StatusCode}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		result.errorMessage = modelresponse.SanitizeBodySnippet(body, 500)
		if field != "output" && resp.StatusCode == http.StatusNotFound && probeutil.IsEndpointIDRequiredError(string(body)) {
			result.errorCode = probeutil.EndpointIDRequiredErrCode
		}
		return result
	}
	if resp.StatusCode != http.StatusOK || err != nil || len(body) > limit {
		return result
	}
	var data struct {
		Model   string
		Error   any
		Status  string
		Choices []struct{ Message map[string]any }
		Content []struct{ Type, Text string }
		Output  []struct {
			Type    string
			Content []struct{ Type, Text string }
		}
	}
	if json.Unmarshal(body, &data) != nil {
		return result
	}
	result.modelInResponse = data.Model
	if data.Error != nil || (data.Status != "" && data.Status != "completed") {
		return result
	}
	switch field {
	case "choices":
		if len(data.Choices) > 0 {
			msg := data.Choices[0].Message
			for _, key := range []string{"content", "reasoning_content", "reasoning", "refusal"} {
				if text, ok := msg[key].(string); ok && strings.TrimSpace(text) != "" {
					result.validCompletion = true
					break
				}
			}
		}
	case "content":
		for _, block := range data.Content {
			if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
				result.validCompletion = true
				break
			}
		}
	case "output":
		for _, item := range data.Output {
			if item.Type != "message" {
				continue
			}
			for _, block := range item.Content {
				if block.Type == "output_text" && strings.TrimSpace(block.Text) != "" {
					result.validCompletion = true
					return result
				}
			}
		}
	}
	return result
}
