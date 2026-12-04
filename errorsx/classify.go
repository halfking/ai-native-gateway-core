package errorsx

import (
	"context"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type ErrorKind string

const (
	KindTransient ErrorKind = "transient"
	KindTimeout   ErrorKind = "timeout"
	KindNetwork   ErrorKind = "network"
	KindRateLimit ErrorKind = "rate_limit"
	// KindRateLimitObserved（2026-11-10，审计 F50）覆盖「上游用**请求侧
	// 状态码**回了一个**限流形态**的正文」——即
	//
	//	HTTP 400 + {"error":{"message":"rate limit exceeded"}}
	//
	// ★ 为什么**不复用** KindRateLimit：KindRateLimit 驱动**节点健康阶梯**
	//   （http_429 ⇒ 把 (凭据,模型) 按 5 分钟拉黑；并参与**连败累计** ⇒
	//   3 连败即整凭据 cooling）⇒ 那正是 2026-11-02 事故的放大器本体
	//   （过度冷却上游 ⇒ 全租户 503）。「上游**说了**限流」与「这个**节点**
	//   限流了」是**两件事**：前者是**归因**，后者是**对节点的裁决**。
	//   本 kind 只做前者。
	//
	// ★ 口径：**状态码是上游对「这次请求」的裁决**（见 isRequestRejectionStatus
	//   的注释）。400/404/413/414/422 ⇒ 上游拒收了这次请求 ⇒ 按事故教训
	//   （上游 4xx 不得进入「节点不健康」阶梯）**不得罚节点**。429 才是限流
	//   的**规范**信号，仍然是 KindRateLimit（不得被本 kind 抢走）。
	//
	// ★ 处置（与 KindRequestRejected 同族，详见各闸门）：
	//   · 不拉黑 (凭据,模型)（PenaltyOf ⇒ PenaltyNone）；
	//   · 不参与连败累计（IsRequestSideError ⇒ true ⇒ nodehealth 落
	//     ErrorKindRequest ⇒ effectsFor 返回 nil）；
	//   · 不扇出探针（AutomaticProbePolicyFor ⇒ none）；
	//   · 换一个兄弟候选（DecideNextAction ⇒ ActionSwitchNode）。
	//   —— 但**归因**变了：error_kind 从 request_rejected 变成
	//   rate_limit_observed ⇒ 运维能看见「上游确实在说限流」，
	//   而节点不会因此被惩罚（这正是本 kind 存在的意义）。
	//
	// ★ 线可见性（wire-visible）：error_kind 字符串 **"rate_limit_observed"**
	//   是**新增**的线可见取值 ⇒ 任何按 kind 字符串分档的客户端 / 看板 /
	//   SQL CHECK 闭集都要认识它（未知取值一律落到「既不重试也不惩罚」的
	//   兜底，绝不落到 transient 那条放大器链上）。
	KindRateLimitObserved ErrorKind = "rate_limit_observed"
	KindAuth              ErrorKind = "auth"
	KindQuota             ErrorKind = "quota"
	KindUpstreamDown      ErrorKind = "upstream_down"
	KindCanceled          ErrorKind = "canceled"
	// KindClientBug (2026-07-28 §5.6) covers client-side mistakes that
	// look like a KindCanceled from the upstream's perspective but
	// originate from the caller's protocol (e.g. echoing a stale
	// tool_call_id). Distinct from KindCanceled so the error_kind
	// taxonomy can keep cancel and bug separately countable.
	KindClientBug ErrorKind = "client_bug"
	// KindRequestRejected（2026-11-02）覆盖「上游回了 4xx，但错误体里**没有**
	// 任何凭据级 / 配额级 / 限流级 / 超时级 / 模型级裁决」的形态——也就是
	// 「上游拒收了这个请求，而我们无法再往下归因」的请求侧错误
	// （仓内既有的 param_rejected 族的同族兄弟）。
	//
	// 2026-11-02（llm.itestu.cn 生产事故的**放大器**段）：这类 400/413/422
	// 此前落到 ClassifyResponseStatus 的 default ⇒ KindTransient ⇒ 连锁：
	//  ① IsRetryable(KindTransient)=true ⇒ 同一 body 被盲重试 3 次；
	//  ② transientSuppressErrorCode 把 (凭据,模型) 按 "http_5xx" 写进
	//     node_probe_state（last_direct_ok=FALSE + next_retry_at=+5min）
	//     ⇒ 这一对被踢出候选池；
	//  ③ node-health reducer 累计到 3 连败 ⇒ EffectSetCredentialUnavailable
	//     ⇒ **整个凭据**（其下全部 binding、全部租户）被置 cooling。
	// 一条客户端错单 ⇒ 全租户 503（生产实测：/v1/embeddings 对所有租户 503）。
	//
	// 口径（与 2026-10-17「推理不是 assistant 答案 ⇒ 必须 failover」同族）：
	// 本 kind 只改**归因**，不改「什么算失败」——请求仍然失败。
	// 判据入口见 IsRequestSideError。
	KindRequestRejected ErrorKind = "request_rejected"
	// KindModelUnavailable（2026-11-02，4xx 归因族收口轮）覆盖「上游确定性地
	// **不提供**这个 (凭据,模型) 对」——即正文不匹配任何模型级/弃用级裁决的
	// **裸 404**（status=404 且正文无裁决）。
	//
	// 为什么它既不是请求侧、也不是 transient：
	//   裸 404 只有两种读法，而**两种都排除**「这次请求不合法」：
	//     ① 「这个账号/部署里没有这个模型」⇒ 这一对 (凭据,模型) 不可用；
	//     ② 「这个凭据的端点路径配错了」⇒ 这一对 (凭据,模型) 不可用。
	//   两种读法的正确处置**都在绑定级**（只冷却这一对，不动账号）。
	//   「二义性在于归到哪个绑定级桶，不在于要不要按 transient 处理」。
	//
	// 生产证据（211 candidate_failure_logs，45 天窗口，见
	// docs/audit/2026-11-02-上游4xx被记成节点不健康-下一轮修复项.md §六）：
	//   · 404 + error_kind='transient' 共 **20 行 / 6 个 (凭据,模型) 对 /
	//     7 次独立事件**；attempt_index 呈 1→2→3 且同一对三次时间戳相隔
	//     6s/11s ⇒ **同节点盲重试实测坐实**；
	//   · 三种正文形态（`404 page not found` /
	//     `Function id … is not found` /
	//     `openai_error bad_response_status_code`）**全部是确定性、绑定级**
	//     失败，没有一个是「节点临时抖动」；
	//   · 那 6 对里 5 对至今 last_direct_ok=false / last_err_code='http_404'
	//     / consecutive_failures 9~21，仍被探针阶梯反复重探（2026-11-02 复核）。
	//
	// 为什么**不复用** KindModelNotFound：它在 terminalActionKind 里 ⇒ 终态
	// 失败 ⇒ **放弃跨凭据故障转移**。而 404 可能是**这一把钥匙**的权限/档位
	// 问题，兄弟凭据能服务同一个模型（211 实测：943 个在册模型里 366 个由
	// ≥2 个凭据服务、198 个由 ≥4 个服务）⇒ 必须保留跨凭据故障转移。
	//
	// 口径：只改**归因与阶梯**，不改「什么算失败」——请求仍然失败。
	KindModelUnavailable ErrorKind = "model_unavailable"
	KindConcurrent       ErrorKind = "concurrent"
	KindAuthRevoked      ErrorKind = "auth_revoked"
	KindQuotaPeriodic    ErrorKind = "quota_periodic"
	KindQuotaBalance     ErrorKind = "quota_balance"
	KindQuotaPermanent   ErrorKind = "quota_permanent"
	KindModelNotFound    ErrorKind = "model_not_found"
	KindStreamTimeout    ErrorKind = "stream_timeout"
	// KindToolCallIdMismatch: client echoed a tool_call_id that the
	// upstream did not recognise. The most common cause is the agent
	// framework losing the id field during streaming accumulation of
	// `delta.tool_calls` chunks, or generating a placeholder id when
	// the upstream response didn't carry one. Reported as a distinct
	// non-fatal, non-retryable kind so the gateway does not punish
	// the credential (this is a client bug, not an upstream failure).
	KindToolCallIdMismatch ErrorKind = "tool_call_id_mismatch"
	// KindContextLength: upstream rejected the request because the prompt
	// (or accumulated conversation history) exceeded the model's context
	// window. Distinct from KindTransient so the executor can:
	//   1. Surface a structured retry-after-trim path
	//      (routing/executor_chat.go attempts one trim+retry before bubbling
	//      the 4xx up to the client).
	//   2. Avoid the standard retryable-error fast path that would re-send
	//      the same oversized body to a different credential.
	// This matches minimax's behaviour: direct calls to api.minimaxi.com
	// silently slide-window trim a too-long conversation, but the proxy
	// path was historically returning the raw 400 because no client-side
	// trim was applied.
	KindContextLength ErrorKind = "context_length_exceeded"
	// KindContextBudgetExceeded: gateway-side bucket budget exhaustion
	// (request tokens exceed the selected bucket's context window limit).
	// Distinct from KindContextLength because:
	//   1. KindContextLength is an upstream 400/422 that says the model itself
	//      cannot handle the request → terminal (trim or fail).
	//   2. KindContextBudgetExceeded is a gateway pre-flight rejection that says
	//      auto selected the wrong bucket (a small-window model for a large
	//      request) → recoverable by switching to a larger-window model.
	// Classification: not terminal, not credential-fatal, allows model-change.
	// Penalty: PenaltyNone (this is a routing mistake, not a node fault).
	KindContextBudgetExceeded ErrorKind = "context_budget_exceeded"
	KindUnsupportedFeature    ErrorKind = "unsupported_feature"
	// KindModelDeprecated: upstream has permanently removed / end-of-lifed the
	// requested model. Distinct from KindModelNotFound (where the model name is
	// simply unknown / typo'd): deprecation is an authoritative upstream
	// statement that the model will NOT come back, so the gateway applies a
	// long (30-day) per-(credential,model) cooling and surfaces HTTP 410 Gone
	// to the client with the upstream's EOL message. Typical signals:
	//   - NVIDIA NIM: HTTP 410 {"detail":"...has reached its end of life..."}
	//   - OpenAI:     404/422 "model ... has been deprecated, use ..."
	//   - Anthropic:  404 "model is deprecated"
	// Routed via a dedicated executor/handler path (NOT IsClientBug, NOT
	// retryable) so the executor does not waste 22 attempts on a dead model.
	KindModelDeprecated ErrorKind = "model_deprecated"
	// KindContentFilter: upstream rejected the request based on content
	// moderation / safety policy (e.g. MiniMax 422 "new_sensitive (1026)",
	// OpenAI "content_filter", Anthropic content policy). This is
	// content-determined: the same prompt is rejected on every sibling
	// credential of the same provider, so the executor short-circuits
	// (does NOT retry other candidates) and the handler returns a 400 to
	// the client with the upstream reason + an actionable hint. The
	// credential is healthy — no cooling / circuit / state write.
	KindContentFilter ErrorKind = "content_filter"
	// KindEmptyResponse: upstream returned HTTP 200 with a well-formed stream
	// or JSON body that contains zero actual content — no delta.content, no
	// reasoning_content, no tool_calls, and no meaningful finish_reason. This
	// is the NIM (Provider 18) failure mode: the stream opens, sends ~1-3
	// chunks with empty choices, then [DONE], producing 0 completion tokens.
	//
	// Classification rationale:
	//   - NOT in IsCredentialFatal: a transient empty burst must not hard-exclude
	//     the credential — it may succeed on retry.
	//   - NOT in IsClientBug: the client's request is valid; the upstream is at
	//     fault.
	//   - NOT in freeCredentialsTolerateTransient: we WANT circuit
	//     RecordFailure to fire so recent_success_rate soft-demotes the
	//     credential, while the non-fatal kind keeps the availability machine
	//     from marking it 'unavailable'.
	//   - Handled by the dedicated stream-resumable failover path (content-gate
	//     returns Resumable=true → executor continues to next candidate), not
	//     the generic IsRetryable retry loop.
	KindEmptyResponse ErrorKind = "empty_response"
	// KindConversion marks a stream / body that the bridge or executor
	// emitted but whose serialization or shape could not be converted
	// (e.g. conversion_error in 2026-07-28 §5.8 taxonomy). Distinct
	// from KindUnsupportedFeature because conversion failure is
	// driven by payload shape, not by upstream capability — a
	// different credential against the same provider would also fail.
	KindConversion ErrorKind = "conversion_error"
	// KindUpstreamContextLoss: upstream returned HTTP 200 with a clean
	// stream ([DONE], stop_reason=end_turn), so the request looks
	// "successful" at the protocol layer, but the prompt_tokens the
	// upstream reported are a tiny fraction of what the request body
	// implies — the upstream silently dropped most of the context before
	// invoking the model (observed on third-party Claude relay
	// apiclaude.cc: a ~919KB body produced prompt_tokens=337 while
	// sibling requests of the same session reported 256K–305K).
	//
	// From the user's perspective this IS an error: the model answers a
	// stripped-down context and returns a near-useless short reply.
	//
	// Classification rationale (deliberately different from KindEmptyResponse):
	//   - NOT in IsClientBug: the client's request is valid.
	//   - NOT in IsCredentialFatal: a single occurrence must not hard-exclude
	//     the credential (it may be a transient relay hiccup).
	//   - NOT in IsRetryable: the response has already streamed to the
	//     client by the time we can detect the mismatch; retry would double
	//     bill. Detection is post-hoc, feeding the quality pipeline.
	//   - NOT skipped by credentialhealth (unlike KindEmptyResponse): this
	//     is a real upstream fault and MUST count toward degradation so the
	//     router can soft-demote / fail over the credential.
	KindUpstreamContextLoss ErrorKind = "upstream_context_loss"
	// KindUpstreamOverloaded: upstream returned a 500/502 whose body says it
	// is overloaded and to retry later (observed on the apiclaude.cc relay:
	// HTTP 502 {"error":{"message":"Our servers are currently overloaded.
	// Please try again later.","type":"upstream_error"}}).
	//
	// Split out of KindUpstreamDown so operators can tell "the provider is
	// shedding load" apart from "the provider is broken" — both used to log
	// as upstream_down, which made the two indistinguishable on dashboards.
	//
	// Deliberately NOT KindConcurrent, even though the body matches
	// concurrentOverloadRe. KindConcurrent carries three side effects that
	// are wrong for a 502:
	//   1. It is absent from the transient continue-list in
	//      executors/executor.go, which is streaming's ONLY failover
	//      safeguard (streaming never enters the sync-retry loop).
	//   2. router.go's isTransientUnavailableReason has no state:concurrent
	//      case, so single-candidate degraded-mode rescue stops working.
	//   3. credentialhealth/tuner.go ratchets down concurrency_limit_auto
	//      for KindConcurrent — correct for a 503 "engine busy", wrong for a
	//      502, and it only recovers via the hourly scaleup worker.
	//
	// Routing behaviour is therefore kept at full parity with
	// KindUpstreamDown (same continue-list, same free-credential tolerance,
	// same bandit/probe treatment). What differs is diagnosis and timing:
	// its own detail code, and a shorter breaker ceiling than
	// upstream_down's 30min because load shedding self-heals in seconds.
	//
	// Scope is intentionally narrow — only 500/502 with an overload-shaped
	// body. 503/529 stay KindConcurrent: those statuses are a genuine
	// concurrency signal and tuner.go's ratchet is the correct response.
	KindUpstreamOverloaded ErrorKind = "upstream_overloaded"
	// KindNoAvailableChannel (2026-08-09): upstream is a OneAPI/new-api style
	// relay (distributor) reporting that NO channel in its group can currently
	// serve the requested model:
	//
	//	503 {"error":{"message":"No available channel for model gpt-5.6-luna
	//	    under group Codex-特价 (distributor)","type":"new_api_error",
	//	    "code":"model_not_found"}}
	//
	// Surfaces as 5xx (commonly 503) with the "No available channel for model
	// X under group Y" message; the relay's own code field says model_not_found
	// but that label is new-api's "no channel mapped" shorthand, NOT the P5
	// "model name is unknown" signal.
	//
	// Classification rationale:
	//   - NOT KindModelNotFound: the P5 path (modelNotFoundRe) is status-gated
	//     to 400/404/422 and hard-shorts routing to a 404. This is a transient
	//     routing gap on ONE distributor group — a sibling credential (different
	//     distributor, or the direct provider) can serve the same model, and the
	//     binding recovers once the group's channel returns.
	//   - NOT retryable (absent from IsRetryable): the pre-fix incident
	//     (2026-08-09, server 154) saw these 503 bodies mis-classified as
	//     KindConcurrent → IsRetryable → the executor re-tried the SAME broken
	//     credential instead of failing over (62 "No available channel" lines
	//     in 24h; provider 9271 accumulated 387 failed upstream attempts).
	//   - NOT in IsCredentialFatal / freeCredentialsTolerateTransient: the
	//     failure is (credential, model)-scoped and recoverable; handled by the
	//     per-model state write + isTransientFailoverKind sibling failover.
	KindNoAvailableChannel ErrorKind = "no_available_channel"
	// KindCircuitOpen (2026-08-30): the per-credential circuit breaker
	// rejected the request because it is OPEN / QUARANTINED / has no probe
	// slot. Distinct from KindConcurrent (which is the limiter's "too many
	// inflight requests" signal) so the candidate_failure_logs_hot dashboard
	// can attribute rejections to "this credential's breaker is open" rather
	// than collapsing it into a generic concurrent pool rejection. Also
	// distinct from the various upstream error kinds (RateLimit, Auth,
	// UpstreamDown) because the circuit is a gateway-side state, not an
	// upstream response. Intentionally NOT in IsRetryable (the breaker
	// timeout / half-open probe decides when to retry, not the kind) and
	// NOT in IsCredentialFatal (a circuit-open is recoverable; the
	// credential will auto-reset after cooling).
	KindCircuitOpen ErrorKind = "circuit_open"
	// KindFpSlotSaturated (2026-08-31): the per-fingerprint concurrency slot
	// for this request was exhausted, so the attempt DEGRADED (it continues
	// without the slot) rather than failed. Distinct from KindRateLimit
	// because rate_limit means the UPSTREAM throttled the credential (a
	// provider-quality signal that feeds provider_error_details), while an
	// fp-slot saturation is a gateway-side admission event for the caller's
	// own request fingerprint: the same request usually succeeds moments
	// later on the same credential. Collapsing the two would inflate the
	// rate_limit bucket on the credential detail page and penalize healthy
	// providers in quality evaluation. Intentionally NOT in IsRetryable and
	// NOT in IsCredentialFatal.
	KindFpSlotSaturated ErrorKind = "fp_slot_saturated"
)

// contextLengthRe matches upstream error bodies that signal "prompt too
// long for the model's context window". The patterns are deliberately
// broad because each provider phrases the same condition differently:
//
//   - OpenAI:     "This model's maximum context length is 8192 tokens..."
//   - Anthropic:  "prompt is too long", "input is too long"
//   - minimax:    "context_length_exceeded", "max_tokens exceed"
//   - deepseek:   "context window exceeded"
//   - zhipu/glm:  "上下文长度超出限制", "tokens too long"
//
// We keep the CJK alternative because a few domestic providers localise
// the error string rather than returning the canonical English form.
var contextLengthRe = regexp.MustCompile(
	`(?i)(context[ _-]?length[ _-]?(exceeded|limit)|` +
		`maximum context length|` +
		`context[ _-]?window[ _-]?(exceeded|is)|` +
		`context[ _-]?window.{0,30}(exceed|limit|maximum)|` +
		`prompt is too long|prompt too long|` +
		`input is too long|` +
		`input.{0,30}(exceed|context window|limit)|` +
		`too many (input )?tokens|` +
		`tokens? exceed|` +
		`reduce the length|` +
		`maximum number of tokens|` +
		// R35 (2026-09-17 audit P2): some proxies return 400 with the raw
		// error code instead of prose — without this the oversized body was
		// classified Transient and re-sent verbatim across credentials.
		`"code"\s*:\s*"request_too_large")`,
)
var contextLengthCJKRe = regexp.MustCompile(
	`上下文(长度)?(超出|超过|超限)|` +
		`tokens? (过多|超限|超过)|` +
		`输入(过长|太长)|` +
		`超出(模型)?(最大)?(上下文|长度|限制)`,
)

// modelNotFoundRe is intentionally narrow (P5 of 2026-06-18-model-match-and-404-plan.md).
//
// We previously used 50-char window regexes (e.g. `model.{0,40}(not found)`) which
// produced false positives on body strings like:
//
//	"Your previous model training run was not found, retry with a new id"
//	"Model is not available in your region"
//	"Model glm-5.1 has been deprecated, please use glm-5.2"
//
// Such cases are NOT model_not_found (they're region/quota/deprecation errors
// that deserve a different status code and a different code path) and the
// gateway used to silently swallow them, surfacing a generic 404 to the
// caller. The new pattern uses \b word boundaries and an explicit identifier
// token between the noun and the "not found" phrase, so the match requires
// the body to literally be talking about a specific model/endpoint name.
//
// Removed phrases and why:
//   - "model.{0,40}not available"     — over-matches region/tier restrictions.
//   - "model.{0,40}deprecated|retired|sunset" — deprecation has its own
//     semantics (a working model being scheduled for removal) and should
//     NOT short-circuit routing to a 404. Future work: a dedicated
//     KindDeprecated kind for telemetry.
//
// 2026-09-15 (245 audit): the noun list gains `function` — NVIDIA NIM names
// its served models "functions" and answers a dead/renamed model id with
//
//	404 {"status":404,"title":"Not Found","detail":"Function '<id>': Not
//	     found for account '<acct>'"}
//
// That body matched none of the previous nouns, so ClassifyErrorWithBody fell
// through to the status-only default (KindTransient, retryable). On 245 this
// misclassification kept a removed NIM function in the retry loop and flapped
// its circuit breaker (326 "circuit opened" cycles in 24h for 18/8 and 18/19)
// instead of arming the binding-scoped model_not_found cooling.
var modelNotFoundRe = regexp.MustCompile(
	`(?i)(` +
		`\b(model|endpoint|function)[\s:]+['"]?[a-z0-9._\-/:]{1,80}['"]?:?\s+(does not exist|is not found|not found|is unknown|unknown)\b|` +
		`\b(no such|unknown)\s+(model|function)\b` +
		`)`,
)

// modelNotFoundWrappedRe is the wrapped-error variant used by ClassifyError,
// where no HTTP status is available to gate on. It deliberately EXCLUDES the
// `function` noun: with a status gate (body paths) "Function '<id>': Not found
// for account" at HTTP 404 reliably identifies a dead NIM function, but a bare
// wrapped string like "no such function" / "Function 'x' not found" is far
// more often the CLIENT's own tool/function-calling mistake echoed by an
// upstream — misclassifying that as model_not_found would hard-terminal the
// survival task AND cool the (credential,model) binding for 5 minutes
// (R30 audit F3, 2026-09-16).
var modelNotFoundWrappedRe = regexp.MustCompile(
	`(?i)(` +
		`\b(model|endpoint)[\s:]+['"]?[a-z0-9._\-/:]{1,80}['"]?:?\s+(does not exist|is not found|not found|is unknown|unknown)\b|` +
		`\b(no such|unknown)\s+model\b` +
		`)`,
)
var modelNotFoundCJKRe = regexp.MustCompile(
	`模型不存在|模型.{0,10}不存在|模型.{0,10}未找到`,
)

// isGenericWebBody reports whether the body looks like a generic web-server
// 404 (Nginx/Apache/Caddy/Traefik/cloud LB) within the first 512 bytes.
// Shared by ClassifyErrorWithBody and ClassifyResponseBody so the two
// classifiers cannot diverge on the same body (V20 guard, R30 parity).
func isGenericWebBody(body []byte) bool {
	bodyLower := strings.ToLower(string(body))
	if len(bodyLower) > 512 {
		bodyLower = bodyLower[:512]
	}
	return strings.Contains(bodyLower, "404 not found") ||
		strings.Contains(bodyLower, "404 page not found") ||
		strings.Contains(bodyLower, "page you requested") ||
		strings.Contains(bodyLower, "page not found") ||
		strings.Contains(bodyLower, "resource not found")
}

// noAvailableChannelRe matches the OneAPI/new-api relay body that reports "no
// channel in this distributor group can serve the requested model":
//
//	"No available channel for model gpt-5.6-luna under group Codex-特价 (distributor)"
//
// We require the "for model"/"to serve model" fragment after the phrase so a
// bare "no available channel" (a generic relay-capacity message) still falls
// through to the overload classifier. The match is scoped to 5xx statuses by
// the callers (see ClassifyErrorWithBody / ClassifyResponseBody): a 4xx
// "no available channel" body should keep the existing status-driven path.
var noAvailableChannelRe = regexp.MustCompile(
	`(?i)no available channel[^\n]{0,160}(for model|for the model|to serve model|serving model)`,
)

// noEnterpriseProviderRe matches the relay verdict "No enterprise provider is
// available for this request path" (2026-10-13 Vapeur claude-haiku streaming
// incident: the chat leg forwards /v1/messages internally and the Claude
// series has no enterprise backend on that path). Same family as
// noAvailableChannelRe — no backend can serve this — but it arrives on 4xx,
// where the channel regex is deliberately status-scoped to 5xx (see its
// comment above). Dedicated narrow regex + dedicated gate (400/403/422/5xx)
// in both classifiers: KindNoAvailableChannel means fail over to a sibling
// credential/model, not blind same-node retries that park a healthy node.
var noEnterpriseProviderRe = regexp.MustCompile(
	`(?i)no [a-z ]{0,24}provider is available for (this request path|this model|model)`,
)

var unsupportedFeatureRe = regexp.MustCompile(
	`(?i)((does not|doesn'?t) support (coding plan|tool|function|tools|function call)|` +
		`(does not|doesn'?t) support (image|vision|image input|multimodal)|` +
		`cannot read .{0,80}(image\.[a-z0-9]+)|` +
		`(tool|function)[- _]?call(ing|s)? (is )?not supported|` +
		`unsupported (parameter|model|feature).{0,20}(tools?|function|tool_choice)|` +
		`当前模型不支持)`,
)

// unsupportedParamValueRe matches OpenAI-style validation rejections of a
// parameter VALUE (as opposed to the parameter itself):
//
//	{"error":{"message":"Unsupported value: 'reasoning_effort' does not
//	 support 'max' with this model. Supported values are: 'none', 'low',
//	 'medium', 'high', and 'xhigh'.","type":"invalid_request_error",
//	 "param":"reasoning_effort","code":"unsupported_value"}}
//
// 2026-10-13（gpt-5.6-sol 无响应事故）：这类 400 此前不匹配任何专用正则，
// 落到 ClassifyResponseStatus 的 default → KindTransient —— 同一 body 被
// 盲重试三次，且 transientSuppressErrorCode 把 (credential, model) 按
// http_5xx 拉黑 5 分钟（后续请求 no_candidate，"无响应"的直接放大器）。
// 请求携带上游不支持的参数值是请求侧问题：重试同 body 必然再败，
// 节点本身是健康的。归类 KindClientBug：跳过盲重试、不冷却凭据；
// reqprobe 的参数剔除重试（executor 里先于可重试判定执行）仍然兜底。
var unsupportedParamValueRe = regexp.MustCompile(
	`(?i)(["']code["']\s*:\s*["']unsupported[_ -]?value["']|` +
		`unsupported value:?\s*['"\x60][a-z0-9_.\-]+['"\x60])`,
)

// unsupportedParamRe matches upstream rejections of a parameter ITSELF (as
// opposed to its value — that's unsupportedParamValueRe above):
//
//	{"error":{"message":"Unsupported parameter: 'temperature' is not
//	 supported with this model.","type":"invalid_request_error",
//	 "code":"invalid_request"}}                      ← Vapeur gpt-5.6-sol
//	{"error":{"message":"Unknown parameter: 'thinking'.", ...}}  ← Vapeur probe
//	"Unrecognized request argument supplied: reasoning_effort"   ← OpenAI
//	"Validation: Unsupported parameter(s): `web_search`"         ← kimi relays
//
// 2026-10-13（Vapeur gpt-5.6-sol temperature 事故）：这类 400 此前不匹配
// 任何专用正则，落到 ClassifyResponseStatus 的 default → KindTransient——
// 同一 body 被盲重试三次（该轮 reqprobe 点名成功但 temperature 在保护集
// 里剥不掉，修的是另一条腿，见 reqprobe skeletonParams）。参数本身不被
// 上游接受是请求侧问题：重试同 body 必然再败，节点是健康的。归
// KindClientBug：跳过盲重试、不冷却凭据；reqprobe 的参数剔除重试
// （executor 里先于可重试判定执行）仍然兜底。
// vendorResponsesStreamUnsupportedRe matches the aggregator-relay verdict that
// the backing vendor cannot serve Responses API STREAMING for a model family
// (2026-10-13 Vapeur claude round: 502 wrapping
// "该供应商不支持 Responses API 流式请求" / English "X provider does not
// support the Responses API"). This is a permanent capability boundary, not
// a dead node: the same node serves non-stream fine, and blind transient
// retries re-park the node every request, taking the whole model (including
// non-stream traffic) out of rotation. KindUnsupportedFeature: fail fast,
// let candidate failover speak, don't cool the credential.
var vendorResponsesStreamUnsupportedRe = regexp.MustCompile(
	`(?i)(不支持\s*responses\s*api|responses\s*api\s*不支持|` +
		`does not support (the )?responses api|responses api .*not supported)`)

// operationNotAllowedRe matches Vapeur's policy refusal "Operation not
// allowed" — emitted for geo/plan/model gates, e.g. claude family streaming
// via the chat endpoint (2026-10-13). Two observed shapes: bare
// {"message":"Operation not allowed"} and double-nested
// {"code":4006,"message":"{\"message\":\"Operation not allowed\"}"} — hence
// phrase-level matching instead of JSON-anchored (this classifier only runs
// on 4xx/403 error bodies, so a model's prose mentioning the phrase cannot
// reach it). Treated as transient by default it burns three same-body
// retries and parks a healthy node; it is request/permission-shaped and
// permanent for the node in question.
var operationNotAllowedRe = regexp.MustCompile(
	`(?i)(operation not allowed|operation is not allowed|操作不被允许|操作不允许)`)

// toolCallPairingRe matches MiniMax's 2013 tool-call pairing rejections
// (2026-10-13 /v1/responses E2E: a client request carrying a dangling
// function_call with no function_call_output gets
// "invalid params, tool call and result not match (2013)"; the sibling
// wording "tool call result does not follow tool call (2013)" comes from the
// earlier split-parallel-call incident). Both are request-shaped: the same
// body can never succeed on retry, yet transient classification burned three
// blind upstream calls, opened the credential circuit (parking the node for
// real traffic), and surfaced a misleading "provider_unavailable" to the
// client. KindClientBug: fail fast, no same-body retries, no cooling.
var toolCallPairingRe = regexp.MustCompile(
	`(?i)(tool call and result[^(]*\(2013\)|tool call result does not follow tool call|invalid params, tool call[^"]*\(?2013\)?)`)

var unsupportedParamRe = regexp.MustCompile(
	`(?i)((unsupported|unknown|unrecognized|unexpected)[_ -]?parameters?(\([a-z]+\))?\s*[:：]|` +
		`unrecognized request argument|` +
		`parameters?\s*\(?s?\)?\s*[:：]?\s*['"\x60][a-z0-9_.\-]+['"\x60]\s+is not supported)`,
)

// jsonModeWordRequiredRe matches OpenAI's structured-output contract error:
// json_object / text.format(json_object) requires the prompt to mention
// "json". Deterministic client-side contract violation — retrying the same
// body can never succeed and cooling the node punishes unrelated traffic
// (measured 2026-10-14: one such 400 on gpt-6.1-sol cascaded into a
// multi-minute no_candidate window for every subsequent request).
//
// Matched vendor phrasings (both legs observed in raw-logs 2026-10-14):
//   - chat:      "'messages' must contain the word 'json' in some form, to
//     use 'response_format' of type 'json_object'."
//   - responses: "Response input messages must contain the word 'json' in
//     some form to use 'text.format' of type 'json_object'."
var jsonModeWordRequiredRe = regexp.MustCompile(
	`(?i)must contain the word ['"]?json['"]? in some form`,
)

// modelDeprecatedRe matches upstream error bodies that signal the model has
// been permanently removed / end-of-lifed / deprecated by the provider.
//
// This is intentionally checked BEFORE modelNotFoundRe: a body like
// "model glm-5.1 has been deprecated, please use glm-5.2" historically fell
// through to KindTransient (modelNotFoundRe deliberately excludes
// "deprecated|retired|sunset" per its comment at L156-170, which explicitly
// called out "Future work: a dedicated KindDeprecated kind for telemetry").
// KindModelDeprecated is that dedicated kind.
//
// Matched vendor phrasings:
//   - NVIDIA NIM (HTTP 410): "has reached its end of life ... and is no
//     longer available"
//   - OpenAI: "model ... has been deprecated", "decommissioned"
//   - Anthropic: "model is deprecated"
//   - Generic: "retired", "sunset", "discontinued", "permanently removed",
//     "end of life", "end-of-life"
var modelDeprecatedRe = regexp.MustCompile(
	`(?i)(end[ _-]?of[ _-]?life|` +
		`no longer available|` +
		`has been deprecated|is deprecated|` +
		`has been (retired|decommissioned|discontinued|sunset|permanently removed)|` +
		`(retired|decommissioned|discontinued|sunset|permanently removed)|` +
		`已(下线|停用|废弃|停止服务)|` +
		`已(永久)?停用)`,
)

// budgetExceededRe detects permanent quota exhaustion (balance insufficient,
// budget exceeded, credits depleted). These are KindQuotaPermanent, not
// KindRateLimit, because they won't resolve until the user tops up their
// account — retrying or waiting is futile.
//
// 2026-07-16 P0 fix: Anthropic 429 with "Organization balance insufficient" +
// "budget_exceeded" was misclassified as KindRateLimit (transient), causing
// the executor to retry and trigger false-positive credential degradation.
// Direct API calls worked (different key with balance), but gateway kept
// trying the exhausted credential.
//
// 2026-07-19 P0 fix: 智谱AI 429 with "您已达到每周/每月使用上限" (code: 1310)
// was misclassified as KindRateLimit because Chinese quota messages weren't
// matched. Extended regex to support Chinese patterns.
//
// 2026-08-08 P0 fix: extend to also match "Insufficient account balance" (apiclaude.cc /
// 智码转发 / OpenAI-compatible balance-exhaustion responses that report on HTTP 403
// instead of 429). Previous patterns required the noun to immediately precede "balance"
// (`balance insufficient` / `insufficient balance`), but the upstream body is:
//
//	{"code":"INSUFFICIENT_BALANCE","message":"Insufficient account balance"}
//
// which has "account" between "Insufficient" and "balance". Without the
// `(?:.{0,20}balance.{0,20}insufficient|insufficient.{0,20}balance)` window, the
// body-pattern check at the 403/402/429 status gates fell through to KindAuth.
// That misclassification produced the user-facing error "Upstream credential API
// key invalid" for what was actually a balance/budget exhaustion event — and
// because KindAuth opens the circuit breaker with exponential backoff (5min → 24h
// cap), it also took the bad credential out of the rotation with no recovery
// signal for the OTHER sibling credentials.
//
// Added patterns:
//   - `insufficient.{0,20}balance` / `balance.{0,20}insufficient`: non-adjacent
//     English phrasing
//   - `"code"\s*:\s*"INSUFFICIENT_BALANCE"` / `"code"\s*:\s*"insufficient_balance"`:
//     explicit OpenAI-style codes (apiclaude.cc, 智码, OneAPI-family relays)
//   - `account.{0,20}(exhausted|depleted|low)`: "Account exhausted", etc.
//
// budgetExceededRe matches upstream error bodies that signal permanent
// quota exhaustion (balance insufficient, budget exceeded, credits
// depleted). These are KindQuotaPermanent, not KindRateLimit, because
// they won't resolve until the user tops up their account — retrying
// or waiting is futile.
//
// 2026-07-16 P0 fix: Anthropic 429 with "Organization balance insufficient" +
// "budget_exceeded" was misclassified as KindRateLimit (transient), causing
// the executor to retry and trigger false-positive credential degradation.
// Direct API calls worked (different key with balance), but gateway kept
// trying the exhausted credential.
//
// 2026-07-19 P0 fix: 智谱AI 429 with "您已达到每周/每月使用上限" (code: 1310)
// was misclassified as KindRateLimit because Chinese quota messages weren't
// matched. Extended regex to support Chinese patterns.
//
// 2026-08-08 P0 fix: extend to also match "Insufficient account balance" (apiclaude.cc /
// 智码转发 / OpenAI-compatible balance-exhaustion responses that report on HTTP 403
// instead of 429). Previous patterns required the noun to immediately precede "balance"
// (`balance insufficient` / `insufficient balance`), but the upstream body is:
//
//	{"code":"INSUFFICIENT_BALANCE","message":"Insufficient account balance"}
//
// which has "account" between "Insufficient" and "balance". Without the
// `(?:.{0,20}balance.{0,20}insufficient|insufficient.{0,20}balance)` window, the
// body-pattern check at the 403/402/429 status gates fell through to KindAuth.
// That misclassification produced the user-facing error "Upstream credential API
// key invalid" for what was actually a balance/budget exhaustion event — and
// because KindAuth opens the circuit breaker with exponential backoff (5min → 24h
// cap), it also took the bad credential out of the rotation with no recovery
// signal for the OTHER sibling credentials.
//
// 2026-08-20 P0 fix (apigpt/apiclaude.cc node-credit-exhaustion regression):
// added the `费用` noun variant for Chinese ("费用用完" / "费用已用完",
// the user's exact phrasing: "节点费用已用完"); added `用完` to the
// exhaustion-verb alternation (existing regex used 用尽/耗尽/不足/超限 but
// missed 用完, which is the colloquial "used up" form); added English
// noActiveQuotaRe（2026-11-13 211 错误盘点轮）：智谱 glm-5.3-flash-trial 的
// 限购配额形态以 **HTTP 400 invalid_request_error** 出现（"ZCode has no
// active limited quota for GLM-5.3-Flash-Trial"），落在 402/403/429 门之外
// ⇒ 两个分类器都判 KindRequestRejected（请求侧参数错误）。这是**账号级
// 配额裁决**：重试同请求永远失败、且运营面应按配额族处置。本模式单列
// （400 也归 quota）而不整体放开 budgetExceededRe 到 400——其他 quota 词
// 在 400 上误命中会误冷却凭据，本模式的措辞（"no active (limited )?quota"）
// 只在中转报配额缺失时出现，误报面可忽略。
var noActiveQuotaRe = regexp.MustCompile(`(?i)\bno\s+active\s+(limited\s+)?quota\b`)

// bindingGroupAccessRe 识别 new_api 家族的「单模型分组权限拒绝」：
// 「无权访问 <组名> 分组」（HTTP 403）。证据指向 (凭据, 分组)——即发起
// 请求的那一对 (凭据,模型)，映射到其它分组的兄弟模型照常服务
// （211 cred 71 实证：opus-4-8 探针 403 连败把整凭据 auth_failed 按探针
// 退避梯推到 24h，而同凭据 opus-5-5 探针 95 连胜完全健康 ⇒ resolve 页
// 对健康模型显示「鉴权失败」整整一天）。
// ⇒ 归 KindModelUnavailable（绑定级，同裸 404 的处置：只冷却这一对，
// 保留跨凭据故障转移），不归凭据级 KindAuth。
// ★ 必须「无权访问」+「分组」**成对**出现：裸「无权访问」（账号级拒绝）
//
//	不在本模式内——账号级 403 保持 KindAuth 凭据级处置不放宽。
var bindingGroupAccessRe = regexp.MustCompile(`无权访问.{0,40}分组`)

// IsBindingGroupAccessDenied 是 bindingGroupAccessRe 的导出面：bg 探针侧
// （isPerModelChatFailure 的 403 分组臂）与两个分类器共用同一份词表，
// 防止「分类器改了、探针侧忘改」的三处抄写漂移（§700 单源纪律）。
func IsBindingGroupAccessDenied(body []byte) bool {
	return bindingGroupAccessRe.Match(body)
}

// fallback "no available credits?" / "out of quota" / "quota exhausted"
// (which were previously caught by concurrentOverloadRe's overly-broad
// trailing group, producing KindConcurrent → same-cred retry against
// a permanently-dead node → eventual attempt-cap exhaustion → 5xx to
// the client). The concurrentOverloadRe fix below removes the
// conflicting patterns so these bodies fall through to this regex
// instead.
var budgetExceededRe = regexp.MustCompile(
	`(?i)(budget[_ -]?exceeded|` +
		`balance[_ -]?insufficient|` +
		`insufficient[_ -]?(credit|balance|funds)|` +
		// 2026-08-08 P0 fix: non-adjacent English variants
		// ("Insufficient account balance", "Your balance is currently insufficient").
		`insufficient.{0,20}balance|` +
		`balance.{0,20}insufficient|` +
		`account.{0,20}(exhausted|depleted|low|unavailable|disabled)|` +
		`credit[s]?[_ -]?(exhausted|depleted|insufficient)|` +
		`account[_ -]?balance[_ -]?(low|insufficient|exhausted)|` +
		`quota[_ -]?exceeded|` +
		`quota.{0,15}exhausted|` + // 2026-08-20 P0 fix: OneAPI / apigpt "quota exhausted" variant
		// 2026-08-20 P0 fix: apigpt / OneAPI distributor relays return
		// "No available credits" / "no available credit" / "no available
		// accounts" when the account behind the relay has been exhausted.
		// Was previously mis-routed to KindConcurrent via concurrentOverloadRe's
		// trailing group ("available accounts"). Now caught here.
		`\bno\s+available\s+(credits?|accounts?)\b|` +
		// 2026-08-20 P0 fix: generic "account unavailable" / "account disabled"
		// signals (apigpt / OneAPI variants). The previous pattern lived in
		// concurrentOverloadRe as `account (not|un)available` but should be
		// a quota signal — the relay's account is unreachable until reset.
		`\baccount\s+(unavailable|disabled|suspended)\b|` +
		`usage[_ -]?limit[_ -]?exceeded|` +
		// 2026-11-13（211 错误盘点轮）：智谱 glm-5.3-flash-trial 的限购配额
		// 形态 "ZCode has no active limited quota for GLM-5.3-Flash-Trial"
		// （HTTP 400 invalid_request_error）——此前不命中任何 quota 词 ⇒ 落
		// KindRequestRejected ⇒ 归因错族（请求侧参数错误 vs 账号级配额）。
		// 注意：该模式同时进 noActiveQuotaRe（400 状态也归 quota，见其注释）。
		`\bno\s+active\s+(limited\s+)?quota\b|` +
		// 2026-08-20 P0 fix: apigpt / OpenAI-style "out of quota" signal.
		// Different from "out of credits" (which the existing `out of credits`
		// pattern already catches); both are quota exhaustion, both permanent.
		`\bout\s+of\s+quota\b|` +
		// 2026-08-08 P0 fix: explicit OpenAI-style balance code from
		// apiclaude.cc / 智码 / OneAPI-family relays that report
		// {"code":"INSUFFICIENT_BALANCE","message":"..."} with HTTP 403.
		`"code"\s*:\s*"INSUFFICIENT_BALANCE"|` +
		`"code"\s*:\s*"insufficient_balance"|` +
		// 2026-11-14（suyun 轮）：new_api 家族的余额**预扣**失败——
		// HTTP 403 + {"code":"insufficient_user_quota"} + 中文形态
		// 「预扣费额度失败, 用户剩余额度: ¥x, 需要预扣费额度: ¥y」。
		// 此前本正则只认 INSUFFICIENT_BALANCE 码、中文动词表（用尽/用完/
		// 耗尽/不足/超限/上限）不含「失败」⇒ 同一上游（suyun）的姊妹形态
		// 「用户额度不足」命中 quota 而「预扣费额度失败」漏网落 403 auth 门
		// ⇒ 整凭据 auth_failed（211 cred 39：探针 150 连胜 + 96 笔真实流量
		// 全成功的健康凭据被误标 15 分钟，72h 窗口同类误标 15+ 次）。
		// ★ 刻意**不含**裸 insufficient_quota（OpenAI 标准码）：那个码在
		//   429 上的既有口径是 KindRateLimit
		//   （classify_quota_code_characterization_test 钉死），user 段避免误吞。
		`"code"\s*:\s*"insufficient_user_quota"|` +
		`insufficient[_ -]?user[_ -]?quota|` +
		`预扣费|` +
		// Chinese quota exhaustion patterns (智谱AI, 智码, apigpt, MiniMax).
		// 2026-08-20 扩展: 加入 `费用` 名词变体（用户原文："节点费用已用完"），
		// 加入 `用完` 动词变体（"用完"是口语"已耗尽"的标准说法，原 regex 仅含
		// 用尽/耗尽/不足/超限，会漏掉"费用用完"这一 apigpt 最常见的中文报错形式）。
		//
		// 2026-08-21 merge: MiniMax Token Plan 在 "达到" 和 "用量上限" 之间插入了
		// 产品名（"Token Plan"），原 0-10 字符窗口不够；同时把 noun 列表扩到
		// 包含 `用量`、把动词列表扩到包含 `上限`。
		//
		// 2026-08-20 备注: 时间周期词仍保持 optional `(每周|每月|每日|使用)?`，
		// 因为以下两类都属配额信号——
		//   (a) 智谱AI/智码的 "您已达到每周/每月使用上限"（周期限额）
		//   (b) apigpt/OneAPI 的 "您已达到 5 小时用量上限"（5h 窗口；该 5h 信号由
		//       quotaResetsRe 兜底，二者必须同时命中才会落到 KindQuotaPeriodic）
		// 唯一会误吞的非配额信号是"并发过大，达到上限"，但 ClassifyErrorWithBody
		// / ClassifyResponseBody 已把 concurrentOverloadCJKRe 提到 budgetExceededRe
		// 之前（见上方注释），"并发过大"先被 CJK 负载分支吞掉，不会到这一行。
		`达到.{0,40}(每周|每月|每日|使用|用量)?上限|` +
		`(配额|额度|余额|费用|账户|用量).{0,10}(用尽|用完|耗尽|不足|超限|已用尽|已用完|上限)|` +
		`(限额|使用量).{0,10}重置|` +
		`"code"\s*:\s*"1310"|` + // 智谱AI specific code
		// OmniRoute-derived provider-specific quota signals (classify429.ts).
		// These distinguish periodic quota_exhausted from transient rate_limit
		// for providers that put the signal in the body, not headers.
		`daily.{0,15}(limit|quota|allocation)|` + // Cloudflare Workers AI "daily free allocation"
		`per.?(day|month).{0,15}limit|` +
		`(monthly|period).{0,15}(limit|quota)|` +
		`individual quota reached|` + // Antigravity / Google Cloud Code
		`INSUFFICIENT_G1_CREDITS_BALANCE|` + // Antigravity credit balance
		`out of credits|` +
		`hard.?(limit|cap))`,
)

// concurrentOverloadRe matches upstream error bodies that signal
// "service overloaded / too many concurrent requests". Providers like
// MiniMax surface concurrent-rate-limit problems as either:
//   - HTTP 429/503 with messages containing "concurrent", "too many",
//     "overloaded", "engine busy", "rpm/tpm", etc.
//   - SSE streams that close prematurely (EOF without [DONE]) under load.

// 2026-07-21 P0 fix: Distinguish periodic (recoverable) from permanent
// quota exhaustion. 智谱AI and similar providers return 429 + a "limit
// will reset at YYYY-MM-DD HH:MM:SS" message when the user hits a
// weekly/monthly cap. The previous single budgetExceededRe matched this
// as KindQuotaPermanent, so writer.go wrote quota_state='permanently_exhausted'
// with quota_recover_at=NULL and CredentialRecovery worker never picked it
// up — the credential stayed blocked for weeks/months even though the
// upstream had already reset the quota.
//
// quotaResetsRe matches recovery-time hints in the error body. If present,
// the upstream is signaling "wait until X then retry" — that's a periodic
// limit, not a permanent one. The {0,80} window covers cases like 智谱AI's
// "您的限额将在 2026-07-19 21:32:20 重置。" (限额→重置 spans ~24 chars, but
// we leave room for longer phrases including ISO timestamps).
var quotaResetsRe = regexp.MustCompile(
	`(?i)(reset[s]?[_ -]?(at|in|on)|` +
		`will[_ -]?reset|` +
		`retry[_ -]?after|` +
		`try[_ -]?again[_ -]?(at|in|after)|` +
		`available[_ -]?(at|in|from)|` +
		`recover[s]?[_ -]?(at|by|until)|` +
		// 2026-08-07 P0 fix: 智码(zhima) 的配额用尽报文用 window_type 标注
		// 窗口语义，而不是给 reset 时间戳。实测（154 生产 cred 34 zhima-1）：
		//   HTTP 429 {"error":"usage limit exceeded","window_type":"total"}
		// 旧逻辑把它落到 KindQuotaPermanent → recover_at=NULL → 永久卡死。
		// 但 window_type（无论 total/daily/weekly/monthly）都表明这是
		// 一个会按周期重置的用量窗口，应走 KindQuotaPeriodic 的恢复通道，
		// 由 balance_quota_probe 实测探活后自动翻回。
		`window[_ -]?type|"window_type"|` +
		// 2026-08-18 fix: 智谱AI GLM Coding Plan 的 5 小时窗口限额报文
		// （"usage limit exceeded ... every 5 hours"，无 reset 时间戳）。
		// 提及 5 小时窗口即表明这是周期性重置窗口，不是永久耗尽；
		// 旧逻辑落到 KindQuotaPermanent → permanently_exhausted 无限挂起。
		// \b 词边界防止误吞 "25 hours"/"15 hours" 或 "25小时" 的尾部子串；
		// standalone `5小时`/`每5小时` 仍会匹配，恢复时间再由探活纠偏。
		`\bfive[_ -]?hours?\b|` +
		`\b5[_ -]?hours?\b|` +
		`\bhour[_ -]?5\b|` +
		`每.{0,3}\b5.{0,3}小时|` +
		`\b5.{0,3}小时|` +
		// Chinese "重置" with up to 80 chars between the noun and 重置
		// (covers 智谱AI "...限额将在 YYYY-MM-DD HH:MM:SS 重置。").
		`(限额|使用量|配额|额度|余额).{0,80}重置|` +
		`重置.{0,80}(时间|日期|于|在)|` +
		// ISO timestamp / date-time pattern indicates a scheduled reset.
		// Use \s instead of a literal space to dodge Go RE2 character-class
		// edge cases at fragment boundaries.
		`\d{4}-\d{2}-\d{2}\s\d{2}:\d{2}:\d{2}|` +
		`\d{4}/\d{2}/\d{2}\s\d{2}:\d{2}:\d{2}|` +
		// Google Gemini: "RESOURCE_EXHAUSTED ... quota will reset after ..."
		// (OmniRoute classify429.ts). The "reset after" qualifier is what
		// distinguishes the periodic variant from a plain resource_exhausted.
		`resource.{0,10}exhausted.{0,60}reset.{0,10}after|` +
		`resource_exhausted)`,
)

// Both patterns must be classified as KindConcurrent so the breaker can
// apply the 5-minute cooling policy and immediately route to the next
// candidate credential instead of retrying the same overloaded one.
//
// 2026-08-20 P0 fix (apigpt/apiclaude.cc node-credit-exhaustion regression):
// the trailing group `available accounts|account (not|un)available|
// quota exhausted|insufficient credit` was removed. Those bodies are
// PERMANENT quota/balance exhaustion (the relay has no accounts/credits
// left), not transient overload, and routing them through KindConcurrent
// caused the executor to same-cred retry against a dead node until the
// attempt-cap was hit and the client received a 5xx. They now fall
// through to budgetExceededRe (which has matching patterns for all
// four) and classify as KindQuotaPermanent so the failover dispatcher
// (failover.go move() + PlanCandidatesPinned) immediately ejects the
// dead credential and switches to a sibling node that supports the
// same model. The reordering in ClassifyErrorWithBody puts the budget
// check first for 402/403/429 statuses (where these signals are typical).
var concurrentOverloadRe = regexp.MustCompile(
	`(?i)(concurrent.{0,30}(limit|exceed|over|too many|reach|max)|` +
		`too many (concurrent|requests|connections)|` +
		`(engine|server|service|api) (overloaded|too busy|busy)|` +
		`(server|service|upstream) (is )?(overload|under pressure)|` +
		`(rpm|tpm).{0,20}(limit|exceed|reach|over)|` +
		`request(ed|s)? too (fast|frequent|many)|` +
		`slow down|try again later|backoff)`,
)
var concurrentOverloadCJKRe = regexp.MustCompile(
	`并发.{0,15}(超限|过大|过高|达到上限|超过限制)|` +
		`请求.{0,10}(过快|频繁|太多)|` +
		`服务.{0,10}(繁忙|过载|压力|降级)|` +
		`稍后重试|限流`,
)

// degradedFunctionRe matches NVIDIA NIM's explicit "DEGRADED function cannot
// be invoked" response. The model may be available through another credential
// or provider, so this is a transient upstream failure, not a client 400.
var degradedFunctionRe = regexp.MustCompile(`(?i)degraded function cannot be invoked`)

// rateLimitBodyRe matches upstream error bodies that **say** the request was
// rate-limited, **without** the upstream having used HTTP 429.
//
// ── 它与 concurrentOverloadRe / concurrentOverloadCJKRe 的分工 ─────────
//
// 那两个是**容量**信号（429/503 上的并发 / 过载）；本条是**归因**信号：
// 上游用**请求侧状态码**（400/404/413/414/422）回了一个「限流形态」的正文。
//
// ★ 为什么**不直接复用** concurrentOverloadRe：并发/过载族里混着
//
//	"slow down|try again later|backoff" 与 "稍后重试" 这类**泛化**措辞
//	⇒ 一个 400 + "internal error, please try again later" 也会被它命中
//	⇒ 归因会从「请求被拒」漂移成「限流」⇒ **误报**。
//	本条只认**限流语义本体**的措辞 ⇒ 误报率压到最低。
//
// ── 为什么**不用** `\b` ────────────────────────────────────────────────
//
// ★ 本仓已被 BSD libc 的 regcomp 咬过一次：`\b` 在 BSD libc 里**不是**
//
//	词边界 ⇒ 白名单里凡是用 `\b` 的模式在 macOS 上语义漂移
//	（scripts/scan-secrets.config:63-65 的做法：`(^|[^A-Za-z0-9_])…`
//	`([^A-Za-z0-9_]|$)`）。
//
// ⇒ 本条一律用**显式边界**：左边界要求「行首或非单词字符」，右边界要求
//
//	「非单词字符或行尾」⇒ 在 glibc / BSD libc 上语义一致。
//
// ★ 其余写法也刻意保持**两个引擎都认**：不用 `(?:…)`（POSIX ERE 没有
//
//	非捕获组）、不用 `\s`（用显式字符类）、字符类里的 `-` 一律放**首位**
//	（`[- _]` 而不是 `[ _-]`：后者在 POSIX ERE 里会被读成**区间**）。
var rateLimitBodyRe = regexp.MustCompile(
	`(?i)(^|[^A-Za-z0-9_])(` +
		// ① 限流语义本体（OpenAI / Anthropic / 各类中转的常见措辞）
		`rate[- _]?limit([ -_]?(exceeded|exceed|ed|hit|reached))?|` +
		`too many requests|` +
		`throttl(e|ed|ing)|` +
		`requests? per (second|minute|hour)[^A-Za-z0-9_]{0,12}(limit|exceed|reach|over)|` +
		`(rpm|tpm)[^A-Za-z0-9_]{0,12}(limit|exceed|reach|over)|` +
		// ② 中文措辞
		`限流|请求过于频繁|请求太频繁|频率超限` +
		`)([^A-Za-z0-9_]|$)`,
)

// isRequestRejectionStatus reports whether the status code means "the upstream
// rejected this request" — the status family that must never enter the
// "node is unhealthy" ladder.
//
// The set is exactly the request-side / binding-side part of the 4xx matrix
// (see classify_4xx_matrix_test.go):
//
//	400 / 413 / 414 / 422 ⇒ KindRequestRejected（请求侧：证据指向这次请求）
//	404                   ⇒ KindModelUnavailable（绑定级：证据指向这一对）
//
// ★ 401 / 403 / 402 are deliberately NOT here: those are credential-level
//
//	verdicts (auth / quota) and their body rules (budgetExceededRe) run on
//	their own status gates. Excluding them keeps a 403 carrying an
//	overload-shaped body from being re-interpreted as an auth failure.
//
// ★ 429 is deliberately NOT here: 429 is the canonical capacity signal, and
//
//	the whole rate-limit family keys on it.
//
// ★ 5xx is deliberately NOT here: 5xx is a node/upstream fault.
func isRequestRejectionStatus(status int) bool {
	switch status {
	case 400, 404, 413, 414, 422:
		return true
	default:
		return false
	}
}

// overloadKindForStatus splits an overload-shaped body into the two
// distinct kinds by HTTP status. Both body classifiers must agree, so
// the rule lives here rather than being duplicated.
//
// 500/502 → KindUpstreamOverloaded. A relay that answers "our servers are
// overloaded, try again later" behind a 500/502 is reporting ITS OWN
// capacity problem. It is not telling us we sent too much concurrency, so
// it must not ratchet down credentials.concurrency_limit_auto
// (credentialhealth/tuner.go only reacts to KindConcurrent) and it must
// keep KindUpstreamDown's routing rights — above all the transient
// continue-list in executors/executor.go, which is the ONLY failover
// safeguard a streaming request has.
//
// 429/503/529 → KindConcurrent, unchanged. Those statuses are the
// upstream's canonical "too many concurrent requests" signal, and
// tuner.go's concurrency auto-tune deliberately keys on them.
func overloadKindForStatus(status int) ErrorKind {
	switch status {
	case http.StatusInternalServerError, http.StatusBadGateway:
		return KindUpstreamOverloaded
	default:
		return KindConcurrent
	}
}

// eofWithoutDoneRe is a Go-level signal: the SSE stream closed before
// the [DONE] sentinel. When combined with provider-known overload (or
// repeated across the same credential) this is treated as concurrent
// overload — upstream silently dropping connections under load.
var eofWithoutDoneRe = regexp.MustCompile(
	`(?i)(eof without|eof_without_done|stream closed before|premature close|unexpected eof)`,
)

// toolCallIdMismatchRe matches the upstream error payload for the
// "client echoed a tool_call_id the upstream did not recognise"
// scenario. MiniMax surfaces this as a 4xx body with code 2013
// and a message containing "tool call id" / "tool id" /
// "tool_result's tool id". Anthropic's equivalent would be a
// 4xx with "tool_use_id" — the regex below is permissive about
// the exact noun so it can flag both vendors without future edits.
//
// 2026-07-11 expansion: also matches the OpenAI Responses API
// continuation-mismatch error "function_call_output requires
// item_reference ids matching each call_id" / "continuation
// requires previous_response_id or replayable tool-call context".
// These are the same class of client bug — the upstream has no
// context to associate the echoed tool output back to a prior
// call — and must NOT trip the transient-then-cooling path that
// would blacklist the credential for 5 minutes while the client
// retries with the same broken payload.
var toolCallIdMismatchRe = regexp.MustCompile(
	`(?i)(tool[_ ]?(call[_ ]?id|use[_ ]?id|result.*tool[_ ]?id).{0,40}(not found|not exist|invalid|unknown|unknown id|does not exist|unrecogn)|` +
		`(?:code|error[_ ]?code|status)["':= ]{0,8}2013|` +
		`message["']?\s*:\s*["']2013["']|` +
		`item[_ ]?reference.*(matching|each|call[_ ]?id)|previous[_ ]?response[_ ]?id|replayable[_ ]?tool[_ ]?call[_ ]?context)`,
)

// invalidRequestFormatRe matches provider validation errors caused by the
// request shape, not by the credential.  Zhipu's coding endpoint returns
// code 1214 for malformed `messages` histories; similar OpenAI-compatible
// relays use the explicit invalid_request_format label.  These errors must
// not be retried across the same provider or cool the credential.
//
// 2026-09-18 audit (245 credential-flap follow-up): MiniMax returns
// "invalid params, invalid thinking.type: \"enabled\" (allowed: adaptive,
// disabled) (2013)" for client-sent reasoning params it does not accept.
// That body previously fell through to the status-only KindTransient
// default, so UpdateOnFailure cooled the credential while the node probe
// (well-formed ping) kept succeeding — the credential flapped
// cooling↔ready every few minutes (prod: cred 21 minimax-prod-v2,
// 2026-09-18 03:0x). Invalid-params 400s are client request shape, never a
// credential health signal, so they join this client-bug class.
var invalidRequestFormatRe = regexp.MustCompile(
	`(?i)(invalid[_ -]?request[_ -]?format|` +
		`["']code["']\s*:\s*["']?1214["']?|` +
		`messages.{0,40}(invalid|illegal|malformed)|` +
		`(invalid|illegal|malformed).{0,40}messages|` +
		`messages[[:space:]]*(参数非法|格式错误|无效)|` +
		`invalid[ _-]?params,[^\n]{0,100}invalid[ _-]?thinking[._ -]?type|` +
		`invalid[ _-]?thinking[._ -]?type[^\n]{0,80}\(2013\))`,
)

// InvalidThinkingSignatureInBody reports whether an upstream 4xx error body
// is the "echoed thinking block carries an unverifiable signature" rejection
// (Anthropic wire shape: "messages.N.content.M: Invalid `signature` in
// `thinking` block").
//
// 2026-12-04（211 Invalid signature 事故轮）背景：thinking.signature 是
// 上游池私有的加密校验 token——同一 Claude 会话先在上游 A 消费（A 池签发
// signature），中间轮次被路由到上游 B，回到 A 时历史里混着 B 签的块 ⇒ A
// 校验失败 400。这不是客户端代码 bug，是网关路由弹跳的产物（ZCode 生产
// 实证：同会话 provider 36→587→36，第 17 条消息的 apiclaude 签名被 vapeur
// 拒绝）。识别它是为了让 anthropic 腿剥离 thinking 块自愈重试——Anthropic
// 官方允许不带历史 thinking 回传（StripThinkingBlocksOnly 既有语义）。
//
// 注意范围：只认「signature + thinking 同时出现在拒绝消息里」的形态，
// 不吞 generic invalid_request——那仍是 KindClientBug。
func InvalidThinkingSignatureInBody(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	return invalidThinkingSignatureRe.Match(body)
}

var invalidThinkingSignatureRe = regexp.MustCompile(
	// Anthropic 官方形态（含内层 JSON 转义变体）："Invalid `signature` in
	// `thinking` block"。signature 与 thinking 之间只隔 in + 可选反引号。
	//
	// ★ 2026-12-05（12h 修订审计轮 · P1-6）：thinking 一侧允许可选的
	//   "redacted_" 前缀 —— Anthropic 的安全拦截会产出 `redacted_thinking` 块，
	//   它同样带 signature、同样受"跨上游弹跳 ⇒ 上游验不过"影响。
	//   旧口径只认 `thinking` ⇒ 这一形态压根不被识别
	//   ⇒ 剥离-自愈重试对它完全失效 ⇒ 用户仍看到"客户端请求体有 bug"式误报
	//   —— 正是本函数要治的病。
	`(?i)invalid.{0,3}\x60?signature\x60?.{0,3}in.{0,3}\x60?(redacted_)?thinking\x60?.{0,3}block`,
)

// contentFilterRe matches upstream error bodies that signal a
// content-moderation / safety-policy rejection. Scoped to avoid false
// positives on legitimate "sensitive" tokens (e.g. "case-sensitive"):
//   - new_sensitive: MiniMax-specific moderation code token.
//   - content_filter / content_policy / content_moderation: OpenAI + others.
//   - policy_violation: generic policy term.
//   - sensitive followed by a 2-5 digit code in optional parens: the
//     MiniMax body shape "input new_sensitive (1026)" / "sensitive (2013)".
//   - prohibited/forbidden content/input/material: generic phrasing.
//   - CJK equivalents for domestic providers.
var contentFilterRe = regexp.MustCompile(
	`(?i)(new_sensitive|` +
		`sensitive[_ -]?words?[_ -]?detected|` +
		`content[_ -]?(filter|policy|moderation)|` +
		`policy[_ -]?violation|` +
		`sensitive[_ ]?\(?\d{2,5}\)?|` +
		`(prohibited|forbidden).{0,30}(content|input|material)|` +
		`安全(审查|策略)|内容(违规|敏感|不合规)|包含敏感)`,
)

func ClassifyError(err error, resp *http.Response) ErrorKind {
	if err != nil {
		// 2026-11-19: ContextBudgetError is a gateway-side bucket budget
		// exhaustion (request exceeds the selected bucket's context window).
		// It is NOT the same as upstream context_length_exceeded:
		//   - KindContextLength: upstream 400/422 → model cannot handle → terminal
		//   - KindContextBudgetExceeded: gateway pre-flight → auto chose wrong bucket → switch model
		// Check this BEFORE other error classification to ensure bucket mismatches
		// trigger model-change instead of being terminal.
		if isContextBudgetError(err) {
			return KindContextBudgetExceeded
		}
		// Check timeout BEFORE cancel: if the error wraps DeadlineExceeded
		// the upstream DID exceed the deadline; classifying it as Canceled
		// (when the ctx tree shadows DeadlineExceeded with the parent's
		// Canceled) would lose the timeout signal and skip failover.
		// The cancel-check below catches the remaining pure-cancel cases.
		if errors.Is(err, context.DeadlineExceeded) {
			return KindTimeout
		}
		if errors.Is(err, context.Canceled) {
			return KindCanceled
		}
		// R32-U1 (2026-09-30 round 32): structural DNS check beats message
		// matching — local resolvers/interceptors word failures differently
		// ("no such host" vs "server misbehaving"), and a resolver that
		// SINKS unknown domains answers at the TCP layer instead, which never
		// reaches this branch. Resolution failure is network-class regardless
		// of wording.
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) {
			return KindNetwork
		}
		msg := strings.ToLower(err.Error())
		// Order matters: overload and EOF-without-done are checked
		// before generic timeouts because upstream-reported overload
		// messages often include words like "timeout" or "connection"
		// that would otherwise be mis-classified.
		//
		// 2026-08-20 P0 fix: preserve the CJK overload precedence used by
		// the body classifier. "并发过大，达到上限" is an overload signal,
		// while "达到每周上限" is a quota signal; both contain "达到上限".
		if concurrentOverloadCJKRe.MatchString(msg) {
			return KindConcurrent
		}
		// Credit/balance exhaustion must beat the English overload classifier
		// so wrapped apigpt errors switch away from the dead credential.
		if budgetExceededRe.MatchString(msg) {
			return KindQuotaPermanent
		}
		if concurrentOverloadRe.MatchString(msg) {
			return KindConcurrent
		}
		if degradedFunctionRe.MatchString(msg) {
			return KindUpstreamDown
		}
		if isBrokenPipeMessage(msg) {
			// 2026-09-08 审计：不按消息猜测 broken pipe 的方向。ClassifyError
			// 的全部调用方分类的是上游尝试错误（client.Do 上传请求体时上游
			// 断开同样产生 "write tcp ...: write: broken pipe"，文本形态与
			// 向客户端写完全一致），此前把 write 形态判为 KindCanceled 让
			// 请求发送阶段的上游故障从可重试退化为终态、跳过故障转移与
			// 凭据状态写入。客户端断开由 errors.Is(err, context.Canceled)
			// 及 stream_recovery 自身的消息匹配负责，不经过这里。
			return KindNetwork
		}
		if eofWithoutDoneRe.MatchString(msg) {
			// EOF without [DONE] is most often a benign provider quirk
			// (e.g. MiniMax omits the [DONE] sentinel on successful
			// streams). Treat as KindStreamTimeout, which is retryable
			// and short-cooling — the executor's chunk-count heuristic
			// already distinguishes benign eof (with chunks sent) from
			// a real overload.
			return KindStreamTimeout
		}
		if strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline") {
			return KindTimeout
		}
		if strings.Contains(msg, "connection") || strings.Contains(msg, "connect") ||
			strings.Contains(msg, "refused") || strings.Contains(msg, "no such host") ||
			strings.Contains(msg, "reset") || strings.Contains(msg, "other side closed") ||
			strings.Contains(msg, "eaddrnotavail") ||
			strings.Contains(msg, "cannot assign requested address") {
			return KindNetwork
		}
		if modelDeprecatedRe.MatchString(msg) {
			return KindModelDeprecated
		}
		// 2026-09-15 (245 audit): generic web-server 404 bodies that reach this
		// path through the legacy `fmt.Errorf("upstream %d: %s", ...)` wrapping.
		// ClassifyErrorWithBody has the isGenericWebError guard for raw bodies;
		// the wrapped-error path had none, so "404 page not found" from a
		// misconfigured relay/LB landed in KindTransient and re-dialed the same
		// dead endpoint. A wrong BASE_URL path is a routing/configuration
		// fault: KindUpstreamDown gets the configuration-fault attribution
		// (breaker auto 60s+ escalation, nodehealth updown) — the kind itself
		// remains retryable per IsRetryable; the win is attribution, not
		// "don't retry" (R30 audit F4 comment fix).
		if strings.Contains(msg, "404 not found") || strings.Contains(msg, "404 page not found") ||
			strings.Contains(msg, "page not found") || strings.Contains(msg, "page you requested") {
			return KindUpstreamDown
		}
		// R30 (2026-09-16, audit F3): status-less wrapped path uses the
		// narrowed regex — see modelNotFoundWrappedRe.
		if modelNotFoundWrappedRe.MatchString(msg) {
			return KindModelNotFound
		}
		if unsupportedFeatureRe.MatchString(msg) {
			return KindUnsupportedFeature
		}
		// 2026-07-03 (Bug #N, defense in depth): the body-driven kinds
		// below were previously only checked in ClassifyErrorWithBody /
		// ClassifyResponseBody, which require the raw body bytes. When
		// an upstream.Error is re-wrapped via fmt.Errorf (the legacy
		// `fmt.Errorf("upstream %d: %s", status, body)` pattern that
		// the executor's tryCandidate used to emit), the body is
		// collapsed into err.Error() and ClassifyError(err, nil) was
		// returning KindTransient for these cases. That broke the
		// IsClientBug / IsRetryable / writeCredentialStateOnError
		// branches downstream and polluted _request_logs.error_kind
		// with "transient" for what is actually a client-side bug.
		//
		// Running the same regexes on the err.Error() string closes
		// the gap for any caller (current or future) that loses the
		// typed *upstream.Error while still keeping the body text in
		// the wrapped message. The patterns are model-agnostic on
		// purpose — they match OpenAI, Anthropic, MiniMax, deepseek,
		// and zhipu bodies alike.
		if contextLengthRe.MatchString(msg) || contextLengthCJKRe.MatchString(msg) {
			return KindContextLength
		}
		if toolCallIdMismatchRe.MatchString(msg) {
			return KindToolCallIdMismatch
		}
		if invalidRequestFormatRe.MatchString(msg) {
			return KindClientBug
		}
		if contentFilterRe.MatchString(msg) {
			return KindContentFilter
		}

		// The budget check above is intentionally the only fallback here;
		// keeping one ordering point prevents wrapped-error classification
		// from diverging from ClassifyErrorWithBody.
		return KindTransient
	}
	if resp == nil {
		return KindUpstreamDown
	}
	// 2026-11-02（12h 审计轮 R2）：本分支此前直接调 ClassifyResponseStatus，
	// 与 ClassifyErrorWithBody 的状态兜底**不是同一张表** ⇒ 同一个 (status)
	// 在两条分类路径上会分叉（400：这条路径给 transient，那条路径给
	// request_rejected）。
	//
	// 当前**没有**生产调用方把 4xx 传进来（upstream/client.go:327 对
	// status<500 直接 return，不进本分支；本仓其余 ClassifyError 调用方
	// 一律传 nil resp）⇒ 这是**潜伏**分叉而非在线缺陷。但潜伏分叉正是
	// §609 说的「注释比实现宽」那一类静默无操作：将来有人给 ClassifyError
	// 补一个带 resp 的调用点，就会把旧口径悄悄带回来。
	//
	// 改成委托给 ClassifyErrorWithBody(status, nil)：正文为空 ⇒ 正文形态
	// 正则整段跳过 ⇒ 走的正是 ClassifyErrorWithBody 的状态兜底 ⇒ 两个
	// 分类器对同一状态码**不可能**再分叉。
	return ClassifyErrorWithBody(resp.StatusCode, nil)
}

// HTTPStatusForKind is the canonical ErrorKind → HTTP status mapping for
// the embeddings exhaustion path (the only call site as of 2026-09-14).
// Chat paths intentionally keep their legacy per-protocol exhaustion
// mappings (see streaming/handler.go and streaming/messages.go — the
// Anthropic surface always answers 503 overloaded_error) — do NOT rewire
// them here without a dedicated contract test. Exhaustion responses use
// the standard semantic families: 429 rate-limit/quota, 503 overloaded
// (this project classifies 503/529 vendor statuses as concurrent-load
// signals, so an overloaded fleet is an overload outcome, not bad gateway),
// 504 timeout, 502 dead upstream/network. Bodies are NOT relayed: the
// gateway never forwards one vendor's error text to a client that may be
// routed elsewhere next attempt. New kinds fall through to 502 rather than
// guessing a client-facing status.
func HTTPStatusForKind(kind ErrorKind) int {
	switch kind {
	case KindRateLimit, KindQuota, KindQuotaPeriodic, KindQuotaBalance, KindQuotaPermanent:
		return http.StatusTooManyRequests
	case KindConcurrent, KindUpstreamOverloaded:
		return http.StatusServiceUnavailable
	case KindTimeout, KindStreamTimeout:
		return http.StatusGatewayTimeout
	case KindNetwork, KindUpstreamDown:
		// KindNetwork covers connection-refused/DNS as much as slow links;
		// 502 (bad gateway) is the honest generic, 504 stays timeout-only.
		return http.StatusBadGateway
	case KindRateLimitObserved:
		// 2026-11-10（F50）：请求侧拒绝（上游用 4xx 回了一个限流形态的正文）。
		// ★ 客户端可见状态沿用**请求侧族**的既有口径（KindRequestRejected
		//   同样落 default ⇒ 502）：本 kind **不是** 429 —— 回 429 会让客户端
		//   以为「限流中、稍后重试」⇒ 与「上游拒收了这次请求」的事实不符，
		//   且会把一个**节点健康无关**的失败渲染成**容量**信号。
		return http.StatusBadGateway
	default:
		return http.StatusBadGateway
	}
}

// ClassifyResponseStatus maps an upstream HTTP response status code to
// an ErrorKind. Status-only (no body peek) so it's safe to call on a
// response whose body is still owned by another reader. Use
// ClassifyErrorWithBody when you also have the body bytes available
// and want overload/model-not-found signals from the payload.
// classifyStatusFallback 返回「正文规则都没命中时，这个状态码单独裁决成什么」。
//
// ★ 2026-11-02（第十三轮 · F-E）：本函数是从 ClassifyErrorWithBody 的
// 尾部**原样抽出**的（不抄第二份 ⇒ 不会漂移），供两处使用：
// ① ClassifyErrorWithBody 的状态兜底；
// ② ClassifyResponseBody 的截断流规则状态门。
//
// ★ 口径：「状态码是上游对『这次请求』的裁决」⇒ 400/413/414/422 ⇒
// 请求侧；404 ⇒ 绑定级；405 族 ⇒ 请求侧（unsupported_feature）；
// 401/402/403/408/429/5xx/其余 ⇒ 凭据级。
func classifyStatusFallback(status int) ErrorKind {
	switch status {
	case 408:
		return KindTimeout
	case 405, 406, 409, 411, 412, 415, 416, 417, 418, 421, 423, 424, 425, 426, 428, 431:
		return KindUnsupportedFeature
	case 400, 413, 414, 422:
		// 2026-11-02：走到这里意味着**所有** body 形态正则都没命中——
		// 没有上下文超限、没有内容审核、没有模型下线/不存在、没有配额耗尽、
		// 没有限流、没有点名参数被拒。上游只说了「这个请求我不收」。
		//
		// 这类 4xx 是**请求侧**证据：同一 body 重打必然再败，而节点本身健康。
		// 此前它落到 ClassifyResponseStatus 的 default（KindTransient），
		// 于是被当成「上游临时故障」⇒ 盲重试 3 次 + 把 (凭据,模型) 按
		// http_5xx 拉黑 5 分钟 + 3 连败后把**整个凭据**置 cooling
		// （2026-11-02 生产事故：一个客户端的错单让 /v1/embeddings 对所有
		// 租户 503）。⇒ 归入 KindRequestRejected。
		//
		// 2026-11-02（12h 审计轮 R1）补 414：414 URI Too Long 是**纯粹**
		// 的「这次请求太长」——与节点健康、凭据配额、模型能力都无关，同一
		// body 重打必然再败。此前它落到状态兜底 ⇒ 与 400 同款的放大器链
		// 仍然可达（IsRetryable=true ⇒ 盲重试 3 次 + 5 分钟拉黑）。
		//
		// 2026-11-02（12h 审计轮 R1'，据生产证据）补 404 的**中间结论**：
		//   裸 404 此前同样落状态兜底 ⇒ 同一条放大链。生产证据
		//   （211 candidate_failure_logs，45 天窗口，见
		//   docs/audit/2026-11-02-上游4xx被记成节点不健康-下一轮修复项.md §六）：
		//   · 404 + error_kind='transient' 共 **20 行 / 6 个 (凭据,模型) 对 /
		//     7 次独立事件**，涉及的对全部是 embedding / 多模态模型；
		//   · attempt_index 呈 1→2→3，同一 (凭据,模型) 的三次时间戳相隔
		//     **6s / 11s** ⇒ **同节点盲重试实测坐实**（不是跨凭据故障转移）；
		//   · 三种正文形态（`404 page not found` /
		//     `Function id … is not found` /
		//     `openai_error bad_response_status_code`）**全部是确定性、
		//     绑定级**失败，**没有一个**是「节点临时抖动」；
		//   · 那 6 对的 consecutive_failures 已到 19～27，仍每 ~2 小时重探。
		// ⇒ 「二义性在于归到哪个绑定级桶，不在于要不要按 transient 处理」：
		//   无论读作「模型不被该凭据提供」还是「端点路径错」，两者都**排除**
		//   transient（transient 恰恰是「节点临时故障」）。
		// ★★ 2026-11-02（4xx 归因族收口轮）：404 **不**留在请求侧，而是归到
		//   **绑定级**的 KindModelUnavailable —— 见下面的 case 404。
		//
		// 仍保留 401 / 402 / 408 / 429 的既有口径：401/403=凭据级(auth)、
		// 402=配额、408=超时、429=限流。
		//
		// ★ 410 的既有口径（2026-08-05 决议：裸 410 走 transient 以便换兄弟
		//   凭据）**本轮不动**——该决议的**目的**（跨凭据故障转移）在
		//   KindRequestRejected 下同样成立（ActionSwitchNode），但把一个
		//   有日期决议的状态码改口径需要它自己的生产证据（404 有，410 没有）
		//   ⇒ 登记为下一轮项。
		// ★ 裸 407 / 419 / 420 / 427 / 430 / 432..499 仍落状态兜底
		//   （KindTransient）——**逐条复核过的显式决定，不是漏网**：
		//   门禁 errorsx/classify_4xx_matrix_test.go 把 400..499 每一格
		//   的裁决钉成矩阵，任何一格改动都必须同步改门禁（附理由）。
		return KindRequestRejected
	case 404:
		// 2026-11-02（4xx 归因族收口轮）：裸 404 归**绑定级**证据。
		//
		// ★ 为什么不是请求侧（KindRequestRejected）：请求侧意味着「证据指向
		//   这次请求，不指向节点」⇒ 不写任何共享状态。裸 404 不满足这条：
		//   它的两种读法（账号里没有这个模型 / 这个凭据的端点路径配错）
		//   **都指向这一对 (凭据,模型)**，都排除「请求本身不合法」。
		//   证据（见上面那段生产取证）：6 对全是确定性、绑定级失败。
		//
		// ★ 为什么不是 transient：transient 的语义是「节点临时故障」，
		//   而这两种读法**都不是**临时故障；按 transient 处理会同时踩中
		//   放大器的三件套（盲重试 ×3 / http_5xx 错标签 / 3 连败整凭据 cooling）。
		//
		// ★ 为什么不是 KindModelNotFound：那是**终态**语义（terminalActionKind）
		//   ⇒ 放弃跨凭据故障转移 ⇒ 兄弟凭据本来能服务同一个模型时也被判死。
		//   本 kind **保留**跨凭据故障转移（ActionSwitchNode）。
		//
		// ★ 处置（阶梯）：只冷却**这一对** (凭据,模型)（绑定级），**不**动
		//   账号（凭据级 cooling / 熔断都不触发），并由探针阶梯负责自愈。
		//   这正是 §六.7 登记的那个缺口：「请求侧族不写任何绑定级抑制 ⇒
		//   该对不再被请求路径拉黑」——对 400 成立（那是请求侧），对 404 不成立。
		return KindModelUnavailable
	}
	return ClassifyResponseStatus(&http.Response{StatusCode: status})
}

func ClassifyResponseStatus(resp *http.Response) ErrorKind {
	switch {
	case resp.StatusCode == 429:
		// 429 with overload-shaped body is upgraded to KindConcurrent by
		// ClassifyErrorWithBody; a plain 429 stays as quota-style rate limit.
		return KindRateLimit
	case resp.StatusCode == 503, resp.StatusCode == 529:
		// 503 Service Unavailable and 529 (Anthropic-style Site Overloaded)
		// are commonly used to signal concurrent load.
		return KindConcurrent
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return KindAuth
	case resp.StatusCode == 402:
		return KindQuota
	case resp.StatusCode >= 500:
		return KindUpstreamDown
	default:
		return KindTransient
	}
}

// ClassifyErrorWithBody maps a (status, body) pair to an ErrorKind. It
// first inspects the body for concurrent-overload and model-not-found
// signals (which can be conveyed via JSON/SSE payloads rather than
// status codes), then falls back to status-based classification.
//
// Callers should pass the body bytes they've already read (or nil if
// the body was unreadable). The body is NOT consumed here; ownership
// stays with the caller.
func ClassifyErrorWithBody(status int, body []byte) ErrorKind {
	// Vapeur 型聚合中转在流式腿把上游 4xx 包成 5xx stream_error
	// （2026-10-13 gpt-5.6-sol temperature 事故）：按内层 4xx 重新分类，
	// 请求侧错误不再被当节点故障盲重试/冷却。见 UnwrapStreamWrapped4xx。
	if status >= 500 {
		if st, embedded, ok := UnwrapStreamWrapped(body); ok {
			return ClassifyErrorWithBody(st, embedded)
		}
	}
	if len(body) > 0 {
		// 2026-07-04 V20 fix: exclude generic web-server 404 bodies from
		// model_not_found classification. Patterns like "404 page not found",
		// "404 Not Found", "The page you requested was not found" come from
		// Nginx, Apache, Caddy, Traefik, or cloud load balancers when the
		// upstream service is unreachable or misconfigured — not from LLM
		// providers. Without this guard, such responses are mis-classified as
		// KindModelNotFound, causing the router to skip cross-credential retry
		// and surface a 404 to the client when the real problem is routing or
		// infrastructure (should be KindUpstreamDown or KindEmpty).
		//
		// Exclusion heuristic: if body contains HTTP status line artifacts
		// ("404 Not Found", "404 page not found") OR generic web phrases
		// ("page you requested", "resource not found", "page not found")
		// within the first 512 bytes, do NOT apply model-specific patterns.
		isGenericWebError := isGenericWebBody(body)

		// 2026-08-09: OneAPI/new-api distributor "no available channel for model
		// X under group Y" on a 5xx. Checked BEFORE the overload branch because
		// this body can also carry the relay's `"code":"model_not_found"` label,
		// and the "no channel mapped" reading must win over both the concurrent
		// classifier and the 4xx-gated modelNotFoundRe. Sibling credentials can
		// serve the model, so this is NOT KindModelNotFound (which hard-shorts
		// routing to a 404) and NOT KindConcurrent (which IsRetryable → re-tries
		// the same broken credential).
		if status >= 500 && noAvailableChannelRe.Match(body) {
			return KindNoAvailableChannel
		}
		// 4xx/5xx 上的「无后端可服务」（Vapeur 专属形态，见 noEnterpriseProviderRe）：
		// 与 channel 同判——换兄弟节点，不盲重试。
		if (status == 400 || status == 403 || status == 422 || status >= 500) && noEnterpriseProviderRe.Match(body) {
			return KindNoAvailableChannel
		}
		if degradedFunctionRe.Match(body) {
			return KindUpstreamDown
		}

		// 2026-08-20 P0 fix (apigpt/apiclaude.cc node-credit-exhaustion regression):
		// the CJK concurrent-overload check MUST run before budgetExceededRe
		// below. budgetExceededRe's "达到.{0,10}(每周|每月|每日|使用)?上限"
		// branch is permissive by design (it catches both "您已达到每周上限"
		// quota signals AND the bare "达到上限" tail of "并发过大，达到上限"
		// overload signals). The differentiator is the leading "并发" —
		// concurrentOverloadCJKRe's "并发.{0,15}(...达到上限...)" captures
		// the overload signal exactly, so we route those bodies to
		// KindConcurrent here and let non-"并发" quota bodies (with the
		// optional time-period word) reach the budget check below.
		// 2026-11-02（4xx 归因族收口轮）：并发/过载正文规则**不在请求侧
		// 状态族上生效**。
		//
		// ★ 为什么：这两个规则此前**没有状态门** ⇒ 一个 4xx 正文只要带
		//   「too many requests / rate limit / 稍后重试 / 并发过大」就落
		//   KindConcurrent ⇒ 节点侧罚则（绑定被拉黑 5 分钟 + URSM 记失败 +
		//   credentialhealth 降级 + nodehealth 连败累计）⇒ **3 连败后整凭据
		//   cooling** ⇒ 全租户 503。这正是 2026-11-02 事故的放大链，只是
		//   换了一副正文面孔（§5.4.1 / F3 登记的「语义相近的两种正文得到
		//   相反处置」）。
		//
		// ★ 口径依据：**状态码是上游对「这次请求」的裁决**。4xx = 上游拒收
		//   了这次请求 ⇒ 按事故教训（§三 ①：上游 4xx 不得进入「节点不健康」
		//   阶梯）不得罚节点。429 / 5xx 才是容量/节点级信号，规则照旧。
		//
		// ★ 与 §5.4.1「新增正文规则映射到 KindRateLimit」的关系：那条建议
		//   的方向**与事故教训相悖**——KindRateLimit 会把 (凭据,模型) 按
		//   http_429 拉黑并参与连败累计 ⇒ 把放大器的两条腿放回来。本轮取
		//   **保守方向**（不惩罚节点），并让它对**所有** 4xx 正文形态一致。
		//
		// ★ 生产证据（211 candidate_failure_logs，45 天窗口）：4xx 正文里
		//   含 rate limit / too many requests / rate_limit 的行数 = **0**
		//   ⇒ 本门不改变任何在网行为，只是把一条**敞着的**放大链关上。
		if !isRequestRejectionStatus(status) && concurrentOverloadCJKRe.Match(body) {
			return overloadKindForStatus(status)
		}

		// 2026-08-20 P0 fix: budget check (402/403/429 only) precedes the
		// English concurrent-overload check so quota bodies are not
		// shadowed by the overload path. The four patterns removed from
		// concurrentOverloadRe's trailing group ("insufficient credit",
		// "quota exhausted", "available accounts", "account (not|un)available")
		// plus the new patterns added to budgetExceededRe (Chinese "费用/用完",
		// English "no available credits?", "out of quota", "quota exhausted")
		// close the apigpt/apiclaude.cc node-credit-exhaustion gap.
		// 2026-11-13（211 错误盘点轮）：noActiveQuotaRe 单列在 quota 状态门之前——
		// 智谱 trial 配额以 400 出现，见 noActiveQuotaRe 注释。两分类器同门（不分叉纪律）。
		if noActiveQuotaRe.Match(body) {
			return KindQuotaPermanent
		}
		// 2026-11-14（suyun 轮）：单模型分组权限拒绝（403）⇒ 绑定级
		// KindModelUnavailable（同裸 404 的处置：只冷却这一对，保留跨凭据
		// 故障转移），不归凭据级 KindAuth。两分类器同门（不分叉纪律）。
		if status == 403 && IsBindingGroupAccessDenied(body) {
			return KindModelUnavailable
		}
		if (status == 402 || status == 403 || status == 429) && budgetExceededRe.Match(body) {
			if quotaResetsRe.Match(body) {
				return KindQuotaPeriodic
			}
			return KindQuotaPermanent
		}

		if !isRequestRejectionStatus(status) && concurrentOverloadRe.Match(body) {
			return overloadKindForStatus(status)
		}
		// KindModelDeprecated (2026-08-05 P0): upstream permanently removed /
		// end-of-lifed the model. Checked BEFORE model_not_found because a
		// deprecation body ("has been deprecated, please use X") deliberately
		// does NOT match modelNotFoundRe (see its L156-170 comment), and would
		// otherwise fall through to KindTransient. Status gate includes 410
		// (Gone) — the canonical EOL status (NVIDIA NIM, OpenAI deprecation
		// proxies) — in addition to 400/404/422.
		if !isGenericWebError &&
			(status == 400 || status == 404 || status == 410 || status == 422) &&
			modelDeprecatedRe.Match(body) {
			return KindModelDeprecated
		}
		// P5 (2026-06-18): model_not_found only on 400/404/422, matching
		// ClassifyResponseBody's status gate. A 5xx body that mentions
		// "model not found" (e.g. a misconfigured proxy returning 502 with
		// a downstream 404 embedded) must be KindUpstreamDown, not
		// KindModelNotFound — the failure is connectivity, not model existence.
		//
		// V20 (2026-07-04): additionally gate on !isGenericWebError. If the
		// body looks like a generic web server 404 (Nginx/Apache/LB), do NOT
		// classify as KindModelNotFound even if modelNotFoundRe matches.
		if !isGenericWebError &&
			(status == 400 || status == 404 || status == 422) &&
			(modelNotFoundRe.Match(body) || modelNotFoundCJKRe.Match(body)) {
			return KindModelNotFound
		}
		if unsupportedFeatureRe.Match(body) {
			return KindUnsupportedFeature
		}
		// Content-moderation / safety-policy rejection (MiniMax 422
		// "new_sensitive (1026)", OpenAI "content_filter", etc). Gate on
		// the typical moderation status codes so a 200 body that happens
		// to contain "sensitive" (e.g. a benign word) is not mis-flagged.
		if (status == 400 || status == 403 || status == 422 || status == 451 || status >= 500) &&
			contentFilterRe.Match(body) {
			return KindContentFilter
		}
		if (status == 400 || status == 413 || status == 422) &&
			(contextLengthRe.Match(body) || contextLengthCJKRe.Match(body)) {
			return KindContextLength
		}
		if toolCallIdMismatchRe.Match(body) {
			return KindToolCallIdMismatch
		}
		if (status == 400 || status == 422) && invalidRequestFormatRe.Match(body) {
			return KindClientBug
		}
		// OpenAI json 模式契约：提示词必须含 "json" 字样（chat 腿
		// response_format 与 responses 腿 text.format 同族）。确定性
		// 客户端契约错误——同 body 重试必败，且按 transient 冷却节点
		// 会把无关流量拖进 no_candidate 级联（2026-10-14 实测，
		// gpt-6.1-sol 一次 400 → 数分钟 no_candidate 窗口）。
		if (status == 400 || status == 422) && jsonModeWordRequiredRe.Match(body) {
			return KindClientBug
		}
		// 参数值不被支持（code:"unsupported_value"），见 unsupportedParamValueRe
		// 注释：请求侧问题，盲重试必再败，且不得按 transient 拉黑节点。
		if (status == 400 || status == 422) && unsupportedParamValueRe.Match(body) {
			return KindClientBug
		}
		// 参数本身不被支持（"Unsupported parameter: 'temperature' …"），
		// 见 unsupportedParamRe 注释：同属请求侧问题，不盲重试。
		if (status == 400 || status == 422) && unsupportedParamRe.Match(body) {
			return KindClientBug
		}
		// MiniMax 2013 工具调用配对缺失（悬空 function_call 等）——请求侧
		// 结构问题，重试同 body 必再败；见 toolCallPairingRe 注释。
		if (status == 400 || status == 422) && toolCallPairingRe.Match(body) {
			return KindClientBug
		}
		// 供应商能力裁决（Responses 流式不支持）与 Vapeur 裸策略拒绝：
		// 永久形态，快速失败让故障转移说话，不冷却节点。
		if (status == 400 || status == 403 || status == 422 || status >= 500) &&
			vendorResponsesStreamUnsupportedRe.Match(body) {
			return KindUnsupportedFeature
		}
		if (status == 400 || status == 403) && operationNotAllowedRe.Match(body) {
			return KindUnsupportedFeature
		}
		// ★ 2026-11-10（审计 F50）：**限流形态正文 + 请求侧状态族**
		//   ⇒ KindRateLimitObserved（归因到「不惩罚节点」的独立 kind）。
		//
		// ★ 口径依据（与 2026-11-02 事故教训同源）：**状态码是上游对
		//   「这次请求」的裁决**。400/404/413/414/422 ⇒ 上游拒收了这次请求
		//   ⇒ 按 §三 ① 不得进入「节点不健康」阶梯。
		//   而正文里**明说**了限流 ⇒ 归因不该停在「无法再归因」的
		//   request_rejected ⇒ 给它一个**专属**的 kind，让运维看得见
		//   「上游确实在说限流」，**同时不罚节点**。
		//
		// ★ 为什么**不能**映射到既有的 KindRateLimit：KindRateLimit 驱动
		//   节点健康阶梯（http_429 ⇒ 拉黑 (凭据,模型) 5 分钟 + 连败累计
		//   ⇒ 3 连败整凭据 cooling ⇒ 全租户 503）⇒ 那正是本轮要关掉的
		//   放大器。**归因精确 ≠ 罚则更重**：本 kind 只精确归因，不继承罚则。
		//
		// ★ 放在**所有**正文规则**之后**：任何更具体的裁决（模型级 / 凭据级 /
		//   配额级 / 上下文级 / 审核级 / 能力级）都优先 ⇒ 本条只接管
		//   「否则就会落 request_rejected」的那一格 ⇒ 零误伤。
		//
		// ★ 门 = isRequestRejectionStatus(status)：
		//   · 429 **不在**门内 ⇒ 429 仍是 KindRateLimit（规范信号）；
		//   · 401/403/402 **不在**门内 ⇒ 它们是凭据级裁决，各有自己的
		//     正文规则（budgetExceededRe 等），本条不得抢；
		//   · 5xx **不在**门内 ⇒ 5xx 是节点级故障，规则照旧。
		if isRequestRejectionStatus(status) && rateLimitBodyRe.Match(body) {
			return KindRateLimitObserved
		}
		// 2026-08-20 P0 fix (apigpt/apiclaude.cc node-credit-exhaustion regression):
		// the budgetExhaustion check has been moved ABOVE the concurrentOverload
		// check in this function (right after the noAvailableChannel/degraded
		// checks, before the overload classification). For 402/403/429 statuses,
		// the budget check wins so a "insufficient credit" / "quota exhausted"
		// body produces KindQuotaPermanent (credential ejected, sibling failover
		// triggered) rather than KindConcurrent (same-cred retry against a
		// dead node). The earlier position in this file had this same check
		// AFTER concurrentOverloadRe, which meant the old overlapping patterns
		// in concurrentOverloadRe's trailing group intercepted the signal first.
		// See the comments at the new position and at budgetExceededRe /
		// concurrentOverloadRe definitions for the full rationale.
	}
	// 2026-06-13: protocol/shape 4xx codes (e.g. 405 Method Not Allowed,
	// 406 Not Acceptable, 415 Unsupported Media Type) are NOT transient —
	// retrying the same payload on a different credential would just
	// bounce off the same upstream rule. Map them to KindUnsupportedFeature
	// so IsClientBug returns true, the executor skips cross-redential
	// retry, and the credential is NOT cooled. 408 (Request Timeout) is
	// mapped to KindTimeout so the network-retry path still fires.
	//
	// 2026-07-08: REMOVED 422 from this list. 422 "Unprocessable Entity"
	// has far broader semantics than the protocol-shape codes above — it
	// is how MiniMax surfaces content-moderation rejections
	// ("new_sensitive (1026)"), how some providers surface context-length
	// errors, and how clients surface malformed-tool bodies. Each of those
	// is classified above via a body-pattern match (contentFilterRe,
	// contextLengthRe, unsupportedFeatureRe). A 422 that matches none of
	// those patterns is ambiguous and should fall through to
	// ClassifyResponseStatus (KindTransient by default) rather than being
	// force-cast to KindUnsupportedFeature, which previously caused
	// content-filter rejections to masquerade as "unsupported_feature"
	// and be retried across every credential.
	//
	// 2026-08-05: REMOVED 410 (Gone) from this list. 410's semantics is
	// "resource permanently removed", which for an LLM gateway almost always
	// means the upstream model has been end-of-lifed. The body-pattern path
	// above now classifies 410+EOL bodies as KindModelDeprecated; a bare 410
	// with no recognizable body falls through to ClassifyResponseStatus
	// (KindTransient) so the executor can retry a sibling credential — the
	// previous mapping to KindUnsupportedFeature (IsClientBug=true) caused the
	// executor to skip cross-credential retry and hammer the dead model 22x.
	return classifyStatusFallback(status)
}

// ClassifyQuota429Body classifies a 429 response body into one of the three
// quota/rate-limit kinds, for callers (e.g. the OmniFree free_quota_tracker
// path) that want ONLY the quota split without the full overload /
// model-not-found / auth classification that ClassifyErrorWithBody performs.
//
// It applies just the budgetExceededRe + quotaResetsRe logic from
// ClassifyErrorWithBody's quota branch (status 402/403/429):
//
//   - body matches budgetExceededRe AND quotaResetsRe → KindQuotaPeriodic
//   - body matches budgetExceededRe only             → KindQuotaPermanent
//   - otherwise (plain 429)                          → KindRateLimit
//
// This is the Go analogue of OmniRoute's classify429.ts, which distinguishes
// transient rate_limit from periodic quota_exhausted so a quota-exhausted key
// is parked until its reset window rather than retried immediately.
func ClassifyQuota429Body(body []byte) ErrorKind {
	if len(body) == 0 {
		return KindRateLimit
	}
	if !budgetExceededRe.Match(body) {
		return KindRateLimit
	}
	if quotaResetsRe.Match(body) {
		return KindQuotaPeriodic
	}
	return KindQuotaPermanent
}

// NextQuotaReset computes when a quota-exhausted window should recover, based
// on the upstream error body. It mirrors OmniRoute's getMsUntilTomorrow /
// accountFallback.ts precedence: a real reset timestamp in the body wins;
// otherwise a daily/monthly keyword hint picks the next UTC midnight or next
// month boundary; otherwise default to next UTC midnight (the common daily
// free-tier cadence).
//
// This is the shared logic that both the credential writer (main/paid path)
// and the OmniFree quota tracker (free path) can call so they agree on reset
// semantics. `now` is accepted as a parameter for deterministic tests.
func NextQuotaReset(body string, now time.Time) time.Time {
	now = now.UTC()
	if t, ok := scanQuotaResetTimestamp(body, now); ok {
		return t.UTC()
	}
	lower := strings.ToLower(body)
	// 2026-08-18 fix: 5-hour usage windows (智谱AI GLM Coding Plan and
	// Anthropic-compatible relays of it) roll at fixed 00/05/10/15/20 UTC+8
	// marks. Recover at the next boundary, not the next UTC midnight —
	// midnight stretched a 凌晨 5 点 window reset to 北京 08:00.
	if fiveHourWindowHintRe.MatchString(body) {
		return nextFiveHourBoundaryUTC8(now)
	}
	if strings.Contains(lower, "month") || strings.Contains(lower, "per month") || strings.Contains(lower, "月") {
		return time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	}
	if strings.Contains(lower, "week") || strings.Contains(lower, "per week") || strings.Contains(lower, "周") {
		daysUntilMonday := (7 - int(now.Weekday()) + int(time.Monday)) % 7
		if daysUntilMonday == 0 {
			daysUntilMonday = 7
		}
		return midnightUTCShared(now.AddDate(0, 0, daysUntilMonday))
	}
	// default: next UTC midnight (daily free-tier cadence)
	return midnightUTCShared(now.AddDate(0, 0, 1))
}

// scanQuotaResetTimestamp is the errorsx-local reset-timestamp scanner. It is
// the same logic as domains/credential/writer.parseQuotaResetTimestamp but
// lives here so errorsx.NextQuotaReset has no dependency on the credential
// domain. Kept in sync; prefer editing both together when patterns change.
//
// Supports both naive (UTC) and RFC3339-aware (`Z` / numeric offset) formats
// so upstream bodies that emit ISO-8601 timestamps with timezones
// (Google Gemini `RESOURCE_EXHAUSTED` reset messages, OpenAI proxies, Zhipu)
// are honored instead of silently falling through to next-UTC-midnight.
// timestampCandidateRe matches plausible ISO-8601 / naive timestamps in a
// 429 body so the scanner can extract them and try each layout. The
// pattern is permissive enough to catch fractional seconds (RFC3339Nano)
// and timezone designators (Z, +HH:MM, -HH:MM), but conservative enough
// to skip JSON tokens like numeric fields. Anchored on the leading
// 4-digit year so we don't pick up "0123" style false-positives.
var timestampCandidateRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?`)

func scanQuotaResetTimestamp(detail string, now time.Time) (time.Time, bool) {
	now = now.UTC()
	// 2026-08-22 fix (audit round-2 §5.3): extract candidate timestamp
	// substrings first, then try each layout against each candidate.
	//
	// Previous implementation slid a window of exactly len(layout) over
	// the body. That fails for short fractional-second timestamps like
	// "2026-08-10T12:34:56.789Z" (24 chars) against time.RFC3339Nano
	// (35 chars including ".999999999Z07:00") — the inner loop
	// `i+window <= len(detail)` produces zero iterations, the layout
	// is silently skipped, and the scanner falls through to the naive
	// layout which parses "2026-08-10T12:34:56" (19 chars) and returns
	// whole seconds (`.789` is dropped). For credentials this means the
	// reset-at is recorded up to 999ms late, which on a tight 5h/24h
	// window can hold a credential in cooling past its real recovery.
	//
	// Extracting candidate substrings via regex first decouples layout
	// length from body length: each candidate is a self-contained
	// timestamp that `time.Parse` can accept with any of the layouts
	// below (the offset-aware layouts ignore trailing components the
	// body doesn't carry, and the naive layouts use ParseInLocation).
	for _, m := range timestampCandidateRe.FindAllString(detail, -1) {
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05",
			"2006-01-02T15:04:05",
			"2006/01/02 15:04:05",
			"2006/01/02T15:04:05",
		} {
			var (
				t   time.Time
				err error
			)
			switch layout {
			case time.RFC3339, time.RFC3339Nano:
				t, err = time.Parse(layout, m)
			default:
				t, err = time.ParseInLocation(layout, m, time.UTC)
			}
			if err != nil {
				continue
			}
			if t.Before(now.Add(-1 * time.Minute)) {
				continue
			}
			return t.UTC(), true
		}
	}
	// Fallback: original sliding-window approach for non-stdout layouts
	// that the regex might miss (defense in depth — the regex above
	// covers the common cases; this catches edge cases like a body
	// containing only a naive timestamp without the 4-digit-year
	// anchor or with whitespace inside the date).
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006/01/02 15:04:05",
		"2006/01/02T15:04:05",
	} {
		window := len(layout)
		if window < 19 {
			window = 19
		}
		for i := 0; i+window <= len(detail); i++ {
			candidate := detail[i : i+window]
			var (
				t   time.Time
				err error
			)
			switch layout {
			case time.RFC3339, time.RFC3339Nano:
				t, err = time.Parse(layout, candidate)
			default:
				t, err = time.ParseInLocation(layout, candidate, time.UTC)
			}
			if err != nil {
				continue
			}
			if t.Before(now.Add(-1 * time.Minute)) {
				continue
			}
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func midnightUTCShared(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// fiveHourWindowHintRe mirrors domains/credential/writer.fiveHourWindowRe:
// any mention of a 5-hour usage window in a quota-exhausted body means the
// limit rolls on that window cadence. Word boundaries keep 25h variants out.
var fiveHourWindowHintRe = regexp.MustCompile(`(?i)(?:\bfive[_ -]?hours?\b|\b5[_ -]?hours?\b|\bhour[_ -]?5\b|每.{0,3}\b5.{0,3}小时|\b5.{0,3}小时)`)

// utc8Zone is the fixed UTC+8 zone used to align 5-hour quota windows.
var utc8Zone = time.FixedZone("UTC+8", 8*3600)

// nextFiveHourBoundaryUTC8 returns the first 5-hour mark (00/05/10/15/20
// in UTC+8) strictly after now.
func nextFiveHourBoundaryUTC8(now time.Time) time.Time {
	local := now.In(utc8Zone)
	nextHour := 5 * (local.Hour()/5 + 1)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, utc8Zone)
	if nextHour >= 24 {
		nextHour -= 24
		day = day.AddDate(0, 0, 1)
	}
	return day.Add(time.Duration(nextHour) * time.Hour)
}

// ClassifyResponseBody inspects an error body fragment (e.g. SSE error
// chunk) for upstream-error signals. Returns the matched ErrorKind or
// "" if the body doesn't match any of the known patterns (caller should
// fall through to other classification).
//
// P5 of 2026-06-18-model-match-and-404-plan.md: model_not_found is only
// returned when the HTTP status is one of 400, 404, or 422. A 5xx body
// that happens to mention "model not found" (e.g. a misconfigured proxy
// returning a 502 with a downstream 404 embedded) is treated as
// KindUpstreamDown instead, because the failure is the gateway's
// connectivity, not the model's existence.
func ClassifyResponseBody(status int, body []byte) ErrorKind {
	// 与 ClassifyErrorWithBody 同判：解包流式腿上被中转包成 5xx 的内层 4xx。
	if status >= 500 {
		if st, embedded, ok := UnwrapStreamWrapped(body); ok {
			return ClassifyResponseBody(st, embedded)
		}
	}
	if len(body) > 0 {
		// 2026-08-09: distributor "no available channel" — see the matching
		// comment in ClassifyErrorWithBody. Body-only classifier (SSE error
		// chunks, relayed body capture) gets the same 5xx-gated treatment so
		// the two classifiers cannot diverge on the same body.
		if status >= 500 && noAvailableChannelRe.Match(body) {
			return KindNoAvailableChannel
		}
		// 4xx/5xx 上的「无后端可服务」（Vapeur 专属形态，见 noEnterpriseProviderRe）：
		// 与 channel 同判——换兄弟节点，不盲重试。
		if (status == 400 || status == 403 || status == 422 || status >= 500) && noEnterpriseProviderRe.Match(body) {
			return KindNoAvailableChannel
		}
		if degradedFunctionRe.Match(body) {
			return KindUpstreamDown
		}
		// 2026-08-20 P0 fix (apigpt/apiclaude.cc node-credit-exhaustion regression):
		// the CJK concurrent-overload check MUST run before budgetExceededRe
		// below. budgetExceededRe's "达到.{0,10}(每周|每月|每日|使用)?上限"
		// branch is permissive by design (it catches both "您已达到每周上限"
		// quota signals AND the bare "达到上限" tail of "并发过大，达到上限"
		// overload signals). The differentiator is the leading "并发" —
		// concurrentOverloadCJKRe's "并发.{0,15}(...达到上限...)" captures
		// the overload signal exactly, so we route those bodies to
		// KindConcurrent here and let non-"并发" quota bodies (with the
		// optional time-period word) reach the budget check below.
		//
		// ★ 2026-11-02（F-A 修）：本分类器的并发/过载正文规则必须与
		//   ClassifyErrorWithBody **逐字同门** ——`!isRequestRejectionStatus(status)`。
		//
		// ★ 为什么（审计档 §八·F-A）：4xx 归因族收口轮只给 `ClassifyErrorWithBody`
		//   加了门（见该函数 1218 / 1237 行），**漏了本分类器** ⇒ 同一个
		//   (status, body) 在两个分类器上**分叉**：
		//   400/404/413/414/422 + 并发正文 ⇒ 本分类器返回 KindConcurrent
		//   （**节点侧罚则**：绑定拉黑 5 分钟 + URSM 记失败 +
		//   credentialhealth 降级 + nodehealth 连败累计 ⇒ 3 连败整凭据 cooling）
		//   而 ClassifyErrorWithBody 返回 KindRequestRejected / KindModelUnavailable
		//   （请求侧 / 绑定级）⇒ **违反本轮「4xx 正文不得落节点侧罚则」的
		//   既定不变量**，且违反仓内「两个分类器不得在同一 (status, body) 上
		//   分叉」的纪律（V20 / R30 锁步）。
		//
		// ★ 口径依据：与 ClassifyErrorWithBody 同一条——**状态码是上游对
		//   「这次请求」的裁决**；4xx = 上游拒收了这次请求 ⇒ 按事故教训
		//   （§三 ①：上游 4xx 不得进入「节点不健康」阶梯）不得罚节点。
		//   429 / 5xx 才是容量/节点级信号，规则照旧（阴性对照见本轮门禁：
		//   429 → KindConcurrent、500 → KindUpstreamOverloaded）。
		//
		// ★ 为什么现在补（潜伏 ≠ 不存在）：本函数的**生产**调用点只有 2 处
		//   （executor_chat.go:1673 / executor_anthropic.go:1266），且都只与
		//   KindModelNotFound / KindModelDeprecated 比较 ⇒ 今天**不**触发罚则；
		//   但本函数是**公开分类器**，任何新调用点接上就是一条敞着的放大链
		//   ⇒ 门必须在这里，不依赖调用点自律。
		if !isRequestRejectionStatus(status) && concurrentOverloadCJKRe.Match(body) {
			return overloadKindForStatus(status)
		}
		// 2026-08-20 P0 fix: budget check (402/403/429 only) precedes the
		// English concurrent-overload check so quota bodies are not
		// shadowed by the overload path. The four patterns removed from
		// concurrentOverloadRe's trailing group ("insufficient credit",
		// "quota exhausted", "available accounts", "account (not|un)available")
		// plus the new patterns added to budgetExceededRe (Chinese "费用/用完",
		// English "no available credits?", "out of quota", "quota exhausted")
		// close the apigpt/apiclaude.cc node-credit-exhaustion gap.
		// 2026-11-13（211 错误盘点轮）：noActiveQuotaRe 单列在 quota 状态门之前——
		// 智谱 trial 配额以 400 出现，见 noActiveQuotaRe 注释。两分类器同门（不分叉纪律）。
		if noActiveQuotaRe.Match(body) {
			return KindQuotaPermanent
		}
		// 2026-11-14（suyun 轮）：单模型分组权限拒绝（403）⇒ 绑定级
		// KindModelUnavailable。与 ClassifyErrorWithBody 的同名分支
		// **逐字同门**（锁步纪律）。
		if status == 403 && IsBindingGroupAccessDenied(body) {
			return KindModelUnavailable
		}
		if (status == 402 || status == 403 || status == 429) && budgetExceededRe.Match(body) {
			if quotaResetsRe.Match(body) {
				return KindQuotaPeriodic
			}
			return KindQuotaPermanent
		}
		// ★ 2026-11-02（F-A 修）：与 ClassifyErrorWithBody 的 1237 行**逐字同门**。
		//   理由见本函数上面那段 F-A 说明：漏门会让 400/404/413/414/422 + 并发正文
		//   在两个分类器上分叉（一个判节点罚则、一个判请求侧/绑定级）。
		if !isRequestRejectionStatus(status) && concurrentOverloadRe.Match(body) {
			return overloadKindForStatus(status)
		}
		// KindModelDeprecated: see ClassifyErrorWithBody. Checked before
		// model_not_found for the same reason (deprecation bodies must not
		// fall through to transient). Includes 410 in the status gate.
		if (status == 400 || status == 404 || status == 410 || status == 422) &&
			modelDeprecatedRe.Match(body) {
			return KindModelDeprecated
		}
		// R30 (2026-09-16, audit F4): parity with ClassifyErrorWithBody's V20
		// guard — a generic web-server 404 body reaching this classifier via an
		// SSE error chunk must not become KindModelNotFound. Same 512-byte
		// heuristic, same rationale.
		if (status == 400 || status == 404 || status == 422) &&
			!isGenericWebBody(body) &&
			(modelNotFoundRe.Match(body) || modelNotFoundCJKRe.Match(body)) {
			return KindModelNotFound
		}
		if unsupportedFeatureRe.Match(body) {
			return KindUnsupportedFeature
		}
		if eofWithoutDoneRe.Match(body) && SeverityOf(classifyStatusFallback(status)) == SeverityCredential {
			// ★ 2026-11-02（第十三轮 · F-E）：给本规则加**状态门**。
			//
			// 「eof without done」= **上游的流被截断**（没吐 [DONE]）
			// ⇒ 它是**上游/节点级**故障的证据 ⇒ 只有当**状态码本身的裁决**
			// 也是「凭据/节点级」时，它才是节点级信号。
			//
			// ★ 门判据 = `SeverityOf(classifyStatusFallback(status))`：
			//   请求侧/绑定级状态族（400/413/414/422、404、405 族）⇒ 门**关**
			//     ⇒ 截断串在那些状态码上只是「上游拒收了这次请求」的
			//       错误描述，不该升级成凭据级冷却；
			//   凭据级状态族（401/402/403/408/429/5xx/其余）⇒ 门**开**
			//     ⇒ 截断信号照旧生效（429 上它本来是 stream_timeout）。
			//
			// ★ 此前本规则**没有状态门** ⇒ 4xx 上（400/404/405/…）也会落
			//   KindStreamTimeout ⇒ 而 KindStreamTimeout 经 nodeHealthErrorKind
			//   落 nodehealth.ErrorKindTimeout ⇒ **凭据级**（isBindingScoped
			//   = false）⇒ 连败到阈值就**整凭据 cooling**。
			//   而同一个 (status, body) 在 ClassifyErrorWithBody 上落的是
			//   请求侧（400/413/414/422 → request_rejected）/ 绑定级
			//   （404 → model_unavailable）/ 请求侧（405/406/409/… →
			//   unsupported_feature）⇒ **正文分类器比状态分类器更狠**
			//   ⇒ 违反「两分类器不得在同一 (status, body) 上分叉」纪律
			//   （V20 / R30）。
			//
			// ★ 口径依据与 F-A 给并发/过载规则加门的那一条同源：**状态码是
			//   上游对「这次请求」的裁决**；4xx = 上游拒收了这次请求 ⇒
			//   按事故教训（§三 ①：上游 4xx 不得进入「节点不健康」阶梯）
			//   不得罚节点。
			//
			// ★ 在网影响为零：`ClassifyResponseBody` 的两个生产调用点
			//   （executor_chat.go / executor_anthropic.go）**只**比较
			//   KindModelNotFound / KindModelDeprecated ⇒ 分叉出来的
			//   KindStreamTimeout 本来就被丢弃 ⇒ 本轮是**堵住下一个调用点
			//   接上就是一条敞着的放大链**这个陷阱。
			return KindStreamTimeout
		}
		if toolCallIdMismatchRe.Match(body) {
			return KindToolCallIdMismatch
		}
		if (status == 400 || status == 422) && invalidRequestFormatRe.Match(body) {
			return KindClientBug
		}
		// 与 ClassifyErrorWithBody 同臂：json 模式契约错误（提示词须含
		// "json"），确定性客户端错误，不按 transient 冷却节点。
		if (status == 400 || status == 422) && jsonModeWordRequiredRe.Match(body) {
			return KindClientBug
		}
		// 参数值不被支持（code:"unsupported_value"）——与 ClassifyErrorWithBody
		// 同判（SSE 流内错误帧同型）。
		if (status == 400 || status == 422) && unsupportedParamValueRe.Match(body) {
			return KindClientBug
		}
		// 参数本身不被支持——同上，与 ClassifyErrorWithBody 同判。
		if (status == 400 || status == 422) && unsupportedParamRe.Match(body) {
			return KindClientBug
		}
		// MiniMax 2013 工具调用配对缺失——与 ClassifyErrorWithBody 同判。
		if (status == 400 || status == 422) && toolCallPairingRe.Match(body) {
			return KindClientBug
		}
		// 能力裁决/策略拒绝——与 ClassifyErrorWithBody 同判。
		if (status == 400 || status == 403 || status == 422 || status >= 500) &&
			vendorResponsesStreamUnsupportedRe.Match(body) {
			return KindUnsupportedFeature
		}
		if (status == 400 || status == 403) && operationNotAllowedRe.Match(body) {
			return KindUnsupportedFeature
		}
		if (status == 400 || status == 403 || status == 422 || status == 451 || status >= 500) &&
			contentFilterRe.Match(body) {
			return KindContentFilter
		}
		if contextLengthRe.Match(body) || contextLengthCJKRe.Match(body) {
			return KindContextLength
		}
		// ★ 2026-11-10（审计 F50）：本规则与 ClassifyErrorWithBody
		//   **同门同判**（限流形态正文 + 请求侧状态族 ⇒ KindRateLimitObserved）。
		//
		// ★★ 2026-11-11 审计 C-5（★ 措辞修正）：★ 原措辞是「**逐字同门**、
		// ★★ **逐字同判**」★★ ⇒ ★★ 那句话**范围写大了** ⇒ ★★ 读者会以为
		// ★★ 「两个分类器整体处处同值」★★ ⇒ ★★ 而实测不是（★ 见下）。
		// ⇒ ★★ 现在明确：**同门同判说的是本条规则**，★ 不是两个函数的整体。
		//
		// ★★ 实测（★ 400..599 × 仓内语料，★ 2026-11-11）：★★ 两个分类器
		// ★★ **确实**会在同一 (status, body) 上分叉，★ 而且**不止 429 一处**：
		// ★★ ①「空串族」**2462** 例（★ 正文分类器不表态、状态分类器按状态兜底）
		// ★★ ②「异值族」**913** 例（★ 两边都表态但值不同）★★
		// ★★ ⇒ ★★ 「429 是唯一例外」这个量化**被推翻**（★ 它只是异值族里
		// ★★ 一个被先看到的样本）★★。
		//
		// ★★ 但分叉的**成因被收口成两类**（★ 机器可核）：★★ ① 单边规则
		// ★★ （★ 当前只有 eofWithoutDoneRe ⇒ 已登记在
		// ★★ errorsx/testdata/dual_classifier_rule_sets.txt）★★ ② 状态优先
		// ★★ （★ 状态分类器带状态族早退/兜底 ⇒它的结果不受正文影响）★★。
		// ★★ 门（★ errorsx/classify_dual_classifier_divergence_test.go）★★：
		// ★★ C5-a 规则集对账 + C5-b「真分叉必须为零」+ C5-c 分歧规模量化 ★★。
		//
		// ★ 为什么必须在这里放一份：★ 本函数是**公开分类器** ⇒ ★ 任何新调用点
		//   接上就是一条敞着的分叉链 ⇒ ★ 门必须在这里，★ 不依赖调用点自律。
		if isRequestRejectionStatus(status) && rateLimitBodyRe.Match(body) {
			return KindRateLimitObserved
		}
		// 2026-08-20 P0 fix: the budgetExhaustion check has been moved to the
		// top of this function (right after degradedFunctionRe, before
		// concurrentOverloadRe) so it runs first against SSE error-chunk
		// bodies. The bottom-of-function placement (post 2026-08-08 P0
		// fix) had the same ordering bug as ClassifyErrorWithBody —
		// concurrentOverloadRe's now-removed trailing group intercepted
		// "insufficient credit" / "quota exhausted" / "No available
		// accounts" first and produced KindConcurrent. See full rationale
		// at the up-front position above and at budgetExceededRe /
		// concurrentOverloadRe definitions.
	}
	return ""
}

// IsConcurrentOverload returns true when the error reason matches known
// upstream concurrent-overload signals (rate-limit body text, etc.).
// NOTE: eof_without_done is NOT treated as concurrent overload here —
// many providers (MiniMax in particular) simply omit the [DONE] sentinel
// on otherwise successful streams. The executor handles eof_without_done
// separately, using chunk-count heuristics to distinguish a genuinely
// truncated stream from a benign missing-sentinel.
func IsConcurrentOverload(reason string) bool {
	if reason == "" {
		return false
	}
	return concurrentOverloadRe.MatchString(reason) || concurrentOverloadCJKRe.MatchString(reason)
}

func IsModelNotFound(kind ErrorKind) bool {
	return kind == KindModelNotFound
}

func IsRetryable(kind ErrorKind) bool {
	switch kind {
	case KindTransient, KindTimeout, KindNetwork, KindUpstreamDown, KindUpstreamOverloaded, KindConcurrent, KindStreamTimeout:
		return true
	// KindContextLength is intentionally NOT in this list. The executor
	// handles context-length 4xx via a dedicated path: it tries one
	// client-side trim+retry (executor_chat.go around the 4xx handler) and
	// then surfaces the 4xx to the caller. Adding it here would route it
	// into the generic retry loop with the same oversized body, which
	// would just bounce off the same upstream limit.
	default:
		return false
	}
}

// IsContextLength returns true if the kind is a context-window exceeded
// signal. Callers use this to decide whether to attempt a one-shot
// client-side trim before bubbling the 4xx up.
func IsContextLength(kind ErrorKind) bool {
	return kind == KindContextLength
}

// IsContentFilter returns true if the kind signals an upstream content-
// moderation / safety-policy rejection. The executor uses this to
// short-circuit the candidate loop (the same content is rejected on
// every sibling credential) and the handler uses it to render a 400
// with the upstream reason + actionable hint. Intentionally NOT in
// IsClientBug (which retries the next candidate), NOT in IsRetryable,
// and NOT in shouldWriteCredentialState (the credential is healthy).
func IsContentFilter(kind ErrorKind) bool {
	return kind == KindContentFilter
}

func IsCredentialFatal(kind ErrorKind) bool {
	switch kind {
	case KindAuth, KindAuthRevoked, KindQuota, KindQuotaPeriodic, KindQuotaBalance, KindQuotaPermanent:
		return true
	default:
		return false
	}
}

// IsClientBug returns true when the kind signals a client-side bug
// (e.g. KindToolCallIdMismatch) where writing credential cooling state
// would only punish the credential for the caller's mistake. The
// gateway should still surface the error to the caller and log the
// detail, but must NOT open a circuit or write availability_recover_at
// in the credentials table.
func IsClientBug(kind ErrorKind) bool {
	// 2026-07-03: Removed KindModelNotFound from this list.
	// model_not_found is typically a provider issue (model removed/renamed
	// upstream), not a client bug. It should trigger binding unavailability
	// via the dedicated mnf branch in executor.go, not skip state writes.
	switch kind {
	case KindClientBug, KindToolCallIdMismatch, KindUnsupportedFeature, KindCanceled:
		return true
	default:
		return false
	}
}

// IsRequestSideError reports whether the failure describes **THIS request**
// (its content / shape / contract) rather than the node's health.
//
// 这是「共享节点健康状态写入」的**唯一判据入口**（2026-11-02 起）：
// 凭据冷却、熔断计数、绑定翻红、URSM 失败记录、探针扇出这几处闸门都必须
// 问它。凡是「这次失败与节点健康无关」的新 kind，都必须登记到这里。
//
// 与 IsClientBug 的分工：
//   - IsClientBug =「客户端自己的 bug」（client_bug / tool_call_id_mismatch /
//     unsupported_feature / canceled）——客户端明确犯了错；
//   - IsRequestSideError = 上面这一族 **加上** request_rejected（上游拒收，
//     但证据不足以再往下归因）。它**不**改变「上游 4xx 的正文是否原样透传给
//     客户端」这一行为（那仍由 IsClientBug 决定，见 executor_ollama.go /
//     executor_gemini.go 的回写分支）——透传与否是**客户端体验**问题，
//     是否惩罚节点是**归因**问题，两者必须分开。
func IsRequestSideError(kind ErrorKind) bool {
	// ★ 2026-11-10（审计 F50）：KindRateLimitObserved **必须**登记在这里 ——
	//   本函数是「共享节点健康状态写入」的**唯一判据入口**（凭据冷却 /
	//   熔断计数 / 绑定翻红 / URSM 失败记录 / 探针扇出 / **连败累计**
	//   这几处闸门都必须问它）。
	//   不登记 ⇒ nodehealth 的 nodeHealthErrorKind 会把它落成**凭据级**
	//   ⇒ reducer 累计 consecutive_failures ⇒ 3 连败 ⇒ 整凭据 cooling
	//   ⇒ 全租户 503 ⇒ 正是本轮要关掉的那条放大器。
	//   登记 ⇒ 落 nodehealth.ErrorKindRequest ⇒ effectsFor 返回 nil
	//   ⇒ 不写绑定、不写凭据不可用、不记熔断、不累计连败、不排探针。
	//
	// ★ 与 IsClientBug 的分工：它**不是**客户端的 bug ⇒ **不**进
	//   IsClientBug（那会改变「上游正文是否原样透传给客户端」的语义）。
	return IsClientBug(kind) || kind == KindRequestRejected || kind == KindRateLimitObserved
}

func isBrokenPipeMessage(msg string) bool {
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "epipe")
}

// isContextBudgetError reports whether err is a *ContextBudgetError from
// domains/streaming/executors. This is a gateway-side bucket budget exhaustion
// (request tokens exceed the selected bucket's context window), distinct from
// upstream context_length_exceeded (400/422). The former should trigger
// model-change to a larger-window model; the latter is terminal.
func isContextBudgetError(err error) bool {
	// Check by error message to avoid import cycle (errorsx cannot import executors)
	if err == nil {
		return false
	}
	msg := err.Error()
	// Match "context_budget_exceeded:" prefix (direct error) or wrapped form
	return strings.HasPrefix(msg, "context_budget_exceeded:") ||
		strings.Contains(msg, ": context_budget_exceeded:")
}
