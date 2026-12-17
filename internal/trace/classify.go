package trace

// ClassifyFailureToStage 把已知的 error_kind 字符串映射到 trace 阶段。
//
// 这是个 best-effort 映射: 不在表内的 code 落回 request_complete 阶段
// (前端在 request_complete 行的 snapshot.failure_hint 看到原始 kind)。
//
// 保持与 domains/streaming/handler.go 既有 classifyFailureStage (gateway/upstream)
// 解耦: trace 关心"发生在哪一步", 而非"是否经过上游"。
//
// ★ 2026-12-17 审计修正：几类「没经过限流闸」的失败此前被错映射到
// rate_limit_check，链路里会出现「rate_limit_check 事件 passed=true，但
// failed_at_stage=rate_limit_check」的自相矛盾，且把处置带向排查 Key 限额：
//   - rate_limit（无 _exceeded 后缀）是上游供应商 429（errorsx 写入侧），
//     它发生在 upstream_request；网关自身限额闸的码是 rate_limit_exceeded。
//   - concurrent 同样是上游 429/503 的分类，不是 Gateway 并发限额
//     （后者是 concurrent_limit_exceeded）。
//   - transient / timeout / request_rejected / provider_circuit_open 属于
//     上游执行期失败，归 upstream_request（此前落默认 request_complete）。
//   - key_throttled 在进入限额闸之前就被拒（鉴权之后的整把限速）；
//     budget_* / tenant_budget_* / team_budget_* 在限流检查之前就被拒 ⇒
//     这些出口都不会产生 rate_limit_check 事件，归默认 request_complete，
//     不再冒充限流闸阶段。
//   - 路由零候选类（invalid_model / no_candidates / modality_mismatch）归
//     route_resolve；会话不可用类归 session_lookup。
func ClassifyFailureToStage(errCode string) Stage {
	switch errCode {
	// Auth / pre-routing
	case "missing_key", "invalid_key", "auth_unavailable", "auth_error",
		"authentication_required":
		return StageAuthenticate
	// 网关自身准入限流闸（这些出口确实发生在 rate_limit_check）。
	// 注意：rate_limit（无 _exceeded）与 key_throttled 不在此列，见顶部注释。
	case "rate_limit_exceeded", "concurrent_limit_exceeded",
		"tpm_limit_exceeded", "limiter_unavailable":
		return StageRateLimit
	// Body
	case "body_read_error", "body_too_large", "json_parse_error",
		"conversion_error", "missing_model", "missing_max_tokens",
		"chat_to_anthropic_conversion_error":
		return StageBodyParse
	// Session
	case "session_forbidden", "session_crosstalk", "session_unavailable",
		"session_error", "session_archive_unavailable":
		return StageSessionLookup
	// Routing
	case "no_candidate", "no_candidates", "invalid_model",
		"modality_mismatch", "model_forbidden_after_auto", "model_not_routable",
		"executor_unavailable", "auto_route_decider_failed":
		return StageRouteResolve
	// Upstream（含上游 429 = rate_limit、上游并发 = concurrent）
	case "upstream_error", "upstream_5xx", "upstream_4xx",
		"upstream_rate_limit", "rate_limit", "concurrent", "transient", "timeout",
		"connection_reset", "hangup", "write_failed",
		"provider_error", "provider_circuit_open", "circuit_open",
		"request_rejected", "content_filter",
		"model_not_found", "model_unavailable",
		"upstream_credential_invalid", "upstream_credential_revoked",
		"upstream_quota_periodic", "upstream_quota_permanent",
		"upstream_overloaded", "no_available_channel":
		return StageUpstreamRequest
	// Stream
	case "stream_error", "stream_timeout", "eof_without_done",
		"no_deltas", "invalid_first_chunk", "invalid_json", "eof_mid_tool_call",
		"first_byte_timeout", "empty_response", "openai_empty_response",
		"empty_upstream_response", "upstream_context_loss":
		return StageStreamComplete
	case "client_cancel", "client_disconnected", "canceled", "request_canceled",
		"routing_client_canceled":
		return StageRequestComplete
	default:
		return StageRequestComplete
	}
}
