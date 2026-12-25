package streaming

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kaixuan/llm-gateway-go/settings"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/authentication" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"    //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"      //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/identity"            //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/session"             //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/streaming/state"     //nolint:depguard // SP-02 state machine wiring
	"github.com/kaixuan/llm-gateway-go/domains/transformation"      //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/i18n"
	"github.com/kaixuan/llm-gateway-go/internal/modelattr"
	"github.com/kaixuan/llm-gateway-go/internal/routedmodel"
	"github.com/kaixuan/llm-gateway-go/internal/textsplit"
	"github.com/kaixuan/llm-gateway-go/middleware"
	"github.com/kaixuan/llm-gateway-go/modelname"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
	"github.com/kaixuan/llm-gateway-go/resolve"
	"github.com/kaixuan/llm-gateway-go/security/sanitize" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
)

type messagesRequestBody struct {
	Model     string          `json:"model"`
	Messages  json.RawMessage `json:"messages"`
	MaxTokens int             `json:"max_tokens"`
	// System is json.RawMessage because Anthropic accepts BOTH shapes — a
	// plain string and an array of content blocks (possibly with
	// cache_control). Declaring it string made any block-array system
	// hard-fail the whole body unmarshal (R12 候选4).
	System        json.RawMessage `json:"system,omitempty"`
	Stream        bool            `json:"stream"`
	Temperature   *float64        `json:"temperature,omitempty"`
	TopP          *float64        `json:"top_p,omitempty"`
	TopK          *int            `json:"top_k,omitempty"`
	StopSequences json.RawMessage `json:"stop_sequences,omitempty"`
	Tools         json.RawMessage `json:"tools,omitempty"`
	ToolChoice    json.RawMessage `json:"tool_choice,omitempty"`
	Metadata      *anthropicMeta  `json:"metadata,omitempty"`
}

type anthropicMeta struct {
	UserID string `json:"user_id,omitempty"`
	// 2026-08-23: gateway-private routing override. Mirrors the
	// X-LLMGW-Preferred-Credential HTTP header so clients that cannot set
	// custom headers (e.g. SDK defaults) can still pin a credential via
	// the OpenAI-compatible metadata extension slot. The admin token gate
	// is applied by ExtractPreferredCredential at the v2 preflight layer;
	// this struct field only carries the parsed value to the decoder.
	PreferredCredential string `json:"preferred_credential,omitempty"`
}

type MessagesHandler struct {
	chatHandler *ChatHandler
}

func NewMessagesHandler(ch *ChatHandler) *MessagesHandler {
	return &MessagesHandler{chatHandler: ch}
}

func (h *MessagesHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w, r, journeyWriter := beginRequestJourney(w, r, h.chatHandler)
	defer finishRequestJourney(r, journeyWriter)
	r = markExplicitStreamSession(r)
	r = h.chatHandler.pinRules(r)
	if h.chatHandler.sanitizeInputMiddleware != nil {
		var authorized bool
		r, authorized = h.chatHandler.prepareSanitizeRequest(r)
		if !authorized {
			h.serveHTTPInner(w, r)
			return
		}
		kernelSanitizeInput(h.chatHandler.securityKernel, h.chatHandler.sanitizeInputMiddleware, chatTenantFromRequest)(http.HandlerFunc(h.serveHTTPInner)).ServeHTTP(w, r)
		return
	}
	h.serveHTTPInner(w, r)
}

func (h *MessagesHandler) serveHTTPInner(w http.ResponseWriter, r *http.Request) {
	//nolint:errcheck // best-effort close
	defer r.Body.Close()

	// ── requestAttempt safety-net: every Anthropic /v1/messages
	//    request must produce exactly one _request_logs row.  See
	//    ChatHandler.ServeHTTP for the rationale.  attemptLogged
	//    and the attempt-state fields are shared with the inner
	//    blocks via Go's closure capture (pointer-typed for slices
	//    / strings so writes propagate back).
	var (
		attemptLoggedFlag   bool
		attemptKeyInfo      *authentication.KeyInfo
		attemptClientModel  string
		attemptErrCode      string
		attemptErrMsg       string
		attemptProviderID   *int
		attemptCredentialID *int
		attemptRequestBody  []byte
		autoWire            *autoRouteDecision
	)
	attemptLogged := &attemptLoggedFlag
	// 2026-06-26: ALWAYS generate a server-side UUID. The
	// RequestIDMiddleware already overwrites X-Request-Id with a fresh
	// value when the request enters the chain, so r.Header.Get reads
	// the server value here. The defensive uuid.NewString fallback
	// covers direct unit-test invocations that bypass the middleware.
	requestIdentity := initializeRequestIdentity(r)
	requestID := requestIdentity.RequestID
	clientRequestID := requestIdentity.ClientRequestID
	w.Header().Set("X-Request-Id", requestID)
	w.Header().Set("X-Gw-Session-Id", requestIdentity.SessionID)
	logCtx := h.chatHandler.NewRequestLogContext(r, requestID, time.Now())
	logCtx.ClientRequestID = clientRequestID
	startTime := logCtx.StartTime

	// SP-02: state machine — share the same entry point as chat completions.
	// requests that fail before any state transition still hit a terminal
	// state via the deferred cancel below.
	rt, _ := h.chatHandler.initRequestStateMachine(r.Context(), requestID, "")
	defer cancelRequestStateMachine(rt, nil)

	// Generate a provisional session ID for early-failure branches.
	// Declared before the deferred safety-net so the closure can capture it.
	provisionalSessionID := requestIdentity.SessionID
	if h.chatHandler.requestLogger != nil {
		if err := h.chatHandler.requestLogger.CreateInitial(r.Context(), &telemetry.InitialRequest{
			RequestID:   requestID,
			TenantID:    "default",
			SessionID:   provisionalSessionID,
			Provisional: true,
			ReceivedAt:  middleware.ServerRequestReceivedAt(r.Context()),
		}); err != nil {
			slog.Warn("request_logger: messages early CreateInitial failed", "request_id", requestID, "error", err)
		}
	}
	_, _ = &attemptErrCode, &attemptErrMsg
	defer func() {
		// Ensure the safety-net logger always sees a non-empty
		// gw_session_id, even for pre-body-parse failures. Idempotent:
		// if the session block below already set a real session ID,
		// this is a no-op.
		applyProvisionalGatewaySessionHeader(r, provisionalSessionID)
		// Panic recovery: catch any panic from the inner pipeline and
		// emit a safety-net _request_logs row before bubbling up.
		if rec := recover(); rec != nil {
			slog.Error("messages handler panic", "panic", rec, "request_id", requestID)
			attemptErrCode = "internal_panic"
			attemptErrMsg = "internal server error"
			if len(attemptRequestBody) == 0 {
				captureAttemptBody(r, &attemptRequestBody, &attemptClientModel)
			}
			if attemptClientModel == "" {
				attemptClientModel = modelattr.UnknownPlaceholder
			}
			latency := int(time.Since(startTime).Milliseconds())
			h.chatHandler.recordFailedRequestWithKey(requestID, attemptClientModel, "",
				attemptProviderID, attemptCredentialID,
				attemptErrCode, attemptErrMsg, latency, attemptRequestBody, attemptKeyInfo, r)
			if !*attemptLogged {
				writeAnthropicError(w, http.StatusInternalServerError, "api_error", "internal server error")
			}
			return
		}
		if attemptErrCode != "" && !*attemptLogged {
			latency := int(time.Since(startTime).Milliseconds())
			h.chatHandler.recordFailedRequestWithKey(requestID, attemptClientModel, "",
				attemptProviderID, attemptCredentialID,
				attemptErrCode, attemptErrMsg, latency, attemptRequestBody, attemptKeyInfo, r)
		}
	}()

	if r.Method != http.MethodPost {
		attemptErrCode = "method_not_allowed"
		attemptErrMsg = "method not allowed"
		// 2026-06-20 audit fix: capture the body + model so the
		// _request_logs row records what the client actually sent
		// (not just "method not allowed"). The deferred safety
		// net at the top of ServeHTTP will read these closure
		// variables and emit a fully-populated row when the
		// inner function returns.
		captureAttemptBody(r, &attemptRequestBody, &attemptClientModel)
		if attemptClientModel == "" {
			attemptClientModel = modelattr.UnknownPlaceholder
		}
		writeAnthropicError(w, http.StatusMethodNotAllowed, "invalid_request", "Method not allowed")
		return
	}

	// A capture failure leaves attemptRequestBody holding a truncated prompt
	// that is still forwarded upstream, so it must not be swallowed.
	if err := ensureRequestBodyBuffered(r, &attemptRequestBody, &attemptClientModel); err != nil {
		h.chatHandler.recordDataLoss(r.Context(), AnomalyRequestBodyTruncated, string(SeverityHigh), requestID,
			"messages: request body capture failed: "+err.Error(),
			map[string]any{"captured_bytes": len(attemptRequestBody), "path": r.URL.Path})
	}

	var keyInfo *authentication.KeyInfo
	if h.chatHandler.keyVerifier != nil && h.chatHandler.keyVerifier.Enabled() {
		rawKey := extractBearerToken(r)
		if rawKey == "" {
			attemptErrCode = "missing_key"
			attemptErrMsg = "missing api key"
			captureAttemptBody(r, &attemptRequestBody, &attemptClientModel)
			writeAnthropicError(w, http.StatusUnauthorized, "authentication_error", "Missing API key")
			return
		}
		ki, verifyErr := verifyRequestKey(r, h.chatHandler.keyVerifier, rawKey)
		if verifyErr != nil {
			if _, ok := verifyErr.(*authentication.InvalidKeyError); ok {
				attemptErrCode = "invalid_key"
				attemptErrMsg = "invalid or expired api key"
				captureAttemptBody(r, &attemptRequestBody, &attemptClientModel)
				writeAnthropicError(w, http.StatusUnauthorized, "authentication_error", "Invalid or expired API key")
				return
			}
			attemptErrCode = "auth_unavailable"
			attemptErrMsg = "authentication service temporarily unavailable"
			captureAttemptBody(r, &attemptRequestBody, &attemptClientModel)
			slog.Warn("messages: key verification RPC failed", "error", verifyErr)
			writeAnthropicError(w, http.StatusServiceUnavailable, "api_error", "Authentication service temporarily unavailable")
			return
		} else {
			keyInfo = ki
			attemptKeyInfo = ki
			// 2026-10-29 identification round: the main flow never called
			// SetKey (only the rate-limit branch did) ⇒ the client-perception
			// block on request_context_attrs was persisted empty for this
			// path. Same wiring order as the chat path.
			logCtx.SetKey(ki)
			h.chatHandler.enrichAuthenticatedRequestWAL(r.Context(), requestID, ki.TenantID, provisionalSessionID)
			bindRequestJourney(r, ki.TenantID, attemptClientModel)
			// SP-02: state machine — auth succeeded.
			rt.Emit(state.EventAuthed)

			// ── 租户月度预算闸（938 enforcement_mode，迁移 996）────────
			//	★ 2026-11-22 审计轮修正（P0）：/v1/messages 面**同样产生
			//	MaaS 花费**（emitTelemetry → ChargeRequestMultimodal →
			//	maas_credit_consumption_buckets），但原先**不经过**租户级
			//	预算闸（闸只落在 chat 面）⇒ hard 模式可被整面绕过。
			//	⇒ 与 chat 面共用同一个闸（domains/streaming/handler.go
			//	enforceTenantMonthlyBudget）。
			if !tenantBillingExempt(r.Context(), keyInfo) && !h.chatHandler.enforceTenantMonthlyBudget(r.Context(), w, keyInfo, requestID, func(errCode, errMsg string, clientStatus int) {
				attemptErrCode = errCode
				attemptErrMsg = errMsg
			}, func(w http.ResponseWriter, status int, reqID, errType, errMsg, errCode string) {
				// 本面其余全部拒绝一律 writeAnthropicError（messages.go:1981 起）；
				// 429 用 rate_limit_error（本面 429 惯例 messages.go:497），503 用 api_error
				// —— 与 SDK 的信封解析对齐，hard 预算拒绝不再被当协议错误。
				anthropicType := "api_error"
				if status == http.StatusTooManyRequests {
					anthropicType = "rate_limit_error"
				}
				writeAnthropicError(w, status, anthropicType, errMsg)
			}) {
				return
			}
		}
	}

	// Pin the kernel snapshot once the caller identity is known so the
	// response/SSE chain reuses the same P1 bindings even when the
	// input-sanitize middleware is not installed.
	kernelTenant := ""
	if keyInfo != nil {
		kernelTenant = keyInfo.TenantID
	}
	r = attachKernelSnapshotForTenant(r, h.chatHandler.securityKernel, kernelTenantOrDefault(kernelTenant))

	bodyBytes, err := readRequestBodyRestore(r, maxBodySize)
	if err != nil {
		if len(bodyBytes) > 0 {
			attemptRequestBody = bodyBytes
			if attemptClientModel == "" {
				attemptClientModel = extractModelFromBody(bodyBytes)
			}
		}
		attemptErrCode = "body_read_error"
		attemptErrMsg = fmt.Sprintf("failed to read request body: %v", err)
		slog.Warn("anthropic request body read failed",
			"request_id", requestID,
			"error", err,
			"content_length", r.ContentLength,
			"partial_bytes", len(bodyBytes),
			"client_model", attemptClientModel,
		)
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request", "Failed to read request body")
		return
	}
	if len(bodyBytes) > 0 {
		attemptRequestBody = bodyBytes
	}
	// 2026-10-29 identification round: mirror the chat path's
	// EnsureCaptured — extract the system prompt and run the shared
	// identification chain (UA tokens → body marker → system-prompt
	// self-identification). MiniMax Code self-identifies only in its
	// system prompt ("You are Mavis… You run inside MiniMax Code"); on
	// this path the fallback never saw the body ⇒ empty agent_name.
	logCtx.Body = bodyBytes
	logCtx.EnsureCaptured()
	// ── 组织/用户级余额预检（三级配额制，2026-11-27）──────────────────
	//	body 读入后（预估成本用 FromBody 同款；bodyBytes 此刻已在手）。
	//	豁免与租户级预算闸同源（default 租户 + 内部 key 自判 + platform 豁免）。
	//	任一级 block ⇒ 402（chat 面 returnBillingError 同款语义、本面错误信封）。
	{
		maasSvc := h.chatHandler.maasSvc
		billingExempt := tenantBillingExempt(r.Context(), keyInfo)
		if maasSvc != nil && maasSvc.Enabled() && !billingExempt &&
			keyInfo != nil && keyInfo.TenantID != "" &&
			!(keyInfo.TenantID == "default" && settings.TieredExemptDefaultTenant()) &&
			!(keyInfo.IsInternal && settings.TieredExemptInternalKeys()) {
			owner := ""
			if keyInfo.OwnerUser != nil {
				owner = *keyInfo.OwnerUser
			}
			tieredCost := h.chatHandler.EstimateRequestCostCreditsFromBody(bodyBytes, logCtx.ClientModel)
			if blocked, err := maasSvc.PreCheckOrgAndUserForOwnerWithRequest(logCtx.trackAdmission(r.Context()), keyInfo.TenantID, owner, requestID, tieredCost); err != nil {
				slog.Warn("tiered balance precheck failed on messages surface, allowing (fail-open)",
					"request_id", requestID, "owner_user", owner, "error", err)
			} else if blocked != nil && !blocked.Allow {
				slog.Warn("tiered balance precheck rejected messages request",
					"request_id", requestID, "owner_user", owner, "reason", blocked.Reason)
				failure := describeBalanceRejection(blocked)
				logCtx.SetError(failure.code, failure.message)
				logCtx.EmitFailure(failure.code, failure.message, nil, nil)
				*attemptLogged = true
				writeAnthropicError(w, failure.status, failure.kind, failure.message)
				return
			}
		}
		// ── 数据面 billing 引擎闸（2026-11-29 P0 任务 3 接线包）────────
		// 分层计费栈请求前预检：位置在 tiered 闸之后（存量链先跑），
		// fail-open，block ⇒ 402（本面错误信封）。判定体见 billing_gate.go。
		// ★ 2026-11-30 12h 审计轮 A-2 收口：租户口径与完成侧结算**对齐** ——
		//   两侧都排除 "default"（maas 计费链本就排除该租户）。原先本面
		//   **包含** default 而结算侧排除 ⇒ 不对称（拦了却不记账）。
		if keyInfo != nil && !billingExempt && keyInfo.TenantID != "" && !defaultTenantExempt(keyInfo.TenantID) {
			billingCost := h.chatHandler.EstimateRequestCostCreditsFromBody(bodyBytes, logCtx.ClientModel)
			if verdict := h.chatHandler.applyBillingEngineGate(r.Context(), keyInfo.TenantID, billingCost); verdict.Block {
				slog.Warn("billing engine gate rejected messages request",
					"request_id", requestID, "tenant_id", keyInfo.TenantID,
					"billing_mode", string(verdict.Mode), "reason", verdict.Reason)
				logCtx.SetError("billing_insufficient_balance", verdict.Reason)
				logCtx.EmitFailure("billing_insufficient_balance", verdict.Reason, nil, nil)
				*attemptLogged = true
				writeAnthropicError(w, http.StatusPaymentRequired, "insufficient_quota", verdict.Reason)
				return
			}
		}
		// ── 团队月度预算闸（2026-11-28 owner 决策接线）────────────────────
		if maasSvc != nil && keyInfo != nil && keyInfo.TeamID != nil && *keyInfo.TeamID > 0 {
			verdict, err := maasSvc.CheckTeamMonthlyBudget(r.Context(), *keyInfo.TeamID)
			if err != nil {
				slog.Warn("team budget check failed, allowing (fail-open)",
					"request_id", requestID, "team_id", *keyInfo.TeamID, "error", err)
			} else if verdict != nil && verdict.Over {
				if verdict.EnforcementMode == "hard" {
					slog.Warn("team monthly budget exceeded, blocking messages",
						"request_id", requestID, "team_id", verdict.TeamID)
					logCtx.SetError("team_budget_exceeded", "team monthly budget exceeded")
					logCtx.EmitFailure("team_budget_exceeded", "team monthly budget exceeded", nil, nil)
					*attemptLogged = true
					writeAnthropicError(w, http.StatusTooManyRequests, "rate_limit_error", "Team monthly budget exceeded")
					return
				} else {
					slog.Warn("team monthly budget exceeded (warn mode, allowing)",
						"request_id", requestID, "team_id", verdict.TeamID)
				}
			}
		}
	}
	// ★ 2026-10-29 audit: EnsureCaptured's ensureRequestBodyBuffered returns
	// early when c.Body is already filled ⇒ c.ClientModel stays empty on this
	// path (the chat path gets it from the same call) ⇒ client_model on the
	// main log row showed blank for /v1/messages traffic. Fill it here with
	// the same "<unknown>" fallback the chat path applies.
	if logCtx.ClientModel == "" {
		if len(bodyBytes) > 0 {
			logCtx.SetClientModel(extractModelFromBody(bodyBytes))
		}
		if logCtx.ClientModel == "" {
			logCtx.SetClientModel(modelattr.UnknownPlaceholder)
		}
	}
	if prov := buildOutboundProvenance(r, nil); len(prov) > 0 {
		logCtx.OutboundProvenance = prov
	}
	if h.chatHandler.attachmentExtractor != nil {
		// P0 安全修复 (2026-11-26): 传递 tenantID 用于配额检查
		var tenantID string
		if keyInfo != nil {
			tenantID = keyInfo.TenantID
		}
		extractResult := h.chatHandler.attachmentExtractor.ExtractFromAnthropicBody(requestID, bodyBytes, tenantID)
		if applyAttachmentResult(logCtx, extractResult) && attachmentStrictMode() {
			attemptErrCode = "attachment_store_failed"
			attemptErrMsg = "attachment storage failed"
			logCtx.SetError(attemptErrCode, attemptErrMsg)
			logCtx.EmitFailure(attemptErrCode, attemptErrMsg, nil, nil)
			*attemptLogged = true
			writeAnthropicError(w, http.StatusServiceUnavailable, "api_error", attemptErrMsg)
			return
		}
	}
	if len(bodyBytes) > maxBodySize {
		attemptErrCode = "body_too_large"
		attemptErrMsg = "request body exceeds 100 MB limit"
		// 2026-06-20 audit fix: extract model from the (truncated) body
		if attemptClientModel == "" {
			attemptClientModel = extractModelFromBody(bodyBytes[:maxBodySize])
		}
		if attemptClientModel == "" {
			attemptClientModel = modelattr.UnknownPlaceholder
		}
		writeAnthropicError(w, http.StatusRequestEntityTooLarge, "invalid_request", "request body exceeds 100 MB limit")
		return
	}
	// ── Gateway prompt admission preflight ───────────────────────────────────
	// Provider-aware compression runs later after candidate resolution.
	if pb, applied, _ := preflightCompress(bodyBytes, "anthropic-messages"); applied {
		bodyBytes = pb
	}
	// ── Prompt budget guard (2026-08-24, 245 memcg OOM) ──────────────────
	// 拒绝发生在 JSON 解析 / 上游转发之前；见 request_meta.go 注释。
	if estTokens, over := promptBudgetExceeded(bodyBytes); over {
		attemptErrCode = "prompt_too_large"
		attemptErrMsg = fmt.Sprintf("prompt exceeds gateway budget: estimated %d tokens > %d limit", estTokens, promptBudgetLimit())
		// ★ 2026-11-24（模型归属审计）：body 已在手上 ⇒ 摘出 model，
		// 避免这一行在模型榜上不可归因。与 chat 面同款。
		if attemptClientModel == "" {
			attemptClientModel = extractModelFromBody(bodyBytes)
		}
		if attemptClientModel == "" {
			attemptClientModel = modelattr.UnknownPlaceholder
		}
		writeAnthropicError(w, http.StatusRequestEntityTooLarge, "invalid_request",
			fmt.Sprintf("Prompt exceeds gateway budget (estimated %d tokens > %d limit)", estTokens, promptBudgetLimit()))
		return
	}

	var reqBody messagesRequestBody
	if err := json.Unmarshal(bodyBytes, &reqBody); err != nil {
		attemptErrCode = "json_parse_error"
		attemptErrMsg = "invalid JSON in request body"
		// 2026-06-20 audit fix: extract model from the invalid JSON (best effort)
		if attemptClientModel == "" {
			attemptClientModel = extractModelFromBody(bodyBytes)
		}
		if attemptClientModel == "" {
			attemptClientModel = modelattr.UnknownPlaceholder
		}
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request", "Invalid JSON in request body")
		return
	}
	if reqBody.Model == "" {
		attemptErrCode = "missing_model"
		attemptErrMsg = "model is required"
		attemptClientModel = modelattr.UnknownPlaceholder
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request", "model is required")
		return
	}
	if reqBody.MaxTokens <= 0 {
		attemptErrCode = "missing_max_tokens"
		attemptErrMsg = "max_tokens must be > 0"
		attemptClientModel = reqBody.Model
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request", "max_tokens must be > 0")
		return
	}

	// Phase C (2026-06-22): Per-candidate protocol conversion now lives
	// in the executor (IR path). The original body bytes are forwarded
	// unchanged; the executor handles Q2/Q4 dispatch internally.
	attemptClientModel = reqBody.Model
	requestedModel := reqBody.Model
	if requestedModel != autoRequestMagic {
		logCtx.captureSpecifiedWorkType(h.chatHandler.decider, r, func() string {
			return extractSignalsForMessages(&reqBody, bodyBytes).LastUserPrompt
		})
	}

	// model=auto: classify + rewrite before CanonicalizeClientModel.
	//
	// 2026-09-29 X-Gw-Test-Mode (see auto_route.go) overrides the auto path
	// for authorised callers. mock / auto-only short-circuit with a
	// synthetic Anthropic-format message after the auto decision lands;
	// other-only skips the auto call entirely.
	testMode, testModeSet := ParseTestMode(r, testModeAllowed(r))
	if testModeSet {
		logCtx.SetTestMode(testMode.String())
	}
	if reqBody.Model == autoRequestMagic && !testMode.SkipsAutoRoute() {
		var apiKeyID int
		if keyInfo != nil {
			apiKeyID = keyInfo.ID
		}
		newBody, wire, shouldFail := h.maybeResolveAutoForMessages(&reqBody, bodyBytes, r, apiKeyID)
		if shouldFail {
			attemptErrCode = "auto_route_decider_failed"
			attemptErrMsg = "auto-route temporarily unavailable; pass an explicit model name and retry"
			applyProvisionalGatewaySessionHeader(r, provisionalSessionID)
			h.chatHandler.recordFailedRequestWithKey(requestID, "auto", "",
				nil, nil, attemptErrCode, attemptErrMsg, 0, bodyBytes, keyInfo, r)
			*attemptLogged = true
			writeAnthropicError(w, http.StatusBadGateway, "server_error",
				"auto-route temporarily unavailable; pass an explicit model name and retry")
			return
		}
		// Flag-off auto returns (nil, nil, false): keep the original body
		// instead of zeroing it (parity with the chat path nil guard).
		if newBody != nil {
			bodyBytes = newBody
		}
		attemptClientModel = reqBody.Model
		if wire != nil {
			writeAutoDecisionHeader(w, wire)
			logCtx.SetAutoDecision(wire)
			autoWire = wire
		} else {
			logCtx.IsAutoRequest = true
		}

		// 2026-09-29 X-Gw-Test-Mode mock short-circuit: same behaviour as
		// the chat path — write a synthetic Anthropic-format message and
		// stop. reqBody.Model at this point is the chosen post-decider
		// model; that's what we surface back to the caller so the test
		// runner can verify "the gateway did resolve model=auto and chose
		// this canonical name" without paying for an upstream call.
		//
		// recordMockRequestLog (not a bare *attemptLogged = true) so the
		// request still produces its one _request_logs row; see the chat
		// path for the full rationale.
		if testMode.IsMockMode() {
			chosen := modelname.CanonicalizeClientModel(ApplyAliasPrefix(reqBody.Model))
			h.chatHandler.recordMockRequestLog(logCtx, testMode, chosen, keyInfo)
			*attemptLogged = true
			writeMockMessagesResponse(w, testMode, requestID, chosen, reqBody.Stream)
			return
		}
	}

	// 2026-07-14: lowercase at the wire boundary.
	clientModel := modelname.CanonicalizeClientModel(ApplyAliasPrefix(reqBody.Model))
	resolveRequestJourney(r, tenant(keyInfo), requestedModel, clientModel)

	// ── Tenant model policy (Round 48, 2026-06-21) ──────────────
	// Inserted here so a denied request never reaches GetCandidates.
	// The /v1/messages path does not use auto_route (Anthropic
	// clients don't send model="auto") so a single pre-check is
	// sufficient.
	if keyInfo != nil {
		profile := clientProfileFromKey(keyInfo)
		denied, canonical, _ := enforceTenantModelPolicy(
			r.Context(), clientModel, keyInfo, h.chatHandler.modelPolicy, h.chatHandler.resolver, profile,
		)
		if denied {
			attemptErrCode = "model_forbidden"
			attemptErrMsg = fmt.Sprintf("Model '%s' is not available for your account", canonical)
			attemptClientModel = canonical
			applyProvisionalGatewaySessionHeader(r, provisionalSessionID)
			h.chatHandler.recordFailedRequestWithKey(requestID, canonical, "",
				nil, nil, attemptErrCode, attemptErrMsg, 0, bodyBytes, keyInfo, r)
			*attemptLogged = true
			writeAnthropicError(w, http.StatusForbidden, "permission_error",
				fmt.Sprintf("Model '%s' is not available for your account", canonical))
			return
		}
	}

	isStream := reqBody.Stream
	// 2026-11-15：TPM 接入——入口估计随 RPM 闸一并预检（chat 面同口径）。
	if rlOutcome := checkGatewayRateLimit(r.Context(), keyInfo, h.chatHandler.rateLimiter, notifyRateLimitWait(w, isStream), estimatePromptTokens(bodyBytes)); !rlOutcome.Skipped {
		writeRateLimitHeaders(w, rlOutcome)
		if rlOutcome.Blocked {
			recordGatewayRateLimitRejection(rlOutcome)
			attemptErrCode = "rate_limit_exceeded"
			attemptErrMsg = "rate limit exceeded"
			if attemptClientModel == "" {
				attemptClientModel = clientModel
			}
			logCtx.SetKey(keyInfo)
			logCtx.SetClientModel(attemptClientModel)
			logCtx.Body = bodyBytes
			// 分型：请求数闸（RPM）与 token 预算闸（TPM）落在不同的明细码上，
			// 否则库里两者都叫 gw_rpm_exceeded。error_kind 不变。详见 rateLimitDetailCode。
			logCtx.SetFailureDetailOverride(rateLimitDetailCode(rlOutcome))
			applyProvisionalGatewaySessionHeader(r, provisionalSessionID)
			h.chatHandler.insertRateLimitedPlaceholder(logCtx)
			logCtx.EmitRateLimited(attemptErrCode, attemptErrMsg, nil, nil)
			*attemptLogged = true
			ratelimit.MarkGatewaySharedKeyRateLimit(w)
			// 2026-11-15（限流统一按 key 轮）：529 → 429。Anthropic 协议里
			// 529 = overloaded_error（上游过载），限流是 429 rate_limit_error；
			// 旧形状把「key 触顶」伪装成「上游过载」，客户端重试语义与监控
			// 归因两错。与其它六个面（chat/responses/embeddings/audio/gemini）
			// 的 429 标准信封对齐。
			writeAnthropicError(w, http.StatusTooManyRequests, "rate_limit_error", "Rate limit exceeded. Please wait and retry.")
			return
		}
	}

	// ── Session resolution (2026-06-29) ────────────────────────────
	// Priority: body > header > Redis Get > CreateV2 > provisional.
	// The body-derived session must be resolved before we consult
	// Redis/CreateV2 so that a client-supplied session_id in the
	// JSON body is honored instead of being shadowed by a freshly
	// generated gw_<uuid>.
	sessionID := extractSessionIDFromRequest(r, bodyBytes)
	var sessionInfo *session.Session
	if sessionID == "" {
		// No session ID provided by client — run the full assignment
		// path which covers message-count-based reuse, recent-session
		// lookup, and CreateV2 auto-create.
		assignment, assignErr := h.chatHandler.assignGatewaySession(r.Context(), bodyBytes, r, keyInfo, sessionID, sessionInfo, clientProfileFromKey(keyInfo))
		if assignErr != nil {
			attemptErrCode = "session_assignment_failed"
			attemptErrMsg = "failed to assign gateway session id"
			applyProvisionalGatewaySessionHeader(r, provisionalSessionID)
			h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, "",
				nil, nil, attemptErrCode, attemptErrMsg, int(time.Since(startTime).Milliseconds()), bodyBytes, keyInfo, r)
			*attemptLogged = true
			writeAnthropicError(w, http.StatusInternalServerError, "internal_error", "failed to assign session id")
			return
		}
		if assignment != nil && assignment.SessionID != "" {
			sessionID = assignment.SessionID
			sessionInfo = assignment.SessionInfo
			if assignment.Resumed {
				w.Header().Set("X-Gw-Session-Id-Resume", sessionID)
				w.Header().Set("X-Gw-Session-Reused", "true")
			}
			if assignment.AutoCreated {
				w.Header().Set("X-Gw-Session-Id-Resume", sessionID)
				w.Header().Set("X-Gw-Session-Auto", "true")
			}
		}
	} else {
		// Client provided session ID — 2026-09-08: normalize to the gateway
		// namespace (deriveGatewaySessionID) and register unknown honored ids
		// via EnsureV2WithID, mirroring the chat handler path. The previous
		// verbatim honor left bare-UUID client identities in a heterogeneous
		// namespace (turn aggregation stuck at 1) and never registered the
		// session, so every follow-up request re-hit ErrSessionNotFound.
		var sessErr error
		sessionID, sessionInfo, sessErr = normalizeAndRegisterClientSession(r, sessionID, h.chatHandler.sessionGetter, keyInfo)
		if errors.Is(sessErr, errClientSessionForbidden) {
			// R24-B (V3-A02): a client-supplied session owned by another
			// key/tenant is rejected before any turn is created (chat-path
			// parity; previously the foreign sessionInfo flowed unchecked).
			attemptErrCode = "session_forbidden"
			attemptErrMsg = "session not owned by this api key"
			h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, "",
				nil, nil, attemptErrCode, attemptErrMsg, int(time.Since(startTime).Milliseconds()), bodyBytes, keyInfo, r)
			*attemptLogged = true
			writeAnthropicError(w, http.StatusForbidden, "permission_error", "session not owned by this api key")
			return
		}
		if errors.Is(sessErr, errClientSessionUnavailable) {
			// R25-W (V3-A02): the session store faulted — ownership could not
			// be verified. Dispatching anyway would trust an unverified
			// client-supplied id; 503 tells the client to retry.
			attemptErrCode = "session_unavailable"
			attemptErrMsg = "session store unavailable"
			h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, "",
				nil, nil, attemptErrCode, attemptErrMsg, int(time.Since(startTime).Milliseconds()), bodyBytes, keyInfo, r)
			*attemptLogged = true
			writeAnthropicError(w, http.StatusServiceUnavailable, "overloaded_error", "session store unavailable")
			return
		}
	}
	if sessionID == "" {
		// Last-resort fallback: use the provisional id so downstream
		// logging never sees an empty gw_session_id.
		sessionID = provisionalSessionID
	}
	r = applyResolvedGatewaySession(r, sessionID, sessionInfo)

	// ── 会话无进展循环守卫（2026-11-28，session_loop_guard.go）────────
	// 与 chat 面同型：session id 终定之后、任何上游工作之前。拒绝走
	// Anthropic 信封（429 rate_limit_error）＋ EmitRateLimited（不计入
	// provider 错误数）。internal 回环 key 豁免。
	if h.chatHandler.loopGuard != nil && (keyInfo == nil || !keyInfo.IsInternal) {
		if lr := h.chatHandler.loopGuard.Check(sessionID, estimatePromptTokens(bodyBytes)); lr.Verdict != LoopAllow {
			lgCode, lgMsg := loopGuardRejectionShape(lr)
			retryAfter := lr.RetryAfter
			if retryAfter < time.Second {
				retryAfter = time.Second
			}
			slog.Warn("loop guard rejected request",
				"request_id", requestID,
				"session_id", sessionID,
				"verdict", lgCode,
				"flat_run", lr.FlatRun,
				"retry_after_s", retryAfter.Seconds())
			logCtx.SetKey(keyInfo)
			logCtx.SetClientModel(clientModel)
			logCtx.Body = bodyBytes
			logCtx.SetFailureDetailOverride(lgCode)
			applyProvisionalGatewaySessionHeader(r, provisionalSessionID)
			h.chatHandler.insertRateLimitedPlaceholder(logCtx)
			logCtx.EmitRateLimited(lgCode, lgMsg, nil, nil)
			*attemptLogged = true
			w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())))
			w.Header().Set("X-Gw-Loop-Guard", lgCode)
			// 2026-12-06（211「用户报限速」事故轮）：type 不再借用
			// "rate_limit_error"（那会让客户端把「会话空转被暂停」渲染成
			// 「供应商限速」）。三个协议面口径一致，见 handler.go 同处注释。
			writeAnthropicError(w, http.StatusTooManyRequests, lgCode, lgMsg)
			return
		}
	}

	logCtx.SetSession(sessionInfo)
	if autoWire != nil {
		recordAutoSelectionFromWire(r, sessionID, autoWire)
	}
	if h.chatHandler.requestLogger != nil {
		tenantID := "default"
		if keyInfo != nil {
			tenantID = keyInfo.TenantID
		}
		if err := h.chatHandler.requestLogger.CreateInitial(r.Context(), &telemetry.InitialRequest{
			RequestID:   requestID,
			TenantID:    tenantID,
			SessionID:   sessionID,
			ClientModel: clientModel,
			Provisional: false,
			ReceivedAt:  middleware.ServerRequestReceivedAt(r.Context()),
		}); err != nil {
			slog.Warn("request_logger: messages session merge failed", "request_id", requestID, "error", err)
		}
	}
	// 2026-08-23: protocol-coverage for provisional metadata — mirror the
	// chat-completions hook so /v1/messages arrivals also feed the rule
	// extractor. The dispatcher's content-block / `system` field
	// handling lets the Anthropic native shape produce the same
	// heuristic signals as the OpenAI chat shape (see
	// sessionmeta.ParseMessages).
	h.chatHandler.invokeProvisionalMetadataOnArrival(r, sessionID, keyInfo, logCtx, bodyBytes)
	// 2026-08-06 audit fix: Anthropic Messages native metadata.user_id
	// remains highest priority; the unified resolver handles the
	// remaining cases (X-End-User-Id header, OpenAI-style body
	// "user" field via loose scan). bodyBytes is the captured request
	// body — passing it lets the resolver recover the "user" field
	// even after r.Body has been drained by upstream parsing.
	var endUser string
	if reqBody.Metadata != nil && reqBody.Metadata.UserID != "" {
		endUser = reqBody.Metadata.UserID
	} else {
		endUser = resolveEndUser("", r, bodyBytes)
	}
	clientID := identity.BuildIdentityFromRequest(r, tenant(keyInfo), appID(keyInfo), apiKeyIDPtr(keyInfo), clientProfileFromKey(keyInfo))

	auditBuilder := newAuditEvent(requestID).
		ClientModel(clientModel).
		IdentityHash(clientID.ShortID()).
		ClientProfile(clientID.Fingerprint.ClientProfile).
		Stream(isStream).
		RequestChecksum(bodyBytes)

	var streamCapture *audit.StreamCapture
	if isStream {
		streamCapture = h.chatHandler.newStreamCapture()
	}
	defer func() {
		if streamCapture != nil {
			auditBuilder.StreamMetrics(streamCapture)
		}
		h.chatHandler.auditor.Emit(r.Context(), auditBuilder.Build())
	}()

	// 2026-07-03: Bug #7 fix - pass tenantID from keyInfo
	tenantID := ""
	if keyInfo != nil {
		tenantID = keyInfo.TenantID
	}

	// ── SR-12 durable snapshot cut point (doc 18 §11.2) ────────────────
	var durableStream *DurableStreamBinding
	if h.chatHandler.durableStore != nil && DurableRequested(r, isStream) {
		in := DurableSnapshotInput{
			Protocol:       "anthropic-messages",
			Endpoint:       "/v1/messages",
			TenantID:       tenantID,
			ApplicationID:  appIDValue(keyInfo),
			APIKeyID:       apiKeyIDValue(keyInfo),
			SessionID:      sessionID,
			SessionSource:  deriveSessionSource(bodyBytes, r),
			ClientModel:    clientModel,
			Body:           bodyBytes,
			IdentityHash:   clientID.IdentityHash,
			ClientProfile:  clientID.Fingerprint.ClientProfile,
			RequestID:      requestID,
			ToolsRequested: len(reqBody.Tools) > 0,
		}
		decision, binding := h.chatHandler.maybeStartDurable(w, r, in, isStream, true)
		if decision == durableHandled {
			return
		}
		durableStream = binding
	}

	candidates, policy, requestModality, candErr := resolveCandidatesForRequest(r.Context(), h.chatHandler.provider, clientModel, clientID.Fingerprint.ClientProfile, tenantID, bodyBytes)
	// 2026-11-26（充值事故轮）：需求驱动复探 —— 有人正在等这个模型 ⇒ 若它有
	// 额度耗尽的节点，立刻探一次（不等 1 小时退避）。见 exhausted_probe.go。
	h.chatHandler.notifyExhaustedNodes(r.Context(), clientModel, tenantID)
	// SP-02: state machine — routing produced a final candidate set.
	rt.Emit(state.EventRouted)
	if candErr != nil {
		// SP-02: routing error path.
		rt.Emit(state.EventFailed)
		// Database or infrastructure error - do NOT disguise as no_candidate
		rc := classifyRoutingError(candErr)
		logCandidatesFailure(rc.code, candErr, clientModel, requestID)
		latency := int(time.Since(startTime).Milliseconds())
		h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, "",
			nil, nil, rc.code, rc.message, latency, bodyBytes, keyInfo, r)
		*attemptLogged = true
		releaseDurableBeforeSurvival(durableStream, "candidate_resolution_failed")
		writeAnthropicError(w, rc.httpStatus, "api_error", rc.message)
		return
	}
	survivalEligible := isStream && (durableStream != nil || h.chatHandler.survivalTenantAllowed != nil && h.chatHandler.survivalTenantAllowed(tenantID))
	if len(candidates) == 0 && !survivalEligible {
		// ── 2026-10-28: 模态不匹配优先于通用 no_candidate ────────────────
		//
		// 与 /v1/chat/completions同一判据：零候选若是因为「模型可路由但登记
		// 模态服务不了本次请求」，那503 overloaded_error 是**误导**——
		// overloaded_error 告诉客户端「过载了，重试」，而重试同一个请求必然
		// 再次失败。Anthropic SDK 的客户端尤其如此：它们看到 overloaded_error
		// 就会自动退避重试。
		//
		// ⇒ 这里必须说清楚：请求带了图/音频，模型读不了。
		if mismatch := h.chatHandler.diagnoseModalityMismatch(r.Context(), clientModel,
			clientID.Fingerprint.ClientProfile, tenantID, requestModality); !mismatch.IsZero() {
			attemptErrCode = "modality_mismatch"
			attemptErrMsg = fmt.Sprintf("Model '%s' does not accept %s input", clientModel, requestModality)
			latency := int(time.Since(startTime).Milliseconds())
			h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, "",
				nil, nil, attemptErrCode, attemptErrMsg, latency, bodyBytes, keyInfo, r)
			*attemptLogged = true
			releaseDurableBeforeSurvival(durableStream, "modality_mismatch")
			h.chatHandler.writeModalityMismatchError(r, w, requestID, clientModel, mismatch, nil, bodyBytes, keyInfo)
			return
		}
		// This is the real no_candidate case - no database error, just no matching providers
		attemptErrCode = "no_candidate"
		// 2026-11-22（211 事故）：零候选若是因为「模型登记了、候选全被状态闸挡住」
		// （上游余额耗尽 / 运维停用…），必须把**原因**告诉客户端——「没有可用的
		// 供应商」读起来是「等一会儿再试」，而真相是重试没用。诊断失败或解释
		// 不了（闸全开）⇒ cause 为空 ⇒ 文案与信封逐字不变。
		noCandCause := h.chatHandler.diagnoseNoCandidateCause(r.Context(), clientModel, tenantID)
		attemptErrMsg = noCandCause.logMessage(clientModel)
		latency := int(time.Since(startTime).Milliseconds())
		// 2026-11-26：归因**进请求日志明细码**（只覆盖 failure_detail_code ⇒
		// error_kind / request_status / 既有计数零变化）⇒ 运维在库里能分出
		// 「上游额度耗尽」与「供应商被停用」，而不是只看到一个泛化码。
		// ★ 完整令牌（含次因）在这里落一行服务端日志（★ 与 chat 面同款口径 ★）。
		if detailCode := noCandCause.detailCode(); detailCode != "" {
			slog.Info("no_candidate cause attributed", "request_id", requestID,
				"model", clientModel, "detail_code", detailCode,
				"cause", noCandCause.causeToken())
		}
		h.chatHandler.recordFailedRequestWithDetail(requestID, clientModel, "",
			nil, nil, attemptErrCode, attemptErrMsg, noCandCause.detailCode(), latency, bodyBytes, keyInfo, r)
		*attemptLogged = true
		releaseDurableBeforeSurvival(durableStream, "no_candidate")
		clientMsg := attemptErrMsg
		if !noCandCause.empty() {
			clientMsg = noCandCause.Message
		}
		// 2026-11-23：根据归因令牌返回对应的状态码（404/403/429/503）和
		// Anthropic error type，以便客户端 SDK 能正确识别"不可重试"的永久性失败。
		status := statusCodeForNoCandidateCause(noCandCause.Causes)
		code := errorCodeForNoCandidateCause(noCandCause.Causes)
		errType := anthropicErrorType(ingressErrorType(status), code)
		// ★ 2026-12-09：瞬时冷却 ⇒ 503 + Retry-After（客户端知道该等多久）。
		setNoCandidateRetryAfter(w, noCandCause)
		writeAnthropicError(w, status, errType, clientMsg, noCandCause.extras())
		return
	}
	if len(candidates) == 0 {
		slog.Info("initial route has no candidates; entering request survival", "request_id", requestID, "model", clientModel)
	}
	if len(candidates) > 0 {
		pid := candidates[0].ProviderID
		cid := candidates[0].CredentialID
		attemptProviderID = &pid
		attemptCredentialID = &cid
	}

	// Phase C (2026-06-22): Per-candidate protocol conversion now lives
	// in the executor (IR path). Pass bodyBytes unchanged; the executor
	// handles Q2/Q4 dispatch internally via IR.
	upstreamBody := bodyBytes

	var modelResolution *resolve.Resolution
	if h.chatHandler.resolver != nil {
		modelResolution = h.chatHandler.resolver.Resolve(r.Context(), clientModel, clientID.Fingerprint.ClientProfile)
	}

	var txResult *transformation.TransformResult
	tCtx := &transformation.TransformContext{
		RequestMode:   "chat",
		ClientProfile: clientID.Fingerprint.ClientProfile,
		ClientModel:   clientModel,
	}
	if modelResolution != nil && modelResolution.CanonicalName != nil {
		tCtx.CanonicalName = *modelResolution.CanonicalName
	}
	if h.chatHandler.matrix != nil {
		txResult = h.chatHandler.matrix.Resolve(tCtx)
	}
	explicitOutbound := ""
	if len(candidates) > 0 {
		explicitOutbound = renderOutboundFromTransform(txResult, candidates[0], tCtx.CanonicalName)
	}

	egressProtocol := ""
	if len(candidates) > 0 {
		egressProtocol = candidates[0].Protocol
	}
	var canonicalID *int
	if modelResolution != nil {
		canonicalID = modelResolution.CanonicalID
	}
	gwSessionID, gwTaskID := gwSessionTaskFromRequest(r, sessionInfo)
	auditCtx := executors.AuditContextFromRequest(r, sessionInfo, bodyBytes, keyInfo)
	auditCtx.RequestID = requestID
	auditCtx.GWSessionID = gwSessionID
	auditCtx.GWTaskID = gwTaskID
	outboundForLog := explicitOutbound
	if len(candidates) > 0 {
		outboundForLog = outboundModelForLog(clientModel, explicitOutbound, candidates[0].RawModel)
	}
	h.chatHandler.recordInitialRequestLog(
		r.Context(),
		requestID, clientModel, outboundForLog, endUser, "messages", keyInfo,
		clientID.Fingerprint.ClientProfile, clientID.IdentityHash,
		attemptProviderID, attemptCredentialID, canonicalID,
		canonicalNameFromResolution(modelResolution), // 2026-07-27: 标准模型名 (migration 458)
		bodyBytes, "anthropic-messages", txResult, egressProtocol, isStream,
		gwSessionID, gwTaskID,
		logCtx,
	)

	var preStream *preStreamKeepalive
	preStreamPrepared := false
	if isStream {
		cfg := currentStreamRuntimeConfig()
		if cfg.enablePreStreamKeepalive {
			if psk, ok := startPreStreamKeepalive(r.Context(), w, cfg.keepaliveInterval, requestID); ok {
				preStream = psk
				preStreamPrepared = true
				w = psk.Writer()
				defer psk.stop()
			}
		}
	}

	journeyInstanceID, journeySeq, journeyTerminal := requestJourneyExecState(r)
	// v6 G-Ⅱ: X-Gw-Due-At 定时请求（到期前停在 dispatch 的到期堆）。
	dispatchDueAt := parseDispatchDueAt(r)
	// V6-W1.6 R8: class 一并写入 logCtx，供首行与完成 UPDATE 落库（608）。
	applyRequestClassToLogCtx(logCtx, dispatchDueAt)
	// 2026-11-13（glm-5.3-flash /v1/messages 全供应商不可用事故）：与 chat
	// 面（handler.go）和 responses 面对称，把跨供应商故障转移的许可带进
	// dispatch。此前本入口从不设置 DispatchAllowProviderChange ⇒ 零值 false
	// ⇒ providerSwitchAllowed 把切换钉死在首供应商 ⇒ 首供应商 3×request_
	// rejected（bigmodel coding 1210）后直接终态「All providers unavailable」，
	// 而 resolve 面里其余 9 家可用候选一个都没试。三个协议入口必须同形
	// （钉测：dispatch_provider_change_wiring_test.go）。
	dispatchAllowProviderChange, dispatchAllowModelChange, dispatchModelAlternatives := requestDispatchOptions(
		logCtx, hasMultipleProviders(candidates),
	)
	dispatchModelPolicy := h.chatHandler.autoFallbackModelPolicy(dispatchAllowModelChange, keyInfo, clientProfileFromKey(keyInfo))
	var routedStreamModel autoRoutedStreamModel
	buildExecParams := func(streamWriter http.ResponseWriter) *executors.ExecParams {
		return &executors.ExecParams{
			PlatformOrigin:             platformOriginForKey(r.Context(), keyInfo),
			AttemptBusinessKey:         reconciliationBusinessKey(keyInfo),
			W:                          streamWriter,
			R:                          r,
			BodyBytes:                  upstreamBody,
			FailoverNotices:            executors.NewFailoverNoticeCollector(),
			IsStream:                   isStream,
			StreamSurvivesClientCancel: explicitStreamSession(r.Context()),
			PreStreamPrepared:          preStreamPrepared,
			OnRoutedModel:              routedStreamModel.onFirstSemantic(logCtx, preStream, streamWriter, ProtocolAnthropic),
			DispatchDueAt:              dispatchDueAt,
			OnStreamReady:              func() {},
			// v6 G-Ⅲ: dispatch 回队/切换通知走 `: thinking:` SSE 注释
			// 通道（不影响会话内容；preStream 为 nil 时安全跳过）。
			OnNodeJump: func(message string) {
				if preStream != nil {
					preStream.writeThinking(message)
				}
			},
			// 审计 R9 候选 17：首字节后流中终态失败补发同款注释帧，
			// 让客户端在连接关闭前拿到失败原因（不进会话内容）。
			OnMidStreamFailure: func(message string) {
				if preStream != nil {
					preStream.writeThinking(message)
				}
			},
			OnStreamHeartbeat: func() error {
				if preStream != nil {
					return preStream.session.Heartbeat()
				}
				return nil
			},
			SuppressSuccessWrite: !isStream,
			ClientProtocol:       "anthropic-messages",
			ClientModel:          clientModel,
			// 原厂直通（2026-10-28 三巡）：请求边界一次确定客户端类型，
			// executor 的 nativePairFor 以此为首选（此前生产从未填过该字段，
			// 只能靠 executor 内 header/UA 兜底 + 每候选重复解析 body 标记）。
			ClientType: extractClientType(r),
			// See domains/streaming/handler.go for the rationale: the
			// executor resolves the upstream model per candidate using
			// params.Transform + cand.RawModel, so we deliberately pass
			// clientModel here (instead of explicitOutbound / outboundForLog)
			// to avoid leaking the FIRST candidate's model into retries.
			OutboundModel: clientModel,
			ClientID:      clientID,
			Transform:     txResult,
			Resolution:    modelResolution,
			Candidates:    candidates,
			Policy:        policy,
			// ★ F11（2026-11-02）：模态必须带进执行器——执行器里后续的候选再解析
			// （探针后刷新 / dispatch 换模型）都靠它过模态门；漏带 ⇒ 那些解析退回
			// 无模态过滤的查询 ⇒ 登记为其它模态的绑定会被塞回本次请求 ⇒ 上游 400
			// ⇒ 绑定翻红 ⇒ 与 2026-11-02 事故同族。
			RequestModality: requestModality,
			AuditBuilder:    auditBuilder,
			Capture:         streamCapture,
			ToolsRequested:  len(reqBody.Tools) > 0,
			StickyKey:       buildRouteStickyKey(tenant(keyInfo), appID(keyInfo), apiKeyIDPtr(keyInfo), clientID.Fingerprint.ClientProfile),
			KeyID: func() int {
				if keyInfo != nil {
					return keyInfo.ID
				}
				return 0
			}(),
			KeyConcurrentLimit: func() int {
				if keyInfo != nil {
					return keyInfo.ConfiguredConcurrent()
				}
				return 0
			}(),
			SessionID:                gwSessionID,
			Model:                    clientModel,
			TenantID:                 tenant(keyInfo),
			AppID:                    appID(keyInfo),
			ApiKeyID:                 apiKeyIDPtr(keyInfo),
			RequestID:                requestID,
			ClientRequestID:          auditCtx.ClientRequestID,
			GWTaskID:                 auditCtx.GWTaskID,
			ParentRequestID:          auditCtx.ParentRequestID,
			TraceID:                  auditCtx.TraceID,
			SpanID:                   auditCtx.SpanID,
			Audit:                    auditCtx,
			JourneyGatewayInstanceID: journeyInstanceID,
			JourneySeq:               journeySeq,
			JourneyTerminal:          journeyTerminal,
			// 2026-11-13：三面同形（见上方注释）。chat/responses 面自
			// 2026-11 前就有；漏的是本入口。
			DispatchAllowProviderChange: dispatchAllowProviderChange,
			DispatchAllowModelChange:    dispatchAllowModelChange,
			DispatchModelAlternatives:   dispatchModelAlternatives,
			DispatchModelAllowed:        dispatchModelPolicy,
			// 2026-11-28：三面同形——内部回环流量不占指纹槽（见 internalKeyRequest）。
			InternalRequest: internalKeyRequest(keyInfo),
		}
	}

	// R25-C: authenticated key owner for the interceptor's owner compare;
	// empty means "owner unknown" → conservative redaction on every field.
	_, callerOwner, _ := keyMetaFromKeyInfo(keyInfo)
	usedSurvival := isStream && (durableStream != nil || h.chatHandler.survivalTenantAllowed != nil && h.chatHandler.survivalTenantAllowed(tenantID))
	var result *executors.ExecuteResult
	var execErr error
	var nativeStreamWriter *interceptingStreamWriter
	observeStreamFrames := isStream && (h.chatHandler.responseInterceptor != nil || logCtx.IsAutoRequest)
	if usedSurvival {
		base := w
		if observeStreamFrames {
			nativeStreamWriter = newInterceptingStreamWriter(w, h.chatHandler.kernelResponseInterceptor(), r.Context(), response.StreamMeta{
				SessionID:      gwSessionID,
				RequestID:      requestID,
				TenantID:       tenantID,
				CallerOwner:    callerOwner,
				ClientProtocol: "anthropic-messages",
				SanitizeHop:    sanitize.SanitizeHopFromContext(r.Context()),
				ClientModel:    clientModel,
				ClientType:     extractClientType(r),
			})
			base = nativeStreamWriter
			defer nativeStreamWriter.finish()
		}
		// SP-02: state machine — survival branch dispatches upstream.
		rt.Emit(state.EventDispatching)
		result, execErr = h.chatHandler.runSurvivalCoordinator(r, base, buildExecParams, tenantID, durableStream)
	} else {
		if durableStream != nil {
			durableStream.Stop()
			slog.Error("durable stream escaped survival branch; failing closed",
				"request_id", requestID, "task_id", durableStream.task.ID)
			writeAnthropicError(w, http.StatusServiceUnavailable, "api_error", "durable request cannot run in-connection on this gateway")
			return
		}
		// SP-02: state machine — executor has accepted the request.
		rt.Emit(state.EventDispatching)
		// R25-G: the non-survival stream must flow through the same
		// intercepting writer as the survival lane; a bare writer left the
		// whole compliance chain bypassed for ordinary streams.
		execWriter := http.ResponseWriter(w)
		if observeStreamFrames {
			nativeStreamWriter = newInterceptingStreamWriter(w, h.chatHandler.kernelResponseInterceptor(), r.Context(), response.StreamMeta{
				SessionID:      gwSessionID,
				RequestID:      requestID,
				TenantID:       tenantID,
				CallerOwner:    callerOwner,
				ClientProtocol: "anthropic-messages",
				SanitizeHop:    sanitize.SanitizeHopFromContext(r.Context()),
				ClientModel:    clientModel,
				ClientType:     extractClientType(r),
			})
			defer nativeStreamWriter.finish()
			execWriter = nativeStreamWriter
		}
		result, execErr = h.chatHandler.executeForRequest(buildExecParams(execWriter))
	}
	if nativeStreamWriter != nil {
		// Finalize buffered output before the generic execErr branch. A policy
		// rejection already writes its one protocol terminal from finish(); the
		// request must be logged as a policy failure without adding an upstream
		// error terminal or success audit.
		nativeStreamWriter.finish()
		if nativeStreamWriter.OutputPolicyBlocked() {
			const blockCode = "output_policy_blocked"
			const blockMessage = "Response blocked by output policy"
			attemptErrCode, attemptErrMsg = blockCode, blockMessage
			auditBuilder.Success(false)
			rt.Emit(state.EventFailed)
			providerID, credentialID := attemptProviderID, attemptCredentialID
			if result != nil {
				if result.Candidate.ProviderID != 0 {
					id := result.Candidate.ProviderID
					providerID = &id
				}
				if result.Candidate.CredentialID != 0 {
					id := result.Candidate.CredentialID
					credentialID = &id
				}
			}
			if logCtx != nil {
				logCtx.SetRoute(providerID, credentialID)
				logCtx.SetError(blockCode, blockMessage)
				// Render-then-emit: nativeStreamWriter.finish() already wrote the
				// protocol terminal through writeTrustedTerminal, which sets
				// Content-Type and writes the frame but never calls WriteHeader —
				// so the committed stream carried HTTP 200 and the block travels
				// as an SSE error frame. 200 is what the client received.
				logCtx.failAndMark(blockCode, blockMessage, providerID, credentialID, http.StatusOK)
			} else {
				latency := int(time.Since(startTime).Milliseconds())
				h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, explicitOutbound,
					providerID, credentialID, blockCode, blockMessage, latency, upstreamBody, keyInfo, r)
			}
			*attemptLogged = true
			return
		}
	}

	if errors.Is(execErr, errorsx.ErrOutputPolicyBlocked) {
		const code = "output_policy_blocked"
		// 2026-10-28 拦截审核轮：/v1/messages 的非流式 403 此前**只有一句
		// message**（r1039 D3 只补了 chat 路径）。与 chat/responses 同口径：
		// 规则/原因/摘要 → 审核单 → message 与旁键都带。
		rule, reason := policyBlockErrorDetail(execErr)
		field, digest := policyBlockPathFromError(execErr), policyBlockDigestFromError(execErr)
		blockTenant := tenant(keyInfo)
		reviewID := registerPolicyBlockReview(PolicyBlockReviewInput{
			TenantID:     blockTenant,
			ClientType:   extractClientType(r),
			RequestID:    requestID,
			Rule:         rule,
			Reason:       reason,
			Field:        field,
			Digest:       digest,
			Evidence:     policyBlockEvidenceFromError(execErr),
			EvidenceKind: policyBlockEvidenceKind(rule),
		})
		message := policyBlockClientMessage(rule, reason, field, requestID, reviewID)
		attemptErrCode, attemptErrMsg = code, message
		auditBuilder.Success(false)
		rt.Emit(state.EventFailed)
		providerID, credentialID := failureAttribution(execErr, candidates)
		if logCtx != nil {
			logCtx.SetRoute(providerID, credentialID)
			if ee, ok := execErr.(*executors.ExecuteError); ok {
				logCtx.ApplyQueueTimestampsFromError(ee)
			}
			// http.StatusForbidden is the argument writeAnthropicError writes on the line below.
			logCtx.failAndMark(code, message, providerID, credentialID, http.StatusForbidden)
		} else {
			latency := int(time.Since(startTime).Milliseconds())
			h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, explicitOutbound,
				providerID, credentialID, code, message, latency, upstreamBody, keyInfo, r)
		}
		*attemptLogged = true
		writeAnthropicError(w, http.StatusForbidden, code, message,
			policyBlockErrorExtras(rule, reason, field, digest, requestID, reviewID))
		return
	}
	if execErr != nil {
		// SP-02: state machine — executor failed (skip when the failure was a
		// client cancel, since r.Context() cancellation has already driven
		// the runtime to StateCancelled).
		if !errors.Is(r.Context().Err(), context.Canceled) {
			rt.Emit(state.EventFailed)
		}
		if executors.IsContextBudgetError(execErr) {
			// 2026-12-07（211 Codex 事故轮）：文案按 budget kind 分流（见
			// executors.ContextBudgetClientMessage 的口径说明）。
			message := executors.ContextBudgetClientMessage(execErr)
			logCtx.failAndMark("context_budget_exceeded", message, attemptProviderID, attemptCredentialID, clientStatusForPrewarmed(preStreamPrepared, http.StatusUnprocessableEntity))
			*attemptLogged = true
			if preStreamPrepared {
				writeAnthropicStreamError(w, "invalid_request_error", message)
			} else {
				writeAnthropicError(w, http.StatusUnprocessableEntity, "invalid_request_error", message, map[string]any{"code": "context_budget_exceeded"})
			}
			return
		}
		errCode := "provider_error"
		errMsg := execErr.Error()
		// 2026-11-11（claude-fable-5-2 事故轮 · 第三层）：请求**形态**拒绝
		// （格式门 fail-closed，KindClientBug）必须回 4xx，且落库分类要是
		// client_bug 而不是误导性的 model_not_found。
		// ★ 为什么单独判：下面的 else-if 只覆盖「Exhausted 且不是请求形态
		// 问题」的一类；请求形态问题的语义与「候选全试完」无关 ⇒ 在此
		// 单独取出，供下面的渲染分支复用。
		shapeStatus, shapeErrType, shapeMsg, shapeCode, shapeRejected := requestShapeRejection(execErr)
		// R59 audit (S7-1): survival terminal decisions must keep their
		// structured failure_detail_code on every protocol face, not just
		// chat (handler.go). Without this, /v1/messages logs
		// gateway_survival_<action> as a bland provider_error.
		if ste, ok := execErr.(*survivalTerminalError); ok {
			errCode = ste.detailCode()
			if ste.kinds != "" {
				w.Header().Set("X-Gateway-Last-Kind", ste.kinds)
			}
		} else if shapeRejected {
			errCode = shapeCode
			errMsg = shapeMsg
		} else if ee, ok := execErr.(*executors.ExecuteError); ok && ee.Exhausted {
			// 2026-11-13（claude-opus-5-5 adaptive-only 事故轮 · 三面对称）：
			// KindRequestRejected = 上游 4xx 拒收请求本身 ⇒ 落库分类必须是
			// request_rejected（不是误导性的 model_not_found）。渲染分支在下方
			// Exhausted 块（400 + 上游 reason 透传）。
			if ee.AnswerlessTerminal {
				// 2026-12-20（211 日志取证轮）：流式「有终态无答案」⇒ 落库分类是
				// empty_response（不是 model_not_found）。渲染分支在下方（400）。
				errCode = "empty_response"
				errMsg = ee.AnswerlessTerminalClientError()
			} else if ee.LastKind == errorsx.KindContentFilter {
				errCode = "content_filter"
				errMsg = i18n.T(r.Context(), i18n.MsgContentFilter,
					map[string]any{"Reason": extractUpstreamReason(execErr)})
			} else if ee.LastKind == errorsx.KindRequestRejected {
				errCode = "request_rejected"
				errMsg = fmt.Sprintf("Upstream rejected the request for model '%s' as invalid (all %d candidates failed).", clientModel, ee.Tried)
				if reason := extractUpstreamReason(execErr); reason != "" {
					errMsg = errMsg + " Reason: " + reason
				}
			} else if surf, circuitOpen := providerCircuitOpenRejection(ee, clientModel); circuitOpen {
				// ★ 2026-11-18 W1-A：熔断把候选打空 ⇒ 落库分类与客户端错误码
				// 都必须是 provider_circuit_open，不能落成误导性的
				// model_not_found / "all providers unavailable" —— 那是「这个
				// 模型真没节点」的意思，处置方向正好相反。
				errCode = surf.Code
				errMsg = surf.Message
			} else if surf, rateLimited := rateLimitExhaustedRejection(ee, clientModel); rateLimited {
				// ★ 2026-11-28：全部候选被上游限流 ⇒ 落库 rate_limit（不是误导性的
				// model_not_found）。渲染分支在下方 Exhausted 块（429 + Retry-After）。
				errCode = surf.Code
				errMsg = surf.Message
			} else {
				errCode = "model_not_found"
				errMsg = "all providers unavailable"
			}
		}
		attemptErrCode = errCode
		attemptErrMsg = errMsg
		logCtx.captureExecutionFailure(execErr)
		logCtx.SetClientModel(clientModel)
		logCtx.SetOutboundModel(explicitOutbound)
		logCtx.Body = preferCapturedBody(upstreamBody, logCtx.Body)
		logCtx.EnsureCaptured()
		providerID, credentialID := failureAttribution(execErr, candidates)
		logCtx.EmitFailure(errCode, errMsg, providerID, credentialID)
		*attemptLogged = true
		if usedSurvival {
			return
		}
		// 2026-12-20（211 日志取证轮）：流式「有终态无答案」⇒ 400 + 不可重试。
		// 2026-12-22 起 dispatch 先重试/切换候选，只在全部耗尽后才落到
		// answerless_output 终态（成因与 211 数据见 handler.go 同名分支）；
		// 已出帧的流只能带内渲染。
		if ee, ok := execErr.(*executors.ExecuteError); ok && ee.AnswerlessTerminal {
			w.Header().Set("X-Gateway-Last-Kind", string(ee.LastKind))
			extras := answerlessTerminalExtras(ee)
			// The Anthropic envelope has no top-level code field (writeAnthropicError
			// writes type/message only), so the code rides in extras like the
			// rate-limit and circuit-open branches.
			codeExtra := map[string]any{"code": "empty_response"}
			if answerlessStreamInBand(preStreamPrepared, streamCapture) {
				writeAnthropicStreamError(w, "invalid_request_error", errMsg, codeExtra, extras)
			} else {
				writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", errMsg, codeExtra, extras)
			}
			return
		}
		// 2026-11-11（claude-fable-5-2 事故轮 · 第三层）：请求形态拒绝 ⇒ 4xx。
		// ★ 放在 Exhausted 块**之前**：请求形态问题的判定与「候选是否试完」
		// 无关（Exhausted=true / false 都该回 4xx）。
		// ★ 与 chat 面（handler.go 的 KindClientBug 分支）同款语义：400 +
		// 不可重试标记 + 真实 kind 的 X-Gateway-Last-Kind 头。
		if shapeRejected {
			w.Header().Set("X-Gateway-Last-Kind", shapeCode)
			if preStreamPrepared {
				writeAnthropicStreamError(w, shapeErrType, shapeMsg)
			} else {
				writeAnthropicError(w, shapeStatus, shapeErrType, shapeMsg)
			}
			return
		}
		if execErr, ok := execErr.(*executors.ExecuteError); ok && execErr.Exhausted {
			// Content moderation: render 400 with upstream reason + hint.
			if execErr.LastKind == errorsx.KindContentFilter {
				if preStreamPrepared {
					writeAnthropicStreamError(w, "content_filter", errMsg)
				} else {
					writeAnthropicError(w, http.StatusBadRequest, "content_filter", errMsg)
				}
				return
			}
			// 2026-11-13（claude-opus-5-5 adaptive-only 事故轮 · 三面对称）：
			// KindRequestRejected = 上游 4xx 拒收请求本身 ⇒ 回 4xx 并透传
			// 上游 message。修前落 overloaded_error 503 "All providers
			// unavailable" ⇒ 客户端把参数错误误读成「没有可用节点」。
			// 落库分类在上方统一 record 前已定为 request_rejected（单行）。
			if execErr.LastKind == errorsx.KindRequestRejected {
				w.Header().Set("X-Gateway-Last-Kind", string(execErr.LastKind))
				if preStreamPrepared {
					writeAnthropicStreamError(w, "invalid_request_error", errMsg)
				} else {
					writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", errMsg)
				}
				return
			}
			// ★ 2026-11-28：全部候选被上游限流 ⇒ 429 + Retry-After + retryable。
			// 修前落 overloaded_error "All providers unavailable" ⇒ 客户端把限流读成
			// 不可重试的「没有可用节点」（211 实测 ZCode retryable=false）。与 chat 面
			// （handler.go）同款契约，判定见 rate_limit_exhausted.go。
			if surf, rateLimited := rateLimitExhaustedRejection(execErr, clientModel); rateLimited {
				setRateLimitHeaders(w, surf.RetryAfter)
				if preStreamPrepared {
					writeAnthropicStreamError(w, "rate_limit_error", surf.Message,
						map[string]any{"code": surf.Code}, rateLimitExtras(surf))
				} else {
					writeAnthropicError(w, surf.Status, "rate_limit_error", surf.Message,
						map[string]any{"code": surf.Code}, rateLimitExtras(surf))
				}
				return
			}
			// ★ 2026-11-18 W1-A：熔断打空 ⇒ 503 + 专属码 provider_circuit_open。
			// ★ 为什么必须在本面单独接线：修前只有 chat 面有专属出口，本面与
			// /v1/responses 都落通用兜底 503 "All providers unavailable" ——
			// 与 2026-11-11「请求形态拒绝」那一轮**完全同型**的漏接。
			if surf, circuitOpen := providerCircuitOpenRejection(execErr, clientModel); circuitOpen {
				setCircuitOpenHeaders(w, surf.RetryAfter)
				if preStreamPrepared {
					writeAnthropicStreamError(w, "overloaded_error", surf.Message, surf.extras())
				} else {
					// Anthropic 信封没有顶层 code 字段（writeAnthropicError 只
					// 写 type/message）⇒ code 走 extras 注入，保证客户端在
					// 两种协议下拿到的是同一个判别依据。
					//
					// ★ 2026-12-02：kind / retryable / retry_after / cause 同样
					// 走 extras ⇒ 进错误对象**顶层**。修前本面只有 code +
					// retry_after，客户端**拿不到**「该不该退避重试」这个
					// 机器可读信号（211 实证：ZCode retryable=false ⇒ 放弃）。
					writeAnthropicError(w, surf.Status, "overloaded_error", surf.Message,
						map[string]any{"code": surf.Code}, surf.extras())
				}
				return
			}
			if preStreamPrepared {
				writeAnthropicStreamError(w, "overloaded_error", "All providers unavailable")
			} else {
				writeAnthropicError(w, http.StatusServiceUnavailable, "overloaded_error", "All providers unavailable")
			}
			return
		}
		if preStreamPrepared {
			writeAnthropicStreamError(w, "overloaded_error", "Upstream request failed")
		} else {
			writeAnthropicError(w, http.StatusServiceUnavailable, "overloaded_error", "Upstream request failed")
		}
		return
	}
	if result != nil && result.CachedReplay {
		return
	}
	logCtx.markAttachmentsSent()

	auditBuilder.Success(true).Latency(time.Duration(result.LatencyMs) * time.Millisecond)

	var responseBody []byte
	outputBlocked := false
	model := autoRoutedModel(logCtx, result)
	if !isStream {
		// R25-B: carry full request identity into the non-stream
		// interception — the zero-value default previously left
		// TenantID/SessionID empty, disabling tenant policy and owner
		// resolution for native non-stream responses.
		responseBody = h.writeNonStreamResponse(w, result.ResponseBody, clientModel, requestID, executors.EstimateAnthropicInputTokens(bodyBytes), nativeResponseInterception{
			ctx:         r.Context(),
			routedModel: model,
			request: response.InterceptRequest{
				SessionID:      gwSessionID,
				RequestID:      requestID,
				TenantID:       tenantID,
				CallerOwner:    callerOwner,
				ClientProtocol: "anthropic-messages",
				ClientModel:    clientModel,
				ClientType:     extractClientType(r),
			},
			failureEmit: func() {
				outputBlocked = true
				if logCtx != nil {
					providerID, credentialID := result.Candidate.ProviderID, result.Candidate.CredentialID
					logCtx.EmitFailure("output_policy_blocked", "Response blocked by output policy", &providerID, &credentialID)
				}
			},
		})
	}
	if outputBlocked {
		// R25-V (2026-09-30 round 30): the failure row emitted inside
		// failureEmit is the terminal audit record for this request. A
		// follow-up success telemetry row would contradict it — the audit
		// trail must show exactly one output_policy_blocked failure, never
		// a success row for a response the client never received.
		*attemptLogged = true
		return
	}
	if isStream {
		writeRoutedStreamModel(w, model)
		h.chatHandler.recordPendingRoutedModel(r.Context(), tenantID, gwSessionID, requestID, model)
	}

	// Phase D (2026-06-22): use InboundBody (original client body) for audit
	// logging, not RequestBody (which may be protocol-converted for upstream).
	// 2026-10-13（交叉格式矩阵 B6 观测缺口）：chat 入向在 serveWithExecutor
	// 里经 applyActualOutboundBody 把 executor 实发字节落进
	// _request_logs_bodies_hot.outbound_body，anthropic 入向此前没有对应
	// 调用——/v1/messages 请求的出站体永远 NULL，Q2/Q4 的扩展字段保留
	// 无法在存档层核验。与 chat 路径同款兜底（nil/空体安全）。
	applyActualOutboundBody(logCtx, result)
	h.chatHandler.emitTelemetry(auditBuilder.Build(), result, endUser, keyInfo, streamCapture, "messages", txResult, result.InboundBody, responseBody, logCtx)
	*attemptLogged = true
}

func convertToChatBody(req *messagesRequestBody) map[string]any {
	chatBody := map[string]any{
		"model":      req.Model,
		"max_tokens": req.MaxTokens,
		"stream":     req.Stream,
	}

	var messages []any
	if len(req.System) > 0 && string(req.System) != "null" {
		if sys := convertAnthropicSystem(req.System); sys != "" {
			messages = append(messages, map[string]any{"role": "system", "content": sys})
		}
	}

	var rawMessages []json.RawMessage
	if len(req.Messages) > 0 {
		if err := json.Unmarshal(req.Messages, &rawMessages); err == nil {
			for _, raw := range rawMessages {
				var msg map[string]any
				if json.Unmarshal(raw, &msg) == nil {
					for _, converted := range convertAnthropicMessage(msg) {
						messages = append(messages, converted)
					}
				}
			}
		}
	}
	chatBody["messages"] = messages

	if req.Temperature != nil {
		chatBody["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		chatBody["top_p"] = *req.TopP
	}
	if len(req.StopSequences) > 0 && string(req.StopSequences) != "null" {
		var stops []string
		if json.Unmarshal(req.StopSequences, &stops) == nil && len(stops) > 0 {
			chatBody["stop"] = stops
		}
	}

	if len(req.Tools) > 0 && string(req.Tools) != "null" {
		var tools []any
		if json.Unmarshal(req.Tools, &tools) == nil {
			openaiTools := convertAnthropicTools(tools)
			if len(openaiTools) > 0 {
				chatBody["tools"] = openaiTools
			}
		}
	}
	if len(req.ToolChoice) > 0 && string(req.ToolChoice) != "null" {
		chatBody["tool_choice"] = convertAnthropicToolChoice(req.ToolChoice)
	}
	if req.Metadata != nil && req.Metadata.UserID != "" {
		chatBody["user"] = req.Metadata.UserID
	}

	return chatBody
}

// ConvertAnthropicBodyToOpenAI converts an Anthropic Messages-format
// request body to OpenAI chat completions format. Used as a callback
// by the executor when a client speaking the Anthropic protocol
// needs to be routed to an OpenAI-completions upstream candidate.
func ConvertAnthropicBodyToOpenAI(bodyBytes []byte) ([]byte, error) {
	var reqBody messagesRequestBody
	if err := json.Unmarshal(bodyBytes, &reqBody); err != nil {
		return nil, fmt.Errorf("parse anthropic body: %w", err)
	}
	chatBody := convertToChatBody(&reqBody)
	return json.Marshal(chatBody)
}

// convertAnthropicMessage converts one Anthropic Messages message into zero
// or more OpenAI chat messages. It returns a slice because a user message
// carrying parallel tool_result blocks expands into one {"role":"tool"}
// message PER result (R12 候选4).
func convertAnthropicMessage(msg map[string]any) []map[string]any {
	role, _ := msg["role"].(string)
	content := msg["content"]

	switch role {
	case "user", "assistant":
	default:
		return []map[string]any{msg}
	}

	switch c := content.(type) {
	case string:
		return []map[string]any{{"role": role, "content": c}}
	case []any:
		return convertBlockMessage(role, c)
	default:
		return []map[string]any{{"role": role, "content": fmt.Sprint(c)}}
	}
}

// convertBlockMessage converts one Anthropic content-block message into
// OpenAI chat message(s), preserving block order. Each tool_result becomes
// its own {"role":"tool","tool_call_id":...} message — the previous
// implementation returned at the FIRST tool_result, silently dropping every
// parallel tool result and any trailing text (R12 候选4). Non-tool blocks
// accumulate into a single trailing message with the source role.
func convertBlockMessage(role string, blocks []any) []map[string]any {
	out := make([]map[string]any, 0, len(blocks))
	var textParts []string
	var toolCalls []map[string]any
	var passthrough []map[string]any
	var contentParts []any
	var hasNonTextContent bool

	// flushRoleMessage appends the accumulated non-tool content as one
	// message with the source role (assistant tool_calls / user content).
	flushRoleMessage := func() {
		if len(toolCalls) > 0 {
			result := map[string]any{
				"role":       role,
				"tool_calls": toolCalls,
			}
			if hasNonTextContent {
				result["content"] = contentParts
			} else if len(textParts) > 0 {
				result["content"] = strings.Join(textParts, "\n")
			}
			out = append(out, result)
			return
		}
		if hasNonTextContent {
			out = append(out, map[string]any{"role": role, "content": contentParts})
			return
		}
		if len(passthrough) > 0 {
			out = append(out, map[string]any{"role": role, "content": passthrough})
			return
		}
		if len(textParts) > 0 {
			out = append(out, map[string]any{"role": role, "content": strings.Join(textParts, "\n")})
		}
	}

	for _, b := range blocks {
		block, ok := b.(map[string]any)
		if !ok {
			textParts = append(textParts, fmt.Sprint(b))
			continue
		}
		blockType, _ := block["type"].(string)
		switch blockType {
		case "text":
			if text, ok := block["text"].(string); ok && text != "" {
				textParts = append(textParts, text)
				contentParts = append(contentParts, map[string]any{"type": "text", "text": text})
			}
		case "tool_use":
			args := block["input"]
			argsJSON, _ := json.Marshal(args)
			toolCalls = append(toolCalls, map[string]any{
				"id":   block["id"],
				"type": "function",
				"function": map[string]any{
					"name":      block["name"],
					"arguments": string(argsJSON),
				},
			})
		case "tool_result":
			toolUseID, _ := block["tool_use_id"].(string)
			if toolUseID == "" {
				toolUseID, _ = block["id"].(string)
			}
			content := extractBlockText(block["content"])
			out = append(out, map[string]any{
				"role":         "tool",
				"tool_call_id": toolUseID,
				"content":      content,
			})
		case "image":
			source, _ := block["source"].(map[string]any)
			if source != nil {
				if imgPart := convertImageBlock(source); imgPart != nil {
					hasNonTextContent = true
					contentParts = append(contentParts, imgPart)
				}
			}
		default:
			// 2026-07-23 auto-fix (Responses/Anthropic content audit):
			// OpenAI Responses API uses type prefix "input_*" (input_text,
			// input_image, ...) which Anthropic Messages API does not
			// recognise. Without this fallback the block is forwarded
			// verbatim to Claude and silently dropped (prompt_tokens=4 in the
			// record, Claude answered "I don't have any prior context").
			// Auto-normalize the text and image types here so the user
			// instruction actually reaches the model. Attachment types
			// remain passthrough because guessed conversions can lose data.
			if normalized, fromType, ok := normalizeOpenAIResponsesBlock(block); ok {
				recordAutoNormalize("messages", fromType, role)
				applyNormalizedBlock(normalized, &textParts, &contentParts, &hasNonTextContent)
				continue
			}
			passthrough = append(passthrough, block)
			contentParts = append(contentParts, block)
		}
	}
	flushRoleMessage()
	if len(out) == 0 {
		// A message with no recognised content still yields one (empty)
		// message so the chat body keeps a valid turn.
		return []map[string]any{{"role": role, "content": ""}}
	}
	return out
}

// convertAnthropicSystem accepts both Anthropic system shapes — a plain
// string or an array of content blocks (e.g. text blocks with cache_control)
// — and returns the joined plain text for the OpenAI system message.
// R12 候选4: the field was previously declared string, so a block-array
// system hard-failed the whole body unmarshal and the request 400'd.
func convertAnthropicSystem(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []any
	if err := json.Unmarshal(raw, &blocks); err == nil {
		return extractBlockText(blocks)
	}
	return ""
}

func extractBlockText(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok && t != "" {
					parts = append(parts, t)
				} else {
					b, _ := json.Marshal(m)
					parts = append(parts, string(b))
				}
			} else {
				parts = append(parts, fmt.Sprint(item))
			}
		}
		return strings.Join(parts, "\n")
	case nil:
		return ""
	default:
		return fmt.Sprint(c)
	}
}

// normalizeOpenAIResponsesBlock rewrites an OpenAI Responses API content block
// into the schema that Anthropic Messages API understands. Returns
// (block, fromType, ok=false) when the block is already valid Anthropic (or
// unknown but harmless) so the caller can fall back to the original
// passthrough behaviour.
//
// Audit finding (2026-07-23): clients that
// built their payload against the OpenAI Responses API spec
// ({"type":"input_text","text":"..."}) used the gateway's /v1/messages
// endpoint and silently lost every Chinese user instruction. Anthropic sees
// "input_text" as an unknown block type and drops the content, leaving
// prompt_tokens close to zero and eliciting a confusing
// "I don't have any prior context" reply. Auto-rewriting here is the
// cheapest possible fix: no reject, no extra round trip, no log spam —
// the gateway just speaks fluent Anthropic on the user's behalf.
func normalizeOpenAIResponsesBlock(block map[string]any) (blockOut map[string]any, fromType string, ok bool) {
	rawType, _ := block["type"].(string)
	switch rawType {
	case "input_text", "output_text":
		text, _ := block["text"].(string)
		if text == "" {
			return nil, "", false
		}
		return map[string]any{"type": "text", "text": text}, rawType, true
	case "input_image":
		// OpenAI Responses API uses {"type":"input_image","image_url":{...}}
		// (mirroring Chat Completions multimodal blocks). Anthropic expects
		// {"type":"image","source":{"type":"url","url":"..."}}.
		imageURL := extractImageURLField(block["image_url"])
		if imageURL == nil {
			return nil, "", false
		}
		return map[string]any{"type": "image", "source": imageURL}, "input_image", true
	case "image_url":
		// Chat Completions style (clients that pass raw chat payloads
		// through /v1/messages by mistake). Same normalisation target.
		imageURL := extractImageURLField(block["image_url"])
		if imageURL == nil {
			return nil, "", false
		}
		return map[string]any{"type": "image", "source": imageURL}, "image_url", true
	case "input_audio":
		// Anthropic has no equivalent input-audio block. Keep the original
		// block so audio bytes and metadata are not destroyed by a guessed
		// text conversion; the caller's passthrough path will retain it.
		return nil, "", false
	case "input_file", "file":
		// File blocks require attachment-specific conversion. Preserve the
		// original block until that converter is available instead of
		// replacing file content with a lossy filename placeholder.
		return nil, "", false
	}
	return nil, "", false
}

// extractImageURLField reshapes either a Chat Completions image_url object
// ({"url": "..."}) or a Responses input_image image_url string into the
// Anthropic {"type":"url","url":"..."} source shape.
func extractImageURLField(raw any) map[string]any {
	switch v := raw.(type) {
	case string:
		if v == "" {
			return nil
		}
		return map[string]any{"type": "url", "url": v}
	case map[string]any:
		if u, ok := v["url"].(string); ok && u != "" {
			if mediaType, data, ok := parseBridgeImageDataURI(u); ok {
				return map[string]any{
					"type":       "base64",
					"media_type": mediaType,
					"data":       data,
				}
			}
			return map[string]any{"type": "url", "url": u}
		}
	}
	return nil
}

// applyNormalizedBlock folds a normalised block back into the running
// textParts / contentParts accumulators so the surrounding convertBlockMessage
// logic stays unaware of the rewrite.
func applyNormalizedBlock(block map[string]any, textParts *[]string, contentParts *[]any, hasNonTextContent *bool) {
	t, _ := block["type"].(string)
	switch t {
	case "text":
		if text, ok := block["text"].(string); ok && text != "" {
			*textParts = append(*textParts, text)
			*contentParts = append(*contentParts, map[string]any{"type": "text", "text": text})
		}
	case "image":
		*hasNonTextContent = true
		*contentParts = append(*contentParts, block)
	}
}

type autoNormalizeCount struct {
	total atomic.Int64
}

var autoNormalizeCounters sync.Map

// recordAutoNormalize emits at most one warning per 1000 rewrites for each
// source/type/role tuple. The counters are process-local observability state;
// request processing is never blocked by logging.
func recordAutoNormalize(source, fromType, role string) {
	key := source + "|" + fromType + "|" + role
	counter, _ := autoNormalizeCounters.LoadOrStore(key, &autoNormalizeCount{})
	n := counter.(*autoNormalizeCount).total.Add(1)
	if n != 1 && n%1000 != 0 {
		return
	}
	slog.Warn("content_block_auto_normalized",
		"source", source,
		"from_type", fromType,
		"role", role,
		"process_total", n,
		"action", "rewrote client OpenAI Responses content block to Anthropic schema")
}

func convertImageBlock(source map[string]any) map[string]any {
	srcType, _ := source["type"].(string)
	switch srcType {
	case "base64":
		mediaType, _ := source["media_type"].(string)
		if mediaType == "" {
			mediaType = "image/png"
		}
		data, _ := source["data"].(string)
		url := fmt.Sprintf("data:%s;base64,%s", mediaType, data)
		return map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": url},
		}
	case "url":
		url, _ := source["url"].(string)
		return map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": url},
		}
	}
	return nil
}

func convertAnthropicTools(tools []any) []map[string]any {
	var result []map[string]any
	for _, t := range tools {
		tool, ok := t.(map[string]any)
		if !ok {
			continue
		}
		fn := map[string]any{"name": tool["name"]}
		if desc, ok := tool["description"].(string); ok && desc != "" {
			fn["description"] = desc
		}
		if schema, ok := tool["input_schema"]; ok {
			fn["parameters"] = schema
		}
		result = append(result, map[string]any{
			"type":     "function",
			"function": fn,
		})
	}
	return result
}

func convertAnthropicToolChoice(raw json.RawMessage) any {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	switch tc := v.(type) {
	case string:
		return tc
	case map[string]any:
		typ, _ := tc["type"].(string)
		switch typ {
		case "auto":
			return "auto"
		case "any":
			return "required"
		case "none":
			return "none"
		case "tool":
			name, _ := tc["name"].(string)
			return map[string]any{
				"type":     "function",
				"function": map[string]any{"name": name},
			}
		}
	}
	return v
}

func (h *MessagesHandler) writeNonStreamResponse(w http.ResponseWriter, body []byte, clientModel, requestID string, inputEstimate int, opts ...nativeResponseInterception) []byte {
	if len(body) == 0 {
		writeAnthropicError(w, http.StatusInternalServerError, "api_error", "Failed to read upstream response")
		return nil
	}

	// 2026-09-21 usage-zero 专项观测(env 门控, 默认关闭): 上游 body 进 handler
	// 时的形态与 usage 有无, 用于定位"上游有 usage、客户端收 0"的丢失点。
	if os.Getenv("LLM_GATEWAY_DEBUG_MESSAGES_BODY") == "true" {
		head := body
		if len(head) > 240 {
			head = head[:240]
		}
		slog.Info("debug: messages non-stream upstream body at handler",
			"request_id", requestID,
			"bytes", len(body),
			"has_usage", bytes.Contains(body, []byte(`"usage"`)),
			"head", string(head))
	}

	format, empty := classifyNonStreamUpstreamResponse(body)
	if empty {
		writeAnthropicError(w, http.StatusBadGateway, "api_error", "模型未返回任何内容")
		return nil
	}

	anthropicBody := body
	if format != nonStreamResponseAnthropic {
		anthropicBody = convertChatResponseToAnthropic(body, clientModel, requestID)
	}

	// 2026-09-21: usage-zero 兜底。流式路径自审计 R3 #2 起用请求体估算填充
	// message_start.usage.input_tokens;非流式路径此前没有等价兜底,一旦上游
	// usage 在管线中丢失,Claude Code 拿到恒 0 的 input_tokens 会系统性低估
	// 上下文,压缩过晚直至溢出。这里与流式同源同值(executors 估算器),
	// 仅在 input_tokens 缺失/为 0 且估算非 0 时补(R51 放宽: 不再要求
	// output_tokens 也为 0; usage 键整体缺失时构造对象), 真实上报永不覆盖。
	if inputEstimate > 0 {
		anthropicBody = patchAnthropicUsageInput(anthropicBody, inputEstimate)
	}

	var opt nativeResponseInterception
	if len(opts) > 0 {
		opt = opts[0]
	}
	// 2026-09-29: wire 收紧 / 真实合规 hook 由 chain 走（非流式 + 流式共用）。
	// TestNativeHandlersApplyRealOutputComplianceBeforeNonStreamWrite
	// 验证 chain 不绕过（原生 Handler 拥有最终写入权）。
	if h.chatHandler != nil && h.chatHandler.responseInterceptor != nil {
		if opt.ctx == nil {
			opt.ctx = context.Background()
		}
		if opt.request.ClientProtocol == "" {
			opt.request.ClientProtocol = "anthropic-messages"
		}
		if opt.request.ResponseBody == nil {
			opt.request.ResponseBody = anthropicBody
		}
		// R25-U3 (2026-09-30 round 27, ruling): on interceptor ERROR the
		// original body passes through (fail-open). This mirrors the chat
		// path and processBody's documented rationale — a transient infra
		// failure (policy DB down) must not kill all traffic. The stream
		// path stays fail-closed because mid-stream bytes already left and
		// cannot be recalled; the asymmetry is deliberate.
		if modified, blocked, interceptResult, err := interceptNativeResponseBody(h.chatHandler.kernelResponseInterceptor(), &opt, anthropicBody); err == nil && !blocked && modified != nil {
			anthropicBody = modified
		} else if blocked {
			// R25-V (2026-09-30 round 30): the blocked provider body must be
			// reflected in the audit trail — a success row (or no row) hides
			// that output governance rejected this response. Emit a failure
			// row attributed to the chosen provider/credential before the
			// terminal error write; the provider body itself never persists.
			if opt.failureEmit != nil {
				opt.failureEmit()
			}
			// 2026-10-28 拦截审核轮：带规则/原因/审核单（此前只有一句 message）。
			rule, reason, field, digest := policyBlockMetadataFrom(interceptResult)
			reviewID := registerPolicyBlockReview(PolicyBlockReviewInput{
				TenantID:     opt.request.TenantID,
				ClientType:   opt.request.ClientType,
				RequestID:    requestID,
				Rule:         rule,
				Reason:       reason,
				Field:        field,
				Digest:       digest,
				Evidence:     policyBlockEvidenceFromMetadata(interceptResult),
				EvidenceKind: policyBlockEvidenceKind(rule),
			})
			writeAnthropicError(w, http.StatusForbidden, "output_policy_blocked",
				policyBlockClientMessage(rule, reason, field, requestID, reviewID),
				policyBlockErrorExtras(rule, reason, field, digest, requestID, reviewID))
			return nil
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", requestID)
	if opt.routedModel != "" {
		w.Header().Set(routedmodel.Header, opt.routedModel)
	}
	w.WriteHeader(http.StatusOK)
	//nolint:errcheck // HTTP write error non-recoverable
	w.Write(anthropicBody)
	return anthropicBody
}

// patchAnthropicUsageInput 把缺失或为 0 的 usage.input_tokens 替换为请求体
// 估算值。body 非 Anthropic 消息形状、usage 无法解析时原样返回; input_tokens
// 已非 0(上游真实上报, 计费路径)时绝不覆盖——无论 output_tokens 是否为 0,
// 只看 input; 上游响应完全没有 usage 键(或为 null)时构造一个仅含估算
// input 的 usage 对象。重marshal 失败也原样返回(兜底路径永不劣化主路径)。
func patchAnthropicUsageInput(body []byte, inputEstimate int) []byte {
	var resp map[string]json.RawMessage
	if err := json.Unmarshal(body, &resp); err != nil {
		return body
	}
	usage := map[string]any{}
	if usageRaw, ok := resp["usage"]; ok {
		if err := json.Unmarshal(usageRaw, &usage); err != nil {
			return body
		}
		if usage == nil { // "usage": null — treat as absent
			usage = map[string]any{}
		}
	}
	if in, _ := usage["input_tokens"].(float64); in != 0 {
		return body
	}
	usage["input_tokens"] = inputEstimate
	if _, ok := usage["output_tokens"]; !ok {
		// Constructed-from-scratch usage keeps the Anthropic shape.
		usage["output_tokens"] = 0
	}
	patched, err := json.Marshal(usage)
	if err != nil {
		return body
	}
	resp["usage"] = patched
	out2, err := json.Marshal(resp)
	if err != nil {
		return body
	}
	return out2
}

func convertChatResponseToAnthropic(body []byte, clientModel, requestID string) []byte {
	var chatResp map[string]json.RawMessage
	if err := json.Unmarshal(body, &chatResp); err != nil {
		return body
	}

	var choices []map[string]any
	if raw, ok := chatResp["choices"]; ok {
		//nolint:errcheck // test parse, non-critical
		json.Unmarshal(raw, &choices)
	}

	finishReason := "stop"
	textContent := ""
	reasoningContent := ""
	var toolCalls []map[string]any

	if len(choices) > 0 {
		choice := choices[0]
		if fr, ok := choice["finish_reason"].(string); ok {
			finishReason = mapAnthropicStopReason(fr)
		}
		if msg, ok := choice["message"].(map[string]any); ok {
			if rc, ok := msg["reasoning_content"].(string); ok {
				reasoningContent = rc
			}
			if c, ok := msg["content"].(string); ok {
				textContent = c
			}
			if tc, ok := msg["tool_calls"].([]any); ok {
				for _, call := range tc {
					if cm, ok := call.(map[string]any); ok {
						fn, _ := cm["function"].(map[string]any)
						argsStr, _ := fn["arguments"].(string)
						var args any
						if json.Unmarshal([]byte(argsStr), &args) != nil {
							args = map[string]any{}
						}
						toolCalls = append(toolCalls, map[string]any{
							"type":  "tool_use",
							"id":    cm["id"],
							"name":  fn["name"],
							"input": args,
						})
					}
				}
			}
		}
	}

	contentBlocks := []map[string]any{}
	// Phase 2: OpenAI `reasoning_content` field → independent thinking block.
	// Phase 4 (non-stream variant): if the upstream packed reasoning
	// into the `content` field as `<think>...</think>` (typical of
	// minimax OpenAI), split it here so SDK clients see the trace
	// separately from the visible answer.
	if reasoningContent != "" {
		contentBlocks = append(contentBlocks, map[string]any{
			"type":     "thinking",
			"thinking": reasoningContent,
		})
	} else if think, rest, ok := textsplit.SplitLeadingThink(textContent); ok {
		contentBlocks = append(contentBlocks, map[string]any{
			"type":     "thinking",
			"thinking": think,
		})
		textContent = rest
	}
	if textContent != "" {
		contentBlocks = append(contentBlocks, map[string]any{
			"type": "text",
			"text": textContent,
		})
	}
	contentBlocks = append(contentBlocks, toolCalls...)
	if len(contentBlocks) == 0 {
		contentBlocks = append(contentBlocks, map[string]any{"type": "text", "text": ""})
	}

	inputTokens := 0
	outputTokens := 0
	if raw, ok := chatResp["usage"]; ok {
		var usage map[string]any
		if json.Unmarshal(raw, &usage) == nil {
			if v, ok := usage["prompt_tokens"].(float64); ok {
				inputTokens = int(v)
			}
			if v, ok := usage["completion_tokens"].(float64); ok {
				outputTokens = int(v)
			}
		}
	}

	msgID := "msg_" + requestID
	if len(requestID) > 24 {
		msgID = "msg_" + requestID[:24]
	}

	resp := map[string]any{
		"id":            msgID,
		"type":          "message",
		"role":          "assistant",
		"content":       contentBlocks,
		"model":         clientModel,
		"stop_reason":   finishReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":  inputTokens,
			"output_tokens": outputTokens,
		},
	}

	result, err := json.Marshal(resp)
	if err != nil {
		return body
	}
	return result
}

func mapAnthropicStopReason(finishReason string) string {
	switch strings.ToLower(finishReason) {
	case "stop", "end_turn":
		return "end_turn"
	case "tool_calls", "function_call":
		return "tool_use"
	case "length", "max_tokens":
		return "max_tokens"
	case "content_filter":
		return "refusal"
	default:
		return "end_turn"
	}
}

func writeAnthropicStreamError(w http.ResponseWriter, errType, message string, extras ...map[string]any) {
	errObj := map[string]any{"type": errType, "message": message}
	// 2026-11-28：与 writeAnthropicError 同款 extras——流已预热时响应头到不了
	// 线上，retryable / retry_after 只能随流内错误帧带给客户端。不传 ⇒ 形状不变。
	for _, extra := range extras {
		for k, v := range extra {
			if v == nil || v == "" {
				continue
			}
			errObj[k] = v
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"type":  "error",
		"error": errObj,
	})
	_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", payload)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func writeAnthropicError(w http.ResponseWriter, statusCode int, errType, message string, extras ...map[string]any) {
	errObj := map[string]any{"type": errType, "message": message}
	// 2026-10-28 拦截审核轮：extras 把策略拦截的旁键（rule/reason/field/
	// digest/request_id/review）并入 error 对象；非拦截调用点不传，形状不变。
	for _, extra := range extras {
		for k, v := range extra {
			if v == nil || v == "" {
				continue
			}
			errObj[k] = v
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	//nolint:errcheck // HTTP write error non-recoverable
	json.NewEncoder(w).Encode(map[string]any{
		"type":  "error",
		"error": errObj,
	})
}

// extractEndUser is the /v1/messages (Anthropic Messages) end-user
// resolver. Delegates to the streaming-package-wide helper so the
// priority chain (parsed body user → X-End-User-Id → body sniff →
// "anonymous") is identical across chat-completions, anthropic
// messages, and openai responses handlers. 2026-08-06: previously this
// function only checked X-End-User-Id and skipped the body entirely,
// which is why Anthropic Messages requests on platforms that don't
// set X-End-User-Id always showed end_user_id="anonymous" (or NULL
// on the failure-path).
// 2026-08-06 audit cleanup: extractEndUser removed. Both /v1/messages
// and /v1/responses now call resolveEndUser directly with the captured
// body bytes, so the wrapper serves no callers. The function was
// previously a thin alias that only consulted X-End-User-Id (see
// extractEndUserFromBody + resolveEndUser in handler.go for the
// unified priority chain: bodyUser → X-End-User-Id → body sniff →
// "anonymous").

func tenant(ki *authentication.KeyInfo) string {
	if ki != nil {
		return ki.TenantID
	}
	return "default"
}

func appID(ki *authentication.KeyInfo) *int {
	if ki != nil {
		return &ki.ApplicationID
	}
	return nil
}

func apiKeyIDPtr(ki *authentication.KeyInfo) *int {
	if ki != nil {
		return &ki.ID
	}
	return nil
}

// buildRouteStickyKey produces the client-scoped sticky key consumed
// by the executor (StickyKey on ExecParams) and the credentialfpslot
// Manager (holder = "the fingerprint owning this slot").
//
// 2026-06-24: signature tightened. The previous version took
// sessionID, endUser, fpSeed, clientModel, normalised the model,
// then passed it through. None of those are part of the fingerprint
// (see BuildClientStickyKey comment for the rationale); keeping them
// out of the signature prevents accidental re-introduction.
//
// Same client (tenant+app+key+profile) → same fingerprint slot,
// across sessions, devices, and model variants. Model-name drift
// (casing, -v2 / -preview suffixes) is no longer a problem because
// model is not in the key at all.
func buildRouteStickyKey(tenantID string, appID, apiKeyID *int, clientProfile string) string {
	return executors.BuildClientStickyKey(tenantID, appID, apiKeyID, clientProfile)
}
