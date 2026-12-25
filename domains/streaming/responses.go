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
	"sort"
	"strconv"
	"strings"
	"sync"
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
	"github.com/kaixuan/llm-gateway-go/middleware"
	"github.com/kaixuan/llm-gateway-go/modelname"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
	"github.com/kaixuan/llm-gateway-go/resolve"
	"github.com/kaixuan/llm-gateway-go/security/sanitize" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
)

type responsesRequestBody struct {
	Model           string                     `json:"model"`
	Input           json.RawMessage            `json:"input"`
	Instructions    string                     `json:"instructions,omitempty"`
	MaxOutputTokens *int                       `json:"max_output_tokens,omitempty"`
	Stream          bool                       `json:"stream"`
	Temperature     *float64                   `json:"temperature,omitempty"`
	TopP            *float64                   `json:"top_p,omitempty"`
	Extra           map[string]json.RawMessage `json:"-"`
}

// responsesHasTools reports whether the request body declared a `tools`
// array (either in the top-level Extra map, or as part of an input
// item). Used to set ExecParams.ToolsRequested so the executor and
// streaming bridges know the client actually asked for tool calls.
func responsesHasTools(req *responsesRequestBody) bool {
	if req == nil {
		return false
	}
	if raw, ok := req.Extra["tools"]; ok && len(raw) > 0 && string(raw) != "null" {
		return true
	}
	if len(req.Input) == 0 {
		return false
	}
	var probe any
	if err := json.Unmarshal(req.Input, &probe); err != nil {
		return false
	}
	switch typed := probe.(type) {
	case []any:
		for _, item := range typed {
			if m, ok := item.(map[string]any); ok {
				if _, has := m["tools"]; has {
					return true
				}
			}
		}
	case map[string]any:
		if _, has := typed["tools"]; has {
			return true
		}
	}
	return false
}

func (r *responsesRequestBody) UnmarshalJSON(data []byte) error {
	type alias responsesRequestBody
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	delete(raw, "model")
	delete(raw, "input")
	delete(raw, "instructions")
	delete(raw, "max_output_tokens")
	delete(raw, "stream")
	delete(raw, "temperature")
	delete(raw, "top_p")
	*r = responsesRequestBody(decoded)
	r.Extra = raw
	return nil
}

type ResponsesHandler struct {
	chatHandler *ChatHandler
}

func NewResponsesHandler(ch *ChatHandler) *ResponsesHandler {
	return &ResponsesHandler{chatHandler: ch}
}

func (h *ResponsesHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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

func (h *ResponsesHandler) serveHTTPInner(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()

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
			slog.Warn("request_logger: responses early CreateInitial failed", "request_id", requestID, "error", err)
		}
	}
	defer func() {
		// Ensure the safety-net logger always sees a non-empty
		// gw_session_id, even for pre-body-parse failures. Idempotent.
		applyProvisionalGatewaySessionHeader(r, provisionalSessionID)
		if rec := recover(); rec != nil {
			slog.Error("responses handler panic", "panic", rec, "request_id", requestID)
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
				writeResponsesError(w, http.StatusInternalServerError, "internal server error", "api_error", "internal_panic")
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
		// ★ 2026-11-24（模型归属审计）：本出口此前**完全没碰 body** ⇒
		// client_model 恒为 "" ⇒ 该行在模型榜上不可归因。chat 面与
		// messages 面在同一位置都有 captureAttemptBody，只有 responses 面
		// 漏了 ⇒ 三个协议面行为不一致。补上，与另两面同款。
		captureAttemptBody(r, &attemptRequestBody, &attemptClientModel)
		if attemptClientModel == "" {
			attemptClientModel = modelattr.UnknownPlaceholder
		}
		writeResponsesError(w, http.StatusMethodNotAllowed, "Method not allowed", "invalid_request", "method_not_allowed")
		return
	}

	// A capture failure leaves attemptRequestBody holding a truncated prompt
	// that is still forwarded upstream, so it must not be swallowed.
	if err := ensureRequestBodyBuffered(r, &attemptRequestBody, &attemptClientModel); err != nil {
		h.chatHandler.recordDataLoss(r.Context(), AnomalyRequestBodyTruncated, string(SeverityHigh), requestID,
			"responses: request body capture failed: "+err.Error(),
			map[string]any{"captured_bytes": len(attemptRequestBody), "path": r.URL.Path})
	}

	var keyInfo *authentication.KeyInfo
	if h.chatHandler.keyVerifier != nil && h.chatHandler.keyVerifier.Enabled() {
		rawKey := extractBearerToken(r)
		if rawKey == "" {
			attemptErrCode = "missing_key"
			attemptErrMsg = "missing api key"
			captureAttemptBody(r, &attemptRequestBody, &attemptClientModel)
			writeResponsesError(w, http.StatusUnauthorized, "Missing API key", "authentication_error", "missing_key")
			return
		}
		ki, verifyErr := verifyRequestKey(r, h.chatHandler.keyVerifier, rawKey)
		if verifyErr != nil {
			if _, ok := verifyErr.(*authentication.InvalidKeyError); ok {
				attemptErrCode = "invalid_key"
				attemptErrMsg = "invalid or expired api key"
				captureAttemptBody(r, &attemptRequestBody, &attemptClientModel)
				writeResponsesError(w, http.StatusUnauthorized, "Invalid or expired API key", "authentication_error", "invalid_key")
				return
			}
			attemptErrCode = "auth_unavailable"
			attemptErrMsg = "authentication service temporarily unavailable"
			captureAttemptBody(r, &attemptRequestBody, &attemptClientModel)
			slog.Warn("responses: key verification RPC failed", "error", verifyErr)
			writeResponsesError(w, http.StatusServiceUnavailable, "Authentication service temporarily unavailable", "api_error", "auth_unavailable")
			return
		}
		keyInfo = ki
		attemptKeyInfo = ki
		// 2026-10-29 identification round: the main flow never called SetKey
		// (only the rate-limit branch did) ⇒ refreshMeta/fillAttemptMeta never
		// ran ⇒ the whole client-perception block (agent_name / client_ip /
		// client_protocol / fingerprint_raw) was persisted empty on
		// request_context_attrs — 211 measured: the /v1/responses family
		// (ZCode CLI, key huangxt-coding) carried the user-visible ZCode
		// self-identification in its system prompt yet landed with an empty
		// agent_name on every row. Same wiring order as the chat path
		// (SetKey after auth → Body → EnsureCaptured after body read).
		logCtx.SetKey(ki)
		h.chatHandler.enrichAuthenticatedRequestWAL(r.Context(), requestID, ki.TenantID, provisionalSessionID)
		bindRequestJourney(r, ki.TenantID, attemptClientModel)
		// SP-02: state machine — auth succeeded.
		rt.Emit(state.EventAuthed)

		// ── 租户月度预算闸（938 enforcement_mode，迁移 996）────────────
		//	★ 2026-11-22 审计轮修正（P0）：/v1/responses 面**同样产生
		//	MaaS 花费**，但原先**不经过**租户级预算闸（闸只落在 chat 面）
		//	⇒ hard 模式可被整面绕过。
		//	⇒ 与 chat 面共用同一个闸（domains/streaming/handler.go
		//	enforceTenantMonthlyBudget）。
		if !tenantBillingExempt(r.Context(), keyInfo) && !h.chatHandler.enforceTenantMonthlyBudget(r.Context(), w, keyInfo, requestID, func(errCode, errMsg string, clientStatus int) {
			attemptErrCode = errCode
			attemptErrMsg = errMsg
		}, func(w http.ResponseWriter, status int, reqID, errType, errMsg, errCode string) {
			// 本面拒绝一律 writeResponsesError（responses.go:1861 起）；429 的
			// errType 用本面 429 惯例 rate_limit_exceeded（responses.go:491），
			// code 保留 tenant_budget_* 可区分性；503 用 server_error。
			respType := errType
			if status == http.StatusTooManyRequests {
				respType = "rate_limit_exceeded"
			}
			writeResponsesError(w, status, errMsg, respType, errCode)
		}) {
			return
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
		slog.Warn("responses request body read failed",
			"request_id", requestID,
			"error", err,
			"content_length", r.ContentLength,
			"partial_bytes", len(bodyBytes),
			"client_model", attemptClientModel,
		)
		writeResponsesError(w, http.StatusBadRequest, "Failed to read request body", "invalid_request", "body_read_error")
		return
	}
	if len(bodyBytes) > 0 {
		attemptRequestBody = bodyBytes
	}
	// 2026-10-29 identification round: mirror the chat path's
	// EnsureCaptured — extract the system prompt from the buffered body
	// and run the shared identification chain (UA tokens → body marker →
	// system-prompt self-identification). readRequestBodyRestore above
	// restored r.Body, and pre-setting logCtx.Body keeps EnsureCaptured
	// from re-reading it; without this the agent fallback never saw the
	// body, so clients that only self-identify in the prompt (ZCode /
	// MiniMax Code "You are Mavis…") landed as empty agent_name.
	logCtx.Body = bodyBytes
	logCtx.EnsureCaptured()
	// ★ 2026-10-29 audit: EnsureCaptured's ensureRequestBodyBuffered returns
	// early when c.Body is already filled ⇒ c.ClientModel stays empty on this
	// path (the chat path gets it from the same call). client_model on the
	// main log row therefore showed blank for /v1/responses traffic. The
	// bytes are in hand, so fill it here — same "<unknown>" fallback the chat
	// path applies (a body with no "model" field must be distinguishable
	// from an absent body).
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
	// ── 组织/用户级余额预检（三级配额制，2026-11-27）──────────────────
	//	body 读入后（预估成本 FromBody 同款）；豁免与租户级预算闸同源
	//	（default 租户 + 内部 key 自判 + platform 豁免）。任一级 block ⇒ 402。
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
				slog.Warn("tiered balance precheck failed on responses surface, allowing (fail-open)",
					"request_id", requestID, "owner_user", owner, "error", err)
			} else if blocked != nil && !blocked.Allow {
				slog.Warn("tiered balance precheck rejected responses request",
					"request_id", requestID, "owner_user", owner, "reason", blocked.Reason)
				failure := describeBalanceRejection(blocked)
				logCtx.SetError(failure.code, failure.message)
				logCtx.EmitFailure(failure.code, failure.message, nil, nil)
				*attemptLogged = true
				writeResponsesError(w, failure.status, failure.message, failure.kind, failure.code)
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
				slog.Warn("billing engine gate rejected responses request",
					"request_id", requestID, "tenant_id", keyInfo.TenantID,
					"billing_mode", string(verdict.Mode), "reason", verdict.Reason)
				logCtx.SetError("billing_insufficient_balance", verdict.Reason)
				logCtx.EmitFailure("billing_insufficient_balance", verdict.Reason, nil, nil)
				*attemptLogged = true
				writeResponsesError(w, http.StatusPaymentRequired, verdict.Reason, "insufficient_quota", "billing_insufficient_balance")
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
					slog.Warn("team monthly budget exceeded, blocking responses",
						"request_id", requestID, "team_id", verdict.TeamID)
					logCtx.SetError("team_budget_exceeded", "team monthly budget exceeded")
					logCtx.EmitFailure("team_budget_exceeded", "team monthly budget exceeded", nil, nil)
					*attemptLogged = true
					writeResponsesError(w, http.StatusTooManyRequests, "Team monthly budget exceeded", "rate_limit_exceeded", "team_budget_exceeded")
					return
				} else {
					slog.Warn("team monthly budget exceeded (warn mode, allowing)",
						"request_id", requestID, "team_id", verdict.TeamID)
				}
			}
		}
	}
	// N21-3（2026-09-30）：/v1/responses 入口此前零附件提取——含媒体轮次的
	// attachments 列恒空。与 messages lane 同构：body 读取后即刻提取，
	// strict 模式（显式 opt-in）下存储失败 503，默认 lenient 仅记录。
	if h.chatHandler.attachmentExtractor != nil {
		extractResult := h.chatHandler.attachmentExtractor.ExtractFromResponsesBody(requestID, bodyBytes)
		if applyAttachmentResult(logCtx, extractResult) && attachmentStrictMode() {
			attemptErrCode = "attachment_store_failed"
			attemptErrMsg = "attachment storage failed"
			logCtx.SetError(attemptErrCode, attemptErrMsg)
			logCtx.EmitFailure(attemptErrCode, attemptErrMsg, nil, nil)
			*attemptLogged = true
			writeResponsesError(w, http.StatusServiceUnavailable, "Attachment storage failed", "api_error", "attachment_store_failed")
			return
		}
	}
	if len(bodyBytes) > maxBodySize {
		attemptErrCode = "body_too_large"
		attemptErrMsg = "request body exceeds 100 MB limit"
		// ★ 2026-11-24（模型归属审计）：body 已在手上（超限，但前 maxBodySize
		// 字节可读）⇒ 摘出 model，避免这一行在模型榜上不可归因。
		// 与 chat 面（handler.go body_too_large 出口）同款。
		if attemptClientModel == "" {
			attemptClientModel = extractModelFromBody(bodyBytes[:maxBodySize])
		}
		if attemptClientModel == "" {
			attemptClientModel = modelattr.UnknownPlaceholder
		}
		writeResponsesError(w, http.StatusRequestEntityTooLarge, "request body exceeds 100 MB limit", "invalid_request", "body_too_large")
		return
	}
	// ── Gateway prompt admission preflight ───────────────────────────────────
	// Provider-aware compression runs later after candidate resolution.
	if pb, applied, pbEst := preflightCompress(bodyBytes, "openai-responses"); applied {
		_ = pbEst
		bodyBytes = pb
	}
	// ── Prompt budget guard (2026-08-24, 245 memcg OOM) ──────────────────
	// 拒绝发生在 JSON 解析 / 上游转发之前；见 request_meta.go 注释。
	if estTokens, over := promptBudgetExceeded(bodyBytes); over {
		attemptErrCode = "prompt_too_large"
		attemptErrMsg = fmt.Sprintf("prompt exceeds gateway budget: estimated %d tokens > %d limit", estTokens, promptBudgetLimit())
		// ★ 2026-11-24（模型归属审计）：body 已在手上 ⇒ 摘出 model。
		// 与 chat 面（handler.go prompt_too_large 出口）同款。
		if attemptClientModel == "" {
			attemptClientModel = extractModelFromBody(bodyBytes)
		}
		if attemptClientModel == "" {
			attemptClientModel = modelattr.UnknownPlaceholder
		}
		writeResponsesError(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("Prompt exceeds gateway budget (estimated %d tokens > %d limit)", estTokens, promptBudgetLimit()),
			"invalid_request", "prompt_too_large")
		return
	}

	var reqBody responsesRequestBody
	if err := json.Unmarshal(bodyBytes, &reqBody); err != nil {
		attemptErrCode = "json_parse_error"
		attemptErrMsg = "invalid JSON in request body"
		// ★ 2026-11-24（模型归属审计）：body 已在手上 ⇒ 即便 JSON 非法，
		// 也尽力摘出 model（extractModelFromBody 对截断/非法 JSON 有
		// loose 兜底）。与 chat 面（handler.go json_parse_error 出口）同款。
		if attemptClientModel == "" {
			attemptClientModel = extractModelFromBody(bodyBytes)
		}
		if attemptClientModel == "" {
			attemptClientModel = modelattr.UnknownPlaceholder
		}
		writeResponsesError(w, http.StatusBadRequest, "Invalid JSON in request body", "invalid_request", "json_parse_error")
		return
	}
	if reqBody.Model == "" {
		attemptErrCode = "missing_model"
		attemptErrMsg = "model is required"
		attemptClientModel = modelattr.UnknownPlaceholder
		writeResponsesError(w, http.StatusBadRequest, "model is required", "invalid_request", "missing_model")
		return
	}

	attemptClientModel = reqBody.Model
	requestedModel := reqBody.Model
	if requestedModel != autoRequestMagic {
		logCtx.captureSpecifiedWorkType(h.chatHandler.decider, r, func() string {
			return extractSignalsForResponses(&reqBody, bodyBytes).LastUserPrompt
		})
	}

	// model=auto: classify + rewrite before CanonicalizeClientModel.
	//
	// 2026-09-29 X-Gw-Test-Mode (see auto_route.go) overrides the auto path
	// for authorised callers. mock / auto-only short-circuit with a
	// synthetic Responses-format body after the auto decision lands;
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
		newBody, wire, shouldFail := h.maybeResolveAutoForResponses(&reqBody, bodyBytes, r, apiKeyID)
		if shouldFail {
			attemptErrCode = "auto_route_decider_failed"
			attemptErrMsg = "auto-route temporarily unavailable; pass an explicit model name and retry"
			writeResponsesError(w, http.StatusBadGateway,
				"auto-route temporarily unavailable; pass an explicit model name and retry",
				"server_error", "auto_route_decider_failed")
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

		// 2026-09-29 X-Gw-Test-Mode mock short-circuit: mirror the chat
		// path — write a synthetic Responses body and stop. The chosen
		// post-decider model is the one the test runner verifies against.
		//
		// recordMockRequestLog (not a bare *attemptLogged = true) so the
		// request still produces its one _request_logs row.
		if testMode.IsMockMode() {
			chosen := modelname.CanonicalizeClientModel(ApplyAliasPrefix(reqBody.Model))
			h.chatHandler.recordMockRequestLog(logCtx, testMode, chosen, keyInfo)
			*attemptLogged = true
			writeMockResponsesResponse(w, testMode, requestID, chosen, reqBody.Stream)
			return
		}
	}

	// 2026-11-12（审计第二轮批 5）：/v1/responses 入站迁移 IR 主路径。
	// 此前此处把手写 convertResponsesToChatBody 的产物作为 ExecParams.BodyBytes
	// 喂给 executor（按 openai-chat 解析）—— Responses 专有顶层参数在转换中
	// 被静默丢弃。迁移后 BodyBytes 直接送 responses 原文，由 executor 按客户端
	// 协议分派 ir.ParseResponses；手写转换退役为 IR 断路器应急回退
	//（Executor.ResponsesToChat，main.go 装配）。
	responsesBodyBytes := append([]byte(nil), bodyBytes...)

	// 2026-07-14: lowercase at the wire boundary.
	clientModel := modelname.CanonicalizeClientModel(ApplyAliasPrefix(reqBody.Model))
	resolveRequestJourney(r, tenant(keyInfo), requestedModel, clientModel)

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
			writeResponsesError(w, http.StatusForbidden,
				fmt.Sprintf("Model '%s' is not available for your account", canonical),
				"permission_error", "model_forbidden")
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
			writeResponsesError(w, http.StatusTooManyRequests, "Rate limit exceeded", "rate_limit_exceeded", "rate_limit_exceeded")
			return
		}
	}

	// ── Session resolution (2026-06-29) ────────────────────────────
	// Priority: body > header > Redis Get > CreateV2 > provisional.
	sessionID := extractSessionIDFromRequest(r, bodyBytes)
	var sessionInfo *session.Session
	if sessionID == "" {
		assignment, assignErr := h.chatHandler.assignGatewaySession(r.Context(), bodyBytes, r, keyInfo, sessionID, sessionInfo, clientProfileFromKey(keyInfo))
		if assignErr != nil {
			attemptErrCode = "session_assignment_failed"
			attemptErrMsg = "failed to assign gateway session id"
			applyProvisionalGatewaySessionHeader(r, provisionalSessionID)
			h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, "",
				nil, nil, attemptErrCode, attemptErrMsg, int(time.Since(startTime).Milliseconds()), bodyBytes, keyInfo, r)
			*attemptLogged = true
			writeResponsesError(w, http.StatusInternalServerError, "failed to assign session id", "internal_error", "session_assignment_failed")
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
			writeResponsesError(w, http.StatusForbidden, "session not owned by this api key", "invalid_request_error", "session_forbidden")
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
			writeResponsesError(w, http.StatusServiceUnavailable, "session store unavailable", "server_error", "session_unavailable")
			return
		}
	}
	if sessionID == "" {
		sessionID = provisionalSessionID
	}
	r = applyResolvedGatewaySession(r, sessionID, sessionInfo)

	// ── 会话无进展循环守卫（2026-11-28，session_loop_guard.go）────────
	// 与 chat/messages 两面同型：session id 终定之后、任何上游工作之前。
	// 拒绝走 Responses 信封（429）＋ EmitRateLimited。internal key 豁免。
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
			writeResponsesError(w, http.StatusTooManyRequests, lgMsg, lgCode, lgCode)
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
			slog.Warn("request_logger: responses session merge failed", "request_id", requestID, "error", err)
		}
	}
	// 2026-08-23: protocol-coverage for provisional metadata — mirror the
	// chat-completions hook so /v1/responses arrivals also feed the rule
	// extractor. The dispatcher's `instructions`/`input` normalization
	// lets the Responses shape produce the same heuristic signals as
	// the OpenAI chat shape (see sessionmeta.ParseMessages).
	h.chatHandler.invokeProvisionalMetadataOnArrival(r, sessionID, keyInfo, logCtx, bodyBytes)
	// 2026-08-06 audit fix: extractEndUser only checks X-End-User-Id and
	// r.Body (which is already drained at this point). The original
	// request body bytes are in bodyBytes — pass them in so we recover
	// the OpenAI Responses "user" top-level field on the success path.
	endUser := resolveEndUser("", r, bodyBytes)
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
			Protocol:       "openai-responses",
			Endpoint:       "/v1/responses",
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
			ToolsRequested: responsesHasTools(&reqBody),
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
		writeResponsesError(w, rc.httpStatus, rc.message, "server_error", rc.code)
		return
	}
	if len(candidates) == 0 {
		// Distinguish "model not recognized anywhere" (400 invalid_model) from
		// "model recognized but no routable provider right now" (503 no_candidate).
		// The ModelKnown probe is one cheap indexed query and saves an upstream
		// round-trip + a confusing 503 for typos in the client request.
		if !h.chatHandler.provider.ModelKnown(r.Context(), clientModel) {
			attemptErrCode = "invalid_model"
			attemptErrMsg = fmt.Sprintf("Model '%s' is not supported by this gateway", clientModel)
			latency := int(time.Since(startTime).Milliseconds())
			h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, "",
				nil, nil, attemptErrCode, attemptErrMsg, latency, bodyBytes, keyInfo, r)
			*attemptLogged = true
			releaseDurableBeforeSurvival(durableStream, "invalid_model")
			writeResponsesError(w, http.StatusBadRequest, attemptErrMsg, "invalid_request_error", "invalid_model")
			return
		}
		survivalEligible := isStream && (durableStream != nil || h.chatHandler.survivalTenantAllowed != nil && h.chatHandler.survivalTenantAllowed(tenantID))
		if !survivalEligible {
			// ── 2026-10-28: 模态不匹配优先于通用 no_candidate ────────────────
			//
			// 与 /v1/chat/completions、/v1/messages 同一判据：零候选若是因为
			// 「模型可路由但登记模态服务不了本次请求」，503 no_candidate 是
			// **误导** —— 它说的是「网关暂时没东西可路由」，客户端的理性反应
			// 是重试，而重试同一个请求必然再次失败。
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
			// 2026-11-22（211 事故）：候选被状态闸挡空时把**原因**告诉客户端
			// （与 /v1/messages、/v1/chat/completions 同一诊断、同一文案）。
			noCandCause := h.chatHandler.diagnoseNoCandidateCause(r.Context(), clientModel, tenantID)
			attemptErrMsg = noCandCause.logMessage(clientModel)
			latency := int(time.Since(startTime).Milliseconds())
			// 2026-11-26：归因**进请求日志明细码**（只覆盖 failure_detail_code
			// ⇒ error_kind / request_status / 既有计数零变化）。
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
			// error type，以便客户端 SDK 能正确识别"不可重试"的永久性失败。
			status := statusCodeForNoCandidateCause(noCandCause.Causes)
			code := errorCodeForNoCandidateCause(noCandCause.Causes)
			// ★ 2026-12-09：瞬时冷却 ⇒ 503 + Retry-After（客户端知道该等多久）。
			setNoCandidateRetryAfter(w, noCandCause)
			writeResponsesError(w, status, clientMsg, ingressErrorType(status), code, noCandCause.extras())
			return
		}
		slog.Info("initial route has no candidates; entering request survival", "request_id", requestID, "model", clientModel)
	}
	if len(candidates) > 0 {
		pid := candidates[0].ProviderID
		cid := candidates[0].CredentialID
		attemptProviderID = &pid
		attemptCredentialID = &cid
	}

	var modelResolution *resolve.Resolution
	if h.chatHandler.resolver != nil {
		modelResolution = h.chatHandler.resolver.Resolve(r.Context(), clientModel, clientID.Fingerprint.ClientProfile)
	}

	var txResult *transformation.TransformResult
	tCtx := &transformation.TransformContext{
		RequestMode:   "responses",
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
		requestID, clientModel, outboundForLog, endUser, "responses", keyInfo,
		clientID.Fingerprint.ClientProfile, clientID.IdentityHash,
		attemptProviderID, attemptCredentialID, canonicalID,
		canonicalNameFromResolution(modelResolution), // 2026-07-27: 标准模型名 (migration 458)
		bodyBytes, "openai-responses", txResult, egressProtocol, isStream,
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
	dispatchAllowProviderChange, dispatchAllowModelChange, dispatchModelAlternatives := requestDispatchOptions(
		logCtx, hasMultipleProviders(candidates),
	)
	dispatchModelPolicy := h.chatHandler.autoFallbackModelPolicy(dispatchAllowModelChange, keyInfo, clientProfileFromKey(keyInfo))
	// v6 G-Ⅱ: X-Gw-Due-At 定时请求（到期前停在 dispatch 的到期堆）。
	dispatchDueAt := parseDispatchDueAt(r)
	// V6-W1.6 R8: class 一并写入 logCtx，供首行与完成 UPDATE 落库（608）。
	applyRequestClassToLogCtx(logCtx, dispatchDueAt)
	var routedStreamModel autoRoutedStreamModel
	buildExecParams := func(streamWriter http.ResponseWriter) *executors.ExecParams {
		return &executors.ExecParams{
			PlatformOrigin:     platformOriginForKey(r.Context(), keyInfo),
			AttemptBusinessKey: reconciliationBusinessKey(keyInfo),
			W:                  streamWriter,
			R:                  r,
			// 2026-11-12（批 5）：BodyBytes 直接送 responses 原文（IR 主路径），
			// executor 按客户端协议分派 ir.ParseResponses。
			BodyBytes:                  responsesBodyBytes,
			ResponsesBodyBytes:         responsesBodyBytes,
			FailoverNotices:            executors.NewFailoverNoticeCollector(),
			IsStream:                   isStream,
			StreamSurvivesClientCancel: explicitStreamSession(r.Context()),
			PreStreamPrepared:          preStreamPrepared,
			OnRoutedModel:              routedStreamModel.onFirstSemantic(logCtx, preStream, streamWriter, ProtocolOpenAIResponses),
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
			// Phase E (2026-07-01): was incorrectly "openai-completions",
			// which caused executor_anthropic.go to use the Q3 OpenAI
			// translator (Anthropic→chat.completion.chunk) for /v1/responses
			// clients, instead of the IR-based Responses translator.
			ClientProtocol: "openai-responses",
			ClientModel:    clientModel,
			// 原厂直通（2026-10-28 三巡）：请求边界一次确定客户端类型（同
			// messages.go 处的说明）。
			ClientType: extractClientType(r),
			// See domains/streaming/handler.go for the rationale: the
			// executor resolves the upstream model per candidate, so we
			// pass clientModel here to avoid leaking the FIRST candidate's
			// outbound id into retry/failover attempts.
			OutboundModel:               clientModel,
			ClientID:                    clientID,
			Transform:                   txResult,
			Resolution:                  modelResolution,
			Candidates:                  candidates,
			Policy:                      policy,
			DispatchAllowProviderChange: dispatchAllowProviderChange,
			DispatchAllowModelChange:    dispatchAllowModelChange,
			DispatchModelAlternatives:   dispatchModelAlternatives,
			DispatchModelAllowed:        dispatchModelPolicy,
			// 2026-11-28：三面同形——内部回环流量不占指纹槽（见 internalKeyRequest）。
			InternalRequest: internalKeyRequest(keyInfo),
			// ★ F11（2026-11-02）：/v1/responses 会带 dispatch 的替代模型
			// 列表（auto-route 换模态），而替代模型的候选解析在执行器里发生
			// ⇒ 模态必须一起带过去，否则那次解析走的是无模态过滤的查询 ⇒
			// 登记为 embedding 的绑定会被选成替代模型 ⇒ 上游 400 ⇒ 绑定翻红
			// ⇒ 与 2026-11-02 事故同族。
			RequestModality: requestModality,
			AuditBuilder:    auditBuilder,
			Capture:         streamCapture,

			ToolsRequested: responsesHasTools(&reqBody),
			// StreamWrapper intentionally unset. The executor routes via
			// AnthropicToResponsesStream / OpenAIToResponsesStream based on
			// ClientProtocol + cand.Protocol — see executor_anthropic.go:StreamResponse
			// and executor_chat.go's Responses bridge block.
			StickyKey: buildRouteStickyKey(tenant(keyInfo), appID(keyInfo), apiKeyIDPtr(keyInfo), clientID.Fingerprint.ClientProfile),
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
				ClientProtocol: "openai-responses",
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
			writeResponsesError(w, http.StatusServiceUnavailable, "durable request cannot run in-connection on this gateway", "api_error", "durable_survival_unavailable")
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
				ClientProtocol: "openai-responses",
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
					providerID, credentialID, blockCode, blockMessage, latency, responsesBodyBytes, keyInfo, r)
			}
			*attemptLogged = true
			return
		}
	}

	if errors.Is(execErr, errorsx.ErrOutputPolicyBlocked) {
		const code = "output_policy_blocked"
		// 2026-10-28 拦截审核轮：/v1/responses 的非流式 403 此前**只有一句
		// message**（r1039 D3 只补了 chat 路径）——同一个拦截在这里既没有
		// 规则名也没有审核单。与 chat 路径同口径：规则/原因/摘要 → 审核
		// 单 → message 与旁键都带。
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
			// http.StatusForbidden is the argument writeResponsesError writes on the line below.
			logCtx.failAndMark(code, message, providerID, credentialID, http.StatusForbidden)
		} else {
			latency := int(time.Since(startTime).Milliseconds())
			h.chatHandler.recordFailedRequestWithKey(requestID, clientModel, explicitOutbound,
				providerID, credentialID, code, message, latency, responsesBodyBytes, keyInfo, r)
		}
		*attemptLogged = true
		writeResponsesError(w, http.StatusForbidden, message, code, "blocked",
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
				writeResponsesStreamError(w, message, "context_budget_exceeded")
			} else {
				writeResponsesError(w, http.StatusUnprocessableEntity, message, "invalid_request_error", "context_budget_exceeded")
			}
			return
		}
		errCode := "provider_error"
		errMsg := execErr.Error()
		// 2026-11-11（claude-fable-5-2 事故轮 · 第三层）：请求**形态**拒绝
		// （格式门 fail-closed，KindClientBug）必须回 4xx，且落库分类要是
		// client_bug 而不是误导性的 model_not_found（详见
		// request_shape_rejection.go 的口径说明）。
		shapeStatus, shapeErrType, shapeMsg, shapeCode, shapeRejected := requestShapeRejection(execErr)
		// R59 audit (S7-1): survival terminal decisions must keep their
		// structured failure_detail_code on every protocol face, not just
		// chat (handler.go). Without this, /v1/responses logs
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
				// model_not_found / "All providers unavailable"。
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
		logCtx.Body = preferCapturedBody(responsesBodyBytes, logCtx.Body)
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
			// The Responses in-band frame carries code/message only; the error
			// type rides in extras so the stream arm agrees with the JSON arm.
			extras["type"] = "invalid_request_error"
			if answerlessStreamInBand(preStreamPrepared, streamCapture) {
				writeResponsesStreamError(w, errMsg, "empty_response", extras)
			} else {
				writeResponsesError(w, http.StatusBadRequest, errMsg, "invalid_request_error", "empty_response", extras)
			}
			return
		}
		// 2026-11-11（claude-fable-5-2 事故轮 · 第三层）：请求形态拒绝 ⇒ 4xx。
		// ★ 放在 Exhausted 块**之前**：请求形态问题的判定与「候选是否试完」
		// 无关（Exhausted=true / false 都该回 4xx）。
		if shapeRejected {
			w.Header().Set("X-Gateway-Last-Kind", shapeCode)
			if preStreamPrepared {
				writeResponsesStreamError(w, shapeMsg, shapeCode)
			} else {
				writeResponsesError(w, shapeStatus, shapeMsg, shapeErrType, shapeCode)
			}
			return
		}
		if execErr, ok := execErr.(*executors.ExecuteError); ok && execErr.Exhausted {
			// Content moderation: render 400 with upstream reason + hint.
			if execErr.LastKind == errorsx.KindContentFilter {
				if preStreamPrepared {
					writeResponsesStreamError(w, errMsg, "content_filter")
				} else {
					writeResponsesError(w, http.StatusBadRequest, errMsg, "content_filter", "content_filter")
				}
				return
			}
			// 2026-11-13（claude-opus-5-5 adaptive-only 事故轮 · 三面对称）：
			// KindRequestRejected = 上游 4xx 拒收请求本身 ⇒ 回 4xx 并透传
			// 上游 message。修前落 server_error 503 "All providers unavailable"
			// ⇒ 客户端把参数错误误读成「没有可用节点」。
			// 落库分类在上方统一 record 前已定为 request_rejected（单行）。
			if execErr.LastKind == errorsx.KindRequestRejected {
				w.Header().Set("X-Gateway-Last-Kind", string(execErr.LastKind))
				if preStreamPrepared {
					writeResponsesStreamError(w, errMsg, "request_rejected")
				} else {
					writeResponsesError(w, http.StatusBadRequest, errMsg, "invalid_request_error", "request_rejected")
				}
				return
			}
			// ★ 2026-11-28：全部候选被上游限流 ⇒ 429 + Retry-After + retryable。
			// 修前落 server_error "All providers unavailable" ⇒ 客户端把限流读成
			// 不可重试的「没有可用节点」。与 chat 面（handler.go）同款契约，判定见
			// rate_limit_exhausted.go。
			if surf, rateLimited := rateLimitExhaustedRejection(execErr, clientModel); rateLimited {
				setRateLimitHeaders(w, surf.RetryAfter)
				if preStreamPrepared {
					writeResponsesStreamError(w, surf.Message, surf.Code, rateLimitExtras(surf))
				} else {
					writeResponsesError(w, surf.Status, surf.Message, "rate_limit_error", surf.Code, rateLimitExtras(surf))
				}
				return
			}
			// ★ 2026-11-18 W1-A：熔断打空 ⇒ 503 + 专属码 provider_circuit_open。
			// ★ 为什么必须在本面单独接线：修前只有 chat 面有专属出口，本面与
			// /v1/messages 都落通用兜底 503 "All providers unavailable" ——
			// 与 2026-11-11「请求形态拒绝」那一轮**完全同型**的漏接。
			if surf, circuitOpen := providerCircuitOpenRejection(execErr, clientModel); circuitOpen {
				setCircuitOpenHeaders(w, surf.RetryAfter)
				if preStreamPrepared {
					writeResponsesStreamError(w, surf.Message, surf.Code, surf.extras())
				} else {
					// ★ 2026-12-02：kind / retryable / retry_after / cause 提到
					// 错误对象**顶层**——修前本面只有 code，客户端拿不到任何
					// 机器可读的重试信号（三面里最薄的一面）。
					writeResponsesError(w, surf.Status, surf.Message, "server_error", surf.Code, surf.extras())
				}
				return
			}
			if preStreamPrepared {
				writeResponsesStreamError(w, "All providers unavailable", "provider_unavailable")
			} else {
				writeResponsesError(w, http.StatusServiceUnavailable, "All providers unavailable", "server_error", "provider_unavailable")
			}
			return
		}
		if preStreamPrepared {
			writeResponsesStreamError(w, "Upstream request failed", "upstream_error")
		} else {
			writeResponsesError(w, http.StatusServiceUnavailable, "Upstream request failed", "server_error", "upstream_error")
		}
		return
	}
	if result != nil && result.CachedReplay {
		return
	}

	auditBuilder.Success(true).Latency(time.Duration(result.LatencyMs) * time.Millisecond)

	var responseBody []byte
	outputBlocked := false
	model := autoRoutedModel(logCtx, result)
	if !isStream {
		// R25-B: carry full request identity into the non-stream
		// interception — the zero-value default previously left
		// TenantID/SessionID empty, disabling tenant policy and owner
		// resolution for native non-stream responses.
		responseBody = h.writeNonStreamResponse(w, result.ResponseBody, clientModel, requestID, nativeResponseInterception{
			ctx:         r.Context(),
			routedModel: model,
			request: response.InterceptRequest{
				SessionID:      gwSessionID,
				RequestID:      requestID,
				TenantID:       tenantID,
				CallerOwner:    callerOwner,
				ClientProtocol: "openai-responses",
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

	h.chatHandler.emitTelemetry(auditBuilder.Build(), result, endUser, keyInfo, streamCapture, "responses", txResult, result.InboundBody, responseBody, logCtx)
	*attemptLogged = true
}

// requestDispatchOptions（2026-11-13 由 responsesDispatchOptions 改名并升为
// 三协议入口共享）：provider 许可=候选跨多供应商；model 换模许可=仅 auto
// 请求（title/summary 回环）且 env 开启。messages.go 与 responses.go 共用
// 同一语义源；chat 面（handler.go）因 retry 循环形态差异保留内联实现，
// 钉测 dispatch_provider_change_wiring_test.go 保证三面同形。
func requestDispatchOptions(logCtx *RequestLogContext, allowProviderChange bool) (bool, bool, []string) {
	allowModelChange := logCtx != nil && logCtx.IsAutoRequest && dispatchAllowModelChangeEnabled()
	if !allowModelChange {
		return allowProviderChange, false, nil
	}
	return allowProviderChange, true, append([]string(nil), logCtx.AutoFallbackModels...)
}

// ConvertResponsesBodyToChat 把 OpenAI Responses wire 转成 legacy chat 形态。
//
// 2026-11-12（审计第二轮批 5）：主路径已迁移 ir.ParseResponses（executor 按
// 客户端协议分派），本转换从请求热路径退役，仅作 IR 断路器打开时的应急回退
// （Executor.ResponsesToChat，cmd/gateway/main.go 装配）——与
// ConvertAnthropicBodyToOpenAI 之于 anthropic 分支的地位相同。
// Responses 专有顶层参数的语义权威在 internal/ir/parse_responses.go；本函数
// 的丢弃/走样行为（text.format 原样透传等）见 convertResponsesToChatBody
// 注释与批 5 审计记录，不应再作为语义参考。
func ConvertResponsesBodyToChat(body []byte) ([]byte, error) {
	var req responsesRequestBody
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("unmarshal responses body: %w", err)
	}
	return json.Marshal(convertResponsesToChatBody(&req))
}

func convertResponsesToChatBody(req *responsesRequestBody) map[string]any {
	chatBody := map[string]any{
		"model": req.Model,

		"stream": req.Stream,
	}

	var messages []any
	if req.Instructions != "" {
		messages = append(messages, map[string]any{"role": "system", "content": req.Instructions})
	}

	var rawInput = req.Input
	if len(rawInput) > 0 {
		switch rawInput[0] {
		case '"':
			var s string
			if json.Unmarshal(rawInput, &s) == nil {
				messages = append(messages, map[string]any{"role": "user", "content": s})
			}
		case '[':
			var items []map[string]any
			if json.Unmarshal(rawInput, &items) == nil {
				for _, item := range items {
					if message, ok := convertResponsesInputItem(item); ok {
						messages = append(messages, message)
						continue
					}
					// 2026-07-23 fix (audit a9ff405d...): unrecognised item
					// shape must NEVER produce an empty-content message.
					// Empty user/assistant content would be silently sent to
					// the upstream model and trigger the "no instruction"
					// symptom that prompted this audit.
					role, _ := item["role"].(string)
					if role == "" {
						role = "user"
					}
					content := normalizeItemContent(item["content"])
					if content == nil {
						// 2026-10-29 24h 审计轮：211 实测 13,448 条 / 2h —— 同一批
						// item_keys 形态每请求重复告警，属客户端数据卫生（status-only
						// assistant item）而非网关故障。首次出现保留 Warn（守住
						// 2026-07-23「no instruction」审计家族的取证信号），同形态重复
						// 降为 Debug。★ 去重键必须**排序后**拼接：mapKeys 按 map
						// 迭代序返回（Go 迭代随机）⇒ 不排序则同一形态被键序打散成
						// 多个键（211 首验实测同形态同秒 3 条「first occurrence」）。
						sortedKeys := mapKeys(item)
						sort.Strings(sortedKeys)
						if _, loaded := droppedItemShapeOnce.LoadOrStore(strings.Join(sortedKeys, ","), true); !loaded {
							slog.Warn("responses input item dropped: no usable content after conversion",
								"item_keys", mapKeys(item), "role", role,
								"note", "first occurrence for this item shape; repeats logged at debug")
						} else {
							slog.Debug("responses input item dropped: no usable content after conversion",
								"item_keys", mapKeys(item), "role", role)
						}
						continue
					}
					messages = append(messages, map[string]any{"role": role, "content": content})
				}
			}
		}
	}
	chatBody["messages"] = messages

	if req.MaxOutputTokens != nil {
		chatBody["max_tokens"] = *req.MaxOutputTokens
	}
	if req.Temperature != nil {
		chatBody["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		chatBody["top_p"] = *req.TopP
	}

	// reasoning → reasoning_effort（2026-10-13，gpt-5.6-sol 无响应事故）。
	// Responses 的 reasoning 对象在 chat/completions 线型上没有对应字段：
	// 原样透传只是「宽容中转恰好认识它」（vapeur 会自行把 effort 映射成
	// reasoning_effort），严格上游会按未知参数整单 400。这里只翻译可移植
	// 成员 effort；summary/context 为 Responses 专属，chat 线型无法表达，
	// 就地丢弃（与 IR 路径的 loss 上报口径一致）。值域收窄不在此做——
	// paramguard（嵌套/顶层两种载体）在两条出站腿上统一 clamp。
	if rawReasoning, ok := req.Extra["reasoning"]; ok && len(rawReasoning) > 0 && string(rawReasoning) != "null" {
		var r struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(rawReasoning, &r) == nil && r.Effort != "" {
			if _, exists := chatBody["reasoning_effort"]; !exists {
				chatBody["reasoning_effort"] = r.Effort
			}
		}
	}

	for key, raw := range req.Extra {
		if len(raw) == 0 {
			continue
		}
		// reasoning 已按 chat 线型翻译为 reasoning_effort，对象本体不再透传。
		if key == "reasoning" {
			continue
		}
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			continue
		}
		if key == "tools" {
			value = normalizeResponsesTools(value)
		}
		chatBody[key] = value
	}

	return chatBody
}

// convertResponsesInputItem preserves the tool-call chain when translating
// Responses API input items to Chat Completions messages. Dropping these
// fields leaves function_call_output without a matching function_call.
func convertResponsesInputItem(item map[string]any) (map[string]any, bool) {
	typ, _ := item["type"].(string)
	switch typ {
	case "function_call":
		id, _ := item["call_id"].(string)
		if id == "" {
			id, _ = item["id"].(string)
		}
		name, _ := item["name"].(string)
		arguments, _ := item["arguments"].(string)
		if id == "" || name == "" {
			return nil, false
		}
		return map[string]any{
			"role":    "assistant",
			"content": nil,
			"tool_calls": []any{map[string]any{
				"id":   id,
				"type": "function",
				"function": map[string]any{
					"name":      name,
					"arguments": arguments,
				},
			}},
		}, true
	case "function_call_output":
		id, _ := item["call_id"].(string)
		if id == "" {
			return nil, false
		}
		output := item["output"]
		if output == nil {
			output = ""
		}
		return map[string]any{
			"role":         "tool",
			"tool_call_id": id,
			"content":      output,
		}, true
	case "message", "input_text", "text":
		// 2026-07-23 fix (audit a9ff405d...): OpenAI Responses API input items
		// put user/assistant text under "text", not "content". Without this
		// branch the fallback silently dropped every Chinese (UTF-8) prompt
		// into {"role":"user","content":""} — upstream Claude saw an empty
		// user message and answered as if no instruction had been issued.
		text := extractItemText(item)
		if text == "" {
			return nil, false
		}
		role, _ := item["role"].(string)
		if role == "" {
			role = "user"
		}
		if role != "user" && role != "assistant" && role != "system" && role != "tool" {
			role = "user"
		}
		return map[string]any{"role": role, "content": text}, true
	case "input_image", "image_url":
		// Forward image input as Chat Completions image_url content part.
		// Anthropic adapter maps this through its own vision bridge.
		imageURL, _ := item["image_url"].(map[string]any)
		if imageURL == nil {
			if s, ok := item["image_url"].(string); ok {
				imageURL = map[string]any{"url": s}
			}
		}
		if imageURL == nil {
			return nil, false
		}
		return map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "image_url", "image_url": imageURL},
			},
		}, true
	case "input_audio":
		// 2026-07-23: explicit case for gpt-4o-audio-preview audio inputs.
		// Pass the audio block through to the upstream provider verbatim.
		if _, ok := item["input_audio"].(map[string]any); !ok {
			return nil, false
		}
		return map[string]any{
			"role":    "user",
			"content": []any{item},
		}, true
	case "input_file", "file":
		// File input is forwarded as a placeholder text reference; the
		// Anthropic adapter / attachment pipeline resolves the actual bytes
		// from the persisted storage using file_id / filename.
		fileID, _ := item["file_id"].(string)
		filename, _ := item["filename"].(string)
		if fileID == "" {
			if fileMap, ok := item["file"].(map[string]any); ok {
				fileID, _ = fileMap["file_id"].(string)
				if filename == "" {
					filename, _ = fileMap["filename"].(string)
				}
			}
		}
		if fileID == "" && filename == "" {
			return nil, false
		}
		ref := fileID
		if ref == "" {
			ref = filename
		}
		return map[string]any{
			"role":    "user",
			"content": fmt.Sprintf("[attached file: %s]", ref),
		}, true
	default:
		return nil, false
	}
}

// extractItemText reads text out of an input item in either Responses-API
// flat form ("text": "...") or wrapped content-array form
// ("content": [{"type":"input_text","text":"..."}, ...]).
// Returns "" when no usable text is found; caller must treat "" as "drop".
func extractItemText(item map[string]any) string {
	if s, ok := item["text"].(string); ok && s != "" {
		return s
	}
	raw, ok := item["content"]
	if !ok {
		return ""
	}
	switch v := raw.(type) {
	case string:
		return v
	case []any:
		// Concatenate text parts in order; preserves multi-block user messages.
		var b strings.Builder
		for _, part := range v {
			pm, ok := part.(map[string]any)
			if !ok {
				continue
			}
			ptype, _ := pm["type"].(string)
			if ptype != "" && ptype != "text" && ptype != "input_text" && ptype != "output_text" {
				continue
			}
			if s, ok := pm["text"].(string); ok && s != "" {
				b.WriteString(s)
			}
		}
		return b.String()
	}
	return ""
}

// normalizeItemContent returns nil when the input value would render as an
// empty message (nil, "", or an array containing no usable parts). Returning
// nil tells the caller to drop the item rather than emit {"content":""}.
//
// For non-text shapes (audio blocks, image_url, custom maps) the value is
// returned untouched so that endpoint-specific extension data (e.g.
// gpt-4o-audio-preview "input_audio" blocks) continues to flow through to
// the upstream provider unmodified.
func normalizeItemContent(v any) any {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) == "" {
			return nil
		}
		return x
	case []any:
		// Empty array → drop (audit invariant: no empty user messages).
		if len(x) == 0 {
			return nil
		}
		// When every part carries text we collapse to a single string,
		// matching the audio test "input_audio_type_passthrough" expectations
		// only when text content is the whole story.
		hasNonTextPart := false
		var b strings.Builder
		for _, part := range x {
			pm, ok := part.(map[string]any)
			if !ok {
				hasNonTextPart = true
				continue
			}
			ptype, _ := pm["type"].(string)
			if ptype != "" && ptype != "text" && ptype != "input_text" && ptype != "output_text" {
				hasNonTextPart = true
				continue
			}
			if s, ok := pm["text"].(string); ok && s != "" {
				b.WriteString(s)
			}
		}
		// Mixed content (text + audio/image/etc.) or all non-text: keep
		// the original array so upstream can render multimodal. This
		// preserves behaviour that audio/video tests depend on.
		if hasNonTextPart {
			return x
		}
		// Text-only array: collapse to a single string.
		if b.Len() == 0 {
			return nil
		}
		return b.String()
	}
	// Any other shape (bool/number/map): pass through. Endpoint-specific
	// blocks such as {"type":"input_audio","input_audio":{...}} arrive
	// here and must reach the upstream model — collapsing to "" would
	// silently drop audio inputs and break multimodal features.
	return v
}

// droppedItemShapeOnce dedupes the "input item dropped" diagnostic: first
// occurrence per item-shape warns, repeats go to debug (211 实测同 5 种形态
// 2h 刷 13,448 条)。
var droppedItemShapeOnce sync.Map

// mapKeys returns the keys of a map for diagnostic logging.
func mapKeys(m map[string]any) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func normalizeResponsesTools(value any) any {
	tools, ok := value.([]any)
	if !ok {
		return value
	}

	normalized := make([]any, 0, len(tools))
	for _, item := range tools {
		tool, ok := item.(map[string]any)
		if !ok {
			normalized = append(normalized, item)
			continue
		}
		if _, exists := tool["function"]; exists {
			normalized = append(normalized, tool)
			continue
		}
		if toolType, _ := tool["type"].(string); toolType != "function" {
			normalized = append(normalized, tool)
			continue
		}

		function := map[string]any{}
		for _, key := range []string{"name", "description", "parameters", "strict"} {
			if val, exists := tool[key]; exists {
				function[key] = val
				delete(tool, key)
			}
		}
		if len(function) == 0 {
			normalized = append(normalized, tool)
			continue
		}
		tool["function"] = function
		normalized = append(normalized, tool)
	}

	return normalized
}

func (h *ResponsesHandler) writeNonStreamResponse(w http.ResponseWriter, body []byte, clientModel, requestID string, opts ...nativeResponseInterception) []byte {
	if len(body) == 0 {
		writeResponsesError(w, http.StatusInternalServerError, "Failed to read upstream response", "server_error", "upstream_read_error")
		return nil
	}

	format, empty := classifyNonStreamUpstreamResponse(body)
	if empty {
		writeResponsesError(w, http.StatusBadGateway, "模型未返回任何内容", "api_error", "empty_upstream_response")
		return nil
	}

	respBody := body
	if format != nonStreamResponseResponses {
		respBody = convertChatResponseToResponses(body, clientModel, requestID)
	}

	var opt nativeResponseInterception
	if len(opts) > 0 {
		opt = opts[0]
	}
	// 2026-09-29: wire 收紧 / 真实合规 hook 由 chain 走。
	if h.chatHandler != nil && h.chatHandler.responseInterceptor != nil {
		if opt.ctx == nil {
			opt.ctx = context.Background()
		}
		if opt.request.ClientProtocol == "" {
			opt.request.ClientProtocol = "openai-responses"
		}
		if opt.request.ResponseBody == nil {
			opt.request.ResponseBody = respBody
		}
		// R25-U3 (2026-09-30 round 27, ruling): on interceptor ERROR the
		// original body passes through (fail-open). This mirrors the chat
		// path and processBody's documented rationale — a transient infra
		// failure (policy DB down) must not kill all traffic. The stream
		// path stays fail-closed because mid-stream bytes already left and
		// cannot be recalled; the asymmetry is deliberate.
		if modified, blocked, interceptResult, err := interceptNativeResponseBody(h.chatHandler.kernelResponseInterceptor(), &opt, respBody); err == nil && !blocked && modified != nil {
			respBody = modified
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
			message := policyBlockClientMessage(rule, reason, field, requestID, reviewID)
			writeResponsesError(w, http.StatusForbidden, message, "output_policy_blocked", "blocked",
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
	_, _ = w.Write(respBody)
	return respBody
}

func convertChatResponseToResponses(body []byte, clientModel, requestID string) []byte {
	var chatResp map[string]json.RawMessage
	if err := json.Unmarshal(body, &chatResp); err != nil {
		return body
	}

	var choices []map[string]any
	if raw, ok := chatResp["choices"]; ok {
		_ = json.Unmarshal(raw, &choices)
	}

	finishReason := "stop"
	textContent := ""
	reasoningContent := ""
	var toolCalls []map[string]any

	if len(choices) > 0 {
		choice := choices[0]
		if fr, ok := choice["finish_reason"].(string); ok {
			finishReason = fr
		}
		if msg, ok := choice["message"].(map[string]any); ok {
			if c, ok := msg["content"].(string); ok {
				textContent = c
			}
			if rc, ok := msg["reasoning_content"].(string); ok {
				reasoningContent = rc
			}
			if tc, ok := msg["tool_calls"].([]any); ok {
				for _, call := range tc {
					toolCall, ok := call.(map[string]any)
					if ok {
						toolCalls = append(toolCalls, toolCall)
					}
				}
			}
		}
	}

	status := "completed"
	if finishReason == "length" {
		status = "incomplete"
	}

	inputTokens, outputTokens, totalTokens := 0, 0, 0
	if raw, ok := chatResp["usage"]; ok {
		var usage map[string]any
		if json.Unmarshal(raw, &usage) == nil {
			if v, ok := usage["prompt_tokens"].(float64); ok {
				inputTokens = int(v)
			}
			if v, ok := usage["completion_tokens"].(float64); ok {
				outputTokens = int(v)
			}
			if v, ok := usage["total_tokens"].(float64); ok {
				totalTokens = int(v)
			}
		}
	}

	created := int(time.Now().Unix())
	if raw, ok := chatResp["created"]; ok {
		var v float64
		if json.Unmarshal(raw, &v) == nil {
			created = int(v)
		}
	}

	respID := "resp_"
	msgID := "msg_"
	if len(requestID) > 24 {
		respID += requestID[:24]
		msgID += requestID[8:24]
	} else {
		respID += requestID
		msgID += requestID
	}

	output := make([]map[string]any, 0, 2)
	if reasoningContent != "" {
		output = append(output, map[string]any{
			"type": "reasoning",
			"id":   msgID + "_reasoning",
			"summary": []map[string]any{{
				"type": "summary_text",
				"text": reasoningContent,
			}},
		})
	}
	if len(toolCalls) > 0 {
		for index, call := range toolCalls {
			function, _ := call["function"].(map[string]any)
			name, _ := function["name"].(string)
			arguments, _ := function["arguments"].(string)
			callID, _ := call["id"].(string)
			output = append(output, map[string]any{
				"type":      "function_call",
				"id":        fmt.Sprintf("%s_fc_%d", msgID, index),
				"call_id":   callID,
				"name":      name,
				"arguments": arguments,
				"status":    "completed",
			})
		}
	} else {
		output = append(output, map[string]any{
			"type":   "message",
			"id":     msgID,
			"status": status,
			"role":   "assistant",
			"content": []map[string]any{{
				"type":        "output_text",
				"text":        textContent,
				"annotations": []any{},
			}},
		})
	}

	resp := map[string]any{
		"id":         respID,
		"object":     "response",
		"created_at": created,
		"model":      clientModel,
		"status":     status,
		"output":     output,
		"usage": map[string]any{
			"input_tokens":  inputTokens,
			"output_tokens": outputTokens,
			"total_tokens":  totalTokens,
		},
		"x_request_id": requestID,
	}

	result, err := json.Marshal(resp)
	if err != nil {
		return body
	}
	return result
}

func writeResponsesStreamError(w http.ResponseWriter, message, code string, extras ...map[string]any) {
	errObj := map[string]any{"code": code, "message": message}
	// 2026-11-28：与 writeResponsesError 同款 extras（retryable / retry_after
	// 随流内错误帧下发）。不传 ⇒ 形状不变。
	for _, extra := range extras {
		for k, v := range extra {
			if v == nil || v == "" {
				continue
			}
			errObj[k] = v
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"type": "response.failed",
		"response": map[string]any{
			"error": errObj,
		},
	})
	_, _ = fmt.Fprintf(w, "event: response.failed\ndata: %s\n\n", payload)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func writeResponsesError(w http.ResponseWriter, statusCode int, message, errType, code string, extras ...map[string]any) {
	errObj := map[string]any{
		"message": message,
		"type":    errType,
		"param":   "model",
		"code":    code,
	}
	// 2026-10-28 拦截审核轮：extras 把策略拦截的旁键（rule/reason/field/
	// digest/request_id/review）并入错误对象；非拦截调用点不传，形状不变。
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
	_ = json.NewEncoder(w).Encode(map[string]any{"error": errObj})
}

// responsesStreamWrapper is a deprecated compatibility wrapper around the
// text-only legacy Responses path; production routing uses the IR bridge.
func responsesStreamWrapper(requestID, clientModel, outboundModel string, capture *audit.StreamCapture) executors.StreamWrapperFunc { //nolint:unused
	return func(w http.ResponseWriter, resp *http.Response, norm executors.NormalizerFunc, cap *audit.StreamCapture) executors.StreamOutcome {
		c := cap
		if c == nil {
			c = capture
		}
		_ = norm
		// P1-2 fix (2026-08-28): Extract context from resp.Request for gate propagation.
		ctx := resp.Request.Context()
		return StreamResponsesSSE(ctx, w, resp, clientModel, outboundModel, requestID, c)
	}
}
