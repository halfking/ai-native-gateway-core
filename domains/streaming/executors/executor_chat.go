package executors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/disguise"
	"github.com/kaixuan/llm-gateway-go/domain" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/compression"
	"github.com/kaixuan/llm-gateway-go/domains/reconciliation"
	"github.com/kaixuan/llm-gateway-go/domains/transformation" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/clienttype"
	"github.com/kaixuan/llm-gateway-go/internal/emptyoutcome"
	"github.com/kaixuan/llm-gateway-go/internal/ir"
	"github.com/kaixuan/llm-gateway-go/internal/modelname"
	"github.com/kaixuan/llm-gateway-go/internal/nativepair"
	"github.com/kaixuan/llm-gateway-go/internal/paramledger"
	"github.com/kaixuan/llm-gateway-go/internal/paramrefusal"
	"github.com/kaixuan/llm-gateway-go/internal/paramreg"
	"github.com/kaixuan/llm-gateway-go/internal/protocolformat"
	"github.com/kaixuan/llm-gateway-go/internal/providercap"
	"github.com/kaixuan/llm-gateway-go/internal/reqprobe"
	"github.com/kaixuan/llm-gateway-go/internal/requestflow"
	"github.com/kaixuan/llm-gateway-go/internal/tooloffer"
	"github.com/kaixuan/llm-gateway-go/internal/upstreamurl"
	vendorstrip "github.com/kaixuan/llm-gateway-go/internal/vendorstrip"
	"github.com/kaixuan/llm-gateway-go/pool"
	"github.com/kaixuan/llm-gateway-go/provider"
	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/kaixuan/llm-gateway-go/settings"
	"github.com/kaixuan/llm-gateway-go/telemetry"
	upstreampkg "github.com/kaixuan/llm-gateway-go/upstream"
)

// nativePairFor 判定「本请求的客户端 × 本候选」是否构成原厂直连对
// （internal/nativepair；2026-10-29 起含厂商感知：候选的 CatalogCode 必须
// 是该模型族的原厂码——nvidia 托管的 z-ai/glm-5.3-flash 不再直通）。
// 客户端身份优先取请求边界的归一化类型（ExecParams.ClientType →
// X-Gw-Client-Type/UA）；仅当其为弱名（空或 unknown）时才采信 body 标记
// （metadata.zcode_version 等，R52 语义：body marker 只覆盖弱名，强名冲突
// 时保守不直通）。
func nativePairFor(params *ExecParams, cand provider.Candidate, sourceBody []byte) bool {
	if !nativepair.Enabled() {
		return false
	}
	ct := ""
	if params != nil {
		ct = params.ClientType
	}
	if ct == "" && params != nil {
		ct = extractClientType(params.R)
	}
	ct = clienttype.Normalize(ct)
	if ct == "" || ct == clienttype.Unknown {
		sessionID := ""
		if params != nil && params.R != nil {
			sessionID = params.R.Header.Get("X-Code-Session-Id")
		}
		if marker := telemetry.ExtractClientTypeFromBody(sourceBody, sessionID); marker != "" {
			ct = clienttype.Normalize(marker)
		}
	}
	if cand.RawModel == "" {
		return false
	}
	return nativepair.Match(ct, cand.CatalogCode, cand.RawModel)
}

// ExecuteHooks (SP-03, 2026-08-19) lets the streaming state machine observe
// the lifecycle of an upstream execution without taking a hard dependency on
// the state package. The handler (SP-02) installs the hooks via
// WithExecuteHooks(ctx, hooks); executeOpenAI reads them from
// params.R.Context() and fires:
//
//   - OnCompressing — once at the top of executeOpenAI, before any work.
//   - OnCompressed  — via defer at the top of executeOpenAI, with the
//     terminal error (nil on success).
//
// Both fields are optional; nil = no-op (preserves existing call sites and
// keeps tests that don't install hooks working).
//
// Because executeOpenAI can be invoked once per upstream attempt inside
// Execute's retry loop, the hooks fire per attempt. Callers that want
// one-shot semantics should wrap their callbacks with sync.Once externally.
type ExecuteHooks struct {
	OnCompressing func()
	OnCompressed  func(err error)
}

type executeHooksCtxKey struct{}

// WithExecuteHooks returns a derived context that carries the provided
// ExecuteHooks. Pass the result to the executor via ExecParams.R so
// executeOpenAI can observe lifecycle events.
func WithExecuteHooks(parent context.Context, hooks *ExecuteHooks) context.Context {
	if hooks == nil {
		return parent
	}
	return context.WithValue(parent, executeHooksCtxKey{}, hooks)
}

// ExecuteHooksFromContext extracts hooks previously stored by
// WithExecuteHooks. Returns nil if no hooks are attached.
func ExecuteHooksFromContext(ctx context.Context) *ExecuteHooks {
	if ctx == nil {
		return nil
	}
	if v, ok := ctx.Value(executeHooksCtxKey{}).(*ExecuteHooks); ok {
		return v
	}
	return nil
}

// ── P0-3 (2026-10-14): eof_without_done 断流原地续问 ──────────────────
//
// 学习 magpie 的 ended-short + continuation：上游 chat SSE 在说完前断掉
// （无 finish_reason、无 [DONE]）且客户端已收到部分正文时，同候选以已发
// 文本为 assistant prefill 续问一次，续问响应帧拼进同一条出站管道。
// ADR-Disp-003 约束下这是同候选、同一 executor 尝试内部的透明动作——
// 不换人、不重复已发字节、不产生第二个 terminal。
//
// The hook lives in THIS package (not domains/streaming) because the
// dependency direction is streaming → executors: the executor owns the
// request, headers and HTTP client needed to re-issue the upstream call,
// while the chat stream reader (domains/streaming/stream.go §11.6 branch)
// owns the EOF detection point. They meet on the upstream request context.

// StreamContinuationFn is installed on the upstream request context before
// the request is built (so the stream reader discovers it via
// resp.Request.Context()). The reader invokes it when the upstream SSE loop
// ends without any terminal marker after the client has already seen
// committed text; the hook must return a fresh SSE body to splice into the
// same outbound pipe, or an error (the reader then falls back to the legacy
// eof_without_done terminal — no partial state is left behind).
type StreamContinuationFn func(prefixText string) (io.ReadCloser, error)

type streamContinuationCtxKey struct{}

// WithStreamContinuation returns a derived context carrying the provided
// continuation hook. nil fn / nil parent are no-ops.
func WithStreamContinuation(parent context.Context, fn StreamContinuationFn) context.Context {
	if fn == nil || parent == nil {
		return parent
	}
	return context.WithValue(parent, streamContinuationCtxKey{}, fn)
}

// StreamContinuationFromContext extracts a continuation hook previously
// stored by WithStreamContinuation. Returns nil when absent.
func StreamContinuationFromContext(ctx context.Context) StreamContinuationFn {
	if ctx == nil {
		return nil
	}
	if fn, ok := ctx.Value(streamContinuationCtxKey{}).(StreamContinuationFn); ok {
		return fn
	}
	return nil
}

// chatStreamContinuation carries the late-bound plumbing for one executor
// attempt's continuation hook. req/client are assigned after the attempt
// closure builds them; the hook is only ever invoked from inside the stream
// read loop, which runs strictly after both assignments.
type chatStreamContinuation struct {
	e      *Executor
	params *ExecParams
	cand   provider.Candidate
	// body is the attempt's outbound chat body — the prefill is APPENDED to
	// exactly what upstream saw, so model rewrite / stream_options / vendor
	// params all survive. Snapshot at install time: bodyBytes is only ever
	// reassigned (never mutated in place) at points that return a retryable
	// error first, so a per-attempt snapshot equals the streamed body.
	body []byte
	mode string // vendor wire mode: prefix (DeepSeek) or partial (Moonshot)
	req  *http.Request
	// client is the same pool/default HTTP client the attempt used.
	client *http.Client
	// used enforces the P0-3 budget: exactly one continuation per executor
	// attempt (== per request, since a committed-output EOF is non-resumable
	// and the candidate loop never re-runs it). The stream reader also keeps
	// a local spent flag; the atomic here is the authoritative guard against
	// any future second splice site.
	used            atomic.Bool
	attemptID       string
	parentAttemptID string
}

func sentEvidenceTime(nanos int64, dispatchAt time.Time) time.Time {
	if nanos != 0 {
		return time.Unix(0, nanos).UTC()
	}
	return dispatchAt.UTC()
}

// invoke implements StreamContinuationFn for chatStreamContinuation.
func (s *chatStreamContinuation) invoke(prefixText string) (io.ReadCloser, error) {
	if s == nil {
		return nil, errors.New("stream continuation: nil state")
	}
	if !s.used.CompareAndSwap(false, true) {
		return nil, errors.New("stream continuation budget already spent")
	}
	if s.req == nil || s.client == nil {
		return nil, errors.New("stream continuation: upstream request not bound")
	}
	if len(prefixText) == 0 {
		return nil, errors.New("stream continuation: no committed text to prefill")
	}
	if ctxErr := s.req.Context().Err(); ctxErr != nil {
		return nil, fmt.Errorf("stream continuation: upstream context done: %w", ctxErr)
	}
	// The request-wide attempt budget is the authority for real upstream HTTP
	// calls — the continuation leg is no exception. Consume BEFORE the wire
	// call: an exhausted budget must not reach the network at all, and a
	// failed continuation must not refund its slot (the call really happened).
	contBody, err := appendAssistantPrefillMessage(s.body, prefixText, s.mode)
	if err != nil {
		return nil, fmt.Errorf("stream continuation: %w", err)
	}
	contBody, err = s.e.prepareAttemptBody(s.params, s.cand, "openai-completions", contBody)
	if err != nil {
		return nil, err
	}
	if _, err := consumeUpstreamAttempt(s.params); err != nil {
		return nil, err
	}
	if s.e.AttemptRecorder != nil && s.params.Capture != nil && s.parentAttemptID != "" {
		u := s.params.Capture.CurrentAttemptUsage()
		evidence := reconciliation.UsageEvidence{InputTokens: int64TokenPtr(u.PromptTokens), OutputTokens: int64TokenPtr(u.CompletionTokens), CacheReadTokens: int64TokenPtr(u.CacheReadTokens), CacheWriteTokens: int64TokenPtr(u.CacheWriteTokens), Source: "stream_capture_current_attempt:" + strings.ToLower(s.cand.Protocol)}
		c, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_ = s.e.AttemptRecorder.RecordUsage(c, s.parentAttemptID, evidence)
		cancel()
	}
	// Clone reuses the full header set of the original request (auth,
	// egress meta, disguise, session, virtual client ids, transform
	// injections). GetBody must be rebound to the continuation body:
	// upstream.Client's retry loop replays via GetBody and would otherwise
	// resend the original (pre-prefill) body.
	clone := s.req.Clone(s.req.Context())
	if s.mode == "prefix" {
		// DeepSeek serves prefix completion under /beta, beside /v1.
		clone.URL.Path = "/beta/chat/completions"
		clone.URL.RawPath = ""
	}
	contBytes := contBody
	clone.Body = io.NopCloser(bytes.NewReader(contBytes))
	clone.ContentLength = int64(len(contBytes))
	clone.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(contBytes)), nil
	}
	// NOTE (pool): no re-acquire — the owning attempt still holds its pool
	// lease (released only when the attempt closure returns, i.e. after the
	// stream loop finishes); acquiring the same single-slot pool here would
	// self-deadlock. Going straight through the same client keeps the same
	// transport/connection pool without the semaphore.
	// R51-F15 同款：续问是准入内的第二次上游调用，必须补记 RPM/TPM 桶，
	// 否则是隐性成本。放在 wire 调用前：成功、非 2xx、网络错误都是一次
	// 真实上游调用，一律计量（放在 200 之后会让失败腿逃过计费）。
	meterExtraUpstreamCall(s.params)
	traffic, clientID, source, tenantID, requestID := providerAttemptClassification(s.params)
	callAttempt := reconciliation.NewAttempt(reconciliation.Attempt{TenantID: tenantID, RequestID: requestID, JobID: s.params.GWTaskID, TrafficClass: traffic, ClientID: clientID, Source: source + ":stream_continuation", AttemptNo: s.params.AttemptNo, ProviderID: s.cand.ProviderID, CredentialID: s.cand.CredentialID, Model: candidateRawModel(s.cand), RateSnapshot: candidateRateSnapshot(s.cand)})
	clone, attemptBatch := s.e.observeProviderCalls(clone, s.params, s.cand, callAttempt)
	var resp *http.Response
	if s.e.Upstream != nil {
		var uErr *upstreampkg.Error
		resp, uErr = s.e.Upstream.DoWithHTTPClient(clone, s.client)
		if attemptBatch != nil {
			if last := attemptBatch.latestAttempt(); last.ID != "" {
				callAttempt = last
			}
		}
		if uErr != nil {
			if len(uErr.Body) > 0 {
				u := reconciliation.ParseUsageEvidence(uErr.Body, s.cand.Protocol)
				s.recordUsage(callAttempt, u)
			}
			return nil, fmt.Errorf("stream continuation upstream call: %s", uErr.Error())
		}
	} else {
		var doErr error
		resp, doErr = upstreampkg.DoObserved(clone, s.client)
		if attemptBatch != nil {
			if last := attemptBatch.latestAttempt(); last.ID != "" {
				callAttempt = last
			}
		}
		if doErr != nil {
			return nil, fmt.Errorf("stream continuation http call: %w", doErr)
		}
	}
	s.attemptID = callAttempt.ID
	if resp.StatusCode != http.StatusOK {
		preview := make([]byte, 256)
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		n := copy(preview, body)
		if s.e.AttemptRecorder != nil {
			u := reconciliation.ParseUsageEvidence(body, s.cand.Protocol)
			s.recordUsage(callAttempt, u)
		}
		//nolint:errcheck // best-effort close on the error path
		_ = resp.Body.Close()
		return nil, fmt.Errorf("stream continuation: upstream status %d (%s)",
			resp.StatusCode, strings.TrimSpace(string(preview[:min(n, len(preview))])))
	}
	slog.Info("stream continuation issued",
		"request_id", s.params.RequestID,
		"provider_id", s.cand.ProviderID,
		"credential_id", s.cand.CredentialID,
		"raw_model", s.cand.RawModel,
		"prefix_len", len(prefixText),
		"continuation_body_bytes", len(contBody),
		"attempt", 1,
	)
	return resp.Body, nil
}

func (s *chatStreamContinuation) recordUsage(a reconciliation.Attempt, u reconciliation.UsageEvidence) {
	if s.e.AttemptRecorder == nil {
		return
	}
	c, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := s.e.AttemptRecorder.RecordUsage(c, a.ID, u); err != nil {
		slog.Warn("continuation usage persistence failed", "attempt_id", a.ID, "error", err)
	}
}

// chatContinuationMode admits only vendor endpoints and model families whose
// assistant prefill has continuation semantics. A relay's model name alone is
// no evidence: generic Chat APIs can silently restart the answer.
func chatContinuationMode(upstreamURL, model string) string {
	u, err := url.Parse(upstreamURL)
	if err != nil || u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") {
		return ""
	}
	if u.Path != "/v1/chat/completions" && u.Path != "/chat/completions" && u.Path != "/beta/chat/completions" {
		return ""
	}
	model = strings.ToLower(strings.TrimSpace(model))
	switch strings.ToLower(u.Hostname()) {
	case "api.deepseek.com":
		if model == "deepseek-chat" {
			return "prefix"
		}
	case "api.moonshot.cn", "api.moonshot.ai":
		switch model {
		case "moonshot-v1-8k", "moonshot-v1-32k", "moonshot-v1-128k":
			return "partial"
		}
	}
	return ""
}

// chatBodyHasExplicitOutputCap reports whether the outbound body sets an
// explicit output ceiling (max_tokens / max_completion_tokens). A continued
// second leg resets the upstream's output budget, so the two legs can
// jointly exceed what the client asked for; the gateway cannot reliably
// compute the remaining allowance, so an explicit cap conservatively
// disables continuation (P0-3 audit fix, 2026-10-16).
func chatBodyHasExplicitOutputCap(body []byte) bool {
	var top struct {
		MaxTokens           *json.RawMessage `json:"max_tokens"`
		MaxCompletionTokens *json.RawMessage `json:"max_completion_tokens"`
	}
	if err := json.Unmarshal(body, &top); err != nil {
		return false
	}
	return top.MaxTokens != nil || top.MaxCompletionTokens != nil
}

// appendAssistantPrefillMessage returns a copy of body with one trailing
// assistant message carrying prefixText as plain text (magpie-style
// assistant prefill continuation).
//
// Boundaries (deliberate, see P0-3 design):
//   - only the choices[0].delta.content text accumulated by the stream
//     reader is prefilled; reasoning_content and tool_call argument
//     fragments are NOT — a half-emitted tool_call JSON cannot be
//     reconstructed into a valid prefill message and would steer the
//     continuation into malformed output;
//   - unknown top-level fields are preserved verbatim (raw-message round
//     trip), so stream_options / tools / vendor params survive;
//   - multi-choice (n>1) upstreams: only choice 0's text exists in the
//     reader accumulator (ParseOpenAIStreamChunk reads choices[0]), so the
//     prefill represents choice 0 only.
func appendAssistantPrefillMessage(body []byte, prefixText, mode string) ([]byte, error) {
	if mode != "prefix" && mode != "partial" {
		return nil, errors.New("upstream has no proven prefill capability")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, fmt.Errorf("parse outbound body: %w", err)
	}
	rawMsgs, ok := top["messages"]
	if !ok {
		return nil, errors.New("outbound body has no messages array")
	}
	var msgs []json.RawMessage
	if err := json.Unmarshal(rawMsgs, &msgs); err != nil {
		return nil, fmt.Errorf("parse messages: %w", err)
	}
	prefill := struct {
		Role    string `json:"role"`
		Content string `json:"content"`
		Prefix  bool   `json:"prefix,omitempty"`
		Partial bool   `json:"partial,omitempty"`
	}{Role: "assistant", Content: prefixText, Prefix: mode == "prefix", Partial: mode == "partial"}
	prefillRaw, err := json.Marshal(prefill)
	if err != nil {
		return nil, err
	}
	msgs = append(msgs, json.RawMessage(prefillRaw))
	newMsgs, err := json.Marshal(msgs)
	if err != nil {
		return nil, err
	}
	top["messages"] = newMsgs
	return json.Marshal(top)
}

// ChatExecutor is the ProtocolHandler for OpenAI Chat Completions
// protocol. It owns: chat-completions URL, Bearer auth, OpenAI-shaped
// stream chunks, OpenAI usage field, XML tool-call fallback for
// providers like minimax M2.7 / xiaomi-mimo.
type ChatExecutor struct {
	Common *CommonExecutor
	// Hooks (set via SetXxx) for downstream consumers.
	Normalize          func([]byte, bool) []byte
	XMLCoerceNonStream func([]byte, bool) []byte
	// P1-2 fix (2026-08-28): Updated to StreamHandler signature with ctx parameter.
	StreamChat StreamHandler
	// StripMinimaxFields strips minimax-private top-level fields
	// (nvext, audio_content, name, etc.) from the chat response body
	// before it is returned to the client. Wired from main.go.
	StripMinimaxFields func([]byte) []byte
	// StripZhipuFields strips zhipu/GLM-private fields (zhipu_request_id,
	// cache_read_tokens, web_search_results, etc.). Wired from main.go.
	StripZhipuFields func([]byte) []byte
	// StripDeepSeekFields strips deepseek-private fields (reasoning_tokens,
	// prompt_cache_hit_tokens, deepseek_request_id, etc.). Wired from main.go.
	StripDeepSeekFields func([]byte) []byte
	// StripDoubaoFields strips doubao/volcengine-private fields (doubao_request_id,
	// seeddance_request_id, content_safety_score, etc.). Wired from main.go.
	StripDoubaoFields func([]byte) []byte
	// RedactBodyFn (2026-07-09) write-time 客户端可见脱敏。
	// 在 w.Write 前调用，让客户端真正收到脱敏后字节（与 post-response
	// OutputComplianceInterceptor 互补：前者改客户端，后者改 telemetry）。
	// 签名：func(body []byte, sessionID, tenantID string) []byte
	// Wired from main.go via streaming.BuildRedactBodyFn.
	RedactBodyFn func([]byte, string, string) []byte
	// QualityProcessNonStream runs the per-provider tool_call quality
	// check (017_quality_fix_mode.sql). Wired from main.go; routing
	// cannot import relay (relay imports routing), so the processor
	// is injected as a hook. Returns (possibly rewritten body,
	// quality signals). When nil, the executor treats the provider
	// as quality_fix_mode='off' (passthrough, no detect, no rewrite).
	QualityProcessNonStream func(body []byte, mode string) (outBody []byte, flags []string, fixActions []byte, score *float64)
	// QualityProcessStreamLine is the streaming equivalent; one SSE
	// "data: ..." line at a time. Accumulates flags and seen tool_call
	// ids across the stream. nil ⇒ off-mode.
	QualityProcessStreamLine func(line, mode string, accFlags []string, seenIDs map[string]int) (outLine string, outFlags []string, outSeen map[string]int)
}

var _ ProtocolHandler = (*ChatExecutor)(nil)

func (c *ChatExecutor) BuildRequest(cand provider.Candidate, body []byte, isStream bool) (*http.Request, error) {
	upstreamURL := upstreamurl.ChatCompletionsURL(cand.BaseURL)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, upstreamURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// R28-P-1: stamp the provider so the shared upstream client can route
	// egress_profile='proxy' providers through their subscription node pool.
	req = upstreampkg.WithEgressMeta(req, cand.ProviderID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cand.APIKey)
	if isStream {
		req.Header.Set("Accept", "text/event-stream")
	}
	return req, nil
}

func (c *ChatExecutor) WriteNonStreamResponse(w http.ResponseWriter, resp *http.Response, clientModel, qualityFixMode string, qualitySignals *QualitySignals) ([]byte, error) {
	//nolint:errcheck // best-effort close
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	// This legacy interface has no request offers; it cannot authorize text calls.
	if c.Normalize != nil {
		body = c.Normalize(body, false)
	}
	if clientModel != "" {
		body = replaceModelInResponseBody(body, clientModel)
	}
	// 2026-07-28: model identity check (silent substitution / 注水). The
	// OpenAI wire format carries the upstream-returned model in the
	// top-level `.model` field. If it doesn't case-insensitively match
	// clientModel (which is the canonicalized client-supplied model),
	// surface the mismatch through qualitySignals so the executor can
	// append a `model_mismatch:<reason>` QualityFlag and the streaming
	// SummaryAsMap will serialize it under auto_decision.model_mismatch
	// (the same path the Anthropic SSE side-channel uses).
	respModel := extractResponseModel(body)
	if respModel != "" && clientModel != "" {
		if mismatched, reason := c.CheckSoftMismatch(clientModel, respModel); mismatched {
			if qualitySignals == nil {
				qualitySignals = &QualitySignals{}
			}
			qualitySignals.Flags = append(qualitySignals.Flags,
				"model_mismatch:"+reason)
		}
	}
	// Write-time 客户端可见脱敏（2026-07-09，增强 1）。
	// 在 w.Write 前调用，让客户端真正收到脱敏后字节。
	// sessionID/tenantID 需从上下文传入（当前简化为空，TODO: 从 routing 上下文注入）。
	if c.RedactBodyFn != nil {
		body = c.RedactBodyFn(body, "", "")
		if err := outputPolicyError(body); err != nil {
			return nil, err
		}
	}
	copyNonStreamResponseHeaders(w.Header(), resp.Header, len(body))
	w.WriteHeader(resp.StatusCode)
	_, err = w.Write(body)
	return body, err
}

// extractResponseModel returns the upstream-returned model name from an
// OpenAI-shaped chat completions body, or "" if the field is absent.
// It tolerates the common cases (string-typed model, surrounding
// fields) and returns "" on any parse failure so the caller can
// safely skip the mismatch check.
func extractResponseModel(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var v struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return ""
	}
	return strings.TrimSpace(v.Model)
}

// intPtrFromInt returns a *int copy of the value. Used for the
// integrity candidate; duplicated from the test-only intPtr to keep
// the executors package's surface stable.
func intPtrFromInt(v int) *int {
	if v == 0 {
		return nil
	}
	out := v
	return &out
}

// P1-2 fix (2026-08-28): Added ctx parameter for context propagation to gate.
func (c *ChatExecutor) StreamResponse(ctx context.Context, w http.ResponseWriter, resp *http.Response) StreamOutcome {
	if c.StreamChat != nil {
		return c.StreamChat(ctx, w, resp, "", "", "", c.Normalize, &audit.StreamCapture{}, false)
	}
	return legacyStreamChat(w, resp)
}

func (c *ChatExecutor) ExtractUsage(resp *http.Response, body []byte) (inputTokens, outputTokens *int) {
	return extractOpenAIUsageFromBody(body)
}

func int64TokenPtr(v *int) *int64 {
	if v == nil {
		return nil
	}
	n := int64(*v)
	return &n
}

func candidateRateSnapshot(c provider.Candidate) map[string]any {
	values := map[string]any{"source": "routing_reference", "billing_mode": c.BillingMode,
		"currency": c.Currency, "protocol": c.Protocol, "unit": "per_1m_tokens"}
	if c.PriceInPer1M != nil {
		values["input"] = *c.PriceInPer1M
	}
	if c.PriceOutPer1M != nil {
		values["output"] = *c.PriceOutPer1M
	}
	if c.CacheReadPricePer1M != nil {
		values["cache_read"] = *c.CacheReadPricePer1M
	}
	if c.CacheWritePricePer1M != nil {
		values["cache_write"] = *c.CacheWritePricePer1M
	}
	return values
}

func (c *ChatExecutor) CheckSoftMismatch(reqModel, respModel string) (bool, string) {
	if reqModel == "" || respModel == "" {
		return false, ""
	}
	// 2026-11-20: last-segment identity (internal/modelname) — the old
	// case-sensitive full-string compare flagged vendor-prefixed echoes
	// ("z-ai/glm-5.3-flash" vs "glm-5.3-flash") and case-only variants.
	if !modelname.Consistent(respModel, reqModel) {
		return true, "openai_protocol_no_silent_fallback"
	}
	return false, ""
}

// extractOpenAIUsageFromBody pulls prompt_tokens / completion_tokens
// from an OpenAI chat completions response body.
func extractOpenAIUsageFromBody(body []byte) (*int, *int) {
	var v struct {
		Usage struct {
			PromptTokens     *int `json:"prompt_tokens"`
			CompletionTokens *int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, nil
	}
	return v.Usage.PromptTokens, v.Usage.CompletionTokens
}

// legacyStreamChat is a minimal OpenAI stream forwarder. Real stream
// handling lives in the relay package (StreamChatWithCaptureAndToolFallback)
// and is wired in by cmd/gateway/main.go through Executor's StreamChat field.
// This fallback exists so ChatExecutor can be used standalone (Phase 1 tests).
func legacyStreamChat(w http.ResponseWriter, resp *http.Response) StreamOutcome {
	if resp == nil || resp.Body == nil {
		return StreamOutcome{Interrupted: true, Reason: "empty_response", Kind: errorsx.KindEmptyResponse}
	}
	defer resp.Body.Close()
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	_, _ = io.Copy(w, resp.Body)
	return StreamOutcome{}
}

// executeOpenAI is the Q1/Q2 (OpenAI / openai-completions) path of the
// existing Executor. The body was previously named tryCandidate in
// executor.go and is moved here verbatim — this is a no-behavior-change
// refactor in support of the anthropic-passthrough split (Phase 1).
//
// The signature matches the plan: (params, cand) -> (*ExecuteResult, error).
// The retry loop / circuit / credential-state handling is at the call
// site (Execute()) and is not duplicated here.

// selectUpstreamTimeout resolves the upstream call's context timeout.
//
// Resolution order:
//   - For non-streaming: UpstreamTimeout (default 120s).
//   - For streaming: StreamTimeout (default 900s) acts as a floor.
//     AdaptiveTimeout (if configured) can only RAISE the timeout above
//     StreamTimeout, never shorten it — long-running streams must not
//     be killed by an over-eager adaptive calculation.
//     NodeTimeout from hotconfig is the next floor; useful for slow nodes.
//
// Extracted from executeOpenAI (2026-07-29) so the streaming-timeout
// invariant is unit-testable in isolation.
func (e *Executor) selectUpstreamTimeout(params *ExecParams, cand provider.Candidate, requestSize int) time.Duration {
	timeout := e.UpstreamTimeout
	if !params.IsStream {
		return timeout
	}

	timeout = e.StreamTimeout

	// Apply adaptive timeout calculation
	if e.TimeoutAdapter != nil {
		var recentTTFB *time.Duration
		if e.TTFBTracker != nil {
			stats := e.TTFBTracker.Get(cand.CredentialID)
			if stats != nil {
				recentTTFB = &stats.RecentTTFB
			}
		}

		adaptiveTimeout := e.TimeoutAdapter.Calculate(AdaptiveTimeoutInput{
			RequestSize: requestSize,
			IsSession:   params.SessionID != "",
			IsRetry:     false,
			AttemptNum:  0,
			ProviderURL: cand.BaseURL,
			RecentTTFB:  recentTTFB,
		})

		slog.Debug("adaptive_timeout calculated",
			"credential_id", cand.CredentialID,
			"model", params.Model,
			"request_size", requestSize,
			"is_session", params.SessionID != "",
			"provider_url", cand.BaseURL,
			"recent_ttfb_ms", func() int64 {
				if recentTTFB != nil {
					return recentTTFB.Milliseconds()
				}
				return 0
			}(),
			"calculated_timeout_ms", adaptiveTimeout.Milliseconds(),
			"default_timeout_ms", timeout.Milliseconds(),
		)

		// Only use adaptive if it's longer than StreamTimeout —
		// don't let it shorten long-running streaming responses.
		if adaptiveTimeout > timeout {
			timeout = adaptiveTimeout
		}
	}

	// 2026-07-22: Override with NodeTimeout from hotconfig if larger.
	nodeTimeout := NodeTimeout(LoadHotConfig())
	if nodeTimeout > timeout {
		slog.Debug("node_timeout override",
			"original", timeout,
			"override", nodeTimeout,
			"credential_id", cand.CredentialID,
		)
		timeout = nodeTimeout
	}

	return timeout
}

// ── P0-1 paramrefusal（2026-10-14）：动态可选字段剔除记忆 ──────────────
//
// docs/research/2026-10-14-magpie对比与优化方案.md：vapeur 类 unknown-relay
// 严格中转对未知顶层字段 400——stream_options 泄漏三连修（r1026 pass1/
// pass2 + r1026b 原生透传腿）、thinking 对象（r1021）都是「每个新字段一次
// 线上事故 + 一次代码修」。本机制把它变成「一次自动重试 + 一行日志」：
// 失败一次 → errorsx.RefusedOptionalParam 解析 400 指名参数 → 剔除后同
// 候选重试一次（每请求预算 1，不分字段）→ 记忆到重启/24h TTL，后续请求
// 在出站 choke point 发前主动剔除。静态防线（StripStreamOptions /
// RejectedBy 名单 / reqprobe）全部保留，本机制纯增量兜底；与 reqprobe 的
// 分工见 internal/paramrefusal 包注释（reqprobe 骨架集保护住的字段——
// 如 stream_options——与 RequestProbe 未接线场景由本机制兜住）。

// paramRefusalStore 返回注入的记忆实例；未注入时用进程级 Default()
// （重启清零，多实例各自学习——文档已认可）。
func (e *Executor) paramRefusalStore() *paramrefusal.Store {
	if e.ParamRefusal != nil {
		return e.ParamRefusal
	}
	return paramrefusal.Default()
}

// paramRefusalWireKey 推导记忆的线格式维度：native responses 传输（含
// chat→responses 升级/回退后）统一记 "openai-responses"，否则按候选协议。
func paramRefusalWireKey(cand provider.Candidate, nativeTransport bool) string {
	if nativeTransport {
		return providercatalog.ProtocolOpenAIResponses
	}
	return cand.Protocol
}

// paramRefusalApply 在出站体上应用已记忆的可选字段剔除（无记忆时零开销
// 原样返回）。
func (e *Executor) paramRefusalApply(body []byte, providerID int, model, wire string) []byte {
	fields := e.paramRefusalStore().StrippableFields(providerID, model, wire)
	if len(fields) == 0 {
		return body
	}
	return transformation.StripTopLevelJSONFields(body, fields)
}

// paramRefusalPresentKeys 返回 keys 中真实存在于 body 顶层的子集（前提
// 在场判定：剔除重试必须先证明首发确实带了被拒字段，否则是「看不见」
// 式假绿——判据纪律第 2 条在热路径上的对应物）。
func paramRefusalPresentKeys(body []byte, keys []string) []string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return nil
	}
	var out []string
	for _, k := range keys {
		if _, ok := obj[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

func (e *Executor) executeOpenAI(
	params *ExecParams,
	cand provider.Candidate,
	maxRetries int,
	tTotal time.Time,
	fpLease *credentialfpslot.Lease,
) (result *ExecuteResult, err error) {
	// SP-03 (2026-08-19): state-machine lifecycle hooks. The handler
	// (SP-02) installs these via WithExecuteHooks(ctx, &ExecuteHooks{...})
	// and executeOpenAI reads them from params.R.Context(). Both fields
	// default to nil so callers that don't install hooks see no behavior
	// change. The hooks bracket this executeOpenAI invocation; SP-02 is
	// responsible for wiring one-shot semantics if needed at the
	// Execute() boundary. Named return values let the OnCompressed
	// defer observe the terminal error/result regardless of which
	// return path triggers.
	execHooks := ExecuteHooksFromContext(params.R.Context())
	if execHooks != nil && execHooks.OnCompressing != nil {
		execHooks.OnCompressing()
	}
	if execHooks != nil && execHooks.OnCompressed != nil {
		defer func() {
			execHooks.OnCompressed(err)
		}()
	}

	// 2026-11-10（用户规则）：同协议直传 + 格式门。客户端协议与出口协议
	// 一致（含 ClientProtocol 为空的内部直发腿）时请求体直传、不改参数/
	// 内容格式——但格式无错误才放行（最小官方规范形状校验，fail-closed）。
	// 校验失败是客户端侧错误（KindClientBug：不进凭据熔断、换候选无意义）。
	// 跨协议路径（anthropic/responses/gemini 客户端 → chat 上游）不走本门：
	// 转换器的 IR parse 本身就是更严的格式检查。
	// 2026-11-10 审计 P1-A：ClientProtocol 必须先归一，否则本门在生产上
	// **恒不触发**。生产唯一来源是 handler.go:4594-4598 的
	// ir.DetectProtocol(bodyBytes)，它对 chat 体返回 "openai-chat"
	// （internal/ir/types.go:33），而 catalog 枚举是 "openai-completions"
	// （provider/catalog/protocol.go:22）⇒ 两个字符串永远不相等。
	// ⇒ IR 开启（生产默认，cmd/gateway/main.go:1950-1952）时本门形同不存在。
	// ⇒ 复用仓内既有的 canonicalInboundWire（executor_gemini.go:214，
	// ollama 腿同款），不再在新位置另写一份比较。
	if cand.Protocol == providercatalog.ProtocolOpenAICompletions &&
		(params.ClientProtocol == "" || canonicalInboundWire(params.ClientProtocol) == providercatalog.ProtocolOpenAICompletions) {
		// 2026-11-13（211 错误盘点轮，glm-5.3-flash 10:37 一簇）：ZCode 会话
		// 重放的 tool 消息缺 tool_call_id 此前被本门 fail-closed 拒绝 ⇒ 重放
		// 同败 ⇒ 会话砖化。校验前先做配对修复（顺序回填最近 assistant 未消费
		// call id；无可配对降级 user 文本）——修复语义与 parse_openai 的
		// repairChatToolCallIDs 同款（转换路径走 parse 层，直传路径走这里）。
		if repaired, changed := ir.RepairOpenAIToolCallIDs(params.BodyBytes); changed {
			params.BodyBytes = repaired
		}
		if err := protocolformat.ValidateOpenAIChatRequest(params.BodyBytes); err != nil {
			return nil, &upstreampkg.Error{
				Kind:    errorsx.KindClientBug,
				Message: fmt.Sprintf("request failed openai-completions format validation: %v", err),
				Err:     err,
				// 2026-11-10 审计 P1-B：请求侧错误必须回 4xx。未设时
				// StatusCode=0 ⇒ dispatchHTTPStatus 原样返回 0 ⇒ 落到通用
				// 兜底 ⇒ 客户端拿到 502/503「上游过载」⇒ SDK 按 5xx 退避
				// 重试一个永久畸形的请求，且真实原因（格式不合法）被埋掉。
				StatusCode: http.StatusBadRequest,
			}
		}
	}

	// Fix-2026-09-25: native Responses is only used when a Responses-format
	// request body is actually available (ResponsesBodyBytes non-empty). When
	// the client sends a Chat Completions request to an openai-responses
	// provider, ResponsesBodyBytes is empty, so we fall through to Chat
	// Completions (the provider's /v1/chat/completions endpoint) instead of
	// trying to use an empty body. The provider's native Responses capability
	// is irrelevant when no Responses body was prepared. The mode-fallback
	// path populates ResponsesBodyBytes from the chat body before calling
	// executeOpenAI, so reqprobe-driven Responses→Chat fallback still works.
	//
	// R-vapeur4 (2026-10-12, chat→responses proactive upgrade): the chat→
	// responses bridge below (line ~1335) is REACTIVE — it only fires after
	// the chat leg returns a 4xx with a verdict-matching body. For bindings
	// whose /chat/completions leg is intermittently slow, returns 200 with
	// empty content, or simply ignores chat requests (vapeur / grok-4.6 is
	// the production example — capability row records /v1/responses → 200
	// while /v1/chat/completions is unreliable in prod logs), that
	// reactivity is a real user-visible regression: every chat-shape request
	// spends one doomed upstream call before the bridge kicks in. When the
	// binding has a VERIFIED positive capability row (SupportsNativeResponses
	// known AND true), we instead upgrade proactively: convert the chat
	// body to Responses-shape once at entry, then drive /v1/responses as the
	// primary leg. Reactive bridge stays in place for unknown-capability or
	// negative-capability bindings (preserves the existing fail-safe), and
	// tryUnsupportedResponsesFallback below still flips back to chat if the
	// proactive Responses call is itself rejected (so a stale capability row
	// cannot deadlock the request).
	proactiveResponsesBody, proactiveUpgraded := proactiveChatToResponsesUpgrade(cand, params)
	if proactiveUpgraded {
		slog.Debug("proactive chat→responses upgrade on verified capability",
			"request_id", params.RequestID,
			"provider_id", cand.ProviderID,
			"credential_id", cand.CredentialID,
			"raw_model", cand.RawModel,
			"is_stream", params.IsStream,
		)
	}

	nativeNonStream := cand.Protocol == providercatalog.ProtocolOpenAIResponses &&
		cand.SupportsNativeResponses && !params.IsStream &&
		(len(params.ResponsesBodyBytes) > 0 || len(proactiveResponsesBody) > 0)
	nativeStream := cand.Protocol == providercatalog.ProtocolOpenAIResponses &&
		cand.SupportsNativeResponsesStream && params.IsStream &&
		(len(params.ResponsesBodyBytes) > 0 || len(proactiveResponsesBody) > 0)

	// A live request is authoritative protocol-capability evidence on both an
	// exact unsupported response and a completed native Responses exchange.
	// Persist it best-effort for this credential/model. Detach from client
	// cancellation because the observation remains useful if the client leaves.
	recordResponsesCapability := func(supported bool) {
		if e.FpSlots == nil || !e.FpSlots.Enabled() || cand.CredentialID <= 0 || cand.RawModel == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(params.R.Context()), 2*time.Second)
		defer cancel()
		if err := e.FpSlots.SetSupportsResponses(ctx, cand.CredentialID, cand.RawModel, supported); err != nil {
			slog.Warn("live Responses capability persistence failed",
				"request_id", params.RequestID,
				"credential_id", cand.CredentialID,
				"raw_model", cand.RawModel,
				"supports_responses", supported,
				"error", err)
		}
	}

	// F04 (V3 持久化协议能力, 2026-09-30) + DurableVerdict (2026-10-02)：
	// 两个方向的能力闸门合并成**一次**持久结论解析。
	//
	// F04 原意：探针已对 THIS (credential, raw model) 判过「上游拒绝
	// Responses API」。没有这一步，每个请求都要靠发一发注定失败的 Responses
	// 再回落 Chat 来重新发现同一个结论——在 node-state TTL 内，每请求一次
	// 必败的上游调用。
	//
	// 2026-10-02 改的是**读错误与无结论的处置**，不是结论本身：
	//   - Redis 有结论        → 用 Redis 结论（两个方向都生效）；
	//   - Redis 读错误        → 回落 SQL 持久结论（credential_model_
	//     capabilities，由 bg/capability_backfill 回填），**不再回落默认值**；
	//   - Redis 无结论        → 回落 SQL 持久结论。
	// 读错误从 debug 抬到 warn：一个读不出来却仍在按持久结论路由的节点，
	// 需要被人看见——第三轮审计里 `slide_window:{}` 的解码 bug 正是靠这个
	// 静默了整整一轮。
	//
	// 方向性约束：负向结论同时关掉两条腿（保守外推，退回 chat 永远安全）；
	// 正向结论**只**开非流式腿——探针发的是一次非流式请求，对 SSE 没有任何
	// 证据，勿外推。
	downgradeEligible := nativeNonStream || nativeStream
	upgradeEligible := !downgradeEligible &&
		// ⚠️ 这里与本轮之前的写法**有意不同**，必须留痕：旧代码用
		// `params.ResponsesBodyBytes != nil`，本轮改为 `len(...) > 0`。
		// 二者在「非 nil 但为空切片」时不一致——旧写法会让开闸条件成立，
		// 于是 nativeNonStream 被置 true 并把一个**空 body**发往
		// /v1/responses。nativeNonStream 自己的定义一直用的是
		// `len(...) > 0`，所以旧写法与它自相矛盾。改后与该定义一致。
		// 代价：这条差异本轮没有专门用例，只由既有 DurableVerdict 用例间接覆盖。
		len(params.ResponsesBodyBytes) > 0 &&
		cand.Protocol == providercatalog.ProtocolOpenAIResponses &&
		!params.IsStream

	if e.FpSlots != nil && e.FpSlots.Enabled() && (downgradeEligible || upgradeEligible) {
		// 2026-10-02 (vapeur 遗留 #3): the router already read this exact node
		// key in its batched MGET (filterHealthyNodes / chooseLeastCooledCandidate)
		// and handed the result over as cand.RoutedNodeState. Reuse it instead of
		// issuing a second GET of the same key on the hot path.
		//
		// nil ⇒ the router did not read a state for this candidate (authoritative
		// URSM v2 path, FpSlots disabled, or the batch read failed open). That is
		// "no snapshot", NOT "no verdict", so we fall back to the original read.
		readSupported, readKnown, readErr := e.FpSlots.GetSupportsResponses(
			params.R.Context(), cand.CredentialID, cand.RawModel, cand.RoutedNodeState)
		supported, known, degraded := resolveDurableResponsesVerdict(
			durableVerdict{Supported: readSupported, Known: readKnown, ReadErr: readErr},
			cand.SupportsNativeResponses, cand.SupportsNativeResponsesKnown)

		if degraded {
			slog.Warn("durable capability read failed, using the SQL durable conclusion",
				"request_id", params.RequestID,
				"credential_id", cand.CredentialID,
				"raw_model", cand.RawModel,
				"sql_supported", cand.SupportsNativeResponses,
				"sql_known", cand.SupportsNativeResponsesKnown,
				"error", readErr)
		}
		switch {
		case known && !supported:
			slog.Debug("durable capability says Responses unsupported, using chat completions",
				"request_id", params.RequestID,
				"credential_id", cand.CredentialID,
				"raw_model", cand.RawModel)
			nativeNonStream = false
			nativeStream = false
		case known && supported && upgradeEligible:
			slog.Debug("durable capability says Responses works, enabling native Responses",
				"request_id", params.RequestID,
				"credential_id", cand.CredentialID,
				"raw_model", cand.RawModel)
			nativeNonStream = true
		}
	}
	// Fix-2026-09-25: only hard-block when the native Responses capability is
	// explicitly enabled but the required infrastructure is missing. When the
	// capability is not enabled (credential_model_capabilities absent/false),
	// fall through to Chat Completions instead of returning 501. This keeps
	// openai-responses providers usable before the capability table is
	// populated by probes.
	if cand.Protocol == providercatalog.ProtocolOpenAIResponses &&
		cand.SupportsNativeResponsesStream &&
		params.IsStream &&
		len(params.ResponsesBodyBytes) > 0 &&
		e.NativeResponsesStream == nil {
		return nil, &upstreampkg.Error{
			Kind:       errorsx.KindUnsupportedFeature,
			Message:    "native Responses stream reader is not initialized",
			StatusCode: http.StatusNotImplemented,
		}
	}

	sourceBody := append([]byte(nil), params.BodyBytes...)
	// reqprobe (2026-09-21): 保留客户端原始（chat 形态）出站体引用。
	// native responses 分支下面会覆写 sourceBody 为 ResponsesBodyBytes；
	// 模式回退时需要从这里恢复。
	clientSourceBody := sourceBody
	// 原厂直通（2026-10-28，internal/nativepair）：客户端是该候选厂商自己的
	// 编码智能体 ⇒ 本候选首发全参数。主动的参数改写与预剥离（paramguard、
	// 能力清洗器、白名单 strip、学习式/拒识记忆预剥离、IR 方言裁剪）全部
	// 跳过；只有上游 4xx 时走下方 reqprobe 剥参重试回退到骨架参数。
	// 按候选判定：zcode 失败转移到 deepseek 候选时，该候选不享受直通。
	nativePair := nativePairFor(params, cand, sourceBody)
	// upgradedFromChat (2026-10-02, chat→responses bridge) marks that WE, not
	// the client, turned a chat-shaped request into a Responses one because the
	// upstream refused the chat leg. The success path must then convert the
	// Responses reply back into a chat envelope before writing it — a
	// chat-shaped client handed a raw `{"object":"response",...}` body would see
	// a malformed answer. Stays false for a genuine Responses client, which
	// keeps the existing passthrough behaviour.
	//
	// Declared here, before the retry loop, for the same reason as the other
	// per-attempt locals: a mode fallback mutates them and returns
	// retryableError, so they must survive into the next iteration.
	//
	// R-vapeur4 (2026-10-12): upgradedFromChat is also set proactively below
	// when proactiveChatToResponsesUpgrade produced a Responses body from the
	// client's chat body. The success path must in both cases convert the
	// Responses reply back into a chat envelope before writing it.
	upgradedFromChat := proactiveUpgraded
	var bodyBytes []byte
	// R34-A1: responses 专属压缩链的 provenance JSON（strategy + dropped
	// indexes + AlignmentMap）。proactive 与 4xx recovery 两条路径写入，
	// preTrimMeta 构建处统一合入 _request_logs.compression_meta。
	var responsesProvenance []byte
	if nativeNonStream || nativeStream {
		// R-vapeur4 (2026-10-12): prefer the proactively converted body over
		// params.ResponsesBodyBytes. A genuine Responses client populates the
		// latter; a chat client triggers the proactive path and has no value
		// there yet.
		if len(params.ResponsesBodyBytes) > 0 {
			sourceBody = append([]byte(nil), params.ResponsesBodyBytes...)
		} else {
			sourceBody = proactiveResponsesBody
		}
		if len(sourceBody) == 0 {
			return nil, &upstreampkg.Error{
				Kind:       errorsx.KindUnsupportedFeature,
				Message:    "native Responses request body is unavailable",
				StatusCode: http.StatusNotImplemented,
			}
		}
		// r1026b（2026-10-13 审计轮）：stream_options 是 openai-chat 线格式
		// 专属参数，Responses 线格式无此字段。原生透传体保留客户端原文，
		// responses 客户端误发时严格中转会 400 Unknown parameter（raw-logs
		// 19:36 实证，vapeur/grok-4.6）。这是 extensions_restore 线格式守卫
		// 之外的第三个 choke point——native 腿不经 IR 序列化；durable 快照
		// 回放（snapshot.NormalizedBody）也走这里。
		if bytes.Contains(sourceBody, []byte(`"stream_options"`)) {
			sourceBody = transformation.StripStreamOptions(sourceBody)
		}
		// r1027（2026-10-14）：chat 风格顶层参数的线格式适配——
		// reasoning_effort→reasoning.effort、response_format→text.format、
		// max_completion_tokens→max_output_tokens、logprobs 系删除
		// （raw-logs 01:03-01:05 四条实证，上游逐条点名 "moved to ..."）。
		// native 透传腿此前不做任何适配，同语义在 IR 转换路径上本就正确。
		if bytes.Contains(sourceBody, []byte(`"reasoning_effort"`)) ||
			bytes.Contains(sourceBody, []byte(`"response_format"`)) ||
			bytes.Contains(sourceBody, []byte(`"max_completion_tokens"`)) ||
			bytes.Contains(sourceBody, []byte(`"logprobs"`)) {
			sourceBody = transformation.AdaptChatParamsToResponsesWire(sourceBody)
		}
		// P0-1 paramrefusal 主动剔除（choke point #1，native 透传腿）：
		// 已被上游 400 拒绝过的可选字段在压缩/改写前先行剔除——静态名单
		// （上面两条）覆盖已知字段，这里覆盖「学到的」字段。
		sourceBody = e.paramRefusalApply(sourceBody, cand.ProviderID, cand.RawModel,
			paramRefusalWireKey(cand, true))
		contextWindow := 0
		if cand.ContextWindow != nil {
			contextWindow = *cand.ContextWindow
		}
		reserve := transformation.OutputTokenReserve(sourceBody, "openai-responses")
		// R34-A1: responses 专属压缩链带 provenance（dropped indexes 等），
		// 由 recordResponsesInputTrim 合入 _request_logs.compression_meta。
		var responsesTrimMeta *transformation.ResponsesInputTrimMeta
		bodyBytes, responsesTrimMeta = transformation.CompressResponsesInputIfNeededWithMeta(sourceBody, contextWindow, reserve)
		recordResponsesInputTrimMeta(&responsesProvenance, sourceBody, bodyBytes, responsesTrimMeta)
		bodyBytes = transformation.RewriteResponsesModel(bodyBytes, cand.RawModel)
		// r1024：客户端把 chat 嵌套形 tools 发到 /v1/responses 时归一化为
		// 平铺形（两种形状语义等价；透传畸形会让上游以 400 拒绝并触发
		// 无意义重试与凭据连坐）。
		bodyBytes = transformation.NormalizeResponsesTools(bodyBytes)
		// paramledger (2026-09-22): native responses 分支不经过
		// finalizeOpenAIUpstreamBody，paramguard（嵌套 reasoning.effort 的
		// 归一/能力降档）在此显式执行并记账。
		bodyBytes = e.applyParamguardLedger(params, bodyBytes, paramreg.Resolve(cand.CatalogCode, cand.Protocol))
	} else {
		bodyBytes, err = e.finalizeOpenAIUpstreamBodyNative(params, cand, sourceBody, nativePair)
		if err != nil {
			return nil, err
		}
	}
	// reqprobe: 前置应用已学习的参数剔除规则（此前已被"剔除后重试成功"
	// 验证过的参数，learnedTTL 滑窗（默认 1h，LLM_GATEWAY_REQPROBE_LEARNED_TTL
	// 可配）；LLM_GATEWAY_REQPROBE_LEARN=off 关闭）。实际出站 wire 在 native
	// 闸门已决定后才可确定，不能使用候选声明协议。
	// 原厂直通对不预剥离（首发永远全参数；上游拒绝由本请求内的 4xx 剥参
	// 重试回退）。2026-10-29 厂商感知修正后这里只剩【原厂端点】候选会跳过
	// （第三方宿主如 nvidia 托管的 glm 走正常路径，学习预剥离生效——否则
	// 第三方宿主每请求吃 N 轮 400 且学习永不回应用）。
	if !nativePair {
		bodyBytes = e.reqprobeApplyLearned(bodyBytes, cand,
			actualOutboundWire(cand, nativeNonStream || nativeStream), params.RequestID)
		// P0-1 paramrefusal 主动剔除（choke point #2，finalize 后统一出站体）：
		// chat 腿首发同样应用已记忆字段（否则记忆对 chat 腿只有「先吃一次
		// 400」的反应价值，没有先发价值）；native 腿在上面 choke point #1 已
		// 对 sourceBody 处理过，此处对派生 bodyBytes 是幂等 no-op。
		bodyBytes = e.paramRefusalApply(bodyBytes, cand.ProviderID, cand.RawModel,
			paramRefusalWireKey(cand, nativeNonStream || nativeStream))
	}

	// 2026-07-16: Pre-request validation
	if e.PreRequestValidator != nil {
		validationResult, validationErr := e.PreRequestValidator.Validate(params.R.Context(), bodyBytes)
		if validationErr != nil {
			slog.Warn("pre_request_validation failed",
				"error", validationErr,
				"credential_id", cand.CredentialID,
				"model", params.Model,
			)
			// Non-strict mode: log but continue
		}
		if validationResult != nil && len(validationResult.Warnings) > 0 {
			for _, warning := range validationResult.Warnings {
				slog.Debug("pre_request_validation warning",
					"warning", warning,
					"credential_id", cand.CredentialID,
					"model", params.Model,
				)
			}
		}
	}

	// Round 47 compression v7 T-NEW-4: capture the pre-request trim
	// delta (transformation.CompressMessagesIfNeeded inside finalize) so
	// emitTelemetry writes compression_meta into _request_logs even when
	// no 4xx happened. Without this the pre-request trim runs silently
	// and operators can't see how many bytes were saved.
	preTrimMeta := buildPreRequestTrimMeta(len(sourceBody), len(bodyBytes), cand.ContextWindow)
	// R34-A1: responsesProvenance 的合并在下方三处 result 构造点进行——
	// 4xx recovery 会在此之后覆盖 responsesProvenance，提前合并会丢
	// recovery 侧证据。
	outboundModel := params.OutboundModel
	if outboundModel == "" {
		outboundModel = cand.RawModel
	}

	contextLenRecovery := contextLengthRecoveryState{}

	// Internal retry for model_not_found (2026-06-20):
	// Track whether we've already retried once for model_not_found on this credential.
	// This flag persists across attempts within the retry loop.
	mnfRetried := false

	// reqprobe (2026-09-21): 请求侧探测状态（参数剔除/模式回退各最多一次，
	// 重试不消耗预算、跳过退避）。probeRetry 与 ctxLenRecoveryRetry 同机制。
	probe := reqProbeRuntime{}
	probeRetry := false
	probeNoDelay := false
	// 2026-11-10 审计 A4：reasoning 预算加倍的「免费重试」同样跳过退避——
	// 上一次响应已 200 收讫，这次是确定性参数修正不是瞬时故障，5s 指数
	// 退避只会白等（与 probeNoDelay 同语义）。
	reasoningBumpNoDelay := false
	// P0-1 paramrefusal：每请求剔除重试预算 1 次（不分字段——第二次指名
	// 说明还有别的问题，连续剥参交给 reqprobe 的有界多轮，本机制只兜
	// 第一跳）。
	paramRefusalTried := false
	// A3 闸门 2（2026-11-28）：协议回退重试预算（每请求最多一次）。
	// 若上游返回"协议不支持"错误（§2.7 同款判据），记录负向记忆并用基协议重试。
	// 与 probe.modeTried（chat↔responses 模式回退）和 paramRefusalTried（参数
	// 剔除）同机制：有界重试、跳过退避、不消耗外层预算。
	protocolFallbackTried := false
	// A successful Chat probe after an explicit "Responses API unsupported"
	// verdict is also a valid execution path. Apply the same decision to live
	// requests before the ordinary 5xx retry/failover branch handles relay 502s.
	// The non-stream Responses handler can convert the Chat result only when it
	// owns the final write (SuppressSuccessWrite).
	//
	// R-vapeur4 (2026-10-12): the original `!(nativeNonStream || nativeStream)`
	// gate assumed a static starting leg (chat → /chat/completions; responses
	// → /v1/responses). The proactive upgrade added in R-vapeur4 starts a chat
	// client on the /v1/responses leg WITHOUT going through this function's
	// gate contract — if the proactive call is itself rejected (stale capability
	// row), we still want to fall back to chat. The verdict-only check that
	// follows (ResponsesUnsupportedError) is what actually protects against
	// false positives: it requires the upstream body to mention "responses api"
	// AND a negation/redirect, which is only meaningful on a responses-leg
	// rejection. Chat-leg rejections that match this detector still flow
	// through the chat→responses reactive bridge above, which runs first in
	// the upstream-handling chain.
	tryUnsupportedResponsesFallback := func(status int, errorBody []byte, kind errorsx.ErrorKind, headers http.Header) (bool, error) {
		if probe.modeTried ||
			!providercap.ResponsesUnsupportedError(status, string(errorBody)) {
			return false, nil
		}
		recordResponsesCapability(false)
		if len(clientSourceBody) == 0 ||
			!(params.IsStream || params.ClientProtocol != providercatalog.ProtocolOpenAIResponses || params.SuppressSuccessWrite) {
			return false, nil
		}
		fallbackBody, fbErr := e.finalizeOpenAIUpstreamBodyNative(params, cand, clientSourceBody, nativePair)
		if fbErr != nil {
			slog.Warn("responses unsupported: could not prepare chat fallback", "request_id", params.RequestID, "error", fbErr)
			return false, nil
		}
		slog.Warn("native responses unsupported, falling back to chat/completions",
			"request_id", params.RequestID,
			"provider_id", cand.ProviderID,
			"credential_id", cand.CredentialID,
			"raw_model", cand.RawModel,
			"status", status,
		)
		if e.RequestProbe != nil {
			probe.input = reqprobe.Input{
				HTTPStatus: status, ErrorBody: append([]byte(nil), errorBody[:min(len(errorBody), 1024)]...),
				OutboundBody: bodyBytes, ErrorKind: string(kind), Protocol: providercatalog.ProtocolOpenAIResponses, NativeResponses: true,
			}
			probe.diag = reqprobe.Diagnosis{
				Trigger: reqprobe.TriggerModeMismatch, SuggestMode: "chat", Reason: "responses_api_unsupported",
			}
			probe.meta = reqprobe.TerminalMeta{
				RequestID: params.RequestID, ProviderID: cand.ProviderID,
				ProviderCode: cand.CatalogCode, ClientModel: params.ClientModel, OutboundModel: cand.RawModel,
			}
			probe.active = true
		}
		sourceBody = clientSourceBody
		bodyBytes = fallbackBody
		nativeNonStream, nativeStream = false, false
		probe.modeTried = true
		probeRetry = true
		e.ledgerRecordProbe(params, cand, nil, "responses", "chat")
		meterExtraUpstreamCall(params)
		return true, &retryableError{err: &upstreampkg.Error{
			Kind: kind, Message: fmt.Sprintf("upstream %d (responses unsupported; chat fallback retry)", status),
			Body: append([]byte(nil), errorBody...), StatusCode: status,
			RetryAfter: upstreampkg.RetryAfterFromHeaders(headers),
		}}
	}

	// BUG-2 fix (2026-06-19): compute timeout once outside the retry loop.
	// Previously the timeout was computed inside the anonymous closure, which
	// caused it to be recomputed on every attempt — minor but cleaner here.
	// 2026-07-16: Use adaptive timeout if available
	timeout := e.selectUpstreamTimeout(params, cand, len(bodyBytes))

	// Ensure at least 1 retry is available for internal model_not_found retry.
	// When maxRetries is 0 (from policy.RetryPerCredential), we still need
	// one retry attempt to verify if model_not_found is transient.
	effectiveMaxRetries := effectiveOpenAIRetryBudget(maxRetries, params.DispatchAttempt)

	// P3-9: mnfBonus grants exactly one extra loop iteration when an mnf
	// retry is outstanding. It flips to 1 the moment mnfRetried is set
	// (inside the mnf branch), and the flag stays true so the bonus never
	// accumulates. This lets the single mnf probe happen even when policy
	// maxRetries is 0, without forcing unrelated errors to retry.
	mnfBonus := 0
	var lastErr error // 2026-07-03 (Bug #N extension): preserve last error for "exhausted retries"
	// 2026-09-01 fix: context-length recovery success flag. When set, the next
	// iteration should NOT increment attempt, allowing the compressed body to
	// be retried immediately without consuming the retry budget.
	ctxLenRecoveryRetry := false
	// 2026-11-10（用户规则：合理处理，不能直接报错）：reasoning 模型把
	// 客户端的 max_tokens 全部烧在思考上（finish_reason=length、
	// completion==reasoning、零可见输出）⇒ 一次免费的同候选重试，出站体
	// max_tokens 加倍（≥2048，cap 32768）。生产实证：MiniMax-M3.1 会话
	// 压缩后 1273 prompt tokens，max_tokens=300 全被 reasoning 吃光 ⇒
	// empty_response ⇒ 全候选 503。只放开一次（reasoningBudgetBumped），
	// 二次仍烧完则按既有 empty 语义 failover。
	reasoningBudgetBumped := false
	// 2026-11-10 审计 P0-A：reasoningBudgetBonus 与 mnfBonus 同机制——
	// **改循环上界**，让这一次「同候选加倍重发」拿到独立的一次迭代。
	//
	// ★ 为什么必须有它（这正是原实现的缺陷）：dispatch_v2 是唯一执行路径
	// （executor.go:2803-2814），且它给协议内循环传的 retryPerCred=0
	// （executor_dispatch.go:445-448「Dispatch mover owns same-node retry.
	// Protocol-local loops must perform exactly one HTTP call」）
	// ⇒ effectiveOpenAIRetryBudget(0, DispatchAttempt=true) = 0
	// ⇒ 原循环 `attempt <= effectiveMaxRetries+mnfBonus` 一次都不多给。
	// ⇒ 加倍后的 bodyBytes 还没发出去，循环就退出了 ⇒ 「免费重试」
	// 在生产上**从未发生**（实测：只发 1 次上游调用，max_tokens 停在 300）。
	// ⇒ 仓内三个「免费重试」里，mnfBonus 改上界、ctxLenRecoveryRetry 与
	// probeRetry 用 attempt-- 抵消自增 —— 本机制必须至少占一席，否则
	// 「重试」只是一条日志。
	reasoningBudgetBonus := 0
	for attempt := 0; attempt <= effectiveMaxRetries+mnfBonus+reasoningBudgetBonus || probeRetry; attempt++ {
		// Candidate-attempt boundary is intentionally logged once per attempt,
		// rather than once per streamed frame, so a retry/failover can be
		// reconstructed without logging request content or secrets.
		slog.Debug("candidate_attempt_start",
			"request_id", params.RequestID,
			"attempt", attempt,
			"provider_id", cand.ProviderID,
			"credential_id", cand.CredentialID,
			"raw_model", cand.RawModel,
			"client_model", params.Model,
			"is_stream", params.IsStream,
			"max_retries", effectiveMaxRetries+mnfBonus,
		)
		// 2026-09-01 fix: if the previous iteration succeeded in context-length

		// recovery, decrement attempt so the compressed body retry doesn't consume
		// the retry budget. This allows the recovery to actually be retried.
		if ctxLenRecoveryRetry {
			ctxLenRecoveryRetry = false
			attempt-- // cancel the increment so the compressed retry is free
		}
		if probeRetry {
			probeRetry = false
			attempt--           // reqprobe 重试同样免费
			probeNoDelay = true // 且立即重发，不退避（参数探测是确定性修正）
		}
		if attempt > 0 && !probeNoDelay && !reasoningBumpNoDelay {
			delay := time.Duration(5*(1<<(attempt-1))) * time.Second
			if isUpstreamOverloaded(lastErr) {
				delay = errorsx.DefaultOverloadRetryDelay
			}
			// 2026-08-08: prefer the upstream's own Retry-After over the
			// blind exponential guess. An overloaded relay that asks for 3s
			// gets 3s; without this the gateway either hammered it 500ms
			// too early or idled 8s too long. Bounded by the in-flight cap
			// (NOT clampRetryAfter's 31 days, which is sized for DB cooling
			// windows and would hang a live request).
			if hinted := upstreamRetryAfterHint(lastErr); hinted > 0 {
				delay = hinted
			}
			// BUG-5 design note (2026-06-19): for session requests the upstream
			// HTTP call uses context.Background() (C1) so client disconnect does
			// NOT cancel the vendor call. However, the backoff select below still
			// uses params.R.Context() — a client disconnect *during* the sleep
			// aborts the retry loop. This asymmetry is intentional: avoid burning
			// vendor quota on retries when the client clearly gave up, while still
			// completing an in-flight vendor call so the response can be cached.
			select {
			case <-params.R.Context().Done():
				return nil, params.R.Context().Err()
			case <-time.After(delay):
			}
		}
		probeNoDelay = false
		reasoningBumpNoDelay = false

		// BUG-2 fix (2026-06-19): create the upstream context at loop scope
		// (not inside the closure with defer cancel()). For the session path,
		// upstreamContext returns a context.WithTimeout(context.Background(),
		// streamTimeout) whose timer goroutine previously lived until the outer
		// function returned if the closure happened to return a retryableError.
		// By calling upCancel() explicitly at the end of every attempt we
		// release the timer immediately, reducing unnecessary timer goroutine
		// accumulation under rapid-retry scenarios.
		upCtx, upCancel := e.upstreamContext(params, timeout)

		result, tryErr := func() (*ExecuteResult, error) {
			var reqPool *pool.Pool
			var upstreamURL string
			switch {
			case cand.Protocol == providercatalog.ProtocolAnthropicMessages:
				upstreamURL = upstreamurl.MessagesURL(cand.BaseURL)
			case nativeNonStream || nativeStream:
				upstreamURL = upstreamurl.ResponsesURL(cand.BaseURL)
			default:
				upstreamURL = upstreamurl.ChatCompletionsURL(cand.BaseURL)
			}
			// Run at the actual HTTP attempt boundary, after every mode switch
			// or context recovery. A first-attempt-only repair misses native
			// Responses and bodies rebuilt by reactive retries.
			wireProtocol := "chat"
			if cand.Protocol == providercatalog.ProtocolAnthropicMessages {
				wireProtocol = "messages"
			} else if nativeNonStream || nativeStream {
				wireProtocol = "responses"
			}
			var historyErr error
			bodyBytes, historyErr = repairOutboundToolHistory(params, cand, bodyBytes, wireProtocol)
			if historyErr != nil {
				return nil, historyErr
			}
			bodyBytes, historyErr = e.prepareAttemptBody(params, cand, wireProtocol, bodyBytes)
			if historyErr != nil {
				return nil, historyErr
			}

			// BUG-2 fix: use upCtx (created at loop scope) directly so the
			// request carries the correct context from the start. Previously
			// the request was created with params.R.Context() and then replaced
			// via req.WithContext(upCtx) — that's equivalent but wasteful.
			//
			// 2026-06-19 quality fix mode (017_quality_fix_mode.sql): stamp
			// the chosen provider's quality_fix_mode onto the upstream
			// context so the relay-side stream reader can apply the
			// per-line quality check without needing a direct Candidate
			// reference. The SetQualityFixModeOnContext helper lives in
			// the relay package; we bridge via the QualitySetMode hook
			// (wired in cmd/gateway/main.go) so routing can stay free
			// of the relay import.
			if e.QualitySetMode != nil {
				upCtx = e.QualitySetMode(upCtx, cand.QualityFixMode)
			}
			// P0-3 (2026-10-14): 断流原地续问 hook。OpenAI-chat 线格式的流式
			// 出站安装续问能力——必须在 http.NewRequestWithContext 之前挂进
			// upCtx，stream reader（domains/streaming/stream.go §11.6 分支）经
			// resp.Request.Context() 才能发现它。req/client 在下方构建完成后
			// late-bind 进 state；hook 只会在流读取循环内被调用，那时两者
			// 均已就位。nativeStream（responses 线格式上游）与 anthropic
			// 线格式上游本轮不覆盖——hook 对 OpenAIToAnthropicStream /
			// OpenAIToResponsesStream 桥（chat 线上游、非 chat 线客户端）同样
			// 挂载但桥侧暂不消费（登记待接线）。仅官方已知 prefill 主机+模型
			// 可装钩；设置缺失默认关闭。工具调用开始后由读循环拒绝续问。
			var continuation *chatStreamContinuation
			continuationMode := chatContinuationMode(upstreamURL, outboundModel)
			if continuationMode != "" && params.IsStream && !nativeStream && e.StreamChat != nil &&
				cand.Protocol != providercatalog.ProtocolAnthropicMessages &&
				!chatBodyHasExplicitOutputCap(bodyBytes) &&
				settings.GetPlatformBool(settings.KeyStreamContinuationEnabled, false) {
				continuation = &chatStreamContinuation{
					e:      e,
					params: params,
					cand:   cand,
					body:   bodyBytes,
					mode:   continuationMode,
				}
				upCtx = WithStreamContinuation(upCtx, continuation.invoke)
			}
			req, err := http.NewRequestWithContext(
				upCtx,
				http.MethodPost,
				upstreamURL,
				bytes.NewReader(bodyBytes),
			)
			if err != nil {
				return nil, err
			}

			// R30 (2026-09-30): the LIVE chat request build (the
			// BuildRequest method below is not on this path — it has no
			// production callers). Stamp the provider so the shared upstream
			// client can route egress_profile='proxy' providers through
			// their subscription node pool (R28-P-1).
			req = upstreampkg.WithEgressMeta(req, cand.ProviderID)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+cand.APIKey)
			if params.IsStream {
				req.Header.Set("Accept", "text/event-stream")
			}
			req.Header.Set("X-Request-Id", diagnosticRequestID(params))
			// Track C C2 audit fix 3.1: propagate session headers
			// to the upstream request so the StreamChat closure in
			// main.go can detect session-bearing requests and
			// attach a pendingCapturer. Without this, the capturer
			// is never created and stream caching is dead code.
			if sid := params.R.Header.Get("X-Gw-Session-Id"); sid != "" {
				req.Header.Set("X-Gw-Session-Id", sid)
			}
			if sid := params.R.Header.Get("X-Session-Id"); sid != "" {
				req.Header.Set("X-Session-Id", sid)
			}
			if fpLease != nil && fpLease.Egress != nil {
				credentialfpslot.ApplyEgressHeaders(req.Header, fpLease.Egress)
			} else {
				req.Header.Set("X-Virtual-Client-Id", params.ClientID.VirtualClientID)
				req.Header.Set("X-Virtual-IP", params.ClientID.VirtualIP)
				req.Header.Set("X-Virtual-MAC", params.ClientID.VirtualMAC)
			}

			if params.Transform != nil {
				for _, h := range params.Transform.StripHeaders {
					req.Header.Del(h)
				}
				for k, v := range params.Transform.InjectHeaders {
					req.Header.Set(k, v)
				}
			}

			if e.HeaderProfiles != nil {
				prof := e.HeaderProfiles.load(params.R.Context(), cand.CatalogCode, cand.Protocol)
				if prof != nil {
					for k, v := range prof.Headers {
						req.Header.Set(k, v)
					}
				}
			}
			// Stamp after client/header-profile transforms so they cannot erase
			// the validated marker-ownership signal on a recursive gateway call.
			if nonce := sanitize.SanitizeHopForOutbound(params.R.Context()); nonce != "" {
				req.Header.Set(sanitize.SanitizeHopHeader, nonce)
			}

			// Apply disguise headers (User-Agent / Accept-Language).
			// Slot-bound sessions get a stable UA per slot (no churn
			// between requests). Stateless requests (no fpLease) fall
			// back to a random pick so the pool still gets exercised.
			if e.DisguisePool != nil {
				slotIdx := -1
				if fpLease != nil {
					slotIdx = fpLease.SlotIndex
				}
				for k, v := range e.DisguisePool.HeadersForSlot(slotIdx) {
					req.Header.Set(k, v)
				}
				e.DisguisePool.MaybeRotate()
			}
			// ADE 指纹档案头（2027-01-02）：置于通用 UA 池之后，显式配置的
			// User-Agent/XD 头优先于池。
			applyZCodeFingerprintHeaders(req, params, cand)

			var httpClient *http.Client
			var poolUnavailable error
			if e.Pools != nil {

				poolKey := pool.PoolKey{
					IdentityHash: params.ClientID.IdentityHash,
					ProviderID:   cand.ProviderID,
					CredentialID: cand.CredentialID,
				}
				if p := e.Pools.GetOrCreate(poolKey, ""); p != nil {
					reqPool = p
					httpClient = p.Client()
				}

			}
			if httpClient == nil {
				httpClient = http.DefaultClient
			} else if err := reqPool.Acquire(upCtx); err != nil {
				poolUnavailable = err
				httpClient = nil
			} else {
				defer reqPool.Release()
			}
			if poolUnavailable != nil {
				return nil, poolUnavailable
			}

			// P0-3: late-bind the continuation hook now that the request and
			// the resolved HTTP client both exist.
			if continuation != nil {
				continuation.req = req
				continuation.client = httpClient
			}

			// Track C (2026-06-18): upCtx is set at loop scope above.
			// Session and survival streams detach from client cancellation so
			// background completion can finish. Ordinary streams retain client
			// cancellation. No stream carries a total wall-clock deadline.

			if e.Upstream != nil {
				req.GetBody = func() (io.ReadCloser, error) {
					return io.NopCloser(bytes.NewReader(bodyBytes)), nil
				}
			}
			if err := e.beginUpstreamAttempt(params, cand, diagnosticProtocol(cand.Protocol, "openai-completions"), bodyBytes); err != nil {
				return nil, err
			}
			trafficClass, trafficClientID, attemptSource, attemptTenantID, attemptRequestID := providerAttemptClassification(params)
			callAttempt := reconciliation.NewAttempt(reconciliation.Attempt{
				TenantID: attemptTenantID, RequestID: attemptRequestID, JobID: params.GWTaskID, TrafficClass: trafficClass, ClientID: trafficClientID,
				Source: attemptSource, AttemptNo: params.AttemptNo, ProviderID: cand.ProviderID,
				CredentialID: cand.CredentialID, Model: candidateRawModel(cand), RateSnapshot: candidateRateSnapshot(cand),
			})
			if continuation != nil {
				continuation.parentAttemptID = callAttempt.ID
			}

			reqStart := time.Now()
			// 2026-08-18 (B1-PR3): log the actual upstream HTTP call so we
			// can see exactly when the request was sent, the upstream URL,
			// and the timeout applied. Without this, the 5-10s gaps between
			// routing_resolve and the first upstream call (during which the
			// opencode client can time out) are invisible in the audit log.
			dl, hasDeadline := upCtx.Deadline()
			slog.Info("upstream_call_starting",
				"request_id", params.RequestID,
				"attempt", attempt,
				"upstream_url", req.URL.String(),
				"upstream_method", req.Method,
				"body_bytes", len(bodyBytes),
				"is_stream", params.IsStream,
				"timeout_remaining_ms", func() int64 {
					if hasDeadline {
						return time.Until(dl).Milliseconds()
					}
					return -1
				}(),
				"rctx_err", func() error {
					if params.R.Context() != nil {
						return params.R.Context().Err()
					}
					return nil
				}(),
			)
			var resp *http.Response
			var uErr *upstreampkg.Error
			req, attemptBatch := e.observeProviderCalls(req, params, cand, callAttempt)
			if e.Upstream != nil {
				if reqPool != nil {
					resp, uErr = e.Upstream.DoWithHTTPClient(req, httpClient)
				} else {
					resp, uErr = e.Upstream.Do(req)
				}
			} else {
				var doErr error
				resp, doErr = upstreampkg.DoObserved(req, httpClient)

				if doErr != nil {
					kind := errorsx.ClassifyError(doErr, nil)
					// P0 fix (2026-07-16): distinguish timeout from client cancel
					// in non-session mode. When the client disconnects WHILE the
					// gateway's own context deadline has been reached, Go's context
					// tree returns Canceled (inherited from the parent) instead of
					// DeadlineExceeded — but the real cause is an upstream timeout.
					// Check the actual deadline to disambiguate.
					if kind == errorsx.KindCanceled {
						if dl, ok := upCtx.Deadline(); ok && !time.Now().Before(dl) {
							kind = errorsx.KindTimeout
						}
					}
					uErr = &upstreampkg.Error{Kind: kind, Message: doErr.Error(), Err: doErr}
				}
			}
			if attemptBatch != nil {
				if last := attemptBatch.latestAttempt(); last.ID != "" {
					callAttempt = last
					if continuation != nil {
						continuation.parentAttemptID = last.ID
					}
				}
			}
			if e.AttemptRecorder != nil && resp == nil && uErr != nil {
				outcome := "unknown"
				if uErr.StatusCode > 0 {
					outcome = "failure"
				}
				attemptCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				if err := e.AttemptRecorder.Finish(attemptCtx, callAttempt.ID, outcome); err != nil {
					slog.Warn("provider attempt transport outcome persistence failed", "attempt_id", callAttempt.ID, "error", err)
				}
				cancel()
			}
			upstreamLatency := time.Since(reqStart)
			if reqPool != nil {
				if uErr != nil || resp == nil || resp.StatusCode >= 500 {
					reqPool.RecordFailure()
				} else {
					reqPool.RecordSuccess()
				}
			}

			// 2026-07-18: structured log around every upstream HTTP attempt
			// so journald can correlate req_id → upstream url → status /
			// err_kind. The minmax-m3 incident
			// (3905e839e0abab5a53efc09222e2d45b) had ZERO logs from this
			// code path: we knew the request was sent, but not to which
			// provider/credential/raw_model and what came back. Without
			// this, distinguishing client-side tool_id_mismatch vs
			// upstream rate-limit vs upstream timeout is impossible.
			attemptLog := func(status int, errKind string, bodyPreview string) {
				attrs := []any{
					"request_id", params.RequestID,
					"attempt", attempt,
					"provider_id", cand.ProviderID,
					"credential_id", cand.CredentialID,
					"raw_model", cand.RawModel,
					"client_model", params.Model,
					"upstream_url", req.URL.String(),
					"upstream_method", req.Method,
					"body_bytes", len(bodyBytes),
					"is_stream", params.IsStream,
					"latency_ms", upstreamLatency.Milliseconds(),
				}
				if status > 0 {
					attrs = append(attrs, "upstream_status", status)
				}
				if errKind != "" {
					attrs = append(attrs, "err_kind", errKind)
				}
				if bodyPreview != "" {
					attrs = append(attrs, "body_bytes", len(bodyPreview), "body_digest", safeUpstreamBodyDigest([]byte(bodyPreview)))
				}
				if uErr != nil {
					attrs = append(attrs, "err_message_bytes", len(uErr.Message), "err_message_digest", safeUpstreamBodyDigest([]byte(uErr.Message)))
				}
				slog.Info("upstream_http_attempt", attrs...)
			}
			_ = attemptLog // ensure variable used even if early-return below
			if uErr != nil {
				attemptLog(0, string(uErr.Kind), "")
			}
			if resp != nil {
				attemptLog(resp.StatusCode, "", "")
			}

			// 2026-07-19: 记录路由尝试到追踪器，用于前端展示完整的路由决策过程
			if params.RoutingTracker != nil {
				var statusCode int
				var errMsg string
				if resp != nil {
					statusCode = resp.StatusCode
				}
				if uErr != nil {
					errMsg = uErr.Message
				}

				result := ClassifyResult(uErr, statusCode)

				attempt := RoutingAttempt{
					ProviderID:   int64(cand.ProviderID),
					CredentialID: int64(cand.CredentialID),
					ProviderName: cand.CatalogCode,
					RawModel:     cand.RawModel,
					UpstreamURL:  req.URL.String(),
					Result:       result,
					LatencyMs:    upstreamLatency.Milliseconds(),
					HTTPStatus:   statusCode,
					ErrorMessage: errMsg,
					Stage:        "upstream",
				}
				if uErr != nil {
					// 2026-09-05 审计闭环2：结构化错误维度（低基数 kind +
					// 三态 retryable），前端不再解析自由文本 message。
					attempt.ErrorKind = string(uErr.Kind)
					retryable := errorsx.ProjectRecovery(uErr.Kind).GenericRetryable
					attempt.Retryable = &retryable
				}
				params.RoutingTracker.Add(attempt)
			}

			// Continue with original logic
			if resp != nil {
				// 2026-07-18: when upstream returns 4xx, the body often
				// carries the real classifier signal
				// ("tool_call_id_mismatch" / "invalid_request_format" / …).
				// Capture a 256-byte preview of the 4xx body so operators
				// don't need tcpdump / _request_logs excavation to figure
				// out WHY the upstream rejected us. Goes after the
				// attemptLog call (the resp.Body is still untouched at
				// this point).

				if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.Body != nil {
					peek := make([]byte, 256)
					n, _ := resp.Body.Read(peek)
					if n > 0 {
						attemptLog(0, "", strings.TrimSpace(string(peek[:n])))
						// Restore the preview so the classifier below sees the
						// complete upstream body, not only its unread suffix.
						resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(peek[:n]), resp.Body))
					}
				}
			}

			if uErr != nil && (resp == nil || resp.StatusCode >= 500) {
				// Vapeur 型流式包裹旁路修复（2026-10-13 gpt-5.6-sol temperature
				// 事故第 4 环）：流式 5xx 时 e.Upstream.Do 返回 uErr，本分支对
				// 不可重试 kind 直接 return——被中转包成 502 的内层 4xx 因此
				// 到不了下方 1187 的 reqprobe 诊断/剥参块（事故现场：502 包着
				// 400 temperature 拒绝，client_bug 直接上抛，剥参重试没机会）。
				// 解包成功即把 resp 改写成内层 4xx（attemptLog 已先行记录真实
				// 502），uErr 清空，落入常规 4xx 流程走诊断/剥参/模式回退。
				if resp != nil && uErr.StatusCode >= 500 {
					if st, embedded, ok := errorsx.UnwrapStreamWrapped4xx(uErr.Body); ok {
						resp.StatusCode = st
						resp.Body = io.NopCloser(bytes.NewReader(embedded))
						uErr = nil
					}
				}
				if uErr != nil {
					if resp != nil {
						if switched, fallbackErr := tryUnsupportedResponsesFallback(resp.StatusCode, uErr.Body, uErr.Kind, resp.Header); switched {
							if resp.Body != nil {
								_ = resp.Body.Close()
							}
							return nil, fallbackErr
						}
					}
					errKind := uErr.Kind
					// 2026-08-08: a 5xx whose body says "overloaded / try again
					// later" is a load signal, not a dead upstream. upstream.Do
					// already classifies from the body, but this branch also runs
					// when e.Upstream is nil (uErr built from doErr alone), so
					// re-check the captured body here. StatusCode==0 (pure network
					// error) can never yield KindUpstreamOverloaded, so the guard
					// below is safe for the bodyless case.
					if len(uErr.Body) > 0 {
						if bodyKind := errorsx.ClassifyErrorWithBody(uErr.StatusCode, uErr.Body); bodyKind == errorsx.KindUpstreamOverloaded {
							errKind = bodyKind
							uErr.Kind = bodyKind
						}
					}
					if errKind == errorsx.KindRateLimit {
						e.Limiter.Shrink(cand.ProviderID, cand.CredentialID)
					}
					// Overload deliberately uses the ORDINARY retryable path.
					//
					// 2026-08-08: an earlier revision of this fix returned
					// unwrapped here to force an immediate credential switch
					// ("failover-first"), on the assumption that re-hitting a
					// saturated relay was wasted effort. Production disproved it.
					// gpt-5.6-luna routes to a single candidate, so there was
					// nothing to fail over to: the candidate loop ran out and the
					// client got an empty 200 (stream_chunks=0, success=false)
					// where the previous build had recovered. In the 24h before
					// that change, the same-credential retry rescued 8 of 8
					// overloaded requests — it is the FASTEST recovery for this
					// failure, not a waste.
					//
					// Cross-credential failover still happens, just in the right
					// order: once the per-credential budget is spent this returns
					// unwrapped (below), and KindUpstreamOverloaded is in the
					// transient continue-list in executor.go, so the candidate
					// loop advances to a sibling.
					if errKind == errorsx.KindUpstreamOverloaded {
						slog.Warn("upstream overloaded",
							"credential_id", cand.CredentialID,
							"provider_id", cand.ProviderID,
							"upstream_status", uErr.StatusCode,
							"retry_after_ms", uErr.RetryAfter.Milliseconds(),
							"attempt", attempt,
							"will_retry_same_credential", attempt < effectiveMaxRetries,
						)
					}
					if !errorsx.IsRetryable(errKind) || attempt >= effectiveMaxRetries {
						return nil, uErr
					}
					return nil, &retryableError{err: uErr}
				}
			}

			if resp != nil && resp.StatusCode >= 400 {
				if e.AttemptRecorder != nil {
					attemptCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
					if err := e.AttemptRecorder.Finish(attemptCtx, callAttempt.ID, "failure"); err != nil {
						slog.Warn("provider attempt outcome persistence failed", "attempt_id", callAttempt.ID, "error", err)
					}
					cancel()
				}
				//nolint:errcheck // best-effort close
				defer resp.Body.Close()
				body := make([]byte, 4096)
				// Audit R20 (2026-09-13): a single Read may short-read and
				// truncate the error body before classification — read until
				// the buffer is full or the body ends (ErrUnexpectedEOF on a
				// partial fill is the expected stop).
				n, _ := io.ReadFull(resp.Body, body)
				if e.AttemptRecorder != nil && n > 0 {
					evidence := reconciliation.ParseProviderResponseEvidence(body[:n], cand.Protocol, reconciliation.ResponseEndpoint(resp))
					attemptCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
					if err := e.AttemptRecorder.RecordUsage(attemptCtx, callAttempt.ID, evidence); err != nil {
						slog.Warn("provider attempt http-error usage persistence failed", "attempt_id", callAttempt.ID, "error", err)
					}
					cancel()
				}
				e.logUpstreamResponse(params, diagnosticProtocol(cand.Protocol, "openai-completions"), body[:n])
				_, _ = io.Copy(io.Discard, resp.Body)
				errKind := errorsx.ClassifyErrorWithBody(resp.StatusCode, body[:n])
				if switched, fallbackErr := tryUnsupportedResponsesFallback(resp.StatusCode, body[:n], errKind, resp.Header); switched {
					return nil, fallbackErr
				}

				if bodyKind := errorsx.ClassifyResponseBody(resp.StatusCode, body[:n]); bodyKind == errorsx.KindModelNotFound || bodyKind == errorsx.KindModelDeprecated {
					// Internal retry for model_not_found (2026-06-20):
					// When upstream returns model_not_found, it may be transient instability
					// rather than a permanent model removal. We retry once on the same
					// credential after a brief delay to verify if the issue persists.
					// This reduces false-positive errors forwarded to clients.
					//
					// P2-8 fix (2026-06-22 audit): the pre-retry delay was a bare
					// time.Sleep, which blocks the goroutine even after the client
					// has disconnected. Replaced with a context-aware select so a
					// client disconnect during the 150ms wait aborts immediately.
					//
					// P3-9 fix: this retry is gated by mnfRetried alone and returns
					// retryableError; the loop exit (below) grants one extra
					// iteration for an outstanding mnf retry even when policy
					// maxRetries is 0, so we no longer force a global
					// effectiveMaxRetries floor.
					if !mnfRetried {
						slog.Info("model_not_found retry",
							"credential_id", cand.CredentialID,
							"model", cand.RawModel,
							"status", resp.StatusCode,
							"upstream_latency_ms", upstreamLatency.Milliseconds(),
							"body_digest", safeUpstreamBodyDigest(body[:min(n, 120)]), "body_bytes", min(n, 120),
						)
						// Give the upstream time to recover before retrying.
						// recover. Abort early if the client disconnects.
						select {
						case <-params.R.Context().Done():
							return nil, params.R.Context().Err()
						case <-time.After(5 * time.Second):
						}
						// Mark as retried and return a retryable error to trigger
						// retry on same credential. mnfBonus grants the extra
						// iteration this retry needs (P3-9).
						mnfRetried = true
						mnfBonus = 1
						return nil, &retryableError{err: &modelNotFoundError{
							credentialID: cand.CredentialID,
							rawModel:     cand.RawModel,
							body:         string(body[:n]),
							status:       resp.StatusCode,
							kind:         bodyKind,
						}}
					}

					// Step 4 (2026-06-18): removed the "if upstreamLatency > 10s
					// reclassify as transient" branch. A slow 404 is still a 404;
					// re-routing it as a retryable transient just makes the same
					// credential re-dialed, wasting RTT and hiding the real cause
					// from the caller. The classifier now requires a matching 4xx
					// status (P5) and a tightened regex, so this branch is the
					// canonical model_not_found path.
					slog.Info("model_not_found skip offer (after retry)",
						"credential_id", cand.CredentialID,
						"model", cand.RawModel,
						"status", resp.StatusCode,
						"kind", bodyKind,
						"upstream_latency_ms", upstreamLatency.Milliseconds(),
						"body_digest", safeUpstreamBodyDigest(body[:min(n, 120)]), "body_bytes", min(n, 120),
					)
					return nil, &modelNotFoundError{
						credentialID: cand.CredentialID,
						rawModel:     cand.RawModel,
						body:         string(body[:n]),
						status:       resp.StatusCode,
						kind:         bodyKind,
					}

				}

				// reqprobe (2026-09-21): 请求侧异常探测，在可重试判定之前
				// 执行——参数剔除/模式回退是确定性修正，先于盲目退避重试
				// 触发才能省掉整个 5s 退避窗。各探测每请求一次，重试免费
				// （probeRetry 抵消 attempt++ 且跳过退避）。
				//
				// 2026-10-13（Vapeur gpt-5.6-sol temperature 事故第 3 环）：
				// 聚合中转流式腿把上游 4xx 包成 5xx stream_error，诊断门按
				// 解包后的状态/错误体走，剥参重试才能在流式路径触发（否则
				// 502→upstream_down→节点 probe 3 连败停 5 分钟）。
				probeStatus, probeBody := resp.StatusCode, body[:min(n, 1024)]
				if probeStatus >= 500 {
					if st, embedded, ok := errorsx.UnwrapStreamWrapped4xx(probeBody); ok {
						probeStatus, probeBody = st, embedded
					}
				}
				if e.RequestProbe != nil && probeStatus >= 400 && probeStatus < 500 {
					probeIn := reqprobe.Input{
						HTTPStatus:      probeStatus,
						ErrorBody:       probeBody,
						OutboundBody:    bodyBytes,
						ErrorKind:       string(errKind),
						Protocol:        actualOutboundWire(cand, nativeNonStream || nativeStream),
						NativeResponses: nativeNonStream || nativeStream,
					}
					if diag, diagOK := reqprobe.Diagnose(probeIn); diagOK {
						probe.input = probeIn
						probe.diag = diag
						probe.meta = reqprobe.TerminalMeta{
							RequestID:     params.RequestID,
							ProviderID:    cand.ProviderID,
							ProviderCode:  cand.CatalogCode,
							ClientModel:   params.ClientModel,
							OutboundModel: cand.RawModel,
						}
						// 模式回退：当前在 native responses 传输、未试过、
						// 且响应侧有 chat→客户端协议转换通道。非流式
						// Responses 客户端只有在 handler 负责最终写入时才安全。
						if diag.Trigger == reqprobe.TriggerModeMismatch &&
							diag.SuggestMode == "chat" &&
							(nativeNonStream || nativeStream) && !probe.modeTried &&
							(params.IsStream || params.ClientProtocol != "openai-responses" || params.SuppressSuccessWrite) {
							if fallbackBody, fbErr := e.finalizeOpenAIUpstreamBodyNative(params, cand, clientSourceBody, nativePair); fbErr == nil {
								slog.Warn("reqprobe: native responses transport rejected, falling back to chat/completions",
									"request_id", params.RequestID,
									"provider_id", cand.ProviderID,
									"credential_id", cand.CredentialID,
									"raw_model", cand.RawModel,
									"status", resp.StatusCode,
									"reason", diag.Reason,
								)
								sourceBody = clientSourceBody
								bodyBytes = fallbackBody
								nativeNonStream, nativeStream = false, false
								probe.modeTried = true
								probe.active = true
								probeRetry = true
								e.ledgerRecordProbe(params, cand, nil, "responses", "chat")
								// R51-F15: 模式回退是准入内的第二次上游调用，补记
								// 到准入 Governor 的 RPM/TPM 桶（不阻塞确定性修正）。
								meterExtraUpstreamCall(params)
								return nil, &retryableError{err: &upstreampkg.Error{
									Kind:       errKind,
									Message:    fmt.Sprintf("upstream %d (reqprobe mode fallback retry)", resp.StatusCode),
									Body:       append([]byte(nil), body[:n]...),
									StatusCode: resp.StatusCode,
									RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
								}}
							}
						}
						// 参数剔除：优先按错误点名参数，未点名则剔除全部
						// 不常见参数。有界多轮（2026-10-13 grok-4.6 thinking
						// 事故：OpenAI 系校验器一次只报一个未知参数，N 个未知
						// 参数需要 N 轮点名→剥→重试，原「每请求一次」在第二个
						// 参数上死局；上限 maxParamStrips 封顶免费重试次数）。
						if diag.Trigger == reqprobe.TriggerParamRejected && probe.paramStrips < maxParamStrips {
							// P0-B：骨架按线格式（native responses 用 responses 线）。
							stripWire := cand.Protocol
							if nativeNonStream || nativeStream {
								stripWire = providercatalog.ProtocolOpenAIResponses
							}
							if strippedBody, stripped := reqprobe.StripParamsForWire(bodyBytes, diag.Param, stripWire); len(stripped) > 0 {
								slog.Warn("reqprobe: upstream rejected request, retrying with params stripped",
									"request_id", params.RequestID,
									"provider_id", cand.ProviderID,
									"credential_id", cand.CredentialID,
									"raw_model", cand.RawModel,
									"status", resp.StatusCode,
									"stripped", strings.Join(stripped, ","),
									"named_param", diag.Param,
									"strip_round", probe.paramStrips+1,
								)
								bodyBytes = strippedBody
								probe.paramStrips++
								probe.strippedAccum = append(probe.strippedAccum, stripped...)
								// diag.Param 记累计清单（成功学习与台账都按它），
								// LearnedParams 按逗号拆分原生支持多参数。
								probe.diag.Param = strings.Join(probe.strippedAccum, ",")
								probe.active = true
								probeRetry = true
								e.ledgerRecordProbe(params, cand, stripped, "", "")
								// R51-F15: 参数剔除重试同型补记。
								meterExtraUpstreamCall(params)
								return nil, &retryableError{err: &upstreampkg.Error{
									Kind:       errKind,
									Message:    fmt.Sprintf("upstream %d (reqprobe param-strip retry: %s)", resp.StatusCode, probe.diag.Param),
									Body:       append([]byte(nil), body[:n]...),
									StatusCode: resp.StatusCode,
									RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
								}}
							}
						}
					}
				}

				// P0-B（原 P0-1 paramrefusal 兜底）：reqprobe 词表未覆盖的
				// 词形（pydantic loc / \uXXXX）走 RefusedOptionalParam →
				// StripCandidates；真剥仍按线格式骨架（StripParamsForWire）。
				// 拒绝即学习写入 RequestProbe（SSOT）；进程内 paramrefusal
				// Store 仍双写一版，过渡期兼容未接线 RequestProbe 的装配。
				// chat 线 stream_options 不再经此路径剔除（与 reqprobe 骨架对齐）。
				if !paramRefusalTried &&
					(probeStatus == http.StatusBadRequest || probeStatus == http.StatusUnprocessableEntity) {
					if field, refused := errorsx.RefusedOptionalParam(probeBody); refused {
						if keys := reqprobe.StripCandidates(field); len(keys) > 0 {
							wire := paramRefusalWireKey(cand, nativeNonStream || nativeStream)
							if present := paramRefusalPresentKeys(bodyBytes, keys); len(present) > 0 {
								if strippedBody, stripped := reqprobe.StripParamsForWire(bodyBytes, strings.Join(present, ","), wire); len(stripped) > 0 {
									slog.Warn("paramrefusal retry",
										"request_id", params.RequestID,
										"provider_id", cand.ProviderID,
										"credential_id", cand.CredentialID,
										"raw_model", cand.RawModel,
										"status", probeStatus,
										"named_param", field,
										"stripped", strings.Join(stripped, ","),
										"wire", wire,
									)
									e.paramRefusalStore().Remember(cand.ProviderID, cand.RawModel, wire, stripped...)
									if e.RequestProbe != nil {
										e.RequestProbe.RecordTerminal(
											reqprobe.Input{HTTPStatus: probeStatus, ErrorBody: probeBody, Protocol: wire},
											reqprobe.Diagnosis{Trigger: reqprobe.TriggerParamRejected, Param: strings.Join(stripped, ",")},
											reqprobe.TerminalMeta{
												RequestID:     params.RequestID,
												ProviderID:    cand.ProviderID,
												ProviderCode:  cand.CatalogCode,
												ClientModel:   params.Model,
												OutboundModel: cand.RawModel,
											},
											false, // 拒绝即学习
										)
									}
									bodyBytes = strippedBody
									paramRefusalTried = true
									probeRetry = true
									meterExtraUpstreamCall(params)
									return nil, &retryableError{err: &upstreampkg.Error{
										Kind:       errKind,
										Message:    fmt.Sprintf("upstream %d (paramrefusal strip retry: %s)", probeStatus, strings.Join(stripped, ",")),
										Body:       append([]byte(nil), probeBody...),
										StatusCode: probeStatus,
										RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
									}}
								}
							}
						}
					}
				}

				// 模式回退（chat→responses，2026-10-02）：上面的分支处理「provider
				// 不支持 Responses → 退回 chat」。本分支补上反向缺口：「模型只存在于
				// Responses → chat 腿被拒」。此前该方向完全没有降级：reqprobe.Diagnose
				// 会给出 SuggestMode:"responses"，但 diagnose.go 明确写着「仅记录建议，
				// executor 不自动切换」，于是 vapEUR 上 gpt-5.3-codex 的 chat 腿 400
				// （code 4006 "The requested operation is unsupported."）必然 503，而
				// 探针走 responses 腿拿到 200，节点还被判为健康。
				//
				// 守门条件（缺一不可）：
				//  · cand.Protocol == openai-responses —— 通用「不支持」文案只有在
				//    「provider 本身就声明 responses 原生」时才有「换条线格式可行」这层
				//    含义；对任何其他 provider这是在浪费一次必败重试；
				//  · chatRequiresResponses —— 参数形状类拒绝不放行，避免用切换线格式
				//    掩盖请求体 bug（与 providercap.ResponsesUnsupportedError 同一切法）；
				//  · 未试过 / 未升级过 —— 每请求至多一次。
				//
				// 客户端协议决定「转换」的方向，这是本分支最关键的分叉
				// （2026-10-02 审计修正）。两种客户端的请求体形状本来就不同：
				//  · chat 客户端：body 是 chat 形态，必须转成 Responses 才能打
				//    /responses，且回来的 Responses 响应必须转回 chat 才能给客户端；
				//  · Responses 客户端：body 已经是 Responses 形态（params 里有
				//    ResponsesBodyBytes），只需换出站腿，响应原样透传即可。
				// 早期实现对两者一视同仁地走「转成 chat」，于是 /v1/responses
				// 客户端收到 chat.completion.chunk，responses handler 判不出终止帧
				// → response.failed / All providers unavailable（真机实证）。
				if !probe.modeTried &&
					cand.Protocol == providercatalog.ProtocolOpenAIResponses &&
					!nativeNonStream && !nativeStream &&
					chatRequiresResponses(resp.StatusCode, string(body[:n])) {
					responsesClient := params.ClientProtocol == providercatalog.ProtocolOpenAIResponses &&
						len(params.ResponsesBodyBytes) > 0
					var retryBody []byte
					if responsesClient {
						// r1026b：与 native 分支同源同治——ResponsesBodyBytes
						// 是客户端原文，stream_options（chat 线格式专属）必须
						// 在这里同样剔除，否则 reactive 重试腿绕过 native
						// 分支的 strip choke point。r1027：chat 风格参数的
						// 线格式适配同此。P0-1 paramrefusal（choke point #3）：
						// 已记忆的 responses 线格式可选字段同样剔除。
						retryBody = e.paramRefusalApply(
							transformation.AdaptChatParamsToResponsesWire(
								transformation.StripStreamOptions(append([]byte(nil), params.ResponsesBodyBytes...))),
							cand.ProviderID, cand.RawModel, paramRefusalWireKey(cand, true))
					} else if converted, convOK := clientBodyToResponsesBody(cand, params, clientSourceBody); convOK {
						retryBody = converted
					}
					if len(retryBody) > 0 {
						slog.Warn("upstream chat/completions rejected: retrying via /v1/responses",
							"request_id", params.RequestID,
							"provider_id", cand.ProviderID,
							"credential_id", cand.CredentialID,
							"raw_model", cand.RawModel,
							"status", resp.StatusCode,
							"client_protocol", params.ClientProtocol,
						)
						bodyBytes = retryBody
						sourceBody = clientSourceBody
						// upgradedFromChat 只在「我们替 chat 客户端造了 Responses
						// 体」时为真——它同时是响应侧需要转回 chat 信封的开关。
						// Responses 客户端必须保持 false，才能走原生透传分支。
						upgradedFromChat = !responsesClient
						if params.IsStream {
							nativeStream = true
						} else {
							nativeNonStream = true
						}
						probe.modeTried = true
						probe.active = true
						probeRetry = true
						e.ledgerRecordProbe(params, cand, nil, "chat", "responses")
						// 与反向分支同理：模式回退是准入内的第二次上游调用，必须补记
						// 到准入 Governor 的 RPM/TPM 桶。
						meterExtraUpstreamCall(params)
						return nil, &retryableError{err: &upstreampkg.Error{
							Kind:       errKind,
							Message:    fmt.Sprintf("upstream %d (chat unsupported; responses fallback retry)", resp.StatusCode),
							Body:       append([]byte(nil), body[:n]...),
							StatusCode: resp.StatusCode,
							RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
						}}
					}
				}

				// A3 闸门 2（2026-11-28）：协议回退（adaptive protocol → base protocol）
				// 守门条件（缺一不可）：
				//  · !protocolFallbackTried —— 每请求至多一次
				//  · cand.Protocol != openai-completions —— 基协议无回退空间
				//  · isProtocolUnsupportedError —— 上游明确拒绝该协议（§2.7 同款判据）
				//
				// 与模式回退（chat↔responses）的分工：
				//  · 模式回退：openai-responses 协议内部的两条线格式切换
				//  · 协议回退：不同协议族之间的降级（anthropic-messages/gemini-generate → openai-completions）
				//
				// 语义：上游返回 404/400/405 且错误体包含"unsupported/not found"等关键词
				// → 记录负向记忆（provider, model, protocol）→ 用基协议重试本次请求。
				//
				// 守门 4（2026-11-29 L157 轮，TestExecuteOpenAIReqProbeModeMismatchRecordsWithoutFallback
				// 基线红收口）：**非流式 openai-responses 客户端不做协议回退**——
				// responses→chat 线格式切换对它不安全（与模式回退
				// executor_chat.go:1992 的安全条件同族：非流式 responses 客户端
				// 只有 handler 负责最终写入才安全；本路径不满足）。放行会复活
				// 2026-11-02 生产事故的「同节点第二次上游调用」形态。
				// 流式 responses / 非 responses 客户端不受影响（A3 原语义保留）。
				if !protocolFallbackTried &&
					cand.Protocol != providercatalog.ProtocolOpenAICompletions &&
					(params.IsStream || params.ClientProtocol != "openai-responses" || params.SuppressSuccessWrite) &&
					isProtocolUnsupportedError(cand.Protocol, resp.StatusCode, string(body[:n])) {

					slog.Warn("upstream protocol unsupported: falling back to base protocol",
						"request_id", params.RequestID,
						"provider_id", cand.ProviderID,
						"credential_id", cand.CredentialID,
						"raw_model", cand.RawModel,
						"rejected_protocol", cand.Protocol,
						"base_protocol", providercatalog.ProtocolOpenAICompletions,
						"status", resp.StatusCode,
					)

					// 记录负向记忆（TTL 24小时）
					provider.RecordProtocolUnsupported(cand.ProviderID, cand.RawModel, cand.Protocol, 24*time.Hour)

					// 准备基协议重试体（复用客户端原始请求体）
					var retryBody []byte
					if len(clientSourceBody) > 0 {
						// 基协议是 openai-completions，使用 chat 线格式
						retryBody = clientSourceBody
					}

					if len(retryBody) > 0 {
						bodyBytes = retryBody
						sourceBody = clientSourceBody
						protocolFallbackTried = true
						probeRetry = true
						e.ledgerRecordProbe(params, cand, nil, cand.Protocol, providercatalog.ProtocolOpenAICompletions)
						// 协议回退是准入内的第二次上游调用，补记到准入 Governor 的 RPM/TPM 桶
						meterExtraUpstreamCall(params)

						// ★ 关键：就地改写候选协议为基协议，触发重试
						// 下一轮循环会用新协议重新构造请求（URL、请求体、响应解析全部自动适配）
						cand.Protocol = providercatalog.ProtocolOpenAICompletions

						return nil, &retryableError{err: &upstreampkg.Error{
							Kind:       errKind,
							Message:    fmt.Sprintf("upstream %d (protocol unsupported; base protocol fallback retry)", resp.StatusCode),
							Body:       append([]byte(nil), body[:n]...),
							StatusCode: resp.StatusCode,
							RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
						}}
					}
				}

				if resp.StatusCode >= 400 && resp.StatusCode < 500 &&
					resp.StatusCode != 429 && resp.StatusCode != 401 &&
					resp.StatusCode != 403 && resp.StatusCode != 402 &&
					errKind != errorsx.KindConcurrent {
					if !errorsx.IsClientBug(errKind) {
						e.recordProtocolCircuitSuccess(params, cand.ProviderID, cand.CredentialID, circuitScopeModel(cand))
					} else {
						slog.Info("upstream rejected request as client bug",
							"credential_id", cand.CredentialID,
							"provider_id", cand.ProviderID,
							"status", resp.StatusCode,
							"kind", errKind,
							"body_digest", safeUpstreamBodyDigest(body[:min(n, 200)]), "body_bytes", min(n, 200),
						)
					}
				} else if errKind == errorsx.KindRateLimit {
					e.Limiter.Shrink(cand.ProviderID, cand.CredentialID)
				} else if errKind == errorsx.KindConcurrent {
					e.writeProtocolCredentialStateOnError(params, params.R.Context(), cand.CredentialID, cand.StandardizedName, errorsx.KindConcurrent,
						&upstreampkg.Error{
							Kind:       errorsx.KindConcurrent,
							Message:    fmt.Sprintf("upstream %d concurrent overload", resp.StatusCode),
							Body:       append([]byte(nil), body[:n]...),
							StatusCode: resp.StatusCode,
							RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
						})
					e.forceUnpinFpLeaseOnFatalKind(params.R.Context(), fpLease, cand.CredentialID, errorsx.KindConcurrent)
					slog.Warn("credential concurrent-overload, failing over to next candidate",
						"request_id", params.RequestID,
						"credential_id", cand.CredentialID,
						"provider_id", cand.ProviderID,
						"status", resp.StatusCode,
						"body_digest", safeUpstreamBodyDigest(body[:min(n, 120)]), "body_bytes", min(n, 120),
					)
					requestflow.Log(requestflow.Event{
						Stage: "failover", RequestID: params.RequestID, Model: params.Model,
						ProviderID: cand.ProviderID, CredentialID: cand.CredentialID,
						Kind: string(errorsx.KindConcurrent), Action: "switch_node",
						Reason: "provider_concurrent_overload", Retryable: true, Attempt: attempt,
					})
				}
				if !errorsx.IsRetryable(errKind) || attempt >= effectiveMaxRetries {
					// Context-length retry path: if the upstream rejected
					// the request because the conversation exceeded the
					// model's context window, attempt one client-side trim
					// + retry. The pre-request trim path
					// (transformation.CompressMessagesIfNeeded) catches obvious
					// overshoots; this catches the case where the heuristic
					// underestimated (e.g. tool_call payloads are heavier
					// than raw chars suggest) and the upstream is the
					// authority on its own context window.
					//
					// The retry attempts at most once. If the second
					// attempt also fails, we bubble the 4xx up unchanged
					// — at that point the client is sending genuinely
					// too much history for this model and needs to make
					// room on its own.
					//
					// Q4 (anthropic-messages passthrough) is skipped: the
					// body bytes are owned by the Q4 streaming writer and
					// mid-stream rewriting would break the byte contract.
					if (errorsx.IsContextLength(errKind) ||
						shouldHeuristicCompact(resp.StatusCode, errKind, len(sourceBody), cand.ContextWindow)) &&
						cand.Protocol != providercatalog.ProtocolAnthropicMessages {
						switch e.handleContextLengthRecovery(params.R.Context(), params, cand, &sourceBody, &contextLenRecovery, resp.StatusCode, body[:n]) {
						case ctxLenRetry:
							if nativeNonStream || nativeStream {
								contextWindow := 0
								if cand.ContextWindow != nil {
									contextWindow = *cand.ContextWindow
								}
								reserve := transformation.OutputTokenReserve(sourceBody, "openai-responses")
								// R34-A1: 4xx recovery 的 aggressive 裁剪同样留
								// provenance；覆盖 proactive 侧（后者是同一次
								// attempt 链的前置 trim，recovery 值反映最终形态）。
								preRecoveryBody := sourceBody
								var recoveryTrimMeta *transformation.ResponsesInputTrimMeta
								sourceBody, recoveryTrimMeta = transformation.CompressResponsesInputAggressivelyWithMeta(sourceBody, contextWindow, reserve)
								recordResponsesInputTrimMeta(&responsesProvenance, preRecoveryBody, sourceBody, recoveryTrimMeta)
								bodyBytes = transformation.RewriteResponsesModel(sourceBody, cand.RawModel)
							} else {
								bodyBytes, err = e.finalizeOpenAIUpstreamBodyNative(params, cand, sourceBody, nativePair)
							}
							if err != nil {
								return nil, err
							}
							// 2026-09-01 fix: context-length recovery succeeded. Set the flag
							// so the next iteration decrements attempt, allowing the compressed
							// body to be retried without consuming the retry budget. This fixes
							// the bug where recovery succeeded but the compressed payload was
							// never sent because attempt >= effectiveMaxRetries on the next loop.
							ctxLenRecoveryRetry = true
							// R51-F15: 压缩后的重发同样是准入内的额外上游调用，补记。
							meterExtraUpstreamCall(params)
							// 2026-07-03 (Bug #N extension): preserve errKind in the
							// retryableError wrapper so if retries are exhausted, the
							// outer tryCandidate returns lastErr with the precise Kind.
							return nil, &retryableError{err: &upstreampkg.Error{
								Kind:       errKind,
								Message:    fmt.Sprintf("upstream %d (context-length recovery retry)", resp.StatusCode),
								Body:       append([]byte(nil), body[:n]...),
								StatusCode: resp.StatusCode,
								RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
							}}
						case ctxLenGiveUp:
							// Return a typed error so the outer Execute
							// loop knows this is a context-length
							// exhaustion (model-size limit, not a
							// credential fault) and can route the
							// failover accordingly without recording a
							// circuit failure or disabling the model
							// offer.
							return nil, &contextLengthExhaustedError{
								credentialID: cand.CredentialID,
								rawModel:     cand.RawModel,
								status:       resp.StatusCode,
								body:         string(body[:min(n, 200)]),
							}
						}
					}
					// reqprobe 终端记录（2026-09-21）：探测已在可重试判定前
					// 触发过（触发即 return 重试），能走到这里说明本次诊断
					// 无可尝试手段（upstream_error / 不可回退的模式不匹配 /
					// 点名参数不可剔），或探测重试后仍失败。probe.recorded
					// 防多次记账；probe.active=true 表示探测重试过但最终仍
					// 失败 → 记 recovered=false。
					// 同上（流式腿 5xx 包内层 4xx 的解包）：终态记账也按
					// 解包后的状态/错误体诊断，learn 台账记真实成因。
					terminalStatus, terminalBody := resp.StatusCode, body[:min(n, 1024)]
					if terminalStatus >= 500 {
						if st, embedded, ok := errorsx.UnwrapStreamWrapped4xx(terminalBody); ok {
							terminalStatus, terminalBody = st, embedded
						}
					}
					if e.RequestProbe != nil && terminalStatus >= 400 && terminalStatus < 500 && !probe.recorded {
						probeIn := reqprobe.Input{
							HTTPStatus:      terminalStatus,
							ErrorBody:       terminalBody,
							OutboundBody:    bodyBytes,
							ErrorKind:       string(errKind),
							Protocol:        actualOutboundWire(cand, nativeNonStream || nativeStream),
							NativeResponses: nativeNonStream || nativeStream,
						}
						if diag, diagOK := reqprobe.Diagnose(probeIn); diagOK {
							probe.recorded = true
							e.RequestProbe.RecordTerminal(probeIn, diag, reqprobe.TerminalMeta{
								RequestID:     params.RequestID,
								ProviderID:    cand.ProviderID,
								ProviderCode:  cand.CatalogCode,
								ClientModel:   params.ClientModel,
								OutboundModel: cand.RawModel,
							}, false)
						}
					}
					// Do not write 4xx to ResponseWriter here — Execute() may
					// fail over to the next credential. Writing first would
					// prepend e.g. "404 page not found" before a later 200 body.
					//
					// 2026-07-03 (Bug #N): preserve errKind via a typed
					// *upstreampkg.Error so the outer Execute() loop and
					// CandidateFailureLogger can read Kind=errKind instead
					// of re-classifying the wrapped fmt.Errorf string via
					// ClassifyError, which falls through to KindTransient
					// for body-driven kinds (KindToolCallIdMismatch,
					// KindContextLength, KindUnsupportedFeature). Without
					// this, the same minimax-m3 tool_call_id_mismatch
					// 4xx that surfaces as "client bug" on the inner
					// branch (line 456) regresses to "transient" in
					// _request_logs.error_kind / circuit / sticky / URSM.
					return nil, &upstreampkg.Error{
						Kind:       errKind,
						Message:    fmt.Sprintf("upstream %d: %s", resp.StatusCode, string(body[:min(n, 200)])),
						Body:       append([]byte(nil), body[:n]...),
						StatusCode: resp.StatusCode,
						RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
					}
				}
				// Same fix for the retryable path: keep the precise kind
				// on the *retryableError wrapper so the outer loop sees
				// the right value if it ever unwraps to a *upstreampkg.Error.
				return nil, &retryableError{err: &upstreampkg.Error{
					Kind:       errKind,
					Message:    fmt.Sprintf("upstream %d: %s", resp.StatusCode, truncateForLogMasked(body[:n], 200)),
					Body:       append([]byte(nil), body[:n]...),
					StatusCode: resp.StatusCode,
					RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
				}}
			}

			latencyMs := int(time.Since(tTotal).Milliseconds())

			// TTFB is known once headers arrive, but provider success is not:
			// streaming bodies can still fail before completion.
			ttfbMs := upstreamLatency.Milliseconds()
			if e.TTFBTracker != nil {
				e.TTFBTracker.Record(cand.CredentialID, upstreamLatency)
			}
			recordAttemptSuccess := func(chunkCount int) {
				if nativeNonStream || nativeStream {
					recordResponsesCapability(true)
				}
				e.reqprobeRecordSuccess(&probe)
				if !params.IsStream && e.AttemptRecorder != nil {
					attemptCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
					if err := e.AttemptRecorder.Finish(attemptCtx, callAttempt.ID, "success"); err != nil {
						slog.Warn("provider attempt outcome persistence failed", "attempt_id", callAttempt.ID, "error", err)
					}
					cancel()
				}
				e.recordProtocolCircuitSuccess(params, cand.ProviderID, cand.CredentialID, circuitScopeModel(cand))
				if e.PostExecutionHook != nil {
					_ = e.PostExecutionHook.RecordOutcome(params.R.Context(), ExecutionOutcome{
						CredentialID:   cand.CredentialID,
						ProviderID:     cand.ProviderID,
						RawModel:       cand.RawModel,
						CanonicalModel: params.Model,
						RequestID:      params.RequestID,
						TenantID:       params.TenantID,
						Success:        true,
						LatencyMs:      time.Since(tTotal).Milliseconds(),
						TTFBMs:         ttfbMs,
						IsStream:       params.IsStream,
						ChunkCount:     chunkCount,
						IsRetry:        attempt > 0,
						AttemptNum:     attempt,
						StartedAt:      tTotal,
						CompletedAt:    time.Now(),
					})
				}
			}

			if params.IsStream {
				if e.AttemptRecorder != nil && resp != nil && resp.StatusCode < 400 {
					e.observeOpenRouterCost(callAttempt, resp)
				}
				if params.OnStreamReady != nil {
					params.OnStreamReady()
					params.OnStreamReady = nil
				}
				if params.OnStreamStarted != nil {
					params.OnStreamStarted(int(ttfbMs))
					params.OnStreamStarted = nil
				}

				var streamOutcome StreamOutcome
				// 并发修复 2026-07-27：异步重试 goroutine 的 params.W 为
				// nil（客户端已收到 202），用 responseSink 换成丢弃
				// writer，让 upstream body 照常读入 params.Capture 而不
				//触碰已失效的客户端连接。
				streamSink := responseSink(params)
				// upgradedFromChat (chat→responses bridge, 2026-10-02): the client
				// asked in chat, so the reply must be rendered as chat SSE. The
				// native passthrough below would forward Responses frames verbatim,
				// which is exactly what this client cannot read — route it through
				// the switch instead, where the body-converting branch lives.
				if nativeStream && !upgradedFromChat {
					streamOutcome = e.NativeResponsesStream(streamReaderContext(params, resp), streamSink, resp, diagnosticRequestID(params), params.Capture, params.ClientSemanticBytesVisible)
				} else {
					switch {
					case e.OpenAIToAnthropicStream != nil &&
						params.ClientProtocol == providercatalog.ProtocolAnthropicMessages &&
						cand.Protocol != providercatalog.ProtocolAnthropicMessages:
						// P1-2 fix (2026-08-28): Pass ctx for context propagation to gate.
						// 审计 R3 #2 (2026-09-09): params.BodyBytes 此时仍是客户端原始
						// Anthropic 体(上游体在 bodyBytes 中另行转换),以其估算
						// message_start.usage.input_tokens,替代恒 0。
						bridgeResp := resp
						if nativeStream && upgradedFromChat {
							copy := *resp
							copy.Body = responsesToChatStream(streamReaderContext(params, resp), resp.Body, outboundModel)
							bridgeResp = &copy
						}
						streamOutcome = e.OpenAIToAnthropicStream(
							streamReaderContext(params, resp), streamSink, bridgeResp,
							params.ClientModel, outboundModel,
							diagnosticRequestID(params),
							params.Capture, nil,
							estimateAnthropicInputTokens(params.BodyBytes),
							params.ToolsRequested,
						)
					case e.OpenAIToResponsesStream != nil &&
						params.ClientProtocol == providercatalog.ProtocolOpenAIResponses &&
						cand.Protocol != providercatalog.ProtocolAnthropicMessages:
						// P1-2 fix (2026-08-28): Pass ctx for context propagation to gate.
						streamOutcome = e.OpenAIToResponsesStream(
							streamReaderContext(params, resp), streamSink, resp,
							params.ClientModel, outboundModel,
							diagnosticRequestID(params),
							params.Capture, nil,
							params.ToolsRequested,
						)
					case params.StreamWrapper != nil:
						streamOutcome = params.StreamWrapper(streamSink, resp, e.Normalize, params.Capture)
					// chat→responses bridge, streaming half (2026-10-02): we upgraded a
					// chat-shaped request onto the Responses wire, so the upstream speaks
					// Responses SSE while the client expects chat SSE. Convert on the
					// BODY and hand the response to the ordinary chat reader below — that
					// keeps [DONE] handling, usage accounting and interruption telemetry on
					// their existing tested path instead of forking the stream handler.
					case e.StreamChat != nil && nativeStream && upgradedFromChat:
						bridgeResp := *resp
						bridgeResp.Body = responsesToChatStream(
							streamReaderContext(params, resp), resp.Body, outboundModel)
						streamOutcome = e.StreamChat(
							streamReaderContext(params, resp), streamSink, &bridgeResp,
							params.ClientModel, outboundModel, cand.CatalogCode,
							e.Normalize, params.Capture, params.ToolsRequested)
					case e.StreamChat != nil:
						// P1-2 fix (2026-08-28): Pass ctx for context propagation to gate.
						streamOutcome = e.StreamChat(streamReaderContext(params, resp), streamSink, resp, params.ClientModel, outboundModel, cand.CatalogCode, e.Normalize, params.Capture, params.ToolsRequested)
					}
				}
				// A native Messages/Responses interceptor rejection is reported by
				// the protocol bridge as a failed client write. Preserve its actual
				// cause here so dispatch cannot retry the provider or downgrade the
				// policy block to a generic upstream interruption.
				if blocker, ok := streamSink.(interface{ OutputPolicyBlocked() bool }); ok && blocker.OutputPolicyBlocked() {
					streamOutcome = StreamOutcome{
						Interrupted:      true,
						Reason:           "output_policy_blocked",
						Resumable:        false,
						Kind:             errorsx.KindContentFilter,
						TerminalRendered: true,
					}
				}
				if e.AttemptRecorder != nil {
					continuationUsed := continuation != nil && continuation.used.Load()
					if params.Capture != nil && !continuationUsed {
						u := params.Capture.CurrentAttemptUsage()
						usage := reconciliation.UsageEvidence{InputTokens: int64TokenPtr(u.PromptTokens), OutputTokens: int64TokenPtr(u.CompletionTokens), CacheReadTokens: int64TokenPtr(u.CacheReadTokens), CacheWriteTokens: int64TokenPtr(u.CacheWriteTokens), Source: "stream_capture_current_attempt:" + strings.ToLower(cand.Protocol)}
						if usage.InputTokens != nil || usage.OutputTokens != nil || usage.CacheReadTokens != nil || usage.CacheWriteTokens != nil {
							attemptCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
							if err := e.AttemptRecorder.RecordUsage(attemptCtx, callAttempt.ID, usage); err != nil {
								slog.Warn("provider attempt stream usage persistence failed", "attempt_id", callAttempt.ID, "error", err)
							}
							cancel()
						}
					}
					outcome := "unknown"
					if continuationUsed {
						outcome = "failure"
					} else if streamOutcome.Interrupted {
						outcome = "failure"
						if isClientStreamInterruption(streamOutcome.Kind, streamOutcome.Reason) {
							outcome = "cancelled"
						}
					} else if params.Capture != nil {
						if done, ok := params.Capture.SummaryAsMap()["stream_done_received"].(bool); ok && done {
							outcome = "success"
						}
					}
					attemptCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
					if err := e.AttemptRecorder.Finish(attemptCtx, callAttempt.ID, outcome); err != nil {
						slog.Warn("provider attempt outcome persistence failed", "attempt_id", callAttempt.ID, "error", err)
					}
					cancel()
					if continuationUsed && continuation.attemptID != "" {
						if params.Capture != nil {
							u := params.Capture.CurrentAttemptUsage()
							evidence := reconciliation.UsageEvidence{InputTokens: int64TokenPtr(u.PromptTokens), OutputTokens: int64TokenPtr(u.CompletionTokens), CacheReadTokens: int64TokenPtr(u.CacheReadTokens), CacheWriteTokens: int64TokenPtr(u.CacheWriteTokens), Source: "stream_capture_current_attempt:" + strings.ToLower(cand.Protocol)}
							attemptCtx, cancel = context.WithTimeout(context.Background(), 200*time.Millisecond)
							if err := e.AttemptRecorder.RecordUsage(attemptCtx, continuation.attemptID, evidence); err != nil {
								slog.Warn("continuation stream usage persistence failed", "attempt_id", continuation.attemptID, "error", err)
							}
							cancel()
						}
						contOutcome := "unknown"
						if streamOutcome.Interrupted {
							contOutcome = "failure"
							if isClientStreamInterruption(streamOutcome.Kind, streamOutcome.Reason) {
								contOutcome = "cancelled"
							}
						} else if params.Capture != nil {
							if done, ok := params.Capture.SummaryAsMap()["stream_done_received"].(bool); ok && done {
								contOutcome = "success"
							}
						}
						attemptCtx, cancel = context.WithTimeout(context.Background(), 200*time.Millisecond)
						if err := e.AttemptRecorder.Finish(attemptCtx, continuation.attemptID, contOutcome); err != nil {
							slog.Warn("continuation outcome persistence failed", "attempt_id", continuation.attemptID, "error", err)
						}
						cancel()
					}
				}
				if params.OnStreamCompleted != nil {
					params.OnStreamCompleted(streamOutcome)
				}
				// 2026-06-19 quality fix mode (017_quality_fix_mode.sql):

				// relay/stream.go writes detected flags into the capture
				// during the stream read loop. Pluck them out here so
				// emitTelemetry can persist them on the request_log row.
				var streamQualityFlags []string
				var streamQualityScore *float64
				if params.Capture != nil {
					streamQualityFlags, _ = params.Capture.QualityStateSnapshot()
					streamQualityScore = params.Capture.QualityScore
				}
				if streamOutcome.Interrupted && isClientStreamInterruption(streamOutcome.Kind, streamOutcome.Reason) {
					// The client closed the response. Preserve the interruption
					// for request telemetry, but do not treat it as upstream
					// failure or trigger a probe.
					slog.Info("executor: client disconnected during stream",
						"credential_id", cand.CredentialID,
						"provider_id", cand.ProviderID,
						"chunk_count", streamOutcome.ChunkCount,
					)
					return &ExecuteResult{
						Response:       resp,
						Candidate:      cand,
						LatencyMs:      latencyMs,
						RequestBody:    append([]byte(nil), bodyBytes...),
						InboundBody:    sourceBody,
						RoutingTracker: params.RoutingTracker,
					}, &streamInterruptedError{
						reason:       streamOutcome.Reason,
						credentialID: cand.CredentialID,
						resumable:    false,
						kind:         errorsx.KindCanceled,
					}
				}
				if streamOutcome.Interrupted {
					isResumable := streamOutcome.Resumable && streamOutcome.ChunkCount < e.StreamRetryThreshold

					streamKind := streamOutcome.Kind
					if streamKind == "" {
						streamKind = errorsx.KindStreamTimeout
					}
					if errorsx.IsConcurrentOverload(streamOutcome.Reason) {
						streamKind = errorsx.KindConcurrent
					}

					// 2026-07-15: empty-stream content-gate returns
					// Resumable=true with ChunkCount=0 when the upstream
					// opened a stream but produced zero content (notably
					// NIM's 13% empty-stream rate). Classify it as
					// KindEmptyResponse so:
					//   - freeCredentialsTolerateTransient does NOT skip
					//     RecordFailure (we want circuit feedback to demote
					//     the chronically-empty credential via recent_success_rate)
					//   - shouldWriteCredentialState returns false (soft kind,
					//     keeps the credential 'ready' for retry)
					//   - isCredentialFatal returns false (transient)
					//   - Resumable + ChunkCount=0 < StreamRetryThreshold
					//     routes it through the candidate-loop continue,
					//     failing over to the next credential transparently.
					if streamOutcome.Reason == "empty_stream_no_content" {
						streamKind = errorsx.KindEmptyResponse
					}
					gatewayPolicyBlocked := streamOutcome.Reason == "output_policy_blocked"

					slog.Warn("executor: stream interrupted",
						"request_id", params.RequestID,
						"provider_id", cand.ProviderID,
						"credential_id", cand.CredentialID,
						"raw_model", cand.RawModel,
						"client_model", params.Model,
						"upstream_url", cand.BaseURL,
						"reason", streamOutcome.Reason,
						"kind", streamKind,
						"chunk_count", streamOutcome.ChunkCount,
						"resumable", isResumable,
						"classified_as", streamKind,
					)

					if gatewayPolicyBlocked {
						// The provider returned a response; the gateway's output policy
						// rejected it. Keep this non-resumable, but do not poison the
						// provider circuit or credential health state.
					} else if isResumable {
						e.recordProtocolCircuitFailure(params, cand.ProviderID, cand.CredentialID, circuitScopeModel(cand), streamKind, cand.BillingMode)
						if streamKind == errorsx.KindConcurrent {
							e.writeProtocolCredentialStateOnError(params, params.R.Context(), cand.CredentialID, cand.StandardizedName, streamKind,
								fmt.Errorf("stream %s (concurrent-overload inferred)", streamOutcome.Reason))
							e.forceUnpinFpLeaseOnFatalKind(params.R.Context(), fpLease, cand.CredentialID, streamKind)
						} else if e.shouldWriteCredentialStateOnConfirmedFailure(cand.ProviderID, cand.CredentialID, circuitScopeModel(cand), streamKind) {
							e.writeProtocolCredentialStateOnError(params, params.R.Context(), cand.CredentialID, cand.StandardizedName, streamKind, fmt.Errorf("stream %s", streamOutcome.Reason))
							e.forceUnpinFpLeaseOnFatalKind(params.R.Context(), fpLease, cand.CredentialID, streamKind)
						}
					} else if streamKind == errorsx.KindConcurrent {
						e.recordProtocolCircuitFailure(params, cand.ProviderID, cand.CredentialID, circuitScopeModel(cand), streamKind, cand.BillingMode)
						e.writeProtocolCredentialStateOnError(params, params.R.Context(), cand.CredentialID, cand.StandardizedName, streamKind,
							fmt.Errorf("stream %s (concurrent-overload inferred, non-resumable)", streamOutcome.Reason))
						e.forceUnpinFpLeaseOnFatalKind(params.R.Context(), fpLease, cand.CredentialID, streamKind)
						slog.Warn("non-resumable stream interrupted by concurrent-overload, credential now in 5-min cooling",
							"credential_id", cand.CredentialID,
							"provider_id", cand.ProviderID,
							"reason", streamOutcome.Reason,
							"chunk_count", streamOutcome.ChunkCount,
						)
					} else {
						e.recordProtocolCircuitFailure(params, cand.ProviderID, cand.CredentialID, circuitScopeModel(cand), streamKind, cand.BillingMode)
						if e.shouldWriteCredentialStateOnConfirmedFailure(cand.ProviderID, cand.CredentialID, circuitScopeModel(cand), streamKind) {
							e.writeProtocolCredentialStateOnError(params, params.R.Context(), cand.CredentialID, cand.StandardizedName, streamKind,
								fmt.Errorf("stream %s (non-resumable)", streamOutcome.Reason))
							e.forceUnpinFpLeaseOnFatalKind(params.R.Context(), fpLease, cand.CredentialID, streamKind)
						}
						slog.Warn("non-resumable stream interrupted",
							"credential_id", cand.CredentialID,
							"provider_id", cand.ProviderID,
							"reason", streamOutcome.Reason,
							"kind", streamKind,
							"chunk_count", streamOutcome.ChunkCount,
						)
					}

					return &ExecuteResult{
						Response:    resp,
						Candidate:   cand,
						LatencyMs:   latencyMs,
						RequestBody: append([]byte(nil), bodyBytes...),
						// Phase D (2026-06-22): inbound body for audit logging
						InboundBody: sourceBody,
						// 2026-06-19 quality fix mode: capture any flags the
						// stream reader observed before the interrupt fired.
						QualityFlags:   streamQualityFlags,
						QualityScore:   streamQualityScore,
						RoutingTracker: params.RoutingTracker,
					}, &streamInterruptedError{
						reason: streamOutcome.Reason, credentialID: cand.CredentialID,
						resumable: isResumable, kind: streamKind,
						statusCode: resp.StatusCode, rawError: streamOutcome.Reason,
						terminalRendered: streamOutcome.TerminalRendered,
					}
				}
				recordAttemptSuccess(streamOutcome.ChunkCount)
				return &ExecuteResult{
					Response:    resp,
					Candidate:   cand,
					LatencyMs:   latencyMs,
					RequestBody: append([]byte(nil), bodyBytes...),
					// Phase D (2026-06-22): inbound body for audit logging
					InboundBody: sourceBody,
					// Round 47 T-NEW-4: stream success path (ClientIsStreaming=true,
					// StreamChat handled the write) also records pre-request trim
					// metadata so emitTelemetry can write compression_meta.
					CompressionReason:   strPtrCompat(contextLenRecovery.lastReason),
					CompressionStrategy: strPtrCompat(contextLenRecovery.lastStrategy),
					CompressionMeta:     mergeCompressionMeta(contextLenRecovery.lastMeta, mergeCompressionMeta(responsesProvenance, preTrimMeta)),
					// 2026-06-19 quality fix mode: relay/stream.go populated
					// capture.QualityFlags as each chunk was processed.
					// relay/handler.go emitTelemetry writes these into
					// _request_logs.quality_flags / quality_score.
					QualityFlags:   streamQualityFlags,
					QualityScore:   streamQualityScore,
					RoutingTracker: params.RoutingTracker,
				}, nil
			}
			//nolint:errcheck // best-effort close
			defer resp.Body.Close()
			respBody, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBodySize)+1))
			if err != nil {
				return nil, err
			}
			e.logUpstreamResponse(params, diagnosticProtocol(cand.Protocol, "openai-completions"), respBody)
			if e.AttemptRecorder != nil {
				usage := reconciliation.ParseUsageEvidence(respBody, cand.Protocol)
				if amount, currency, semantics, ok := reconciliation.ParseReportedCost(respBody, reconciliation.ResponseEndpoint(resp)); ok {
					usage.ReportedAmount = &amount
					usage.ReportedCurrency = currency
					usage.ReportedSemantics = semantics
				}
				if usage.InputTokens != nil || usage.OutputTokens != nil || usage.CacheReadTokens != nil || usage.CacheWriteTokens != nil {
					attemptCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
					if err := e.AttemptRecorder.RecordUsage(attemptCtx, callAttempt.ID, usage); err != nil {
						slog.Warn("provider attempt usage persistence failed", "attempt_id", callAttempt.ID, "error", err)
					}
					cancel()
				}
				if id := reconciliation.ProviderRequestID(resp.Header, respBody); id != "" {
					attemptCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
					if err := e.AttemptRecorder.RecordHTTP(attemptCtx, callAttempt.ID, resp.StatusCode, id, time.Time{}); err != nil {
						slog.Warn("provider attempt request-id persistence failed", "attempt_id", callAttempt.ID, "error", err)
					}
					cancel()
				}
			}
			if len(respBody) > maxBodySize {
				slog.Warn("upstream response truncated", "size", len(respBody))
				respBody = respBody[:maxBodySize]
			}
			if nativeNonStream {
				if validationErr := validateNativeResponsesBody(respBody); validationErr != nil {
					return nil, validationErr
				}
			}
			// chat→responses bridge (2026-10-02): WE upgraded this chat-shaped
			// request onto the Responses wire because the upstream refused the
			// chat leg. The reply therefore arrives in Responses shape and must
			// be converted back before it reaches a chat-shaped client —
			// otherwise it receives `{"object":"response",...}` where it expects
			// `chat.completion`.
			//
			// validateNativeResponsesBody above already ran on the genuine
			// upstream body, so this only rewrites the client-facing copy.
			//
			// A failed conversion is NOT written through: forwarding the raw
			// Responses envelope would hand the client a malformed answer, and
			// an empty conversion is indistinguishable from an upstream failure.
			// Returning before WriteHeader lets the caller's existing
			// empty-response / candidate-failover contract handle it.
			if nativeNonStream && upgradedFromChat {
				chatBody, convOK := responsesBodyToChatBody(respBody, params.ClientModel)
				if !convOK {
					slog.Warn("chat→responses bridge: cannot render the Responses reply as a chat completion",
						"request_id", params.RequestID,
						"provider_id", cand.ProviderID,
						"credential_id", cand.CredentialID,
						"raw_model", cand.RawModel,
						"body_bytes", len(respBody),
					)
					return nil, &upstreampkg.Error{
						Kind:       errorsx.KindEmptyResponse,
						Message:    "responses reply could not be converted to a chat completion",
						Body:       append([]byte(nil), respBody...),
						StatusCode: resp.StatusCode,
						RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
					}
				}
				respBody = chatBody
			}
			// 2026-07-15: non-stream empty-response failover. The upstream
			// returned HTTP 200 with a well-formed but content-less body

			// (notably NIM: `{"choices":[{"message":{}}],"usage":{...}}`).
			// Previously this fell through to the handler's terminal 502
			// (messages.go:863 / responses.go:691). Now we return a
			// retryable error with KindEmptyResponse BEFORE WriteHeader so
			// the outer candidate loop's transient-error continue branch
			// (executor.go:1814) fails over to the next credential with
			// no client-side error. The handler-side 502 stays as the
			// final fallback when ALL candidates are empty.
			if !nativeNonStream && !params.IsStream && isNonStreamEmptyResponse(respBody) {
				// ★ R150 轮（2026-10-27）：把「为什么空」记进日志。
				//
				// 改动前的读数（本地 8782 实测）：日志只有 status=200 与
				// credential_id ⇒ 运维无法区分「上游挂了」与「上游答了、但
				// 整个输出预算被推理吃掉、content 从未产出」（实测：
				// completion_tokens == reasoning_tokens == max_tokens，
				// finish_reason=length）。
				//
				// ★ **零契约风险**：只增加 slog 字段，**不改任何路由行为、
				// 不改任何客户端可见面**（分类口径仍由 internal/emptyoutcome
				// 那张唯一真值表决定）。
				emptyReason, emptyUsage := emptyoutcome.InspectEmptyBody(respBody)
				// 2026-11-10：reasoning 烧光输出预算（finish_reason=length 且
				// reasoning≈completion、零可见输出）不是「上游坏了」——是客户端
				// 给的输出余量装不下这个 reasoning 模型的思考。加倍 max_tokens
				// 同候选免费重试一次；二次仍烧完才走既有 empty failover。
				if emptyReason == emptyoutcome.EmptyReasonBudgetExhausted &&
					emptyUsage.FinishReason == "length" && !reasoningBudgetBumped {
					if bumpedBody, bumped := bumpReasoningBudget(bodyBytes); bumped {
						reasoningBudgetBumped = true
						reasoningBumpNoDelay = true // 审计 A4：确定性修正免退避
						// 2026-11-10 审计 P0-A：必须同时抬上界，否则这次重发
						// 在 dispatch_v2（retryPerCred=0）下拿不到迭代 ⇒
						// 「重试」只存在于日志里，bodyBytes 永不上线。
						reasoningBudgetBonus = 1
						bodyBytes = bumpedBody
						slog.Warn("executor: reasoning exhausted the completion budget; retrying same candidate with doubled max_tokens",
							"request_id", params.RequestID,
							"credential_id", cand.CredentialID,
							"provider_id", cand.ProviderID,
							"raw_model", cand.RawModel,
							"completion_tokens", emptyUsage.CompletionTokens,
							"reasoning_tokens", emptyUsage.ReasoningTokens,
							"prompt_tokens", emptyUsage.PromptTokens,
						)
						return nil, &retryableError{err: &upstreampkg.Error{
							Kind:    errorsx.KindTransient,
							Message: "reasoning exhausted completion budget; retrying with doubled max_tokens",
						}}
					}
				}
				slog.Warn("executor: non-stream empty response, failing over to next candidate",
					"request_id", params.RequestID,
					"credential_id", cand.CredentialID,
					"provider_id", cand.ProviderID,
					"raw_model", cand.RawModel,
					"client_model", params.Model,
					"status", resp.StatusCode,
					"empty_reason", string(emptyReason),
					"finish_reason", emptyUsage.FinishReason,
					"completion_tokens", emptyUsage.CompletionTokens,
					"reasoning_tokens", emptyUsage.ReasoningTokens,
					"prompt_tokens", emptyUsage.PromptTokens,
				)
				requestflow.Log(requestflow.Event{
					Stage: "failover", RequestID: params.RequestID, Model: params.Model,
					ProviderID: cand.ProviderID, CredentialID: cand.CredentialID,
					Kind: string(errorsx.KindEmptyResponse), Action: "switch_node",
					Reason: "empty_response_candidate_failover", Retryable: true,
				})
				return nil, &upstreampkg.Error{
					Kind:       errorsx.KindEmptyResponse,
					Message:    "upstream returned empty response (zero content)",
					Body:       append([]byte(nil), respBody...),
					StatusCode: resp.StatusCode,
					RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
				}
			}
			if nativeNonStream {
				if !params.SuppressSuccessWrite && params.W != nil {
					if e.IntegrityDetector != nil && len(respBody) > 0 {
						e.IntegrityDetector.Observe(params.R.Context(), IntegrityCandidate{
							RequestID: params.RequestID, TenantID: params.TenantID,
							ApplicationID: params.AppID, APIKeyID: params.ApiKeyID,
							ProviderID: intPtrFromInt(cand.ProviderID), ProviderCode: cand.CatalogCode,
							CredentialID: intPtrFromInt(cand.CredentialID), ClientModel: params.ClientModel,
							OutboundModel: outboundModel, RawModel: cand.RawModel, IsStream: false,
							ResponseBody: append([]byte(nil), respBody...),
						})
					}
				}
				// Restore Responses reasoning.effort before redacting; both transforms
				// must precede the Content-Length/header copy (R51, paramledger).
				// Deferred/native handlers still commit ResponseBody later. Apply
				// the same policy decision even when this executor owns no write.
				respBody = e.redactClientResponse(params, e.restoreClientEcho(params, respBody))
				if err := outputPolicyError(respBody); err != nil {
					return &ExecuteResult{
						Candidate: cand, LatencyMs: latencyMs,
						RequestBody: append([]byte(nil), bodyBytes...), InboundBody: sourceBody,
					}, err
				}
				if !params.SuppressSuccessWrite && params.W != nil {
					if !params.DeferredOutputGovernance {
						e.logClientResponse(params, diagnosticProtocol(params.ClientProtocol, "openai-responses"), respBody)
					}
					copyNonStreamResponseHeaders(params.W.Header(), resp.Header, len(respBody))
					params.W.WriteHeader(resp.StatusCode)
					_, _ = params.W.Write(respBody)

				}
				recordAttemptSuccess(0)
				return &ExecuteResult{
					Response: resp, Candidate: cand, LatencyMs: latencyMs,
					RequestBody: append([]byte(nil), bodyBytes...), InboundBody: sourceBody,
					ResponseBody:        append([]byte(nil), respBody...),
					IntegrityObserved:   e.IntegrityDetector != nil && !params.SuppressSuccessWrite && params.W != nil && len(respBody) > 0,
					CompressionReason:   strPtrCompat(contextLenRecovery.lastReason),
					CompressionStrategy: strPtrCompat(contextLenRecovery.lastStrategy),
					CompressionMeta:     mergeCompressionMeta(contextLenRecovery.lastMeta, mergeCompressionMeta(responsesProvenance, preTrimMeta)),
					RoutingTracker:      params.RoutingTracker,
				}, nil
			}
			// 2026-06-19 quality fix mode (017_quality_fix_mode.sql).
			// Run before any other body transform so the scanner sees
			// the raw upstream tool_calls shape. detect_only/fix modes
			// may rewrite empty names to __unknown_tool_<i>__; the
			// subsequent XMLCoerce / Normalize / StripMinimax passes
			// then operate on the (possibly) cleaner body.
			//
			// We only invoke the hook when QualityFixMode is non-empty
			// so off-mode providers skip the call entirely. The hook
			// itself also short-circuits on 'off' (defence in depth) but
			// the routing-side guard keeps the no-op free of the JSON
			// unmarshal pass in applyFixes.
			var qualityBody []byte
			var qualityFlags []string
			var qualityActions []byte
			var qualityScore *float64
			if e.QualityProcessNonStream != nil && cand.QualityFixMode != "" {
				qualityBody, qualityFlags, qualityActions, qualityScore =
					e.QualityProcessNonStream(respBody, cand.QualityFixMode)
				if qualityBody != nil {
					respBody = qualityBody
				}
			}
			if params.ClientModel != "" {
				respBody = replaceModelInResponseBody(respBody, params.ClientModel)
			}
			if e.XMLCoerceNonStreamWithContext != nil {
				respBody = e.XMLCoerceNonStreamWithContext(streamReaderContext(params, resp), respBody)
			}
			if e.Normalize != nil {
				respBody = e.Normalize(respBody, false)
			}
			// 2026-08-28 P0-MiniMax-1: Detect MiniMax base_resp.status_code
			// before stripVendorFields. MiniMax wraps errors in HTTP 200
			// responses with {base_resp: {status_code: non-0, status_msg}}.
			// If we strip base_resp first, the error signal is permanently lost.
			catalogCode := strings.ToLower(strings.TrimSpace(cand.CatalogCode))
			if catalogCode == "minimax" || catalogCode == "" {
				if code, msg, isErr := parseMiniMaxBaseResp(respBody); isErr {
					kind := classifyMiniMaxStatusCode(code)
					return nil, &upstreampkg.Error{
						Kind:       kind,
						Message:    fmt.Sprintf("MiniMax error %d: %s", code, msg),
						Body:       append([]byte(nil), respBody...),
						StatusCode: resp.StatusCode, // HTTP status is 200 but base_resp signals error
						RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
					}
				}
			}
			// 2026-07-20: Strip vendor-private fields (minimax/zhipu/deepseek/doubao)
			// before protocol conversion and client write. Missing this step caused
			// 5xx errors for gpt-5.2/gpt-5.6-luna/Minimax-m3 when vendor fields were
			// present in the response body but not properly cleaned.
			respBody = e.stripVendorFields(respBody, cand.CatalogCode)
			// Q2 non-stream response (anthropic client ← openai upstream):
			// the upstream body is still OpenAI-shaped at this point; if
			// the client is Anthropic, convert to Anthropic Messages JSON
			// before writing to the wire. Without this branch the
			// Anthropic SDK receives a `choices[].message.content` shape
			// and rejects it as malformed.
			//
			// Prefer the IR path when the feature flag is on; otherwise
			// fall back to the legacy hook. 2026-06-29 fix — see
			// docs/2026-06-29-protocol-conversion-matrix.md.
			if params.ClientProtocol == providercatalog.ProtocolAnthropicMessages && cand.Protocol != providercatalog.ProtocolAnthropicMessages {
				if e.IR != nil {
					var irScoped IRConverter
					if scoped, ok := e.IR.(ProviderScoped); ok {
						irScoped = scoped.WithProviderScope(cand.ProviderID)
					} else {
						irScoped = e.IR
					}
					if irResp, irErr := irScoped.ParseOpenAIResponse(respBody); irErr == nil {
						if converted, serErr := irScoped.SerializeAnthropicResponse(irResp, params.ClientModel); serErr == nil {
							respBody = converted
						} else {
							return nil, &upstreampkg.Error{
								Kind:       errorsx.KindConversion,
								Message:    "convert OpenAI response to Anthropic response",
								Err:        serErr,
								StatusCode: resp.StatusCode,
							}
						}

					} else {
						// 2026-08-28 P1-GLM-2: If ParseOpenAIResponse returns a
						// *ir.ParseError (e.g. GLM finish_reason error channel),
						// treat it as an upstream error rather than silently
						// forwarding the raw body to the client.
						var parseErr *ir.ParseError
						if errors.As(irErr, &parseErr) {
							return nil, &upstreampkg.Error{
								Kind:       parseErr.Kind,
								Message:    parseErr.Message,
								Body:       append([]byte(nil), respBody...),
								StatusCode: resp.StatusCode,
								RetryAfter: upstreampkg.RetryAfterFromHeaders(resp.Header),
							}
						}
						return nil, &upstreampkg.Error{
							Kind:       errorsx.KindConversion,
							Message:    "parse OpenAI response for Anthropic client",
							Err:        irErr,
							StatusCode: resp.StatusCode,
						}
					}
				} else if e.ChatResponseToAnthropic != nil {
					if converted, convErr := e.ChatResponseToAnthropic(respBody, params.ClientModel, params.R.Header.Get("X-Request-Id")); convErr == nil {
						respBody = converted
					} else {
						return nil, &upstreampkg.Error{
							Kind:       errorsx.KindConversion,
							Message:    "convert OpenAI response to Anthropic response",
							Err:        convErr,
							StatusCode: resp.StatusCode,
						}
					}

				}
			}
			// 并发修复 2026-07-27：异步重试路径既设 SuppressSuccessWrite
			// 也把 W 置为 nil，两个条件都检查，避免任何将来新增的
			// detached 调用方只置空 W 却漏设 flag 时在这里 panic。
			if !params.SuppressSuccessWrite && params.W != nil {
				// 2026-07-28: 在写回客户端前，调用模型完整性检测器。覆盖
				// model_mismatch（静默替换/注水）、finish_refusal、
				// finish_truncation、token_arith_fail、empty_response、
				// repeated_content。recorder 内部用 context.WithoutCancel
				// + 3s 预算，延迟或失败都不会影响 W.Write。
				if e.IntegrityDetector != nil && len(respBody) > 0 {
					e.IntegrityDetector.Observe(params.R.Context(), IntegrityCandidate{
						RequestID:          params.RequestID,
						TenantID:           params.TenantID,
						ApplicationID:      params.AppID,
						APIKeyID:           params.ApiKeyID,
						ProviderID:         intPtrFromInt(cand.ProviderID),
						ProviderCode:       cand.CatalogCode,
						CredentialID:       intPtrFromInt(cand.CredentialID),
						ClientModel:        params.ClientModel,
						OutboundModel:      outboundModel,
						RawModel:           cand.RawModel,
						ProviderResponseID: resp.Header.Get("X-Request-Id"),
						SystemFingerprint:  resp.Header.Get("X-System-Fingerprint"),
						IsStream:           false,
						ResponseBody:       append([]byte(nil), respBody...),
					})
				}
			}
			respBody = e.redactClientResponse(params, respBody)
			if err := outputPolicyError(respBody); err != nil {
				return &ExecuteResult{
					Candidate: cand, LatencyMs: latencyMs,
					RequestBody: append([]byte(nil), bodyBytes...), InboundBody: sourceBody,
				}, err
			}
			if !params.SuppressSuccessWrite && params.W != nil {
				if !params.DeferredOutputGovernance {
					// R25-V: under DeferredOutputGovernance these bytes only
					// reached the handler's capture buffer; the handler may
					// still block or rewrite them, so LogClientResponse (the
					// "bytes the client actually received" lane) waits for the
					// governed commit.
					e.logClientResponse(params, diagnosticProtocol(params.ClientProtocol, "openai-completions"), respBody)
				}
				copyNonStreamResponseHeaders(params.W.Header(), resp.Header, len(respBody))
				params.W.WriteHeader(resp.StatusCode)
				//nolint:errcheck // HTTP write error non-recoverable
				params.W.Write(respBody)
			}
			recordAttemptSuccess(0)
			return &ExecuteResult{
				Response:    resp,
				Candidate:   cand,
				LatencyMs:   latencyMs,
				RequestBody: append([]byte(nil), bodyBytes...),
				// Phase D (2026-06-22): inbound body for audit logging
				InboundBody:  sourceBody,
				ResponseBody: append([]byte(nil), respBody...),
				// The detector above observed this successful response before its
				// client write. Preserve that fact for handler finalization.
				IntegrityObserved: e.IntegrityDetector != nil && !params.SuppressSuccessWrite && params.W != nil && len(respBody) > 0,
				// Round 47 compression v7 T-NEW-2: surface the compression
				// event captured by handleContextLengthRecovery so
				// relay/handler.go emitTelemetry can write it to
				// _request_logs.compression_*.
				CompressionReason:   strPtrCompat(contextLenRecovery.lastReason),
				CompressionStrategy: strPtrCompat(contextLenRecovery.lastStrategy),
				CompressionMeta:     mergeCompressionMeta(contextLenRecovery.lastMeta, mergeCompressionMeta(responsesProvenance, preTrimMeta)),
				// Round 47 compression v7 T-NEW-4: pre-request trim
				// metadata merged in via mergeCompressionMeta above.
				// 2026-06-19 quality fix mode: relay/handler.go emitTelemetry
				// copies these into _request_logs.quality_* columns.
				QualityFlags:      qualityFlags,
				QualityFixActions: qualityActions,
				QualityScore:      qualityScore,
				RoutingTracker:    params.RoutingTracker,
			}, nil
		}()

		if tryErr == nil {
			// BUG-2 fix: cancel the upstream context immediately on success.
			// The timer goroutine is released without waiting for the outer
			// function to return.
			upCancel()
			// Memora persistence (fire-and-forget). We enqueue the
			// request conversation + non-stream response body so L1
			// session memory accumulates facts for later retrieval on
			// context-overflow. The sink is nil-checked inside the helper.
			e.enqueueMemoraWrite(params, sourceBody, result.ResponseBody)
			return result, nil
		}
		// BUG-2 fix: always cancel the upstream context at the end of each
		// attempt to release the timer goroutine created by
		// context.WithTimeout immediately, regardless of whether the attempt
		// succeeded or failed.
		upCancel()
		lastErr = tryErr // 2026-07-03 (Bug #N extension): save for "exhausted retries"
		if _, ok := tryErr.(*retryableError); !ok {
			return nil, tryErr
		}
	}
	// 2026-07-03 (Bug #N extension): return lastErr instead of fmt.Errorf
	// so the precise Kind (e.g. KindContextLength, KindTimeout) is preserved.
	// Before this fix, "exhausted retries" always re-classified to KindTransient.
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("exhausted %d retries for credential %d", effectiveMaxRetries, cand.CredentialID)
}

func effectiveOpenAIRetryBudget(maxRetries int, dispatchAttempt bool) int {
	if maxRetries < 1 && !dispatchAttempt {
		return 1
	}
	return maxRetries
}

// finalizeOpenAIUpstreamBody applies prepareRequestBody plus OpenAI-path-only
// transforms (Q2 anthropic→openai conversion, disguise, prompt-cache injection).
// finalizeOpenAIUpstreamBody 是历史三参签名（nativePair=false），保留给
// 既有测试与直调调用点；运行时路径一律走 finalizeOpenAIUpstreamBodyNative。
func (e *Executor) finalizeOpenAIUpstreamBody(params *ExecParams, cand provider.Candidate, sourceBody []byte) ([]byte, error) {
	return e.finalizeOpenAIUpstreamBodyNative(params, cand, sourceBody, false)
}

// finalizeOpenAIUpstreamBodyNative 在 finalize 基础上多带 nativePair：
// 原厂直通对（internal/nativepair 命中）时 IR Extensions 不做方言裁剪、
// paramguard 与能力清洗器整族跳过 —— 首发全参数，出错回退在 reqprobe。
func (e *Executor) finalizeOpenAIUpstreamBodyNative(params *ExecParams, cand provider.Candidate, sourceBody []byte, nativePair bool) ([]byte, error) {
	// Step 4 audit fix (2026-07-28): bind a per-request IR scope so anomaly
	// dedup is bounded to THIS request instead of the process-global map.
	// Both SerializeOpenAI call sites below (the IR path and the legacy IR
	// path) emit ir_protocol_loss / ir_unknown_field through this scope; the
	// deferred cleanup restores the prior scope. nil reporter = use the
	// process-wide DefaultAnomalyReporter / injected reporter.
	scope, cleanup := ir.WithIRScope(nil)
	defer cleanup()
	_ = scope

	// Phase B (2026-06-22): When e.IR is set, use Parse→IR→Serialize instead of
	// the legacy AnthropicToOpenAI callback. This reduces conversion complexity
	// from O(N²) to O(N) and unifies all protocol handling through the IR layer.
	if params.ClientProtocol == providercatalog.ProtocolAnthropicMessages && e.IR != nil {
		// Check format_conversion.enabled (provider-level override)
		if e.ProviderSettings != nil {
			if enabled, ok := e.ProviderSettings.GetBool(params.R.Context(), cand.ProviderID, "format_conversion.enabled"); ok && !enabled {
				return nil, fmt.Errorf("format conversion disabled for provider %d (anthropic→openai)", cand.ProviderID)
			}
		}
		// Select a provider-scoped converter before injecting request metadata.
		var irScoped IRConverter
		if scoped, ok := e.IR.(ProviderScoped); ok {
			irScoped = scoped.WithProviderScope(cand.ProviderID)
		} else {
			irScoped = e.IR
		}
		if converter, ok := irScoped.(interface {
			SetContext(*domain.TransportContext)
		}); ok {
			// V6-W1.6 T2: carry the dispatch request class (定时请求) into the
			// converter so the parsed IR is class-stamped.
			converter.SetContext(&domain.TransportContext{
				UpstreamCatalogCode: cand.CatalogCode,
				ProviderID:          cand.ProviderID,
				RequestClass:        string(ir.ClassOf(params.DispatchDueAt)),
				DueAt:               params.DispatchDueAt,
			})
		}
		// Parse Anthropic body → IR → Serialize OpenAI
		irReq, err := irScoped.ParseAnthropic(sourceBody)
		if err != nil {
			// 2026-08-08 P0 Fix: when the IR stream-side circuit breaker is
			// OPEN, fall back to the legacy AnthropicToOpenAI callback (set
			// by cmd/gateway/main.go). Without this fallback, a single IR
			// parse failure (e.g. malformed client body) trips the breaker
			// and every subsequent Anthropic→OpenAI request gets 503'd
			// before the legacy path even runs.
			if errors.Is(err, transformation.ErrConverterCircuitOpen) && e.AnthropicToOpenAI != nil {
				slog.Warn("ir_converter_circuit_open_fallback_to_legacy_chat",
					"request_id", params.RequestID,
					"provider_id", cand.ProviderID,
					"credential_id", cand.CredentialID,
					"raw_model", cand.RawModel,
					"client_model", params.ClientModel,
					"stage", "parse_anthropic",
				)
				return e.legacyChatToOpenAIBody(params, cand, sourceBody, nativePair)
			}
			return nil, fmt.Errorf("ir parse anthropic: %w", err)
		}
		// Override model to outbound model (matching existing behavior)
		irReq.Model = resolveOutboundModel(params, cand)
		// 2026-07-12: Validate and fix request format before serialization.
		// Applies automatic fixes: orphaned tool messages, empty content,
		// tool_call structure, role alternation, system message placement.
		// Prevents upstream rejections from MiniMax 2013, OpenAI item_reference,
		// and other format-related errors.
		//
		// 2026-07-18: thread params.RequestID so each removal logs are
		// request-scoped. Without this, the legacy + IR paths' orphan-
		// removal logs cannot be correlated to gateway request id in
		// journald, defeating the purpose of the fix.
		// 2026-07-18 (audit): summarize the IR path's effect so we can
		// prove in production logs that the fix actually fired for the
		// offending request.
		// 2026-09-07 (audit) fix: the previous comparison measured len()
		// against itself and could never fire — capture the pre-fix count.
		msgCountBefore := len(irReq.Messages)
		irReq = ir.ValidateAndFixRequest(irReq, params.RequestID)
		// 2026-09-18（MiniMax thinking 事故 P5 收尾）: 与 legacy 分支同理由，
		// irReq.TargetProvider 必须在序列化前标上。此前该分支依赖 converter
		// SetContext(UpstreamCatalogCode) 在 transport 层的二次还原兜底
		// Extensions 字段，但 ir.Thinking（parse_anthropic 消费 anthropic 的
		// thinking 产生）只在 internal/ir.SerializeOpenAI 内按
		// req.TargetProvider 渲染方言 —— transport 层兜底够不到它，导致
		// Anthropic 协议入向到 MiniMax/DeepSeek 等 OpenAI 形态上游时推理
		// 意图被静默丢弃（P5）。
		//
		// 2026-10-13（交叉矩阵 R2.D1）：catalog_code 为空串的中转（联界/
		// 智码等）盖 unknown-relay 哨兵 —— 路由已定但厂商未知，扩展字段
		// 还原走 DialectUnknown fail-open；空串留给「路由前序列化点」的
		// fail-closed 语义。
		if cand.CatalogCode != "" {
			irReq.TargetProvider = cand.CatalogCode
		} else {
			irReq.TargetProvider = paramreg.CatalogCodeUnknownRelay
		}
		// 原厂直通（2026-10-28）： Extensions 还原按 nativePair 走全量
		// 原样分支（internal/ir/restoreExtensions），序列化器只读此标志。
		irReq.NativePassthrough = nativePair
		if lf := len(irReq.Messages); lf != msgCountBefore {
			slog.Debug("finalizeOpenAIUpstreamBody: IR validate+fix applied",
				"request_id", params.RequestID,
				"path", "anthropic_to_openai_ir",
				"model", params.Model,
				"messages_before", msgCountBefore,
				"messages", lf,
			)
		} else {
			slog.Debug("finalizeOpenAIUpstreamBody: IR validate+fix passed",
				"request_id", params.RequestID,
				"path", "anthropic_to_openai_ir",
				"model", params.Model,
				"messages", lf,
			)
		}
		// R61 S2-F3 续：serialize_openai 的 report* 经 irRequestID 读载体，
		// stamp 使 openai 面 format-anomaly 带真实 request_id（对齐 anthropic 面）。
		irReq = stampIRRequestID(irReq, params.RequestID)
		bodyBytes, err := irScoped.SerializeOpenAI(irReq)
		if err != nil {
			// 2026-08-08 P0 Fix: same IR-circuit-open fallback as ParseAnthropic.
			// SerializeOpenAI shares the same process-local breaker; on OPEN
			// we drop back to the legacy AnthropicToOpenAI callback so the
			// request still reaches upstream.
			if errors.Is(err, transformation.ErrConverterCircuitOpen) && e.AnthropicToOpenAI != nil {
				slog.Warn("ir_converter_circuit_open_fallback_to_legacy_chat",
					"request_id", params.RequestID,
					"provider_id", cand.ProviderID,
					"credential_id", cand.CredentialID,
					"raw_model", cand.RawModel,
					"client_model", params.ClientModel,
					"stage", "serialize_openai",
				)
				return e.legacyChatToOpenAIBody(params, cand, sourceBody, nativePair)
			}
			return nil, fmt.Errorf("ir serialize openai: %w", err)
		}
		bodyBytes, err = e.applyOpenAITailTransformsNative(params, cand, bodyBytes, nativePair)
		if err != nil {
			return nil, err
		}
		return e.applyOptionalOpenAIStrategies(params, cand, bodyBytes), nil
	}

	// 2026-11-12（审计第二轮批 5）：/v1/responses 入站迁移 IR 主路径。
	// 此前 responses 客户端的 body 在 handler 经手写 convertResponsesToChatBody
	// 预转成 chat 形态再按 openai-chat 解析 —— Responses 专有顶层参数
	//（store / previous_response_id / truncation / service_tier /
	// safety_identifier / text.format 等）在手写转换里被丢弃或走样
	//（text.format 原样以 "text" 键透传 chat wire ⇒ 严格上游 400），且
	// responses wire 语义存在双实现（convertResponsesToChatBody vs
	// ir.ParseResponses）。迁移后原始 responses wire 直接走
	// ir.ParseResponses（与上方 anthropic 分支同款盖章链）。
	// 断路器打开时回退 e.ResponsesToChat（手写转换降级为应急路径）。
	if params.ClientProtocol == providercatalog.ProtocolOpenAIResponses && e.IR != nil {
		// Check format_conversion.enabled (provider-level override, 同 anthropic 分支)
		if e.ProviderSettings != nil {
			if enabled, ok := e.ProviderSettings.GetBool(params.R.Context(), cand.ProviderID, "format_conversion.enabled"); ok && !enabled {
				return nil, fmt.Errorf("format conversion disabled for provider %d (responses→openai)", cand.ProviderID)
			}
		}
		var irScoped IRConverter
		if scoped, ok := e.IR.(ProviderScoped); ok {
			irScoped = scoped.WithProviderScope(cand.ProviderID)
		} else {
			irScoped = e.IR
		}
		if converter, ok := irScoped.(interface {
			SetContext(*domain.TransportContext)
		}); ok {
			converter.SetContext(&domain.TransportContext{
				UpstreamCatalogCode: cand.CatalogCode,
				ProviderID:          cand.ProviderID,
				RequestClass:        string(ir.ClassOf(params.DispatchDueAt)),
				DueAt:               params.DispatchDueAt,
			})
		}
		irReq, err := irScoped.ParseResponses(sourceBody)
		if err != nil {
			if errors.Is(err, transformation.ErrConverterCircuitOpen) && e.ResponsesToChat != nil {
				slog.Warn("ir_converter_circuit_open_fallback_to_legacy_chat",
					"request_id", params.RequestID,
					"provider_id", cand.ProviderID,
					"credential_id", cand.CredentialID,
					"raw_model", cand.RawModel,
					"client_model", params.ClientModel,
					"stage", "parse_responses",
				)
				return e.legacyResponsesToOpenAIBody(params, cand, nativePair)
			}
			return nil, fmt.Errorf("ir parse responses: %w", err)
		}
		irReq.Model = resolveOutboundModel(params, cand)
		irReq = ir.ValidateAndFixRequest(irReq, params.RequestID)
		// 与 anthropic 分支同款方言盖章（P5/unknown-relay 哨兵语义见彼处注释）。
		if cand.CatalogCode != "" {
			irReq.TargetProvider = cand.CatalogCode
		} else {
			irReq.TargetProvider = paramreg.CatalogCodeUnknownRelay
		}
		irReq.NativePassthrough = nativePair
		irReq = stampIRRequestID(irReq, params.RequestID)
		bodyBytes, err := irScoped.SerializeOpenAI(irReq)
		if err != nil {
			if errors.Is(err, transformation.ErrConverterCircuitOpen) && e.ResponsesToChat != nil {
				slog.Warn("ir_converter_circuit_open_fallback_to_legacy_chat",
					"request_id", params.RequestID,
					"provider_id", cand.ProviderID,
					"credential_id", cand.CredentialID,
					"raw_model", cand.RawModel,
					"client_model", params.ClientModel,
					"stage", "serialize_openai",
				)
				return e.legacyResponsesToOpenAIBody(params, cand, nativePair)
			}
			return nil, fmt.Errorf("ir serialize openai: %w", err)
		}
		bodyBytes, err = e.applyOpenAITailTransformsNative(params, cand, bodyBytes, nativePair)
		if err != nil {
			return nil, err
		}
		return e.applyOptionalOpenAIStrategies(params, cand, bodyBytes), nil
	}

	// Legacy path (no IR converter set): use existing callbacks
	p := *params
	p.BodyBytes = sourceBody
	bodyBytes := prepareRequestBodyWithNative(&p, cand, nativePair, e.ParamLedger)

	// 2026-07-12: Apply format validation even in legacy path.
	// Parse → Validate → Serialize to clean up malformed requests.
	//
	// 2026-07-18: thread params.RequestID + log path/body-size/msg-count
	// so we can prove in prod logs whether validation ran and what it
	// changed. The minmax-m3 tool_call_id_mismatch incident (req
	// 3905e839e0abab5a53efc09222e2d45b) had no logs from this path,
	// making it impossible to confirm whether the sanitizer was hit.
	if e.IR != nil {
		var irScoped IRConverter
		if scoped, ok := e.IR.(ProviderScoped); ok {
			irScoped = scoped.WithProviderScope(cand.ProviderID)
		} else {
			irScoped = e.IR
		}
		preBodyBytes := len(bodyBytes)
		preMsgs := -1 // populated only on successful parse
		irReq, parseErr := irScoped.ParseOpenAI(bodyBytes)
		if parseErr == nil {
			preMsgs = len(irReq.Messages)
			irReq = ir.ValidateAndFixRequest(irReq, params.RequestID)
			// Override model to outbound model
			irReq.Model = resolveOutboundModel(params, cand)
			// 2026-09-18（MiniMax thinking 事故）: 此路径（OpenAI 协议入向的
			// 主路径）此前从未设置 TargetProvider，restoreExtensions 的方言
			// 决策回退到 openai_chat，paramreg 的 KindTranslatable/KindDialectOnly
			// 规则（如 thinking enabled→adaptive for MiniMax）全部不生效。
			// ParseAnthropic 分支靠 SetContext(UpstreamCatalogCode) 在 transport
			// 层二次还原兜底；本分支没有那次兜底，必须在序列化前直接标上。
			// 空串 catalog 盖哨兵，语义同上（R2.D1）。
			if cand.CatalogCode != "" {
				irReq.TargetProvider = cand.CatalogCode
			} else {
				irReq.TargetProvider = paramreg.CatalogCodeUnknownRelay
			}
			// 原厂直通（2026-10-28 生产验证轮补盖）：本路径（legacy_with_ir，
			// OpenAI 入向主路径）此前漏盖 NativePassthrough —— GLM 原厂上游
			// 靠方言恰好认 GLM 键而「看起来」保真，zcode→glm 路由到第三方
			// 宿主（nvidia / 空 catalog 中继）时 enable_thinking/thinking 被
			// paramreg RejectedByUnknown 裁掉（211 实测 87 中 1）。
			irReq.NativePassthrough = nativePair
			// R45 (2026-09-19, Gemini thinking 专项): Gemini 入向在 handler
			// step-6 路由前序列化，thinkingConfig 的 budget 形 intent 已在
			// 合成 body 中丢失。从请求 context 恢复（见 ir.SourceReasoning），
			// 使 applyThinkingToOpenAIChat 能按本次已知的 TargetProvider
			// 方言渲染。无携带值时为无操作（原生 OpenAI 入向不受影响）。
			irReq = ir.RestoreSourceReasoning(irReq, params.R.Context())
			// R61 S2-F3 续：同上，openai 主路径序列化前 stamp。
			irReq = stampIRRequestID(irReq, params.RequestID)
			serializedBody, serializeErr := irScoped.SerializeOpenAI(irReq)
			if serializeErr != nil {
				slog.Warn("finalizeOpenAIUpstreamBody: legacy IR serialization failed; preserving pre-validation body",
					"request_id", params.RequestID,
					"path", "legacy_with_ir_serialize_failed",
					"model", params.Model,
					"provider_id", cand.ProviderID,
					"credential_id", cand.CredentialID,
					"raw_model", cand.RawModel,
					"pre_body_bytes", preBodyBytes,
					"error", serializeErr,
				)
			} else {
				bodyBytes = serializedBody
				slog.Info("finalizeOpenAIUpstreamBody: legacy IR path validated",
					"request_id", params.RequestID,
					"path", "legacy_with_ir",
					"model", params.Model,
					"provider_id", cand.ProviderID,
					"credential_id", cand.CredentialID,
					"raw_model", cand.RawModel,
					"pre_body_bytes", preBodyBytes,
					"post_body_bytes", len(bodyBytes),
					"pre_messages", preMsgs,
					"post_messages", len(irReq.Messages),
				)
			}
		} else if errors.Is(parseErr, transformation.ErrConverterCircuitOpen) {
			// 2026-08-09 P0 fix (req cb103844b742b0611478cd033ad3c187,
			// tool_call_id_mismatch on gpt-5.6-luna/apiclaude.cc): when the
			// breaker-wrapped e.IR.ParseOpenAI trips OPEN, do NOT skip
			// validation outright — that let an orphaned tool_call_id
			// reach upstream unsanitized. Instead fall back to the
			// breaker-independent package-level ir.ParseOpenAI /
			// ValidateAndFixRequest / SerializeOpenAI (the same functions
			// applyInlineValidation already uses for the e.IR == nil case),
			// so SanitizeToolMessages still runs regardless of breaker state.
			if irReq2, err2 := ir.ParseOpenAI(bodyBytes); err2 == nil {
				preMsgs = len(irReq2.Messages)
				irReq2 = ir.ValidateAndFixRequest(irReq2, params.RequestID)
				irReq2.Model = resolveOutboundModel(params, cand)
				// 同上（2026-09-18）: 断路器兜底路径同样需要方言感知。
				// 2026-10-13 12h 审计轮（P2-5）：本处此前是裸赋值，
				// 漏了 :2396 / :2482 两处同族站点的 unknown-relay 哨兵 ——
				// catalog_code 为空的中转（联界/智码等）走到这里会塌成空串，
				// 于是 resolveTargetDialect 走 DialectForProtocol 分支，
				// 把「厂商未知」误判成「厂商=目标协议」⇒ fail-closed 裁掉扩展字段，
				// 正是 31d466e21 要消灭的那种行为，只是换了一条路径复发。
				if cand.CatalogCode != "" {
					irReq2.TargetProvider = cand.CatalogCode
				} else {
					irReq2.TargetProvider = paramreg.CatalogCodeUnknownRelay
				}
				// 原厂直通（2026-10-28 生产验证轮补盖）：断路器兜底分支与
				// legacy_with_ir 主分支同族，同样必须盖章（漏一处生效点 =
				// 没跳，本轮生产验证教训）。
				irReq2.NativePassthrough = nativePair
				// R45: 断路器兜底路径同样恢复 context 携带的入向推理意图。
				irReq2 = ir.RestoreSourceReasoning(irReq2, params.R.Context())
				// R61 S2-F3 续：断路器兜底路径同样 stamp。
				irReq2 = stampIRRequestID(irReq2, params.RequestID)
				if fixedBytes, err3 := ir.SerializeOpenAI(irReq2); err3 == nil {
					bodyBytes = fixedBytes
					slog.Warn("finalizeOpenAIUpstreamBody: IR circuit open, validated via breaker-independent fallback",
						"request_id", params.RequestID,
						"path", "legacy_with_ir_circuit_open_fallback",
						"model", params.Model,
						"provider_id", cand.ProviderID,
						"credential_id", cand.CredentialID,
						"raw_model", cand.RawModel,
						"pre_body_bytes", preBodyBytes,
						"post_body_bytes", len(bodyBytes),
						"pre_messages", preMsgs,
						"post_messages", len(irReq2.Messages),
					)
				} else {
					slog.Warn("legacy path: IR circuit open, fallback serialize failed, skipping validation",
						"request_id", params.RequestID,
						"path", "legacy_with_ir_circuit_open_fallback_serialize_failed",
						"model", params.Model,
						"provider_id", cand.ProviderID,
						"raw_model", cand.RawModel,
						"pre_body_bytes", preBodyBytes,
						"error", err3.Error(),
					)
				}
			} else {
				slog.Warn("legacy path: IR circuit open, fallback parse failed, skipping validation",
					"request_id", params.RequestID,
					"path", "legacy_with_ir_circuit_open_fallback_parse_failed",
					"model", params.Model,
					"provider_id", cand.ProviderID,
					"raw_model", cand.RawModel,
					"pre_body_bytes", preBodyBytes,
					"error", err2.Error(),
				)
			}
		} else {
			slog.Warn("legacy path: IR parse failed, skipping validation",
				"request_id", params.RequestID,
				"path", "legacy_with_ir_parse_failed",
				"model", params.Model,
				"provider_id", cand.ProviderID,
				"raw_model", cand.RawModel,
				"pre_body_bytes", preBodyBytes,
				"error", parseErr.Error(),
			)
		}
	} else {
		// 2026-07-18 (e.IR == nil): legacy path WITHOUT IR converter.
		// applyInlineValidation (inline_validation.go) was defined 2026-07-12
		// but had zero callers until 2026-07-18. THIS wiring is the fix
		// for the minimax-m3 tool_call_id_mismatch incident class
		// (req 3905e839e0abab5a53efc09222e2d45b): without it, orphan
		// tool messages reach upstream unmangled; MiniMax 4xx-cascades;
		// gateway loops 90s; client gets 503.
		preBodyBytes := len(bodyBytes)
		bodyBytes = applyInlineValidation(bodyBytes, params.RequestID, cand.CatalogCode, params.R.Context(), nativePair)
		postBodyBytes := len(bodyBytes)
		slog.Info("finalizeOpenAIUpstreamBody: legacy path (no IR) + inline validation",
			"request_id", params.RequestID,
			"path", "legacy_no_ir_with_inline",
			"model", params.Model,
			"provider_id", cand.ProviderID,
			"credential_id", cand.CredentialID,
			"raw_model", cand.RawModel,
			"pre_body_bytes", preBodyBytes,
			"post_body_bytes", postBodyBytes,
			"delta_bytes", postBodyBytes-preBodyBytes,
		)
	}

	if e.NormalizeOpenAITools != nil {
		bodyBytes = e.NormalizeOpenAITools(bodyBytes)
	}
	if params.ClientProtocol == providercatalog.ProtocolAnthropicMessages {
		// Phase 3.2: Check format_conversion.enabled (provider-level override)
		if e.ProviderSettings != nil {
			if enabled, ok := e.ProviderSettings.GetBool(params.R.Context(), cand.ProviderID, "format_conversion.enabled"); ok && !enabled {
				return nil, fmt.Errorf("format conversion disabled for provider %d (anthropic→openai)", cand.ProviderID)
			}
		}
		if e.AnthropicToOpenAI != nil {
			converted, err := e.AnthropicToOpenAI(bodyBytes)
			if err != nil {
				return nil, fmt.Errorf("convert anthropic body to openai: %w", err)
			}
			bodyBytes = converted
		}
	}
	bodyBytes, err := e.applyOpenAITailTransformsNative(params, cand, bodyBytes, nativePair)
	if err != nil {
		return nil, err
	}
	return e.applyOptionalOpenAIStrategies(params, cand, bodyBytes), nil
}

// legacyChatToOpenAIBody performs the legacy Anthropic→OpenAI body conversion
// without using the IR converter. Extracted so the IR-circuit-open fallback
// path can reuse it without duplicating the format_conversion / disguise /
// prompt-cache tail logic.
func (e *Executor) legacyChatToOpenAIBody(params *ExecParams, cand provider.Candidate, sourceBody []byte, nativePair bool) ([]byte, error) {
	// 2026-08-08 P0 Fix: extracted from finalizeOpenAIUpstreamBody so the
	// IR-circuit-open fallback has a single, audited implementation.
	p := *params
	p.BodyBytes = sourceBody
	bodyBytes := prepareRequestBodyWithNative(&p, cand, nativePair, e.ParamLedger)
	if params.ClientProtocol == providercatalog.ProtocolAnthropicMessages {
		if e.ProviderSettings != nil {
			if enabled, ok := e.ProviderSettings.GetBool(params.R.Context(), cand.ProviderID, "format_conversion.enabled"); ok && !enabled {
				return nil, fmt.Errorf("format conversion disabled for provider %d (anthropic→openai)", cand.ProviderID)
			}
		}
		if e.AnthropicToOpenAI != nil {
			converted, err := e.AnthropicToOpenAI(bodyBytes)
			if err != nil {
				return nil, fmt.Errorf("convert anthropic body to openai: %w", err)
			}
			bodyBytes = converted
		}
	}
	bodyBytes, err := e.applyOpenAITailTransformsNative(params, cand, bodyBytes, nativePair)
	if err != nil {
		return nil, err
	}
	return e.applyOptionalOpenAIStrategies(params, cand, bodyBytes), nil
}

// legacyResponsesToOpenAIBody 是 responses 分支的 IR 断路器应急回退
// （镜像 legacyChatToOpenAIBody，2026-11-12 批 5）：responses wire 经
// e.ResponsesToChat 回调（手写转换，主路径已退役）转成 chat 形态后走
// 通用 legacy 出站管线。
func (e *Executor) legacyResponsesToOpenAIBody(params *ExecParams, cand provider.Candidate, nativePair bool) ([]byte, error) {
	p := *params
	bodyBytes := prepareRequestBodyWithNative(&p, cand, nativePair, e.ParamLedger)
	if e.ResponsesToChat != nil {
		converted, err := e.ResponsesToChat(bodyBytes)
		if err != nil {
			return nil, fmt.Errorf("convert responses body to openai: %w", err)
		}
		bodyBytes = converted
	}
	bodyBytes, err := e.applyOpenAITailTransformsNative(params, cand, bodyBytes, nativePair)
	if err != nil {
		return nil, err
	}
	return e.applyOptionalOpenAIStrategies(params, cand, bodyBytes), nil
}

func (e *Executor) applyOptionalOpenAIStrategies(params *ExecParams, cand provider.Candidate, bodyBytes []byte) []byte {
	if cand.ContextWindow != nil {
		bodyBytes = transformation.CompressMessagesIfNeeded(bodyBytes, *cand.ContextWindow)
	}
	requestCtx := context.Background()
	if params != nil && params.R != nil {
		requestCtx = params.R.Context()
	}
	if out, applied, runnerMeta := e.runCompressionStrategiesWithMeta(requestCtx, bodyBytes, cand.ContextWindow, compression.ModeAutoThreshold, forceCompression(params)); applied {
		if params != nil {
			params.CompressionRunnerMeta = runnerMeta
		}
		return out
	} else if params != nil && len(runnerMeta) > 0 {
		params.CompressionRunnerMeta = runnerMeta
	}
	return bodyBytes
}

// applyOpenAITailTransforms 是历史三参签名（nativePair=false），保留给
// 既有调用点；运行时路径走 applyOpenAITailTransformsNative。
func (e *Executor) applyOpenAITailTransforms(params *ExecParams, cand provider.Candidate, bodyBytes []byte) ([]byte, error) {
	return e.applyOpenAITailTransformsNative(params, cand, bodyBytes, false)
}

// applyOpenAITailTransformsNative runs the format-agnostic tail steps of the OpenAI
// upstream body pipeline: tool normalization, disguise, prompt-cache injection.
// Lives in its own helper so the IR path and the legacy path share it.
// nativePair（原厂直通对）为真时跳过 paramguard —— GLM tool_choice 归一 /
// MiniMax n=1 / reasoning_effort 钳制整族不适用：原厂工具对自己模型的
// 参数表达即事实源，上游拒绝由 reqprobe 4xx 剥参重试回退。
func (e *Executor) applyOpenAITailTransformsNative(params *ExecParams, cand provider.Candidate, bodyBytes []byte, nativePair bool) ([]byte, error) {
	if e.NormalizeOpenAITools != nil {
		bodyBytes = e.NormalizeOpenAITools(bodyBytes)
	}
	if disguise.IsEnabled() && disguise.ShouldApply(bodyBytes) {
		profileName := ""
		if params.Transform != nil && params.Transform.DisguiseProfileID != "" {
			profileName = params.Transform.DisguiseProfileID
		} else if params.ClientID.Fingerprint.ClientProfile != "" {
			profileName = params.ClientID.Fingerprint.ClientProfile
		}
		if profileName != "" {
			if profile, ok := disguise.LoadProfiles("")[profileName]; ok {
				applicationID := 0
				if params.AppID != nil {
					applicationID = *params.AppID
				}
				bodyBytes, _ = disguise.Apply(bodyBytes, nil, &profile, params.TenantID, applicationID)
				slog.Debug("disguise layer applied", "profile", profileName)
			}
		}
	}
	if params.SessionKey != "" && cand.SupportsPromptCache {
		bodyBytes, _ = injectCacheParams(bodyBytes, cand.CacheMode, params.SessionKey)
	}
	if nativePair {
		return applyZCodeFingerprint(params, cand, bodyBytes, "openai"), nil
	}
	bodyBytes = e.applyParamguardLedger(params, bodyBytes, paramreg.Resolve(cand.CatalogCode, cand.Protocol))
	return applyZCodeFingerprint(params, cand, bodyBytes, "openai"), nil
}

// prepareRequestBody builds the upstream request body from params and cand.
// 历史签名（nativePair=false），保留给既有测试与直调调用点；运行时路径
// 走 prepareRequestBodyWithNative。
//
// It performs the protocol-aware transformations that happen BEFORE the
// request is sent: model-name substitution, OpenAI stream_options injection
// (skipped for anthropic-messages since Anthropic has no such field),
// transform whitelist, tool-history collapse, capability sanitizer, message
// merge.
//
// Extracted as a free function so unit tests can verify each protocol
// branch without spinning up the full HTTP retry loop.
func prepareRequestBody(params *ExecParams, cand provider.Candidate, ledgerOpt ...*paramledger.Ledger) []byte {
	return prepareRequestBodyWithNative(params, cand, false, ledgerOpt...)
}

// prepareRequestBodyWithNative 在 prepareRequestBody 基础上多带 nativePair
// （原厂直通对，internal/nativepair）：跳过白名单 strip、能力清洗器
// （minimax SimplifyTools / deepseek max_tokens 钳制）与 paramguard 语义级
// 改写 —— 首发全参数；结构性与上下文类变换（模型名替换、stream_options
// 注入、消息合并、压缩）保留。上游拒绝由 reqprobe 4xx 剥参重试回退。
func prepareRequestBodyWithNative(params *ExecParams, cand provider.Candidate, nativePair bool, ledgerOpt ...*paramledger.Ledger) []byte {
	var prepareBodyLedger *paramledger.Ledger
	if len(ledgerOpt) > 0 {
		prepareBodyLedger = ledgerOpt[0]
	}
	outboundModel := resolveOutboundModel(params, cand)

	bodyBytes := params.BodyBytes
	if !params.localInference() && outboundModel != "" && outboundModel != params.ClientModel {
		bodyBytes = replaceModelInRequestBody(bodyBytes, outboundModel)
	}
	// injectStreamOptions adds OpenAI-specific `"stream_options":{"include_usage":true}`
	// to streaming requests so upstream returns a final usage chunk we can
	// attribute for billing. Anthropic streams usage via message_start +
	// message_delta events and has no stream_options field; injecting it would
	// either be silently ignored or, worse, rejected by strict providers.
	// Guard on protocol. 客户端自带 stream_options 时不覆盖（原样保留）。
	if params.IsStream && cand.Protocol != providercatalog.ProtocolAnthropicMessages {
		bodyBytes = injectStreamOptions(bodyBytes)
	}
	if params.Transform != nil && !nativePair {
		bodyBytes = transformation.ApplyRequestWhitelist(
			bodyBytes,
			params.Transform.PassthroughFields,
			params.Transform.StripRequestFields,
			cand.Protocol,
		)
	} else if params.Transform != nil && nativePair && len(params.Transform.StripRequestFields) > 0 {
		// 原厂直通有意绕过 admin 配置的 strip 列表（用户要求「所有参数保留，
		// 出错才回退」）。当前仓内 matrix 默认无 strip（data/
		// request_transform_matrix.yaml 不存在 ⇒ 默认规则）；若运营为某客户端
		// 配了 strip，这里是它对原生对失效的唯一痕迹。
		// RISK-3（2026-10-29）：Debug 在生产 Info 级不可见 ⇒ 留痕机制默认
		// 不可观测（原厂直通生产验证轮 §7），升 Info —— 该行出现即意味着
		// 运营配置与直通语义冲突，属于需要运营侧知晓的运行事实而非调试细节。
		slog.Info("native pair bypasses transform strip_request_fields",
			"request_id", params.RequestID,
			"catalog_code", cand.CatalogCode,
			"raw_model", cand.RawModel,
			"stripped_fields", strings.Join(params.Transform.StripRequestFields, ","),
		)
	}
	if !transformation.IsToolUseCapable(cand.CatalogCode, cand.Protocol) && transformation.NeedsToolCollapse(bodyBytes) {
		bodyBytes = transformation.CollapseToolHistory(bodyBytes)
	}
	if !nativePair {
		bodyBytes = transformation.ApplyCapabilitySanitizer(bodyBytes, cand.CatalogCode)
		bodyBytes = applyGuardToLedger(prepareBodyLedger, params.RequestID, bodyBytes, paramreg.Resolve(cand.CatalogCode, cand.Protocol))
	}
	bodyBytes = transformation.MergeConsecutiveMessages(bodyBytes)
	// Client-side context window enforcement for Q1/Q2/Q3 openai protocol.
	// Q4 (anthropic-messages) is handled in prepareAnthropicRequestBody
	// (executor_anthropic.go). See transform/ctx_compress.go for rationale:
	// upstreams like minimax trim server-side on direct calls, but proxy
	// clients must trim at the gateway.
	if cand.Protocol != providercatalog.ProtocolAnthropicMessages && cand.ContextWindow != nil {
		reserve := transformation.OutputTokenReserve(bodyBytes, params.ClientProtocol)
		bodyBytes = transformation.CompressMessagesIfNeededWithReserve(bodyBytes, *cand.ContextWindow, reserve)
	}
	return bodyBytes
}

// resolveOutboundModel picks the upstream model field for the CURRENT candidate.
//
// Selection rules (2026-07-14 NIM fix):
//  1. If the resolved transform template explicitly names an upstream model
//     (params.Transform.OutboundModel non-empty) AND it differs from the
//     candidate's offer raw name, use the template. This preserves the
//     historical "admin-override transform wins" path relied on by
//     executor_glm_test.go::TestResolveOutboundModel_ExplicitTransformWins.
//  2. Otherwise, if params.OutboundModel is non-empty AND it differs from the
//     candidate's offer raw name, use params.OutboundModel. This preserves
//     the legacy call sites that pre-set OutboundModel from the FIRST
//     candidate's outboundForLog when that value still differs from the
//     current candidate's offer.
//  3. Otherwise use the CURRENT candidate's cand.RawModel (which is already
//     COALESCE(outbound_model_name, raw_model_name) from model_offers). This
//     guarantees that retries/failovers to another candidate send the new
//     candidate's own upstream model ID — fixing the previous behaviour where
//     the FIRST candidate's value was applied unconditionally and caused
//     cross-provider 404s (e.g. NVIDIA NIM receiving "glm-5.2" instead of the
//     required "z-ai/glm-5.2").
//
// handlers/messages/responses now set params.OutboundModel = clientModel
// (NOT the first candidate's outboundForLog), so step (2) is effectively
// dormant in the runtime path; we keep it for direct callers (tests, async
// retry) that still thread an explicit outbound.
//
// Mirrors Python prepare_candidate → render_outbound_model() default path.
func resolveOutboundModel(params *ExecParams, cand provider.Candidate) string {
	if params == nil {
		return cand.RawModel
	}
	if params.Transform != nil && params.Transform.OutboundModel != "" {
		// A local pin names the rendered model. Resolve the template again for
		// this candidate, never using the first offer's value on failover.
		if params.localInference() && strings.Contains(params.Transform.OutboundModel, "{") {
			canonical := ""
			if params.Resolution != nil && params.Resolution.CanonicalName != nil {
				canonical = *params.Resolution.CanonicalName
			}
			return transformation.RenderOutboundModel(params.Transform.OutboundModel, cand.RawModel, candidateRawModel(cand), canonical)
		}
		if cand.OfferRawModel == "" || params.Transform.OutboundModel != cand.OfferRawModel {
			return params.Transform.OutboundModel
		}
	}
	if params.OutboundModel != "" && params.OutboundModel != params.ClientModel {
		if cand.OfferRawModel == "" || params.OutboundModel != cand.OfferRawModel {
			return params.OutboundModel
		}
	}
	return cand.RawModel
}

// executeAnthropic is the Q3/Q4 (anthropic-messages upstream) path.
// The real implementation is in executor_anthropic.go; it lives there
// (not in this file) so that OpenAI-shape assumptions cannot leak into
// the Anthropic path.

// strPtrCompat returns a pointer to the given string. Used by the
// compression v7 fields which need a pointer helper that doesn't conflict
// with the relay package's strPtr (we can't import relay from routing
// without introducing a cycle).
func strPtrCompat(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

const detachedStreamMaxLifetime = 2 * time.Hour

// Streaming requests are bounded by streamChunkTimeout while the client stays
// attached. A detached durable stream also receives a wall-clock cap so an
// upstream that keeps emitting infrequent data cannot retain a pool slot
// indefinitely after the client has disconnected.
//
// R32 (P2-A): WithoutCancel strips the whole cancellation chain — that is what
// buys client-cancel immunity, but it also stripped the dispatch lease
// renewer's fail-closed abort, so a durable stream kept running on an expired
// lease until natural completion. The forwarder now pins a lease-abort-only
// cancel source into the forward context (domains/dispatch/detached_abort.go);
// WithoutCancel preserves values, so we re-attach it here: client disconnect
// stays immune, lease abort terminates the upstream call.
func (e *Executor) upstreamContext(params *ExecParams, timeout time.Duration) (context.Context, context.CancelFunc) {
	if params.IsStream && params.StreamSurvivesClientCancel {
		parent := context.WithoutCancel(params.R.Context())
		if !params.SurvivalDeadline.IsZero() {
			upCtx, cancel := context.WithDeadline(parent, params.SurvivalDeadline)
			if abort := dispatch.DetachedStreamAbort(params.R.Context()); abort != nil {
				return newAbortAwareContext(upCtx, abort), cancel
			}
			return upCtx, cancel
		}
		upCtx, cancel := context.WithTimeout(parent, detachedStreamMaxLifetime)
		if abort := dispatch.DetachedStreamAbort(params.R.Context()); abort != nil {
			return newAbortAwareContext(upCtx, abort), cancel
		}
		return upCtx, cancel
	}
	if params.IsStream {
		return context.WithCancel(params.R.Context())
	}
	return context.WithTimeout(params.R.Context(), timeout)
}

// abortAwareContext exposes base's values/deadline but additionally completes
// when abort fires, reporting abort's error. The watcher goroutine lives no
// longer than the base context (the caller cancels it at attempt end via the
// upstreamContext CancelFunc), the same lifetime class as the WithTimeout
// timer it wraps.
type abortAwareContext struct {
	context.Context
	done    chan struct{}
	errOnce sync.Once
	err     atomic.Value // error
	once    sync.Once
}

func newAbortAwareContext(base, abort context.Context) *abortAwareContext {
	c := &abortAwareContext{Context: base, done: make(chan struct{})}
	go func() {
		select {
		case <-abort.Done():
			c.errOnce.Do(func() { c.err.Store(abort.Err()) })
			c.once.Do(func() { close(c.done) })
		case <-base.Done():
			c.once.Do(func() { close(c.done) })
		}
	}()
	return c
}

func (c *abortAwareContext) Done() <-chan struct{} { return c.done }

func (c *abortAwareContext) Err() error {
	if err, ok := c.err.Load().(error); ok {
		return err
	}
	return c.Context.Err()
}

// streamReaderContext uses the context attached to the actual upstream
// response. Durable streams intentionally detach that context from client
// cancellation, so protocol readers must not fall back to params.R here.
func streamReaderContext(params *ExecParams, resp *http.Response) context.Context {
	ctx := context.Background()
	if resp != nil && resp.Request != nil {
		ctx = resp.Request.Context()
	} else if params != nil && params.R != nil {
		ctx = params.R.Context()
	}
	if params != nil {
		// BodyBytes remains the original client protocol body across retries;
		// detached durable readers retain their actual upstream cancellation.
		ctx = tooloffer.WithNames(ctx, tooloffer.FromRequest(params.BodyBytes))
	}
	return ctx
}

// parseMiniMaxBaseResp extracts MiniMax's HTTP 200-wrapped error signal
// (base_resp.status_code). Inline version to avoid import cycle with streaming pkg.
func parseMiniMaxBaseResp(body []byte) (statusCode int, statusMsg string, isError bool) {
	return vendorstrip.ParseMiniMaxBaseResp(body)
}

func classifyMiniMaxStatusCode(code int) errorsx.ErrorKind {
	return vendorstrip.ClassifyMiniMaxStatusCode(code)
}

// proactiveChatToResponsesUpgrade converts a chat-format request to a
// Responses-format body ahead of the first upstream call, but ONLY when the
// binding's native-Responses capability has been positively verified. It is
// the proactive counterpart to the reactive chat→responses bridge inside
// executeOpenAI (line ~1335), which only fires after the chat leg returns a
// 4xx with a verdict-matching body.
//
// Why proactive is needed at all (R-vapeur4, 2026-10-12): the chat leg can be
// intermittently slow, return 200 with empty content, or simply be ignored by
// the upstream (vapeur / grok-4.6 in prod — capability row records
// /v1/responses → 200 while /v1/chat/completions returns 200 with body_bytes
// 80 and 3-8s latency, sometimes a 5s-canceled timeout). The reactive bridge
// catches the 4xx case but does nothing for 200-with-empty or 5xx-canceled —
// every chat-shape request still spends one doomed upstream call.
//
// Gates (every clause must hold; all-or-nothing is intentional):
//
//   - cand.Protocol == openai-responses
//     Without this the conversion would route to a non-Responses endpoint and
//     always fail. Also matches the existing chat→responses reactive bridge
//     gate.
//   - cand.SupportsNativeResponsesKnown && cand.SupportsNativeResponses
//     A missing or stale capability row MUST NOT trigger the proactive path;
//     reactive bridge keeps handling that case unchanged. The two checks
//     together mean "the capability table has a row saying supported=true for
//     THIS (credential, model)".
//   - !params.IsStream OR (params.IsStream && cand.SupportsNativeResponsesStream)
//     Streaming requires its own positive capability row.
//   - len(params.ResponsesBodyBytes) == 0
//     A genuine Responses client already populated its own Responses body —
//     nothing to upgrade. Without this guard we would silently overwrite the
//     client's bytes with a converted chat body.
//   - params.ClientProtocol != openai-responses
//     Symmetric to the previous guard at the protocol layer.
//   - len(params.BodyBytes) > 0
//     Need a chat body to convert from. Empty body would be silently rewritten
//     into an invalid Responses body and is more likely a misuse signal.
//   - chatBodyToResponsesBody succeeds
//     Pure conversion; failure falls back to the original chat leg (where
//     the reactive bridge can still run if the upstream rejects chat).
//
// Returns nil/false when ANY gate fails. The caller MUST treat false as
// "no proactive upgrade; use the original chat leg" — never as an error.
//
// Mirrored by the test TestProactiveChatToResponsesUpgrade_Gates in
// proactive_responses_upgrade_test.go.
func proactiveChatToResponsesUpgrade(cand provider.Candidate, params *ExecParams) (body []byte, upgraded bool) {
	if cand.Protocol != providercatalog.ProtocolOpenAIResponses {
		return nil, false
	}
	if !cand.SupportsNativeResponsesKnown || !cand.SupportsNativeResponses {
		return nil, false
	}
	if params == nil {
		return nil, false
	}
	if params.IsStream && !cand.SupportsNativeResponsesStream {
		return nil, false
	}
	if len(params.ResponsesBodyBytes) > 0 {
		// Genuine Responses client already provided its own body.
		return nil, false
	}
	if params.ClientProtocol == providercatalog.ProtocolOpenAIResponses {
		return nil, false
	}
	if len(params.BodyBytes) == 0 {
		return nil, false
	}
	return clientBodyToResponsesBody(cand, params, params.BodyBytes)
}

// Both proactive and reactive upgrades must parse the actual client dialect.
// Parsing Messages as Chat discards tool_use/result blocks before wire repair.
func clientBodyToResponsesBody(cand provider.Candidate, params *ExecParams, sourceBody []byte) (body []byte, upgraded bool) {
	// Messages handlers retain the original Anthropic body. Parse its actual
	// dialect before the shared Responses conversion so system/tools survive.
	if params.ClientProtocol == providercatalog.ProtocolAnthropicMessages {
		parsed, err := ir.ParseAnthropic(sourceBody)
		if err != nil {
			return nil, false
		}
		if model := strings.TrimSpace(cand.RawModel); model != "" {
			parsed.Model = model
		}
		parsed.TargetProvider = cand.CatalogCode
		// An explicit effort remains authoritative over the thinking budget,
		// matching ParseOpenAI's precedence on the previous Chat intermediate.
		var explicitEffort string
		if json.Unmarshal(parsed.Extensions["reasoning_effort"], &explicitEffort) == nil && explicitEffort != "" {
			parsed.Reasoning = &ir.ReasoningConfig{Effort: explicitEffort}
		}
		// Preserve the existing Responses thinking translation without passing
		// through the Chat dialect, which cannot carry Anthropic thinking.
		if parsed.Thinking != nil && parsed.Reasoning == nil {
			raw, _ := json.Marshal(parsed.Thinking)
			if _, translated, ok := paramreg.TranslateThinkingForProtocol(raw, "responses"); ok {
				var reason struct {
					Effort string `json:"effort"`
				}
				if json.Unmarshal(translated, &reason) == nil {
					parsed.Reasoning = &ir.ReasoningConfig{Effort: reason.Effort}
				}
			}
		}
		converted, err := ir.SerializeResponsesRequest(parsed)
		return converted, err == nil && len(converted) > 0
	}
	converted, ok := chatBodyToResponsesBody(sourceBody, cand.RawModel)
	if !ok {
		return nil, false
	}
	return converted, true
}
