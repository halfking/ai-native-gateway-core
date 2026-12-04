package streaming

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/sessionid"
)

type RequestIdentity struct {
	RequestID       string
	ClientRequestID string
	TenantID        string
	APIKeyID        int
	ClientType      string
	ClientModel     string
	SessionID       string
	UserKey         string
	// SubAgents (2026-09-03) — parsed snapshot from X-Gw-Sub-Agents header.
	// Empty when the header is missing or malformed. Used by the goal hook
	// (sub-agent gate) and the goal-mode continue payload builder.
	SubAgents SubAgentSnapshot
}

// initializeRequestIdentity establishes one stable request and provisional
// gateway-session identity even when middleware is bypassed by direct tests.
func initializeRequestIdentity(r *http.Request) RequestIdentity {
	identity := RequestIdentity{TenantID: "default"}
	if r == nil {
		identity.RequestID = generateRequestID()
		identity.SessionID = generateSystemSessionID()
		return identity
	}
	identity.RequestID = strings.TrimSpace(r.Header.Get("X-Request-Id"))
	if identity.RequestID == "" {
		identity.RequestID = generateRequestID()
		r.Header.Set("X-Request-Id", identity.RequestID)
	}
	identity.ClientRequestID = strings.TrimSpace(r.Header.Get("X-Gw-Client-Request-Id"))
	if identity.ClientRequestID == "" {
		identity.ClientRequestID = strings.TrimSpace(r.Header.Get("X-Client-Request-Id"))
	}
	identity.SessionID = sessionid.FromGatewayHeader(r.Header)
	if identity.SessionID == "" {
		// 2026-09-08: a stable legacy client identity (e.g. ZCode's
		// bare-UUID x-session-id) must win over the provisional random.
		// Stamping a fresh gw_<uuid> here shadowed the client's id, and the
		// chat handler then honored the RANDOM one — request rows from one
		// client conversation never grouped and session turns stayed at 1.
		if legacy := extractSessionIDFromHeaders(r); legacy != "" {
			identity.SessionID = deriveGatewaySessionID(legacy)
		} else {
			identity.SessionID = generateSystemSessionID()
		}
		r.Header.Set("X-Gw-Session-Id", identity.SessionID)
	}
	identity.ClientType = strings.TrimSpace(r.Header.Get("X-Gw-Client-Type"))
	identity.SubAgents = parseSubAgentsHeader(r.Header.Get(SubAgentHeader))
	return identity
}

func sanitizeGwSessionHeader(v string) string {
	s := sanitizeRequestCorrelationID(v)
	if s == "" {
		return ""
	}
	// Accept the three gateway-namespaced session-id prefixes:
	//   gw_<uuid>  — user main session
	//   gt_<...>   — auto-title branch session (admin/auto_title_generator.go)
	//   gs_<...>   — auto-summary branch session (admin/auto_summary_generator.go)
	// Treat plain UUID-style values as client metadata/session identifiers,
	// not gateway session IDs. Branch prefixes MUST stay in sync with the
	// X-Gw-Session-Id header set by the auto-title / auto-summary loopback
	// callers; otherwise the loopback's session_id is silently dropped and
	// the resulting _request_logs_hot row shows a fresh gw_<uuid>.
	if !strings.HasPrefix(s, "gw_") && !strings.HasPrefix(s, "gt_") && !strings.HasPrefix(s, "gs_") {
		return ""
	}
	return s
}

// isBranchSessionID reports whether the already-sanitized session id belongs to
// an auto-generated background branch rather than a user-facing main session.
// The two namespaces are written by the auto-title / auto-summary loopback
// (admin/auto_title_generator.go, admin/auto_summary_generator.go) and MUST be
// preserved verbatim on the request log row so operators can SQL:
//
//	WHERE gw_session_id LIKE 'gt\_%' ESCAPE '\'   -- every auto-title row
//	WHERE gw_session_id LIKE 'gs\_%' ESCAPE '\'   -- every auto-summary row
//
// They must NOT be auto-created/migrated into a fresh gw_<uuid> by the chat
// handler's ErrSessionNotFound fallback, nor written into the no-session
// "last system session" resume pointer. The prefixes MUST stay in sync with
// sanitizeGwSessionHeader above.
func isBranchSessionID(sessionID string) bool {
	return strings.HasPrefix(sessionID, "gt_") || strings.HasPrefix(sessionID, "gs_")
}

// Deprecated (2026-09-08 结构审计): 仅身份契约单测引用。导出的非生产入口
// 不再对齐 deriveGatewaySessionID 的确定性映射(会 mint 随机 gw_),新代码
// 一律走生产 handler 的 initializeRequestIdentity 路径,防止复活
// b02a5c385 修掉的"随机 gw_ 覆写客户端稳定 id"缺陷。下轮清理候选。
//
// InitializeRequestIdentity is the exported helper that establishes one
// stable request identity (server-issued request_id, optional client
// request_id, and a provisional gateway session id) at the HTTP
// boundary. It mirrors the contract used by the production ChatHandler
// pipeline so that new callers (and tests that bypass the full
// ChatHandler) get identical behaviour:
//
//   - request_id: prefers the inbound X-Request-Id (set by the
//     RequestIDMiddleware); if absent, generates a fresh value and
//     writes it back to BOTH the request header (so downstream
//     middleware / audit / telemetry see it) AND the response header
//     (so the client can correlate on the way back).
//   - client_request_id: reads X-Gw-Client-Request-Id first, then
//     falls back to the legacy X-Client-Request-Id; if non-empty and
//     different from request_id, writes the canonical
//     X-Client-Request-Id back to the response so legacy clients
//     still see the value they sent.
//   - session_id: reuses ensureSessionID semantics — it RETURNS the
//     resolved id but does NOT mutate the response header. The full
//     session assignment pipeline decides whether to surface the id
//     to the client (after body parsing + DB lookup).
//   - tenant_id: defaults to "default" when no keyInfo context is
//     available; ChatHandler overrides this after API key
//     authentication.
//
// Why this is a separate function (2026-07-28, request-flow audit
// spec §10 Step 2):
//
//   - The internal initializeRequestIdentity(r) helper exists to feed
//     the Messages/Responses/Gemini sub-handlers, which never see
//     http.ResponseWriter directly. They only mutate r.Header for
//     downstream observability, so they don't need the response-side
//     writes.
//   - InitializeRequestIdentity is the version new code SHOULD call:
//     it writes the canonical response headers (X-Request-Id,
//     X-Client-Request-Id) so external clients and proxies can
//     correlate requests even when the upstream middleware is
//     skipped (e.g. integration tests that bypass the router).
//
// This helper MUST stay within the ChatHandler package — it touches
// the package-private RequestIdentity type and reuses the same
// generation functions. Do not move to a shared package without
// lifting RequestIdentity with it.
func InitializeRequestIdentity(r *http.Request, w http.ResponseWriter) RequestIdentity {
	identity := RequestIdentity{TenantID: "default"}

	// request_id: prefer inbound X-Request-Id; generate + write back
	// if missing. Mirror the value to the response header so external
	// clients see the server-issued id even on direct (non-proxied)
	// connections.
	identity.RequestID = strings.TrimSpace(getRequestHeader(r, "X-Request-Id"))
	if identity.RequestID == "" {
		identity.RequestID = generateRequestID()
		setRequestHeader(r, "X-Request-Id", identity.RequestID)
	}
	if w != nil {
		w.Header().Set("X-Request-Id", identity.RequestID)
	}

	// client_request_id: canonical header first, legacy fallback.
	// When non-empty and different from request_id, surface it on the
	// response so legacy clients can still echo the value back.
	identity.ClientRequestID = strings.TrimSpace(getRequestHeader(r, "X-Gw-Client-Request-Id"))
	if identity.ClientRequestID == "" {
		identity.ClientRequestID = strings.TrimSpace(getRequestHeader(r, "X-Client-Request-Id"))
	}
	if identity.ClientRequestID != "" && w != nil && identity.ClientRequestID != identity.RequestID {
		w.Header().Set("X-Client-Request-Id", identity.ClientRequestID)
	}

	// provisional session_id: reuse ensureSessionID semantics. The id
	// is returned for early-failure logging / request_log_context but
	// is NOT written to the response header — the full session
	// assignment pipeline (after body parsing + DB lookup) decides
	// what to surface.
	identity.SessionID = ensureSessionIDIdentity(r)

	identity.ClientType = strings.TrimSpace(getRequestHeader(r, "X-Gw-Client-Type"))
	return identity
}

// getRequestHeader is a nil-safe wrapper around r.Header.Get.
func getRequestHeader(r *http.Request, key string) string {
	if r == nil {
		return ""
	}
	return r.Header.Get(key)
}

// setRequestHeader is a nil-safe wrapper around r.Header.Set.
func setRequestHeader(r *http.Request, key, value string) {
	if r == nil {
		return
	}
	r.Header.Set(key, value)
}

// ensureSessionIDIdentity mirrors the provisional-only behaviour of
// (*ChatHandler).ensureSessionID without taking a *ChatHandler
// receiver — used by InitializeRequestIdentity when called outside
// the full handler pipeline.
//
// Contract (2026-07-28):
//   - returns the client-supplied X-Gw-Session-Id when present and
//     gw_-prefixed
//   - otherwise returns a fresh gw_<uuid> so _request_logs.gw_session_id
//     is never empty
//   - NEVER writes X-Gw-Session-Id back to the response — the
//     canonical session id is decided after body parsing
func ensureSessionIDIdentity(r *http.Request) string {
	if id := sanitizeGwSessionHeader(getRequestHeader(r, "X-Gw-Session-Id")); id != "" {
		return id
	}
	return generateSystemSessionID()
}

// stripLegacyToolCallText removes the legacy "[Tool Call: <name>]\n"
// markers (and the bare arguments JSON that immediately follows them)
// from a stream_text_content blob when the same tool_calls are also
// available as structured data via audit.StreamCapture.ToolCalls.
//
// audit/stream.go ObserveChunk appends both a structured entry
// (sc.ToolCalls, via mergeToolCall) AND a free-text rendering into
// sc.textContent. The latter is preserved for any consumer that reads
// stream_text_content as a unified text preview. When emitTelemetry
// synthesizes a final response_body, however, the structured entries
// must be the SOLE source of truth for tool_calls — otherwise the same
// data appears twice in different shapes and OpenAI Chat Completions
// clients (which expect content to be plain assistant prose and
// tool_calls to be a separate array) reject the response.
//
// The marker format emitted by audit/stream.go is:
//
//	"\n[Tool Call: <name>]\n<arguments-json>"
//
// We strip every "[Tool Call: ...]" marker plus the JSON value that
// follows it on the same logical block. We are deliberately conservative:
// the marker text is a fixed-prefix sentinel that no upstream LLM emits
// in practice, so false-positive stripping is not a concern.
var legacyToolCallMarkerRE = regexp.MustCompile(`(?s)\[Tool Call:[^\]]*\]\n?`)

func stripLegacyToolCallText(s string) string {
	if s == "" {
		return s
	}
	return legacyToolCallMarkerRE.ReplaceAllString(s, "")
}

// ServiceID maps an API key to a (providerID, credentialID) pair.
type ServiceID struct {
	ProviderID   int
	CredentialID int
}
