package streaming

// Auto-route integration for v2.0.
//
// This file is the minimal wire-up that lets a client send
//   {"model": "auto"}
// and have the gateway pick the best model for them based on
//   - classified task type
//   - 5-min live index (success rate, p95 latency, pressure ratio)
//   - client profile preference (smart / speed_first / cost_first)
//
// Failure mode: if auto-route fails entirely (decider unset, index
// stale, LLM fallback down), the client sees a 502 with
// `code=auto_route_decider_failed` rather than a wrong model.
//
// R78 订正：本段原文是「the gateway falls back to the existing
// route-by-explicit-model path. The client sees a 502 with
// `code=auto_route_unavailable`」——**两处都与实现相反**，且与本文件 612 行
// 自己的注释直接矛盾（那里明写 "The fallback model rewrite is no longer
// applied here"，并 return shouldFail=true 让 handler 返 502）：
//   1. 没有 fallback：decider 失败即 502，不改写成任何模型；
//   2. 错误码是 auto_route_decider_failed，不是 auto_route_unavailable——
//      后者全仓没有产生方，只有本注释和 admin/admin_llm_task.go 那个恒假的
//      重试分支在引用（该分支已于 R78 一并改用真实错误码）。

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/domains/session"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
)

// autoFallbackModel returns the model used when decider fails or is
// unconfigured. Override via LLM_GATEWAY_AUTO_FALLBACK_MODEL env var.
// Defaults to "claude-sonnet-4.5" (canonical name).
func autoFallbackModel() string {
	if m := strings.TrimSpace(os.Getenv("LLM_GATEWAY_AUTO_FALLBACK_MODEL")); m != "" {
		return m
	}
	// 2026-09-14 O5 fix: the hardcoded default was "claude-sonnet-4.5" —
	// a premium model whose credentials are dead in production, so any
	// decider==nil instance answered every model="auto" request with a
	// guaranteed 503 no_candidate. The fallback default must be a model
	// that is actually routable: deepseek-v4-flash is the measured
	// cost-efficient workhorse (auto-matching audit §一) with live
	// credentials. Still env-overridable per deployment.
	return "deepseek-v4-flash"
}

// autoHeaderName is the response header carrying the decision JSON.
// Stable name (no x- prefix) so it's easy to grep in proxy logs.
const autoHeaderName = "X-Gw-Auto-Decision"

// autoProfileHeader is the per-request override header.
const autoProfileHeader = "X-Gw-Auto-Profile"

// autoTaskHintHeader is the optional client-provided task hint.
const autoTaskHintHeader = "X-Gw-Task-Hint"

// autoWorkTypeHeader carries the ACC / client work-type key (finer than L1 task_type).
const autoWorkTypeHeader = "X-Gw-Work-Type"

// autoIsAutoHeader marks a gateway-internal auto request (auto title /
// auto summary). Honored by the streaming handler to exclude it from
// title-gen chaining and to flag it as internal in request metrics.
const autoIsAutoHeader = "X-Gw-Is-Auto"

// autoParentRequestIDHeader (2026-08-06) carries the parent user request_id
// for gateway-internal loopback calls (auto title / auto summary). Handler
// entry reads it into logCtx.ParentRequestID, which flows into
// _request_logs_hot.parent_request_id so operators can SQL JOIN the loopback
// row back to the parent user request that triggered it.
const autoParentRequestIDHeader = "X-Gw-Parent-Request-Id"

// autoSourceActorHeader (2026-08-06) names the emitting component for a
// gateway-internal loopback call (e.g. "auto-title-generator"). Handler
// entry reads it into logCtx.OriginActor, which flows into
// _request_logs_hot.origin_actor so operators can SQL
// `WHERE origin_actor = 'auto-title-generator'` to find every auto-title row.
const autoSourceActorHeader = "X-Gw-Source-Actor"

// autoRequestMagic is the model name that triggers auto-route mode.
// Chosen to be OpenAI/Anthropic reserved-name-safe: "auto" is not a
// real model name (yet — Anthropic uses "auto" for tool_choice but
// that's a separate field), so no client will collide by accident.
const autoRequestMagic = "auto"

// maxWireDecisionBytes caps the JSON-serialised decision we put in
// both the X-Gw-Auto-Decision response header and _request_logs.auto_decision.
// Without this cap, a cohort with many candidates could trigger a
// multi-MB decision. 16 KiB is enough for top-3 candidates with full
// per-dim scores.
//
// v2.0.3 audit fix #16.
const maxWireDecisionBytes = 16 * 1024

// autoTestModeHeader (2026-09-29) selects how a request interacts with the
// production upstream layer. The default (header absent) is "live": every
// stage of the handler pipeline runs and a real upstream LLM call is issued.
//
// Modes:
//
//	mock         — auto routing runs; the dispatch / upstream call is replaced
//	               by a synthetic protocol-correct response carrying the
//	               X-Gw-Auto-Decision header. Use this to test the auto
//	               matching pipeline against a live gateway without burning
//	               upstream tokens. Requires authorisation — see
//	               testModeAllowed().
//	auto-only    — alias of "mock" today; kept separate so future revisions
//	               can diverge (e.g. "auto-only" might exercise additional
//	               auto-route-side hooks that "mock" skips). Same runtime
//	               behaviour as mock.
//	other-only   — auto routing is SKIPPED: the body's explicit model name
//	               is honoured verbatim, and the rest of the pipeline
//	               (auth, policy, dispatch, upstream call) proceeds normally.
//	               Use this to isolate non-auto regressions.
//	live / full  — full production pipeline, including a real upstream call.
//	               Header absent and the two literal values are equivalent.
//
// Every mode honours the request's "stream" flag: a streaming request gets
// protocol-correct SSE framing ending in the protocol's terminator, never a
// bare JSON object.
//
// Authorisation is enforced once per request at handler entry (see
// testModeAllowed): it requires a shared secret presented in
// X-Gw-Test-Mode-Token, and is fail-closed when that secret is unconfigured.
// An unauthorised caller that names a non-empty mode is downgraded to
// TestModeLive silently, so a hostile probe can't toggle behaviour purely
// by setting a header.
const autoTestModeHeader = "X-Gw-Test-Mode"

// TestMode is the parsed value of the X-Gw-Test-Mode header. The zero value
// (TestModeLive) is the production default — see autoTestModeHeader doc.
type TestMode string

const (
	// TestModeLive runs the full production pipeline. Header absent and
	// "live" / "full" are equivalent.
	TestModeLive TestMode = ""
	// TestModeMock runs auto routing, then short-circuits with a synthetic
	// OpenAI-compatible response. No upstream LLM call is made.
	TestModeMock TestMode = "mock"
	// TestModeAutoOnly is a future-proofed alias of TestModeMock. The two
	// share runtime semantics today; the names are kept distinct so the
	// reports can tell whether the caller asked for "whole-pipeline mock"
	// or "auto-only mock" once their semantics diverge.
	TestModeAutoOnly TestMode = "auto-only"
	// TestModeOtherOnly skips auto routing entirely; the explicit model name
	// is honoured and the request proceeds through the production pipeline.
	// Use to isolate non-auto regressions.
	TestModeOtherOnly TestMode = "other-only"
	// TestModeFull is the explicit "do everything normally" alias.
	TestModeFull TestMode = "full"
)

// ParseTestMode reads and validates the X-Gw-Test-Mode header. Returns
// (mode, true) when the header is present AND the value is recognised AND
// the caller is authorised to use non-live modes; (TestModeLive, false) when
// the header is absent, malformed, or unauthorised.
//
// Authorisation is gated by testModeAllowed(); an unauthorised client that
// sets X-Gw-Test-Mode gets the live behaviour silently so a probe can't
// toggle the production code path by guessing a header value.
func ParseTestMode(r *http.Request, allowed bool) (TestMode, bool) {
	if r == nil {
		return TestModeLive, false
	}
	raw := strings.TrimSpace(r.Header.Get(autoTestModeHeader))
	if raw == "" {
		return TestModeLive, false
	}
	switch TestMode(strings.ToLower(raw)) {
	case TestModeMock:
		if !allowed {
			return TestModeLive, false
		}
		return TestModeMock, true
	case TestModeAutoOnly:
		if !allowed {
			return TestModeLive, false
		}
		return TestModeAutoOnly, true
	case TestModeOtherOnly:
		if !allowed {
			return TestModeLive, false
		}
		return TestModeOtherOnly, true
	case TestModeFull, TestModeLive:
		return TestModeLive, true
	default:
		// Unrecognised mode — treat as live (and report "not set" so the
		// log row stays at the default test_mode value rather than recording
		// an unparseable user-supplied string).
		return TestModeLive, false
	}
}

// IsMockMode reports whether mode is one of the upstream-bypassing modes
// (mock / auto-only). Use this to decide whether to short-circuit before
// dispatch.
func (m TestMode) IsMockMode() bool {
	return m == TestModeMock || m == TestModeAutoOnly
}

// SkipsAutoRoute reports whether mode is TestModeOtherOnly.
func (m TestMode) SkipsAutoRoute() bool {
	return m == TestModeOtherOnly
}

// String returns the canonical lowercase mode name; empty string for live.
func (m TestMode) String() string {
	if m == "" {
		return "live"
	}
	return string(m)
}

// testModeTokenHeader carries the shared secret that authorises the
// non-live test modes for callers that do NOT originate inside this
// process (cmd/autoroute-e2e-audit, manual curl from an operator
// workstation, CI jobs).
//
// Why a dedicated secret instead of X-Gw-Source-Actor (2026-09-29 audit):
// X-Gw-Source-Actor is listed in loopback.CorrelationHeaders, so
// middleware.StripUntrustedCorrelationHeaders DELETES it from every
// request that lacks this process's per-boot loopback token
// (internal/loopback/token.go). By the time an external audit tool's
// request reaches the handler, the actor header is already gone — the
// original actor-based gate therefore evaluated to false for exactly
// the callers it was written for, silently downgrading mock to live
// and re-introducing the real upstream call the mode exists to avoid.
//
// The secret is configured out-of-band (LLM_GW_TEST_MODE_TOKEN) and
// compared in constant time. An unset env var means the external path
// is unavailable (fail-closed), NOT that every caller is authorised.
const testModeTokenHeader = "X-Gw-Test-Mode-Token"

// testModeTokenEnv names the env var holding the shared secret.
const testModeTokenEnv = "LLM_GW_TEST_MODE_TOKEN"

// testModeActors are the in-process loopback actors that may enable test
// modes without presenting the shared secret. Every one of them is a
// gateway-internal caller that already survived the loopback-token
// check, so this list is an allowlist of already-trusted inners, not an
// authentication mechanism. It is intentionally empty-by-default: none
// of the production loopbacks (auto-title / auto-summary / session-summary)
// have any use for mock mode, and listing them would mean a future
// caller could silence a real upstream call. Test-mode requests from
// outside this process must use the shared secret.
var testModeActors = map[string]bool{}

// testModeAllowed (2026-09-29) is the access-control gate for the
// non-live test modes. It returns true only when the caller proves
// authorisation by one of two means:
//
//  1. It is an in-process loopback actor listed in testModeActors
//     (already trusted: such requests carry the per-boot loopback
//     token and thus survived header stripping).
//  2. It presents X-Gw-Test-Mode-Token matching LLM_GW_TEST_MODE_TOKEN
//     (constant-time compare, same posture as middleware.AdminToken).
//
// Fail-closed in every other case: an unauthorised caller that names a
// non-live mode is downgraded to TestModeLive, so a hostile probe
// cannot toggle the production code path by guessing header values.
// When the env var is unset the secret path is unavailable entirely.
func testModeAllowed(r *http.Request) bool {
	if r == nil {
		return false
	}
	if actor := strings.TrimSpace(r.Header.Get(autoSourceActorHeader)); actor != "" {
		if testModeActors[actor] {
			return true
		}
		// A non-empty actor that is not allowlisted is still a loopback
		// caller; fall through to the secret check rather than failing
		// early, so the same policy applies to every caller shape.
	}
	expected := strings.TrimSpace(os.Getenv(testModeTokenEnv))
	if expected == "" {
		return false
	}
	provided := r.Header.Get(testModeTokenHeader)
	if provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

// autoRouteDecision is the wire format of X-Gw-Auto-Decision. Stable
// JSON schema — clients may parse it for observability.
type autoRouteDecision struct {
	TaskType                  string              `json:"task_type"`
	Confidence                float64             `json:"confidence"`
	Profile                   string              `json:"profile"`
	Classifier                string              `json:"classifier"`
	Reason                    string              `json:"reason"`
	ChosenModel               string              `json:"chosen_model"`
	ChosenRawModel            string              `json:"chosen_raw_model"`
	ChosenCredID              int64               `json:"chosen_credential_id"`
	EnabledFeatures           []string            `json:"enabled_features,omitempty"`
	FilterReasons             []string            `json:"filter_reasons,omitempty"`
	CacheReused               bool                `json:"cache_reused"`
	FallbackUsed              bool                `json:"fallback_used"`
	ExperimentID              string              `json:"experiment,omitempty"`
	Treatment                 autoroute.Treatment `json:"treatment,omitempty"`
	AssignmentVersion         string              `json:"assignment_version,omitempty"`
	AssignmentKeyHash         string              `json:"assignment_key_hash,omitempty"`
	EmbeddingShadowTask       string              `json:"embedding_shadow_task,omitempty"`
	EmbeddingShadowSimilarity *float64            `json:"embedding_shadow_similarity,omitempty"`
	// R48 (2026-09-20) role 路由审计字段。omitempty + 仅在值非空时映射：
	// flag-off / 无角色头时序列化字节与本特性加入前完全一致。
	SessionRole string `json:"session_role,omitempty"`
	TaskKind    string `json:"task_kind,omitempty"`
	// R52 (2026-10-01) role 偏好命中的层："kind" = kind 偏好层（多为轻量池
	// 低价模型）；"mainstream" = 整层缺席后兜底到主流模型。omitempty +
	// 仅非空映射，与 SessionRole/TaskKind 同一约定——flag-off 与兜底层
	// 未命中的请求，序列化字节与本字段加入前完全一致。
	RoleFallbackLayer string `json:"role_fallback_layer,omitempty"`
	// RoutingSource 仅在 role_route 命中时映射到 wire（刻意不全量透出：
	// 其余来源值 V1/V2 早已落库，全量透出会改变 flag-off 字节流）。
	RoutingSource  string               `json:"routing_source,omitempty"`
	CandidatesTop3 []autoRouteCandidate `json:"candidates_top3"`
	// ClassifierUsage is server-side audit metadata. The response-header writer
	// strips it before returning the decision to clients.
	ClassifierUsage *autoroute.ExternalClassifierUsage `json:"classifier_usage,omitempty"`

	// Process-local inputs for pre-first-byte dispatch recovery. They are not
	// serialized into the response header or audit JSON.
	failoverModels []string
	// reselectModels is the **wide** zero-candidate reselect ladder
	// (canonical model names, hottest first). Process-local only — never
	// serialized into the response header or the auto_decision JSONB.
	// See autoroute/reselect.go for the rationale.
	reselectModels []string
	signals        autoroute.ClassificationSignals
	workType       string

	// Process-local selection snapshot fields. The wire candidate list is an
	// intentionally small audit view; these values preserve the exact winner
	// metrics needed by auto_route_selections without retaining the full
	// autoroute.Decision in protocol handlers.
	selectionCandidateRank   int
	selectionCompositeScore  float64
	selectionAffinityScore   float64
	selectionAffinityApplied bool
	selectionExplore         bool
}

// autoRouteCandidate is one row of the top-N audit list.
//
// CHANNEL_QUALITY_ROUTING（2026-06-28）新增 ChannelQuality / Reliability：
// 4 维评分（intent 0.4 + price 0.2 + channel 0.3 + reliability 0.1）下，
// 这两个维度是"质量优先于价格"策略的核心载体，必须对客户端可见
// （通过 X-Gw-Auto-Decision header）。
type autoRouteCandidate struct {
	Model          string  `json:"model"`
	Score          float64 `json:"composite_score"`
	Price          float64 `json:"price_score"`
	Speed          float64 `json:"speed_score"`
	Stability      float64 `json:"stability_score"`
	Match          float64 `json:"match_score"`
	Pressure       float64 `json:"pressure_score"`
	ContextFit     float64 `json:"context_fit"`
	ChannelQuality float64 `json:"channel_quality,omitempty"` // 0-100，越高越可靠
	Reliability    float64 `json:"reliability,omitempty"`     // 0-100，由 success_rate+p95_latency 推导
	RouteTier      string  `json:"route_tier,omitempty"`
}

// extractSignalsForAuto builds the ClassificationSignals from the
// parsed request body. Conservative estimation — undercounting tokens
// is OK (long_context false negative is acceptable); overcounting is
// also OK (false positive just routes to a long-context-friendly model).
//
// Image detection: scans the messages array for type="image_url" or
// type="image" content parts. Cheap pass; doesn't decode the URL.
//
// Tool detection: counts the tools array length.
//
// Code block detection: looks for ``` (triple-backtick fence) in any
// message content.
//
// Token estimation: ~4 chars per token (English / mixed), CJK chars
// count as ~1.5 tokens each (more efficient packing).
//
// 新增（需求 #1）：IDE 客户端指纹提取（ClientType）
func extractSignalsForAuto(reqBody *chatRequestBody, rawBody []byte) autoroute.ClassificationSignals {
	// ★ A nil reqBody is legal: the Anthropic /v1/messages path has no
	// chatRequestBody parsed yet, and it calls into the alternatives finder
	// (which needs signals for task-type ordering). Reading
	// reqBody.Messages on a nil pointer would panic on an already-failing
	// request — the one place a panic is least acceptable.
	if reqBody == nil {
		reqBody = &chatRequestBody{}
	}
	sigs := autoroute.ClassificationSignals{
		ToolCount:       countToolsInBody(rawBody),
		HasImages:       false,
		HasCodeBlock:    bytes.Contains(rawBody, []byte("```")),
		EstimatedTokens: estimateTokens(rawBody),
		ClientType:      "", // 新增字段，稍后从 HTTP 头提取
	}

	if len(reqBody.Messages) > 0 {
		sigs.MessageCount = countJSONArrayLen(reqBody.Messages)
	}

	// Walk messages to extract system prompt + last user prompt + image parts.
	// Defensive against arbitrary JSON shape; falls back silently on errors.
	var msgs []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(reqBody.Messages, &msgs); err == nil {
		for _, m := range msgs {
			switch strings.ToLower(m.Role) {
			case "system":
				sigs.SystemPrompt += string(m.Content) + "\n"
			case "tool":
				sigs.HasToolResults = true
			case "user":
				// Try string content first; fall back to array of parts
				var s string
				if err := json.Unmarshal(m.Content, &s); err == nil {
					sigs.LastUserPrompt = s
					continue
				}
				var parts []struct {
					Type     string          `json:"type"`
					Text     string          `json:"text"`
					ImageURL json.RawMessage `json:"image_url"`
				}
				if err := json.Unmarshal(m.Content, &parts); err == nil {
					var buf strings.Builder
					for _, p := range parts {
						switch strings.ToLower(p.Type) {
						case "image_url", "image":
							sigs.HasImages = true
						case "text", "":
							buf.WriteString(p.Text)
							buf.WriteByte(' ')
						}
					}
					sigs.LastUserPrompt = buf.String()
				}
			}
		}
	}
	sigs.Language = detectLanguage(sigs.LastUserPrompt + sigs.SystemPrompt)
	return sigs
}

// estimateTokens uses a conservative heuristic: 4 bytes per token for
// latin/ASCII, 2 tokens per CJK rune (comment contract: 1 CJK char ≈ 1.5-2).
// Returns 0 for empty input.
//
// H-5 (audit round2): the former single accumulator divided CJK counts by 4
// too, valuing one CJK char at ~0.5 tokens and never tripping the
// long_context route gate for Chinese requests.
func estimateTokens(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	asciiBytes := 0
	cjkRunes := 0
	for i := 0; i < len(b); {
		r, size := decodeRune(b[i:])
		if r >= 0x4E00 && r <= 0x9FFF {
			cjkRunes++
		} else {
			asciiBytes += size
		}
		i += size
	}
	// ASCII: ~4 bytes per token. CJK: ~2 tokens per rune (conservative side
	// of 1.5-2; overestimating is the safe direction for long-context gating).
	return asciiBytes/4 + cjkRunes*2
}

// decodeRune decodes one UTF-8 rune from b. Returns (r, n). On invalid
// input returns (U+FFFD, 1) — best-effort, never panics.
func decodeRune(b []byte) (rune, int) {
	if len(b) == 0 {
		return 0, 0
	}
	c := b[0]
	switch {
	case c < 0x80:
		return rune(c), 1
	case c < 0xC0:
		return 0xFFFD, 1
	case c < 0xE0:
		if len(b) < 2 {
			return 0xFFFD, 1
		}
		return rune(c&0x1F)<<6 | rune(b[1]&0x3F), 2
	case c < 0xF0:
		if len(b) < 3 {
			return 0xFFFD, 1
		}
		return rune(c&0x0F)<<12 | rune(b[1]&0x3F)<<6 | rune(b[2]&0x3F), 3
	default:
		if len(b) < 4 {
			return 0xFFFD, 1
		}
		return rune(c&0x07)<<18 | rune(b[1]&0x3F)<<12 | rune(b[2]&0x3F)<<6 | rune(b[3]&0x3F), 4
	}
}

// detectLanguage returns "zh", "en", or "mixed" based on CJK char density.
func detectLanguage(s string) string {
	cjk, total := 0, 0
	for _, r := range s {
		if r == ' ' || r == '\n' || r == '\t' || r == '\r' {
			continue
		}
		total++
		if r >= 0x4E00 && r <= 0x9FFF {
			cjk++
		}
	}
	if total == 0 {
		return "en"
	}
	ratio := float64(cjk) / float64(total)
	switch {
	case ratio > 0.5:
		return "zh"
	case ratio > 0.15:
		return "mixed"
	default:
		return "en"
	}
}

// countJSONArrayLen counts the number of top-level elements in a JSON array.
// Returns 0 if the input is not a valid JSON array.
func countJSONArrayLen(raw json.RawMessage) int {
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return 0
	}
	return len(arr)
}

// maybeResolveAuto inspects the parsed request and, if it's an auto-route
// request (model == "auto"), runs the decider and rewrites the body so
// the chosen model is what gets sent upstream.
//
// Parameters:
//   - reqBody    : the parsed chat request
//   - rawBody    : the original request bytes (used for token estimation)
//   - r          : the HTTP request (for X-Gw-Auto-Profile / X-Gw-Task-Hint)
//   - apiKeyID   : the resolved API key ID (0 for unauthenticated)
//
// Returns:
//   - newBody     : possibly-rewritten body bytes (nil if not auto or
//     no rewrite performed)
//   - decision    : non-nil when auto-route ran (success or failure)
//   - shouldFail  : true when auto-route was attempted and failed;
//     caller should return 502 immediately
//
// On non-auto requests, returns (nil, nil, false) — zero overhead.
func (h *ChatHandler) maybeResolveAuto(reqBody *chatRequestBody, rawBody []byte, r *http.Request, apiKeyID int) ([]byte, *autoRouteDecision, bool) {
	if reqBody.Model != autoRequestMagic {
		return nil, nil, false
	}
	if h.decider == nil {
		// No decider wired → fall back to default model
		reqBody.Model = autoFallbackModel()
		return rewriteBodyWithModel(rawBody, autoFallbackModel()), nil, false
	}

	sigs := extractSignalsForAuto(reqBody, rawBody)
	// 从 HTTP 头 + 系统提示词语义匹配提取客户端/智能体类型
	sigs.ClientType = extractClientTypeWithPrompt(r, sigs.SystemPrompt)
	// R48 (2026-09-20): 会话角色识别——X-Gw-Agent-Role 声明为主，
	// 网关内部 loopback 的 X-Gw-Source-Actor 推断为辅（该头已被 R35-R1
	// 中间件按 loopback 令牌剥离，到达此处只可能可信）。
	sigs.AgentRole = autoroute.ResolveAgentRoleFromHeaders(
		r.Header.Get(autoroute.AgentRoleHeader),
		r.Header.Get(autoSourceActorHeader),
	)

	headerProfile := r.Header.Get(autoProfileHeader)
	taskHint := autoroute.TaskType(r.Header.Get(autoTaskHintHeader))

	// Extract session ID for intent caching.
	// v2.0.4: if session ID present, Decider reuses the cached intent
	// (10min TTL) instead of reclassifying on every request.
	sessionID := r.Header.Get("X-Gw-Session-Id")
	if sessionID == "" {
		sessionID = r.Header.Get("X-Session-Id")
	}

	// Carry the request id into the Decider so the affinity explore bucket can
	// hash on it (deterministic per-request sampling). X-Request-Id is stamped
	// upstream before this handler runs; if absent, affinity explore is skipped
	// and the request is scored with affinity applied normally.
	reqCtx := r.Context()
	if rid := r.Header.Get("X-Request-Id"); rid != "" {
		reqCtx = autoroute.WithRequestID(reqCtx, rid)
	}
	// R37 (R35-R2): carry the caller actor so recordFeedbackAsync can skip
	// gateway-synthetic rounds (goal-% shadow rounds, internal loopbacks).
	if actor := r.Header.Get(autoSourceActorHeader); actor != "" {
		reqCtx = autoroute.WithOriginActor(reqCtx, actor)
	}

	reqCtx, taskHint, workType := autoWorkTypeContext(reqCtx, h.decider, r, sigs.LastUserPrompt, taskHint)

	// Extract X-Gw-Agent-Depth header for tier selection degradation.
	// Depth >= 2 triggers tier-c (economy) for nested agent cost optimization.
	// P1 feature (HANDOFF task 4.1).
	if depthStr := strings.TrimSpace(r.Header.Get("X-Gw-Agent-Depth")); depthStr != "" {
		if depth, err := strconv.Atoi(depthStr); err == nil && depth > 0 {
			reqCtx = autoroute.WithAgentDepth(reqCtx, depth)
		}
	}

	decision, err := h.decider.DecideWithFeatureFlags(reqCtx, sigs, apiKeyID, headerProfile, taskHint, sessionID)
	if err != nil {
		// 2026-07-01 P1: surface the real failure instead of masking it.
		//
		// The previous behaviour ("log warn + silently rewrite to fallback
		// model") made DB / Redis / feature-flag outages look like normal
		// auto-route selections in request_logs. Operators saw streams of
		// "auto-route fell back to chat-default" with no signal that the
		// routing data layer was actually broken, which is exactly the
		// class of misleading telemetry the routing-error-transparency
		// work is fighting against
		// (docs/2026-07-01-unknown-error-root-cause.md).
		//
		// Behaviour contract going forward:
		//   1. Always emit ERROR (not WARN) — alerts can fire.
		//   2. Return shouldFail=true so the handler emits 502 + a
		//      transparent error_kind rather than writing a _request_logs
		//      row that looks like a successful auto-route selection.
		//
		// The fallback model rewrite is no longer applied here. Clients
		// retrying with model="..." explicitly continue to work because
		// auto-route resolution is opt-in via the magic "auto" model name.
		slog.Error("auto-route: decider failed - routing data query error",
			"error", err,
			"task_hint", string(taskHint),
			"profile_header", headerProfile,
		)
		return nil, nil, true
	}

	// ★ 2026-12-22（L461／第 330 轮「路由记忆与回切」轮）：**模型级回切** ——
	//   本会话此前因「原模型不可用」而降级（dispatch 换模或 auto 跨请求
	//   重选时落账，见 domains/dispatch/priority_affinity.go 与
	//   reconcileModelDegrade）；若原模型现在已经恢复可路由 ⇒ 切回原模型，
	//   并清除降级记忆。
	//
	//   没有这一段时：会话一旦降级就**永久**留在降级模型上（auto 每次重新
	//   选路也不会优先原模型），原模型恢复与否对会话毫无影响。
	h.reconcileModelDegrade(reqCtx, sessionID, decision)

	reqBody.Model = decision.ChosenModel
	rewritten := rewriteBodyWithModel(rawBody, decision.ChosenModel)
	wire := decisionToWire(decision)
	if wire != nil {
		wire.failoverModels = append([]string(nil), decision.TierFailoverModels...)
		wire.signals = sigs
		wire.workType = workType
	}

	// Record the selection for the feedback loop. IDs and numbers only — no
	// prompt or conversation content (see telemetry.AutoSelection). Best-effort,
	// non-blocking: the async writer drops on a full queue rather than stalling.
	//
	// Pass the wire we already built (it carries wire.signals) — re-deriving a
	// fresh wire here loses the signals, and ExtractStructuredFeatures would
	// then compute every bucket from empty prompts (language=unknown, xs,
	// constant content_hash), leaving the training columns useless.
	recordAutoSelectionFromWire(r, sessionID, wire)

	return rewritten, wire, false
}

// reconcileModelDegrade applies the session's model-level routing memory after
// the auto decider has produced a decision.
//
// 2026-12-28（批判式审计修正）：模型级记忆/回切原先只在 chat completions
// 路径接线，且只在「同一请求内 dispatch 换模」时落账。因此：
//   - /v1/messages 与 /v1/responses 的 auto 请求从不回切（也不清记忆）；
//   - 若原模型在决策前就已被可用性过滤剔除、auto 下一轮直接改选模型 B，
//     同请求内没有发生 dispatch 模型切换 ⇒ 没有降级记忆 ⇒ 原模型 A 恢复
//     后会话永远回不去（跨请求重选缺口）。
//
// 现在三种协议共用本函数，并补上跨请求记忆：
//   - 已有降级记录（A → B）：决策回到 A ⇒ 清记忆；仍停在 B 且 A 实时可
//     路由 ⇒ 切回 A 并清记忆；决策落到第三方 C ⇒ 尊重决策器的当场判断，
//     仅当原降级目标 B 也已不可路由时把 fallback 前移为 C（保留 origin A）；
//   - 没有降级记录：若本会话上一次成功模型与本次决策不同，且上一次模型
//     当前**不可路由** ⇒ 记下 A → B（可用性驱动的模型降级）；若 A 仍可
//     路由（普通任务切换 / 评分变化）则不制造降级记忆；
//   - 会话存储读写失败一律 best-effort，不阻断本次请求的交付。
func (h *ChatHandler) reconcileModelDegrade(ctx context.Context, sessionID string, decision *autoroute.Decision) {
	if h == nil || h.sessionPref == nil || sessionID == "" || decision == nil {
		return
	}
	if deg, ok := h.sessionPref.GetDegraded(ctx, sessionID); ok && deg.OriginModel != "" {
		switch {
		case deg.OriginModel == decision.ChosenModel:
			// 原模型本身又被选中了 ⇒ 降级结束，清记忆。
			_ = h.sessionPref.ClearDegraded(ctx, sessionID)
		case deg.FallbackModel != "" && decision.ChosenModel == deg.FallbackModel:
			// ★ 守卫（L461 补记 · 顾问复审发现）：只有「会话仍停在降级
			// 目标模型上」才允许强制切回原模型。
			//
			// 为什么要有这道守卫：降级记录里没有 task type / 请求意图，
			// 若决策器此刻自行改选了第三个模型 C（那是它对本次请求的
			// 当场判断），强行切回 origin 会覆盖决策器的判断 ⇒ 把会话
			// 钉到一个与本次请求不匹配的模型上。
			//
			// 守卫只挡「决策落在第三方模型」这一种；降级路径上的会话
			// （决策 = 记录的 fallback）照常回切。
			if applyModelFailback(decision, deg, h.originalModelRoutable(ctx, decision, deg.OriginModel)) {
				slog.Info("auto-route: switching back to the original model",
					"session_id", sessionID,
					"original_model", deg.OriginModel,
					"fallback_model", deg.FallbackModel,
					"degraded_at", deg.At,
				)
				_ = h.sessionPref.ClearDegraded(ctx, sessionID)
			}
		default:
			// 决策落在了第三个模型上 ⇒ 不强制回原模型。如果记录的降级
			// 目标 B 自己也已经不可路由，就把 fallback 前移到 C（origin 链
			// 仍保留 A）⇒ 后续 A 恢复、决策仍落在 C 时也能自动回切；若 B
			// 仍然可路由（只是决策器按任务改了主意），保持记录不动。
			if deg.FallbackModel != "" && !h.originalModelRoutable(ctx, decision, deg.FallbackModel) {
				if err := h.sessionPref.MarkDegraded(ctx, sessionID, deg.OriginModel, decision.ChosenModel, "auto_reselect"); err == nil {
					slog.Info("auto-route: advanced degraded fallback model",
						"session_id", sessionID,
						"original_model", deg.OriginModel,
						"previous_fallback", deg.FallbackModel,
						"fallback_model", decision.ChosenModel,
					)
				}
			}
		}
		return
	}

	// 没有降级记录：识别「跨请求可用性降级」。上一次成功模型 A 与本次
	// 决策 B 不同，且 A 当前确实不可路由 ⇒ 记下 A → B；否则只是正常
	// 的任务/评分切换，不得制造降级记忆。
	prev, found := h.sessionPref.Get(ctx, sessionID)
	if !found || prev == nil || prev.Model == "" || prev.Model == decision.ChosenModel {
		return
	}
	if h.originalModelRoutable(ctx, decision, prev.Model) {
		return
	}
	if err := h.sessionPref.MarkDegraded(ctx, sessionID, prev.Model, decision.ChosenModel, "auto_reselect"); err == nil {
		slog.Info("auto-route: recorded availability-driven model degrade",
			"session_id", sessionID,
			"original_model", prev.Model,
			"fallback_model", decision.ChosenModel,
		)
	}
}

// originalModelRoutable 回答「原模型现在是否还可路由」。
//
// 2026-12-22（L461）：两个数据源，任一命中即算可路由：
//
//	· 决策对象里的候选面（本次打分候选 / 可路由宽梯子）——决策**未命中
//	  会话意图缓存**时可用；
//	· 决策器直查**实时索引**（autoroute.Decider.ModelRoutable）——会话缓存
//	  命中时决策对象里没有候选面，只有这条能答（生产常态）。
func (h *ChatHandler) originalModelRoutable(ctx context.Context, d *autoroute.Decision, model string) bool {
	if model == "" {
		return false
	}
	if autoModelRoutable(d, model) {
		return true
	}
	if h == nil || h.decider == nil {
		return false
	}
	return h.decider.ModelRoutable(ctx, model)
}

// applyModelFailback decides whether the session should switch back to the
// model it originally asked for.
//
// 2026-12-22 (L461): the decision is made **here**, on the auto decision
// object, before the body is rewritten — so the request that goes upstream is
// served by the original model again.
//
// Three outcomes:
//   - the original model is the current winner ⇒ the degradation is over ⇒
//     clear the memory (switched=false, the winner stays);
//   - the original model is routable again ⇒ switch back to it
//     (switched=true);
//   - the original model is still not routable ⇒ stay on the fallback
//     (switched=false, the memory is kept for the next request).
//
// routable is supplied by the caller because the answer needs the **live
// index** (the decision object carries no candidate list on a session-intent
// cache hit — see autoroute/model_routable.go).
func applyModelFailback(d *autoroute.Decision, deg *session.RouteDegrade, routable bool) bool {
	if d == nil || deg == nil || deg.OriginModel == "" {
		return false
	}
	if deg.OriginModel == d.ChosenModel {
		return false
	}
	if !routable {
		return false
	}
	d.ChosenModel = deg.OriginModel
	// The credential / upstream raw model are re-resolved by the router during
	// execution ⇒ the decision-time values no longer describe who serves the
	// request. Clearing them keeps the audit trail honest instead of pointing
	// at a credential that never ran.
	d.ChosenCredentialID = 0
	d.ChosenRawModel = ""
	return true
}

// autoModelRoutable 判断某个模型在本次 auto 决策里**当前是否可路由**。
//
// 2026-12-22（L461／第 330 轮「路由记忆与回切」轮）：判据来自 auto 决策
// 的两个候选视图，它们都经过**同一套实时可用性过滤**（autoroute 的硬门：
// 凭据可用态 / 配额态 / 熔断 / 绑定可用位 / 节点探针）：
//
//	· Decision.ReselectCandidates —— 「当前可路由模型」的宽梯子
//	  （autoroute/reselect.go），不含本次被选中的那个；
//	· Decision.CandidatesTopN —— 本次决策实际打分过的候选（审计视图，
//	  截断到 top-N），含被选中的那个。
//
// 原模型出现在其中任一 ⇒ 它已经恢复 ⇒ 可以切回；都不在 ⇒ 它当前仍然不可用
// （继续留在降级模型上）。
func autoModelRoutable(d *autoroute.Decision, model string) bool {
	if d == nil || model == "" {
		return false
	}
	if d.ChosenModel == model {
		return true
	}
	for _, candidate := range d.ReselectCandidates {
		if candidate == model {
			return true
		}
	}
	for _, scored := range d.CandidatesTopN {
		if scored.Candidate.CanonicalName == model {
			return true
		}
	}
	return false
}

// recordAutoSelectionFromWire is the protocol-neutral selection sink used by
// non-chat handlers after their final gateway session has been resolved. The
// wire carries the same IDs, decision snapshot, and process-local winner
// metrics as the originating Decision, without retaining prompt content.
func recordAutoSelectionFromWire(r *http.Request, sessionID string, wire *autoRouteDecision) {
	if r == nil || wire == nil {
		return
	}
	telemetry.WriteAutoSelection(buildAutoSelection(r, sessionID, wire))
}

// buildAutoSelection translates the resolved wire into a telemetry row. The
// structured features MUST be derived from wire.signals — the signals the
// decider actually saw. Deriving them from a fresh/zero-value signals struct
// yields degenerate training columns (language=unknown, xs buckets, a single
// content_hash for every request; the 2026-09-07 dataset defect).
func buildAutoSelection(r *http.Request, sessionID string, wire *autoRouteDecision) telemetry.AutoSelection {
	// Extract structured features v1 from signals (non-reversible, privacy-safe)
	features := autoroute.ExtractStructuredFeatures(wire.signals, wire.Profile)

	return telemetry.AutoSelection{
		RequestID:         r.Header.Get("X-Request-Id"),
		SessionID:         sessionID,
		TaskID:            sanitizeRequestCorrelationID(r.Header.Get("X-Gw-Task-Id")),
		TaskType:          wire.TaskType,
		Profile:           wire.Profile,
		Classifier:        wire.Classifier,
		Confidence:        wire.Confidence,
		ChosenModel:       wire.ChosenModel,
		CandidateRank:     maxInt(wire.selectionCandidateRank, 1),
		CompositeScore:    wire.selectionCompositeScore,
		AffinityScore:     wire.selectionAffinityScore,
		AffinityApplied:   wire.selectionAffinityApplied,
		Explore:           wire.selectionExplore,
		FallbackUsed:      wire.FallbackUsed,
		ExperimentID:      wire.ExperimentID,
		Treatment:         string(wire.Treatment),
		AssignmentVersion: wire.AssignmentVersion,
		AssignmentKeyHash: wire.AssignmentKeyHash,
		// Structured features v1 (privacy-safe, non-reversible)
		DetectedLanguage:       features.DetectedLanguage,
		PromptLengthBucket:     features.PromptLengthBucket,
		ContextLengthBucket:    features.ContextLengthBucket,
		TurnCountBucket:        features.TurnCountBucket,
		HasCodeIndicator:       features.HasCodeIndicator,
		HasMathIndicator:       features.HasMathIndicator,
		HasTableIndicator:      features.HasTableIndicator,
		HasMultimediaIndicator: features.HasMultimediaIndicator,
		IntentCategory:         features.IntentCategory,
		DomainHint:             features.DomainHint,
		ComplexityBucket:       features.ComplexityBucket,
		LatencySensitive:       features.LatencySensitive,
		CostSensitive:          features.CostSensitive,
		FeatureVersion:         features.FeatureVersion,
		ContentHash:            features.ContentHash,
		// R50 (migration 731): role-route attribution — flag-off 时三值皆空
		//（wire 只在 flag on 时透出 SessionRole/TaskKind，RoutingSource 仅
		// role_route 命中时非空），旧行为字节不变。
		SessionRole:   wire.SessionRole,
		TaskKind:      wire.TaskKind,
		RoutingSource: wire.RoutingSource,
		// R52: 兜底层归属只进 wire JSON（X-Gw-Auto-Decision 头 +
		// _request_logs.auto_decision JSONB，查询用
		// auto_decision->>'role_fallback_layer'）。**刻意不进**
		// telemetry.AutoSelection：那是 migration 731 建的选型学习分析表，
		// 加列要新迁移 + 回填 + nullability 决策，而本字段是"这次选了
		// 第几层偏好"的诊断信息，不是 (task_type, profile) 奖励单元的
		// 输入——不进它不污染学习样本，缺它只是少一个分析维度。
	}
}

func maxInt(value, fallback int) int {
	if value < 1 {
		return fallback
	}
	return value
}

// rewriteBodyWithModel produces a copy of the body with the model field
// replaced. Returns the original bytes on parse failure (best-effort —
// upstream provider will see the literal string "auto" and may 400).
func rewriteBodyWithModel(body []byte, newModel string) []byte {
	if len(body) == 0 {
		return body
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	m["model"] = newModel
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}

// decisionToWire converts an autoroute.Decision to the wire format.
func decisionToWire(d *autoroute.Decision) *autoRouteDecision {
	if d == nil {
		return nil
	}
	wire := &autoRouteDecision{
		TaskType:            string(d.TaskType),
		Confidence:          d.Confidence,
		Profile:             string(d.Profile),
		Classifier:          d.Classifier,
		ClassifierUsage:     d.ExternalUsage,
		Reason:              d.Reason,
		ChosenModel:         d.ChosenModel,
		ChosenRawModel:      d.ChosenRawModel,
		ChosenCredID:        d.ChosenCredentialID,
		EnabledFeatures:     d.EnabledFeatures,
		FilterReasons:       d.FilterReasons,
		CacheReused:         d.CacheReused,
		FallbackUsed:        d.FallbackUsed,
		ExperimentID:        d.ExperimentID,
		Treatment:           d.Treatment,
		AssignmentVersion:   d.AssignmentVersion,
		AssignmentKeyHash:   d.AssignmentKeyHash,
		EmbeddingShadowTask: d.EmbeddingShadowTask,
		// R48: 仅非空时透出，flag-off wire 字节不变。
		SessionRole: d.SessionRole,
		TaskKind:    d.TaskKind,
		// R52: 同约定，仅非空时透出。
		RoleFallbackLayer: d.RoleFallbackLayer,
	}
	// R48: routing_source 仅 role_route 命中时出现在 wire（见字段注释）。
	if d.RoutingSource == "role_route" {
		wire.RoutingSource = d.RoutingSource
	}
	if d.EmbeddingShadowTask != "" {
		similarity := d.EmbeddingShadowSimilarity
		wire.EmbeddingShadowSimilarity = &similarity
	}
	// 根修 5：宽退路池透传到进程内字段（不进响应头 / 不进审计 JSON）。
	wire.reselectModels = append([]string(nil), d.ReselectCandidates...)
	for i, c := range d.CandidatesTopN {
		wire.CandidatesTop3 = append(wire.CandidatesTop3, autoRouteCandidate{
			Model:          c.Candidate.CanonicalName,
			Score:          c.Breakdown.Composite,
			Price:          c.Breakdown.PriceScore,
			Speed:          c.Breakdown.SpeedScore,
			Stability:      c.Breakdown.StabilityScore,
			Match:          c.Breakdown.MatchScore,
			Pressure:       c.Breakdown.PressureScore,
			ContextFit:     c.Breakdown.ContextFit,
			ChannelQuality: c.Breakdown.ChannelQuality,
			Reliability:    c.Breakdown.Reliability,
			RouteTier:      c.Breakdown.RouteTier,
		})
		if c.Candidate.CanonicalName == d.ChosenModel {
			wire.selectionCandidateRank = i + 1
			wire.selectionCompositeScore = c.Breakdown.Composite
			wire.selectionAffinityScore = c.Breakdown.Affinity
			wire.selectionAffinityApplied = c.Breakdown.AffinityApplied
			wire.selectionExplore = c.Breakdown.Explore
		}
	}
	return wire
}

// capDecisionSize truncates wire.CandidatesTop3 from the tail until
// serialisation fits in maxWireDecisionBytes. Always keeps the chosen
// model (top-1) intact. Returns the (possibly truncated) wire.
func capDecisionSize(wire *autoRouteDecision) *autoRouteDecision {
	if wire == nil || len(wire.CandidatesTop3) == 0 {
		return wire
	}
	for len(wire.CandidatesTop3) > 0 {
		b, err := json.Marshal(wire)
		if err != nil {
			return wire
		}
		if len(b) <= maxWireDecisionBytes {
			return wire
		}
		wire.CandidatesTop3 = wire.CandidatesTop3[:len(wire.CandidatesTop3)-1]
	}
	return wire
}

// writeAutoDecisionHeader serialises the decision as JSON and sets
// the response header. Errors are swallowed (header is best-effort).
func writeAutoDecisionHeader(w http.ResponseWriter, wire *autoRouteDecision) {
	if wire == nil {
		return
	}
	// Vendor usage and estimated spend are internal audit data. Keep them in
	// _request_logs.auto_decision, but do not expose them in a client response.
	clientWire := *wire
	clientWire.ClassifierUsage = nil
	clientWire = *capDecisionSize(&clientWire)
	b, err := json.Marshal(&clientWire)
	if err != nil {
		return
	}
	w.Header().Set(autoHeaderName, string(b))
}

// autoDecisionTrace projects the auto-route classifier and model selection
// into the routing decision log. It returns nil for invalid wire JSON.
func autoDecisionTrace(wireJSON []byte) json.RawMessage {
	var wire autoRouteDecision
	if err := json.Unmarshal(wireJSON, &wire); err != nil {
		return nil
	}
	b, err := json.Marshal(map[string]any{
		"source":               "auto_route",
		"task_type":            wire.TaskType,
		"fallback_used":        wire.FallbackUsed,
		"confidence":           wire.Confidence,
		"classifier":           wire.Classifier,
		"chosen_model":         wire.ChosenModel,
		"chosen_raw_model":     wire.ChosenRawModel,
		"chosen_credential_id": wire.ChosenCredID,
	})
	if err != nil {
		return nil
	}
	return b
}

// SetAutoRoute wires the autoroute decider. Call from main.go at startup.
// Passing nil disables auto-route (the handler falls back to default model
// for any model="auto" request).
func (h *ChatHandler) SetAutoRoute(d *autoroute.Decider) {
	h.decider = d
}

// countToolsInBody returns the length of the top-level "tools" array.
func countToolsInBody(body []byte) int {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return 0
	}
	toolsRaw, ok := obj["tools"]
	if !ok || len(toolsRaw) == 0 || string(toolsRaw) == "null" {
		return 0
	}
	return countJSONArrayLen(toolsRaw)
}

// mockChatResponse is the OpenAI-compatible body shape we emit when an
// authorised caller asks for a mock / auto-only response. The model field is
// the post-decider chosen model so the client can verify the auto routing
// actually rewrote model="auto" to the expected canonical name; the choice
// stays in X-Gw-Auto-Decision and the body model MUST match it so a downstream
// log scraper can JOIN the two without a lookup table.
type mockChatResponse struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []mockChoice   `json:"choices"`
	Usage   map[string]any `json:"usage"`
	// mock_marker surfaces the test mode and the x-gw-test-mode value back
	// to the caller so a test runner can grep its own response and verify
	// the requested mode was honoured. It is NOT a standard OpenAI field;
	// documented as a test-only extension under X-Gw-Mock-Marker.
	MockMarker string `json:"mock_marker,omitempty"`
}

type mockChoice struct {
	Index        int            `json:"index"`
	Message      map[string]any `json:"message"`
	FinishReason string         `json:"finish_reason"`
}

// mockAutoResponseContent is the assistant message we return for a mock
// chat completion. It is intentionally short and self-describing so a human
// inspecting the response can tell the answer did not come from a real LLM.
const mockAutoResponseContent = "[auto-test mock] routing decision verified; no upstream call was made."

// mockMarkerHeaders sets the two response headers every mock reply carries.
//
//	X-Gw-Mock-Marker  — the test mode that fired; lets a runner assert the
//	                    mode was honoured without parsing the body.
//	X-Gw-Test-Mode    — the request-time mode, echoed for symmetry with
//	                    other X-Gw-* request/response pairs.
func mockMarkerHeaders(w http.ResponseWriter, mode TestMode) {
	w.Header().Set("X-Gw-Mock-Marker", mode.String())
	w.Header().Set("X-Gw-Test-Mode", mode.String())
}

// writeMockChatResponse emits a synthetic OpenAI-format chat completion that
// echoes the auto-routing decision back to the caller and short-circuits the
// dispatch / upstream call. The header set:
//
//	X-Gw-Auto-Decision    — the same wire the live path emits
//	X-Gw-Mock-Marker      — human-readable marker of the test mode that fired
//
// mockModel is the chosen model (post-decider). mode is the parsed TestMode.
// requestID is propagated into the mock body id so a test can correlate
// _request_logs rows with the response.
//
// stream selects the SSE framing. A client that sent "stream": true is
// holding an SSE connection open and will block until the stream is
// terminated by a [DONE] sentinel; replying with a single JSON object
// would leave such a client hanging until its own timeout, and an SDK
// would fail to parse it. See writeMockChatStream.
func writeMockChatResponse(w http.ResponseWriter, mode TestMode, requestID, mockModel string, stream bool) {
	if stream {
		writeMockChatStream(w, mode, requestID, mockModel)
		return
	}
	body := mockChatResponse{
		ID:      "chatcmpl-mock-" + requestID,
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   mockModel,
		Choices: []mockChoice{{
			Index: 0,
			Message: map[string]any{
				"role":    "assistant",
				"content": mockAutoResponseContent,
			},
			FinishReason: "stop",
		}},
		Usage: map[string]any{
			"prompt_tokens":     0,
			"completion_tokens": 0,
			"total_tokens":      0,
			"mock":              true,
		},
		MockMarker: mode.String(),
	}
	w.Header().Set("Content-Type", "application/json")
	mockMarkerHeaders(w, mode)
	w.WriteHeader(http.StatusOK)
	//nolint:errcheck // best-effort; HTTP write error is terminal for the response anyway
	_ = json.NewEncoder(w).Encode(body)
}

// writeSSEFrame writes one `data: <json>` SSE frame plus the blank line
// separator the SSE grammar requires. Shared by all three protocol
// mock stream writers.
func writeSSEFrame(w http.ResponseWriter, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	//nolint:errcheck // best-effort; client disconnect ends the response anyway
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
}

// writeSSEEvent writes one named SSE event (`event: <name>` + data),
// required by the Anthropic and Responses stream grammars.
func writeSSEEvent(w http.ResponseWriter, event string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	//nolint:errcheck
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
}

// writeMockChatStream emits the OpenAI chat-completions SSE framing:
// a role delta, a content delta carrying the marker text, a finish
// chunk, and the terminating `data: [DONE]` sentinel. Without the
// sentinel an SSE reader never sees end-of-stream.
func writeMockChatStream(w http.ResponseWriter, mode TestMode, requestID, mockModel string) {
	id := "chatcmpl-mock-" + requestID
	created := time.Now().Unix()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	mockMarkerHeaders(w, mode)
	w.WriteHeader(http.StatusOK)

	chunk := func(delta map[string]any, finish any) map[string]any {
		return map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   mockModel,
			"choices": []map[string]any{{
				"index":         0,
				"delta":         delta,
				"finish_reason": finish,
			}},
		}
	}
	writeSSEFrame(w, chunk(map[string]any{"role": "assistant", "content": ""}, nil))
	writeSSEFrame(w, chunk(map[string]any{"content": mockAutoResponseContent}, nil))
	writeSSEFrame(w, chunk(map[string]any{}, "stop"))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	//nolint:errcheck
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// writeMockMessagesResponse emits a synthetic Anthropic-format /v1/messages
// response. Mirror of writeMockChatResponse for the Anthropic protocol —
// same shape (content blocks), same MockMarker, same X-Gw-Mock-Marker
// response header so test runners can find the mark regardless of endpoint.
func writeMockMessagesResponse(w http.ResponseWriter, mode TestMode, requestID, mockModel string, stream bool) {
	if stream {
		writeMockMessagesStream(w, mode, requestID, mockModel)
		return
	}
	body := map[string]any{
		"id":            "msg-mock-" + requestID,
		"type":          "message",
		"role":          "assistant",
		"model":         mockModel,
		"stop_reason":   "end_turn",
		"stop_sequence": nil,
		"content": []map[string]any{
			{"type": "text", "text": mockAutoResponseContent},
		},
		"usage": map[string]any{
			"input_tokens":  0,
			"output_tokens": 0,
			"mock":          true,
		},
		"mock_marker": mode.String(),
	}
	w.Header().Set("Content-Type", "application/json")
	mockMarkerHeaders(w, mode)
	w.WriteHeader(http.StatusOK)
	//nolint:errcheck
	_ = json.NewEncoder(w).Encode(body)
}

// writeMockMessagesStream emits the Anthropic Messages SSE grammar:
// message_start → content_block_start → content_block_delta →
// content_block_stop → message_delta → message_stop. The event names and
// their order are part of the protocol contract; an SDK that sees them
// out of order (or missing message_stop) treats the turn as truncated.
func writeMockMessagesStream(w http.ResponseWriter, mode TestMode, requestID, mockModel string) {
	id := "msg-mock-" + requestID

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	mockMarkerHeaders(w, mode)
	w.WriteHeader(http.StatusOK)

	writeSSEEvent(w, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            id,
			"type":          "message",
			"role":          "assistant",
			"model":         mockModel,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":  0,
				"output_tokens": 0,
			},
		},
	})
	writeSSEEvent(w, "content_block_start", map[string]any{
		"type":          "content_block_start",
		"index":         0,
		"content_block": map[string]any{"type": "text", "text": ""},
	})
	writeSSEEvent(w, "content_block_delta", map[string]any{
		"type":  "content_block_delta",
		"index": 0,
		"delta": map[string]any{"type": "text_delta", "text": mockAutoResponseContent},
	})
	writeSSEEvent(w, "content_block_stop", map[string]any{
		"type":  "content_block_stop",
		"index": 0,
	})
	writeSSEEvent(w, "message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": 0},
	})
	writeSSEEvent(w, "message_stop", map[string]any{"type": "message_stop"})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// writeMockResponsesResponse emits a synthetic OpenAI Responses API
// (/v1/responses) shape. Mirror of writeMockChatResponse for the Responses
// protocol.
func writeMockResponsesResponse(w http.ResponseWriter, mode TestMode, requestID, mockModel string, stream bool) {
	if stream {
		writeMockResponsesStream(w, mode, requestID, mockModel)
		return
	}
	body := map[string]any{
		"id":         "resp-mock-" + requestID,
		"object":     "response",
		"created_at": time.Now().Unix(),
		"model":      mockModel,
		"status":     "completed",
		"output": []map[string]any{
			{
				"type":    "message",
				"role":    "assistant",
				"content": []map[string]any{{"type": "output_text", "text": mockAutoResponseContent}},
			},
		},
		"usage": map[string]any{
			"input_tokens":  0,
			"output_tokens": 0,
			"mock":          true,
		},
		"mock_marker": mode.String(),
	}
	w.Header().Set("Content-Type", "application/json")
	mockMarkerHeaders(w, mode)
	w.WriteHeader(http.StatusOK)
	//nolint:errcheck
	_ = json.NewEncoder(w).Encode(body)
}

// writeMockResponsesStream emits the OpenAI Responses SSE grammar:
// response.created → response.output_item.added →
// response.output_text.delta → response.output_item.done →
// response.completed. The terminal response.completed event is what a
// Responses SDK waits for; without it the client blocks.
func writeMockResponsesStream(w http.ResponseWriter, mode TestMode, requestID, mockModel string) {
	id := "resp-mock-" + requestID
	created := time.Now().Unix()

	shell := func(status string) map[string]any {
		return map[string]any{
			"id":          id,
			"object":      "response",
			"created_at":  created,
			"model":       mockModel,
			"status":      status,
			"output":      []any{},
			"usage":       nil,
			"mock_marker": mode.String(),
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	mockMarkerHeaders(w, mode)
	w.WriteHeader(http.StatusOK)

	writeSSEEvent(w, "response.created", map[string]any{
		"type": "response.created", "response": shell("in_progress"),
	})
	writeSSEEvent(w, "response.output_item.added", map[string]any{
		"type":         "response.output_item.added",
		"output_index": 0,
		"item": map[string]any{
			"type": "message", "id": id + "-msg", "role": "assistant", "content": []any{},
		},
	})
	writeSSEEvent(w, "response.output_text.delta", map[string]any{
		"type":         "response.output_text.delta",
		"output_index": 0,
		"item_id":      id + "-msg",
		"delta":        mockAutoResponseContent,
	})
	writeSSEEvent(w, "response.output_text.done", map[string]any{
		"type":         "response.output_text.done",
		"output_index": 0,
		"item_id":      id + "-msg",
		"text":         mockAutoResponseContent,
	})
	writeSSEEvent(w, "response.output_item.done", map[string]any{
		"type":         "response.output_item.done",
		"output_index": 0,
		"item": map[string]any{
			"type": "message", "id": id + "-msg", "role": "assistant",
			"content": []map[string]any{{"type": "output_text", "text": mockAutoResponseContent}},
		},
	})
	completed := shell("completed")
	completed["output"] = []map[string]any{{
		"type":    "message",
		"id":      id + "-msg",
		"role":    "assistant",
		"content": []map[string]any{{"type": "output_text", "text": mockAutoResponseContent}},
	}}
	completed["usage"] = map[string]any{
		"input_tokens": 0, "output_tokens": 0, "mock": true,
	}
	writeSSEEvent(w, "response.completed", map[string]any{
		"type": "response.completed", "response": completed,
	})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// Keep existing auto-route fields while adding the actual dispatch evaluation.
func mergeExecutionTrace(trace *executors.Trace, autoTrace json.RawMessage) json.RawMessage {
	execution, _ := json.Marshal(trace)
	if len(autoTrace) == 0 {
		return execution
	}
	var fields, executionFields map[string]json.RawMessage
	if json.Unmarshal(autoTrace, &fields) != nil || fields == nil ||
		json.Unmarshal(execution, &executionFields) != nil {
		return execution
	}
	for key, value := range executionFields {
		fields[key] = value
	}
	merged, _ := json.Marshal(fields)
	return merged
}
