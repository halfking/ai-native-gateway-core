package streaming

// auto_route_nonchat.go — model=auto for /v1/messages (Anthropic) and
// /v1/responses (OpenAI Responses API).
//
// These endpoints share the same auto-route shape as /v1/chat/completions
// (see auto_route.go maybeResolveAuto): detect model=="auto", extract
// classification signals, call the Decider, rewrite the model field. The
// only difference is the request body shape, so each gets its own signal
// extractor.
//
// Embeddings (model=auto) is handled separately in embeddings.go because
// it bypasses task classification entirely (uses RecommendByModality).

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/kaixuan/llm-gateway-go/autoroute"
)

// extractSignalsForMessages builds ClassificationSignals from an Anthropic
// /v1/messages body. Anthropic messages have the same {role, content} shape
// as OpenAI chat, plus a top-level `system` string. Tools come from the
// `tools` array.
func extractSignalsForMessages(reqBody *messagesRequestBody, rawBody []byte) autoroute.ClassificationSignals {
	sigs := autoroute.ClassificationSignals{
		SystemPrompt:    convertAnthropicSystem(reqBody.System), // R12 候选4: System is now json.RawMessage (string or block array) — the classifier gets plain text for both shapes.
		ToolCount:       countToolsInBody(rawBody),
		EstimatedTokens: estimateTokens(rawBody),
	}
	if len(reqBody.Messages) > 0 {
		sigs.MessageCount = countJSONArrayLen(reqBody.Messages)
	}
	// Walk messages for last user prompt + image parts + tool results.
	var msgs []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(reqBody.Messages, &msgs); err == nil {
		for _, m := range msgs {
			switch m.Role {
			case "user":
				// string content
				var s string
				if err := json.Unmarshal(m.Content, &s); err == nil {
					sigs.LastUserPrompt = s
					continue
				}
				// array of content blocks
				var blocks []struct {
					Type string          `json:"type"`
					Text string          `json:"text"`
					Src  json.RawMessage `json:"source"`
				}
				if err := json.Unmarshal(m.Content, &blocks); err == nil {
					var buf []byte
					for _, b := range blocks {
						switch b.Type {
						case "text", "":
							buf = append(buf, []byte(b.Text)...)
							buf = append(buf, ' ')
						case "image":
							sigs.HasImages = true
						}
					}
					sigs.LastUserPrompt = string(buf)
				}
			case "tool":
				sigs.HasToolResults = true
			}
		}
	}
	if bytes.Contains(rawBody, []byte("```")) {
		sigs.HasCodeBlock = true
	}
	sigs.Language = detectLanguage(sigs.LastUserPrompt + sigs.SystemPrompt)
	return sigs
}

// extractSignalsForResponses builds ClassificationSignals from an OpenAI
// /v1/responses body. `instructions` is the system prompt; `input` is a
// string or an array of input items.
func extractSignalsForResponses(reqBody *responsesRequestBody, rawBody []byte) autoroute.ClassificationSignals {
	sigs := autoroute.ClassificationSignals{
		SystemPrompt:    reqBody.Instructions,
		ToolCount:       countToolsInBody(rawBody),
		EstimatedTokens: estimateTokens(rawBody),
	}
	// input: string | array of {role, content}
	if len(reqBody.Input) > 0 {
		var s string
		if err := json.Unmarshal(reqBody.Input, &s); err == nil {
			sigs.LastUserPrompt = s
			sigs.MessageCount = 1
		} else {
			var items []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			}
			if err := json.Unmarshal(reqBody.Input, &items); err == nil {
				sigs.MessageCount = len(items)
				for i := len(items) - 1; i >= 0; i-- {
					if items[i].Role == "user" {
						sigs.LastUserPrompt = responsesUserText(items[i].Content)
						break
					}
				}
			}
		}
	}
	if bytes.Contains(rawBody, []byte("```")) {
		sigs.HasCodeBlock = true
	}
	sigs.Language = detectLanguage(sigs.LastUserPrompt + sigs.SystemPrompt)
	return sigs
}

func responsesUserText(content json.RawMessage) string {
	var text string
	if err := json.Unmarshal(content, &text); err == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(content, &parts); err != nil {
		return ""
	}
	var texts []string
	for _, part := range parts {
		if part.Type == "input_text" || part.Type == "text" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, " ")
}

// maybeResolveAutoForMessages is the /v1/messages counterpart of
// maybeResolveAuto. Returns (rewrittenBody, wireDecision, shouldFail).
// On non-auto requests returns (nil, nil, false).
func (h *MessagesHandler) maybeResolveAutoForMessages(reqBody *messagesRequestBody, rawBody []byte, r *http.Request, apiKeyID int) ([]byte, *autoRouteDecision, bool) {
	if reqBody.Model != autoRequestMagic {
		return nil, nil, false
	}
	// Flag gate: off → no-op (caller sees "not auto", model stays "auto").
	if flags := autoroute.GetFeatureFlags(); flags == nil || !flags.AutoOnMessages {
		return nil, nil, false
	}
	decider := h.chatHandler.decider
	if decider == nil {
		reqBody.Model = autoFallbackModel()
		return rewriteBodyWithModel(rawBody, autoFallbackModel()), nil, false
	}
	sigs := extractSignalsForMessages(reqBody, rawBody)
	sigs.ClientType = extractClientTypeWithPrompt(r, sigs.SystemPrompt)
	// R49 修订（2026-09-20 审计 P1）：/v1/messages 协议面同样解析会话角色头
	//（与 chat completions 路径 auto_route.go 同款）——缺失时 worker 子代理经
	// Anthropic 协议的 role 路由静默失效，且跨协议共用 session_id 时
	// role 缓存互相打失效。
	sigs.AgentRole = autoroute.ResolveAgentRoleFromHeaders(
		r.Header.Get(autoroute.AgentRoleHeader),
		r.Header.Get(autoSourceActorHeader),
	)
	headerProfile := r.Header.Get(autoProfileHeader)
	taskHint := autoroute.TaskType(r.Header.Get(autoTaskHintHeader))
	sessionID := r.Header.Get("X-Gw-Session-Id")
	if sessionID == "" {
		sessionID = r.Header.Get("X-Session-Id")
	}
	reqCtx := autoroute.WithRequestID(r.Context(), r.Header.Get("X-Request-Id"))
	reqCtx = autoroute.WithOriginActor(reqCtx, r.Header.Get(autoSourceActorHeader))
	reqCtx, taskHint, workType := autoWorkTypeContext(reqCtx, decider, r, sigs.LastUserPrompt, taskHint)
	// Extract X-Gw-Agent-Depth header for tier selection degradation (P1 feature).
	if depthStr := strings.TrimSpace(r.Header.Get("X-Gw-Agent-Depth")); depthStr != "" {
		if depth, err := strconv.Atoi(depthStr); err == nil && depth > 0 {
			reqCtx = autoroute.WithAgentDepth(reqCtx, depth)
		}
	}
	decision, err := decider.DecideWithFeatureFlags(reqCtx, sigs, apiKeyID, headerProfile, taskHint, sessionID)
	if err != nil {
		return nil, nil, true // caller emits 502 auto_route_decider_failed
	}
	// 2026-12-28 审计修正：/v1/messages 与 chat completions 共用同一套
	// 模型级降级记忆 / 自动回切（此前只有 chat 路径接了这一段）。
	h.chatHandler.reconcileModelDegrade(reqCtx, sessionID, decision)
	reqBody.Model = decision.ChosenModel
	wire := decisionToWire(decision)
	if wire != nil {
		wire.failoverModels = append([]string(nil), decision.TierFailoverModels...)
		wire.signals = sigs
		wire.workType = workType
	}
	return rewriteBodyWithModel(rawBody, decision.ChosenModel), wire, false
}

// maybeResolveAutoForResponses is the /v1/responses counterpart.
func (h *ResponsesHandler) maybeResolveAutoForResponses(reqBody *responsesRequestBody, rawBody []byte, r *http.Request, apiKeyID int) ([]byte, *autoRouteDecision, bool) {
	if reqBody.Model != autoRequestMagic {
		return nil, nil, false
	}
	if flags := autoroute.GetFeatureFlags(); flags == nil || !flags.AutoOnResponses {
		return nil, nil, false
	}
	decider := h.chatHandler.decider
	if decider == nil {
		reqBody.Model = autoFallbackModel()
		return rewriteBodyWithModel(rawBody, autoFallbackModel()), nil, false
	}
	sigs := extractSignalsForResponses(reqBody, rawBody)
	sigs.ClientType = extractClientTypeWithPrompt(r, sigs.SystemPrompt)
	// R49 修订（2026-09-20 审计 P1）：/v1/responses 协议面同款角色头解析
	//（见上方 maybeResolveAutoForMessages 注释）。
	sigs.AgentRole = autoroute.ResolveAgentRoleFromHeaders(
		r.Header.Get(autoroute.AgentRoleHeader),
		r.Header.Get(autoSourceActorHeader),
	)
	headerProfile := r.Header.Get(autoProfileHeader)
	taskHint := autoroute.TaskType(r.Header.Get(autoTaskHintHeader))
	sessionID := r.Header.Get("X-Gw-Session-Id")
	if sessionID == "" {
		sessionID = r.Header.Get("X-Session-Id")
	}
	reqCtx := autoroute.WithRequestID(r.Context(), r.Header.Get("X-Request-Id"))
	reqCtx = autoroute.WithOriginActor(reqCtx, r.Header.Get(autoSourceActorHeader))
	reqCtx, taskHint, workType := autoWorkTypeContext(reqCtx, decider, r, sigs.LastUserPrompt, taskHint)
	// Extract X-Gw-Agent-Depth header for tier selection degradation (P1 feature).
	if depthStr := strings.TrimSpace(r.Header.Get("X-Gw-Agent-Depth")); depthStr != "" {
		if depth, err := strconv.Atoi(depthStr); err == nil && depth > 0 {
			reqCtx = autoroute.WithAgentDepth(reqCtx, depth)
		}
	}
	decision, err := decider.DecideWithFeatureFlags(reqCtx, sigs, apiKeyID, headerProfile, taskHint, sessionID)
	if err != nil {
		return nil, nil, true
	}
	// 2026-12-28 审计修正：/v1/responses 同样接入模型级降级记忆 / 回切。
	h.chatHandler.reconcileModelDegrade(reqCtx, sessionID, decision)
	reqBody.Model = decision.ChosenModel
	wire := decisionToWire(decision)
	if wire != nil {
		wire.failoverModels = append([]string(nil), decision.TierFailoverModels...)
		wire.signals = sigs
		wire.workType = workType
	}
	return rewriteBodyWithModel(rawBody, decision.ChosenModel), wire, false
}
