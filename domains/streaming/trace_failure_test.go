package streaming

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
)

// TestSanitizeTraceError — 链路错误摘要必须脱敏、压平空白、按 UTF-8 边界截断。
func TestSanitizeTraceError(t *testing.T) {
	if got := sanitizeTraceError(""); got != "" {
		t.Fatalf("empty input should stay empty, got %q", got)
	}

	// 压平换行/多空格。
	if got := sanitizeTraceError("line1\n\n  line2\tline3"); got != "line1 line2 line3" {
		t.Fatalf("whitespace should collapse, got %q", got)
	}

	// 凭据形态必须被脱敏（Bearer / sk-*）。
	msg := "upstream failed: Authorization: Bearer abcdefghijklmnop12345 key sk-abcdefghijklmnopqrstuvwx"
	got := sanitizeTraceError(msg)
	if strings.Contains(got, "abcdefghijklmnop12345") || strings.Contains(got, "sk-abcdefghijklmnopqrstuvwx") {
		t.Fatalf("credential shapes leaked into trace error: %q", got)
	}
	if !strings.Contains(got, "redacted") {
		t.Fatalf("expected redaction marker, got %q", got)
	}

	// 超长截断：不超过上限且必须是合法 UTF-8（含多字节字符时不能切半）。
	long := strings.Repeat("中", 300)
	cut := sanitizeTraceError(long)
	if !utf8.ValidString(cut) {
		t.Fatalf("truncated error is not valid UTF-8")
	}
	if len(cut) > traceErrorSummaryMaxBytes+len("…") {
		t.Fatalf("truncated error too long: %d bytes", len(cut))
	}
	if !strings.HasSuffix(cut, "…") {
		t.Fatalf("expected ellipsis suffix on truncation, got %q", cut)
	}

	// 短消息不应被加省略号。
	if short := sanitizeTraceError("short error"); short != "short error" {
		t.Fatalf("short error should pass through, got %q", short)
	}
}

// TestTerminalTraceEvidence — 终态账本证据只取非空字段，且优先取终态条目。
func TestTerminalTraceEvidence(t *testing.T) {
	if got := terminalTraceEvidence(nil); got != nil {
		t.Fatalf("nil context should yield nil, got %v", got)
	}
	if got := terminalTraceEvidence(&RequestLogContext{}); got != nil {
		t.Fatalf("empty context should yield nil, got %v", got)
	}

	errKind := "provider_error"
	detail := "upstream_quota_exhausted"
	stage := "upstream_request"
	upstreamStatus := 502
	clientStatus := 503

	ctx := &RequestLogContext{
		ErrCode:               "fallback_code",
		FailureDetailOverride: "fallback_detail",
	}
	ctx.SetTerminal("failure", &telemetry.RequestLogEntry{
		ErrorKind:          &errKind,
		FailureDetailCode:  &detail,
		FailureStage:       &stage,
		UpstreamStatusCode: &upstreamStatus,
		ClientStatusCode:   &clientStatus,
	})

	kv := terminalTraceEvidence(ctx)
	got := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		k, _ := kv[i].(string)
		got[k] = kv[i+1]
	}
	want := map[string]any{
		"error_kind":          "provider_error",
		"failure_detail_code": "upstream_quota_exhausted",
		"failure_stage":       "upstream_request",
		"client_status":       503,
		"upstream_status":     502,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("evidence[%q] = %v, want %v", k, got[k], v)
		}
	}
	if _, ok := got["error_kind"]; ok && got["error_kind"] == "fallback_code" {
		t.Errorf("terminal entry ErrorKind should override ctx.ErrCode")
	}

	// 终态条目缺字段时回退到 logCtx 兜底字段。
	fallback := &RequestLogContext{ErrCode: "provider_error", FailureDetailOverride: "gw_detail"}
	fkv := terminalTraceEvidence(fallback)
	fgot := map[string]any{}
	for i := 0; i+1 < len(fkv); i += 2 {
		k, _ := fkv[i].(string)
		fgot[k] = fkv[i+1]
	}
	if fgot["error_kind"] != "provider_error" || fgot["failure_detail_code"] != "gw_detail" {
		t.Fatalf("fallback evidence mismatch: %v", fgot)
	}
	if _, ok := fgot["upstream_status"]; ok {
		t.Fatalf("zero status code should not be written: %v", fgot)
	}
}
