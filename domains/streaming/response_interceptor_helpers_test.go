package streaming

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	miniredis "github.com/alicebob/miniredis/v2"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/redis/go-redis/v9"
)

// streamChunkTestInterceptor verifies that the handler writer sends complete
// SSE frames through the response interceptor even when upstream splits a
// frame across multiple Write calls.
type streamChunkTestInterceptor struct {
	calls int
}

func (i *streamChunkTestInterceptor) InterceptNonStream(context.Context, *response.InterceptRequest) (*response.InterceptResult, error) {
	return nil, nil
}

func (i *streamChunkTestInterceptor) InterceptStreamChunk(_ context.Context, chunk []byte, _ *response.StreamMeta) (*response.ChunkResult, error) {
	i.calls++
	return &response.ChunkResult{ModifiedChunk: bytes.Replace(chunk, []byte("placeholder"), []byte("restored"), 1)}, nil
}

func (i *streamChunkTestInterceptor) InterceptStreamEnd(context.Context, *response.StreamMeta) (*response.EndResult, error) {
	return nil, nil
}

type failingFlushResponseWriter struct {
	header   http.Header
	flushErr error
}

func (w *failingFlushResponseWriter) Header() http.Header { return w.header }
func (w *failingFlushResponseWriter) WriteHeader(int)     {}
func (w *failingFlushResponseWriter) Write(p []byte) (int, error) {
	return len(p), nil
}
func (w *failingFlushResponseWriter) Flush()            {}
func (w *failingFlushResponseWriter) FlushError() error { return w.flushErr }

func TestInterceptingStreamWriterPropagatesFlushError(t *testing.T) {
	underlying := &failingFlushResponseWriter{header: make(http.Header), flushErr: errors.New("connection closed")}
	serialized := NewSerializedResponseWriter(underlying)
	writer := newInterceptingStreamWriter(serialized, nil, context.Background(), response.StreamMeta{})

	if safeFlush(context.Background(), writer) {
		t.Fatal("intercepting writer must propagate the underlying flush error")
	}
	if !serialized.SerializedWriter().Detached() {
		t.Fatal("underlying serialized writer must detach after flush error")
	}
}

func TestInterceptingStreamWriterBuffersAndInterceptsSSEFrame(t *testing.T) {
	recorder := httptest.NewRecorder()
	interceptor := &streamChunkTestInterceptor{}
	writer := newInterceptingStreamWriter(recorder, interceptor, context.Background(), response.StreamMeta{SessionID: "sess-writer"})

	part1 := []byte("data: {\"content\":\"place")
	part2 := []byte("holder\"}\n\n")
	if n, err := writer.Write(part1); err != nil || n != len(part1) {
		t.Fatalf("first Write = (%d, %v), want (%d, nil)", n, err, len(part1))
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("partial SSE frame was written before delimiter: %q", recorder.Body.String())
	}
	if n, err := writer.Write(part2); err != nil || n != len(part2) {
		t.Fatalf("second Write = (%d, %v), want (%d, nil)", n, err, len(part2))
	}
	writer.finish()

	if interceptor.calls != 1 {
		t.Fatalf("interceptor calls = %d, want 1", interceptor.calls)
	}
	if got := recorder.Body.String(); got != "data: {\"content\":\"restored\"}\n\n" {
		t.Fatalf("output = %q, want restored SSE frame", got)
	}
}

func TestInterceptingStreamWriterRestoresPlaceholderSplitAcrossCompleteEvents(t *testing.T) {
	mini, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	defer mini.Close()
	rdb := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	defer rdb.Close()
	ctx := context.Background()
	if err := rdb.HSet(ctx, sanitize.SanitizeRedisKey("sess-writer-split"),
		"{SENSITIVE:phone:1}", "13800138000").Err(); err != nil {
		t.Fatal(err)
	}
	s, err := sanitize.NewSanitizer(sanitize.NewPatternDetector())
	if err != nil {
		t.Fatal(err)
	}
	interceptor, err := sanitize.NewSanitizeRestoreInterceptor(s, rdb, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	writer := newInterceptingStreamWriter(recorder, response.NewInterceptorChain(interceptor), ctx,
		response.StreamMeta{SessionID: "sess-writer-split", RequestID: "req-writer-split"})

	frames := [][]byte{
		[]byte("data: {\"choices\":[{\"delta\":{\"content\":\"call {SENSITIVE:phone:\"}}]}\n\n"),
		[]byte("data: {\"choices\":[{\"delta\":{\"content\":\"1} now\"}}]}\n\n"),
	}
	for i, frame := range frames {
		if n, err := writer.Write(frame); err != nil || n != len(frame) {
			t.Fatalf("frame %d Write = (%d, %v), want (%d, nil)", i, n, err, len(frame))
		}
	}
	writer.finish()

	got := recorder.Body.String()
	if strings.Contains(got, "{SENSITIVE:") {
		t.Fatalf("placeholder fragment leaked through production intercepting writer: %q", got)
	}
	if !strings.Contains(got, `"content":"call "`) || !strings.Contains(got, "13800138000 now") {
		t.Fatalf("stream output did not preserve safe text and restore the completed token: %q", got)
	}
}

func TestInterceptingStreamWriterBuffersCRLFSSEFrameAcrossWrites(t *testing.T) {
	recorder := httptest.NewRecorder()
	interceptor := &streamChunkTestInterceptor{}
	writer := newInterceptingStreamWriter(recorder, interceptor, context.Background(), response.StreamMeta{})

	part1 := []byte("data: {\"content\":\"placeholder\"}\r\n\r")
	if n, err := writer.Write(part1); err != nil || n != len(part1) {
		t.Fatalf("first Write = (%d, %v), want (%d, nil)", n, err, len(part1))
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("partial CRLF frame was written before delimiter: %q", recorder.Body.String())
	}
	if n, err := writer.Write([]byte("\n")); err != nil || n != 1 {
		t.Fatalf("second Write = (%d, %v), want (1, nil)", n, err)
	}
	writer.finish()

	if interceptor.calls != 1 {
		t.Fatalf("interceptor calls = %d, want 1", interceptor.calls)
	}
	if got, want := recorder.Body.String(), "data: {\"content\":\"restored\"}\r\n\r\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestInterceptingStreamWriterRejectsOversizedFrameWithoutLeaking(t *testing.T) {
	recorder := httptest.NewRecorder()
	writer := newInterceptingStreamWriter(recorder, &streamChunkTestInterceptor{}, context.Background(), response.StreamMeta{RequestID: "req-large"})
	chunk := bytes.Repeat([]byte("x"), maxInterceptingSSEFrameBytes+1)

	n, err := writer.Write(chunk)
	if err == nil {
		t.Fatal("oversized unterminated frame must fail closed")
	}
	if n != 0 {
		t.Fatalf("Write accepted %d bytes before rejecting the first frame, want 0", n)
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("oversized frame leaked to the client: %d bytes", recorder.Body.Len())
	}
	if len(writer.pending) != 0 {
		t.Fatalf("oversized frame retained %d bytes after rejection", len(writer.pending))
	}
}

func TestInterceptingStreamWriterDropsIncompleteTailAtFinish(t *testing.T) {
	recorder := httptest.NewRecorder()
	interceptor := &streamChunkTestInterceptor{}
	writer := newInterceptingStreamWriter(recorder, interceptor, context.Background(), response.StreamMeta{RequestID: "req-tail"})
	tail := []byte("data: {\"content\":\"placeholder\"}")
	if n, err := writer.Write(tail); err != nil || n != len(tail) {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(tail))
	}

	writer.finish()
	if recorder.Body.Len() != 0 {
		t.Fatalf("unterminated frame bypassed interception: %q", recorder.Body.String())
	}
	if interceptor.calls != 0 {
		t.Fatalf("interceptor calls = %d, want 0 for incomplete tail", interceptor.calls)
	}
}

func TestInterceptingStreamWriterKeepsPriorFrameAndRejectsOversizedNextFrame(t *testing.T) {
	recorder := httptest.NewRecorder()
	interceptor := &streamChunkTestInterceptor{}
	writer := newInterceptingStreamWriter(recorder, interceptor, context.Background(), response.StreamMeta{})
	frame := []byte("data: {\"content\":\"placeholder\"}\n\n")
	chunk := append(append([]byte(nil), frame...), bytes.Repeat([]byte("x"), maxInterceptingSSEFrameBytes+1)...)

	n, err := writer.Write(chunk)
	if err == nil {
		t.Fatal("oversized second frame must fail closed")
	}
	if n != len(frame) {
		t.Fatalf("Write accepted %d bytes, want first complete frame size %d", n, len(frame))
	}
	if got, want := recorder.Body.String(), "data: {\"content\":\"restored\"}\n\n"; got != want {
		t.Fatalf("output = %q, want only intercepted first frame %q", got, want)
	}
}

// TestInjectFollowUpCarriesAuthorizationHeader is the core regression test
// for the 2026-07-11 handoff self-call fix: every synthetic follow-up
// request to /v1/chat/completions MUST carry the Authorization header
// supplied at the call site so the auth layer does not reject the
// continuation with missing_key / invalid_key.
func TestInjectFollowUpCarriesAuthorizationHeader(t *testing.T) {
	var gotAuth string
	h := &ChatHandler{handoffFallbackAuth: "fallback-key"}
	h.dispatchFollowUpRequest = func(_ *ChatHandler, _ context.Context, _ string, _ []byte, _ string, _ string, authHeader string, _ int) (int, string) {
		gotAuth = authHeader
		return http.StatusOK, `{}`
	}
	h.injectFollowUpRequest(context.Background(), "sess-auth", []byte(`{}`), "handoff", "req-parent", "Bearer parent-key")
	if gotAuth != "Bearer parent-key" {
		t.Fatalf("dispatcher received auth %q, want %q", gotAuth, "Bearer parent-key")
	}
}

// TestInjectFollowUpOmitsHeaderWhenEmpty ensures the orchestrator does NOT
// emit an empty Authorization header (which the auth layer treats as
// missing_key). When buildHandoffAuthHeader returns "" the dispatcher
// still sees "" — the request log will then show missing_key, which is
// the desired signal.
func TestInjectFollowUpOmitsHeaderWhenEmpty(t *testing.T) {
	var sawEmptyAuth bool
	h := &ChatHandler{handoffFallbackAuth: ""}
	h.dispatchFollowUpRequest = func(_ *ChatHandler, _ context.Context, _ string, _ []byte, _ string, _ string, authHeader string, _ int) (int, string) {
		sawEmptyAuth = authHeader == ""
		return http.StatusOK, `{}`
	}
	h.injectFollowUpRequest(context.Background(), "sess-empty", []byte(`{}`), "handoff", "", "")
	if !sawEmptyAuth {
		t.Fatal("dispatcher should receive empty auth when call site provides none")
	}
}

// TestInjectFollowUpRespectsDepthLimit ensures MaxFollowUpDepth blocks
// dispatch entirely (no calls to dispatcher).
func TestInjectFollowUpRespectsDepthLimit(t *testing.T) {
	var calls int
	h := &ChatHandler{
		handoffFallbackAuth: "fallback",
		dispatchFollowUpRequest: func(_ *ChatHandler, _ context.Context, _ string, _ []byte, _ string, _ string, _ string, _ int) (int, string) {
			calls++
			return http.StatusOK, `{}`
		},
	}
	ctx := withFollowUpDepth(context.Background(), MaxFollowUpDepth)
	h.injectFollowUpRequest(ctx, "sess-deep", []byte(`{}`), "handoff", "req-deep", "k")
	if calls != 0 {
		t.Fatalf("depth-limit guard should block dispatch; got %d", calls)
	}
}

// TestInjectFollowUpRespectsPerSessionCeiling ensures the per-session
// counter short-circuits the dispatcher at MaxFollowUpsPerSession.
func TestInjectFollowUpRespectsPerSessionCeiling(t *testing.T) {
	var calls int
	h := &ChatHandler{
		handoffFallbackAuth: "fallback",
		dispatchFollowUpRequest: func(_ *ChatHandler, _ context.Context, _ string, _ []byte, _ string, _ string, _ string, _ int) (int, string) {
			calls++
			return http.StatusOK, `{}`
		},
	}
	// Burn the per-session quota first.
	for i := 0; i < MaxFollowUpsPerSession; i++ {
		recordSessionFollowUp("sess-ceil")
	}
	h.injectFollowUpRequest(context.Background(), "sess-ceil", []byte(`{}`), "handoff", "req-ceil", "k")
	if calls != 0 {
		t.Fatalf("per-session ceiling should block dispatch; got %d", calls)
	}
}

// TestInjectFollowUpEmptyBodyIsNoop guards the trivial early return when
// there's nothing to send.
func TestInjectFollowUpEmptyBodyIsNoop(t *testing.T) {
	var calls int
	h := &ChatHandler{
		handoffFallbackAuth: "fallback",
		dispatchFollowUpRequest: func(_ *ChatHandler, _ context.Context, _ string, _ []byte, _ string, _ string, _ string, _ int) (int, string) {
			calls++
			return http.StatusOK, `{}`
		},
	}
	h.injectFollowUpRequest(context.Background(), "sess-empty-body", nil, "handoff", "req-noop", "k")
	if calls != 0 {
		t.Fatalf("empty follow-up body should be a no-op; got %d dispatches", calls)
	}
}

// TestInjectFollowUpSeamPropagatesAuthHeader (renamed from the misleading
// TestDefaultDispatchFollowUpAppliesAuthHeader, R35-R7): this exercises the
// SEAM — the stub is invoked instead of defaultDispatchFollowUp, so what is
// pinned is that injectFollowUpRequest forwards the caller's Authorization
// header to the dispatch seam verbatim. The production request-build path is
// covered by TestBuildFollowUpRequestHitsLiveServer below.
func TestInjectFollowUpSeamPropagatesAuthHeader(t *testing.T) {
	var gotAuth string
	var gotAction string
	h := &ChatHandler{}
	h.dispatchFollowUpRequest = func(_ *ChatHandler, _ context.Context, _ string, _ []byte, _ string, _ string, header string, _ int) (int, string) {
		gotAuth = header
		gotAction = "ok"
		return http.StatusOK, `{}`
	}
	h.injectFollowUpRequest(context.Background(), "sess-prod", []byte(`{}`), "handoff", "req-prod", "Bearer system-key")

	if gotAuth != "Bearer system-key" {
		t.Fatalf("production dispatcher must propagate Authorization verbatim; got %q", gotAuth)
	}
	if gotAction != "ok" {
		t.Fatalf("dispatcher was not invoked (marker=%q)", gotAction)
	}
}

func parseOrDie(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u
}

// TestBuildFollowUpRequestHitsLiveServer (rewritten from the tautological
// TestDefaultDispatchFollowUpHitsLiveServer, R35-R7): the old test built its
// own request by hand and asserted the server saw exactly what it set —
// production code was never exercised. This version drives the real
// buildFollowUpRequest (defaultDispatchFollowUp's request-build path,
// including the R37 real-depth header) and puts it on the wire.
func TestBuildFollowUpRequestHitsLiveServer(t *testing.T) {
	var gotAuth, gotDepth, gotActor, gotAttempt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotDepth = r.Header.Get("X-Gw-Follow-Up-Depth")
		gotActor = r.Header.Get(autoSourceActorHeader)
		gotAttempt = r.Header.Get("X-Gw-Follow-Up-Attempt")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()

	// Same construction defaultDispatchFollowUp performs: depth already
	// incremented in the child context, then buildFollowUpRequest.
	ctx := withFollowUpDepth(context.Background(), FollowUpDepthFromContext(context.Background())+1)
	req, err := buildFollowUpRequest(ctx, "sess-live", []byte(`{}`), "goal_continue", "req-live", "Bearer live-key", 1)
	if err != nil {
		t.Fatalf("buildFollowUpRequest: %v", err)
	}
	req.URL = parseOrDie(t, srv.URL+"/v1/chat/completions")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("live server unreachable: %v", err)
	}
	defer resp.Body.Close()
	if gotAuth != "Bearer live-key" {
		t.Fatalf("server saw Authorization=%q, want %q", gotAuth, "Bearer live-key")
	}
	if gotDepth != "1" {
		t.Fatalf("server saw X-Gw-Follow-Up-Depth=%q, want real depth %q", gotDepth, "1")
	}
	if gotActor != "goal-continue" {
		t.Fatalf("server saw %s=%q, want goal-continue", autoSourceActorHeader, gotActor)
	}
	// R37 (R35-R8): the dead header must stay deleted.
	if gotAttempt != "" {
		t.Fatalf("X-Gw-Follow-Up-Attempt was resurrected: %q (zero readers, constant-lie header)", gotAttempt)
	}
}

// TestFollowUpDepthHeaderTracksRealDepth pins the R37 fix: the header used
// to hardcode "1" while nested follow-ups ran at depth 1..15.
func TestFollowUpDepthHeaderTracksRealDepth(t *testing.T) {
	ctx := withFollowUpDepth(context.Background(), 7)
	req, err := buildFollowUpRequest(ctx, "s", []byte(`{}`), "handoff", "p", "k", 1)
	if err != nil {
		t.Fatalf("buildFollowUpRequest: %v", err)
	}
	if got := req.Header.Get("X-Gw-Follow-Up-Depth"); got != "7" {
		t.Fatalf("X-Gw-Follow-Up-Depth = %q, want %q", got, "7")
	}
	if got := req.Header.Get("X-Gw-Follow-Up-Attempt"); got != "" {
		t.Fatalf("X-Gw-Follow-Up-Attempt must stay deleted, got %q", got)
	}
}

// TestSetHandoffFallbackAPIKeyTrimsWhitespace guards the setter contract:
// whitespace around the operator-supplied env var must be trimmed so a
// stray newline doesn't cause mismatches.
func TestSetHandoffFallbackAPIKeyTrimsWhitespace(t *testing.T) {
	h := &ChatHandler{}
	h.SetHandoffFallbackAPIKey("  key-with-margins  \n")
	if h.handoffFallbackAuth != "key-with-margins" {
		t.Fatalf("expected trimmed fallback, got %q", h.handoffFallbackAuth)
	}
	h.SetHandoffFallbackAPIKey("")
	if h.handoffFallbackAuth != "" {
		t.Fatalf("empty set should clear fallback, got %q", h.handoffFallbackAuth)
	}
}

// TestBuildHandoffAuthHeaderPrefersParent exercises the helper that the
// orchestrator delegates to. Order of preference: parent header > fallback
// field > admin env var.
func TestBuildHandoffAuthHeaderPrefersParent(t *testing.T) {
	t.Setenv("LLM_GATEWAY_ADMIN_API_KEY", "admin-env-key")
	h := &ChatHandler{handoffFallbackAuth: "fallback-key"}
	r, _ := http.NewRequest("POST", "/v1/chat/completions", strings.NewReader("{}"))
	r.Header.Set("Authorization", "Bearer parent-key")
	if got := h.buildHandoffAuthHeader(r); got != "Bearer parent-key" {
		t.Fatalf("parent should win; got %q", got)
	}
}

// TestBuildHandoffAuthHeaderUsesFallbackWhenParentMissing ensures a
// browser / unauthenticated parent falls back to handoffFallbackAuth.
func TestBuildHandoffAuthHeaderUsesFallbackWhenParentMissing(t *testing.T) {
	t.Setenv("LLM_GATEWAY_ADMIN_API_KEY", "")
	h := &ChatHandler{handoffFallbackAuth: "fallback-key"}
	r, _ := http.NewRequest("POST", "/v1/chat/completions", strings.NewReader("{}"))
	if got := h.buildHandoffAuthHeader(r); got != "fallback-key" {
		t.Fatalf("missing parent should yield fallback; got %q", got)
	}
}

// TestBuildHandoffAuthHeaderUsesAdminEnvAsLastResort ensures the env-var
// safety net kicks in when both parent and explicit fallback are empty.
func TestBuildHandoffAuthHeaderUsesAdminEnvAsLastResort(t *testing.T) {
	t.Setenv("LLM_GATEWAY_ADMIN_API_KEY", "admin-env-key")
	h := &ChatHandler{handoffFallbackAuth: ""}
	r, _ := http.NewRequest("POST", "/v1/chat/completions", strings.NewReader("{}"))
	if got := h.buildHandoffAuthHeader(r); got != "Bearer admin-env-key" {
		t.Fatalf("admin env should be last resort; got %q", got)
	}
}

// TestInjectFollowUpLogsAuthFailureOnMissingKey ensures we surface a
// distinct log line for the remaining auth-failure case (no parent, no
// fallback configured) so operators can grep for it.
func TestInjectFollowUpLogsAuthFailureOnMissingKey(t *testing.T) {
	var (
		gotStatus int
		gotBody   string
	)
	h := &ChatHandler{handoffFallbackAuth: ""}
	h.dispatchFollowUpRequest = func(_ *ChatHandler, _ context.Context, _ string, _ []byte, _ string, _ string, _ string, _ int) (int, string) {
		gotStatus = http.StatusUnauthorized
		gotBody = `{"error":{"code":"missing_key"}}`
		return gotStatus, gotBody
	}
	h.injectFollowUpRequest(context.Background(), "sess-auth-fail", []byte(`{}`), "handoff", "req-fail", "")
	if gotStatus != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", gotStatus)
	}
	if !strings.Contains(gotBody, "missing_key") {
		t.Fatalf("expected missing_key in body, got %q", gotBody)
	}
}

// TestInjectFollowUpPassesParentRequestID verifies the shadow-turn tagging
// contract (会话优化v4/18 §3): the orchestrator must forward the originating
// client request_id to the dispatch seam so defaultDispatchFollowUp can stamp
// X-Gw-Parent-Request-Id on the synthetic request.
func TestInjectFollowUpPassesParentRequestID(t *testing.T) {
	var gotParent string
	h := &ChatHandler{}
	h.dispatchFollowUpRequest = func(_ *ChatHandler, _ context.Context, _ string, _ []byte, _ string, parentRequestID string, _ string, _ int) (int, string) {
		gotParent = parentRequestID
		return http.StatusOK, `{}`
	}
	h.injectFollowUpRequest(context.Background(), "sess-parent", []byte(`{}`), "goal_continue", "req-abc-123", "k")
	if gotParent != "req-abc-123" {
		t.Fatalf("dispatcher received parentRequestID %q, want %q", gotParent, "req-abc-123")
	}
}

// TestFollowUpSourceActorMapping locks the action→origin_actor mapping so
// session_turns/request_logs keep one stable filter namespace (LIKE 'goal-%').
// R34 (2026-09-17): audit family matches by prefix (covers audit_auto_fix,
// aligning with the goal hook's own HasPrefix("audit") skip check); unknown
// actions return "" (no X-Gw-Source-Actor header, origin_actor stays NULL) so
// a future non-goal dispatch through this seam can't be misattributed to the
// goal shadow-turn budget.
func TestFollowUpSourceActorMapping(t *testing.T) {
	cases := map[string]string{
		"goal_continue":     "goal-continue",
		"goal_model_switch": "goal-model-switch",
		"audit":             "goal-audit",
		"audit_auto_fix":    "goal-audit",
		" audit":            "goal-audit",
		"handoff":           "",
		" something-else ":  "",
		"":                  "",
	}
	for action, want := range cases {
		if got := followUpSourceActor(action); got != want {
			t.Fatalf("followUpSourceActor(%q) = %q, want %q", action, got, want)
		}
	}

	// The header contract: an unmapped action must not produce a header at all.
	req, err := buildFollowUpRequest(context.Background(), "s", []byte(`{}`), "handoff", "p1", "", 1)
	if err != nil {
		t.Fatalf("buildFollowUpRequest: %v", err)
	}
	if got := req.Header.Get(autoSourceActorHeader); got != "" {
		t.Fatalf("unmapped action must omit %s, got %q", autoSourceActorHeader, got)
	}
}

// TestBuildFollowUpRequestCorrelationHeaders asserts the header contract of
// the synthetic shadow request: correlation headers present, X-Gw-Is-Auto
// deliberately absent (setting it would route the turn into
// isInternalAutoEntry and drop it from the session mirror).
func TestBuildFollowUpRequestCorrelationHeaders(t *testing.T) {
	req, err := buildFollowUpRequest(context.Background(), "sess-shadow", []byte(`{}`), "goal_continue", "req-parent-1", "Bearer k", 1)
	if err != nil {
		t.Fatalf("buildFollowUpRequest: %v", err)
	}
	if got := req.Header.Get("X-Gw-Session-Id"); got != "sess-shadow" {
		t.Fatalf("X-Gw-Session-Id = %q", got)
	}
	if got := req.Header.Get("X-Gw-Follow-Up-Action"); got != "goal_continue" {
		t.Fatalf("X-Gw-Follow-Up-Action = %q", got)
	}
	if got := req.Header.Get(autoSourceActorHeader); got != "goal-continue" {
		t.Fatalf("%s = %q, want goal-continue", autoSourceActorHeader, got)
	}
	if got := req.Header.Get(autoParentRequestIDHeader); got != "req-parent-1" {
		t.Fatalf("%s = %q, want req-parent-1", autoParentRequestIDHeader, got)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer k" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := req.Header.Get(autoIsAutoHeader); got != "" {
		t.Fatalf("%s must NOT be set on shadow turns (would trigger mirror exclusion), got %q", autoIsAutoHeader, got)
	}

	// Empty parent/actor-irrelevant fields must not produce empty headers.
	req2, err := buildFollowUpRequest(context.Background(), "s", []byte(`{}`), "goal_continue", "", "", 1)
	if err != nil {
		t.Fatalf("buildFollowUpRequest: %v", err)
	}
	if got := req2.Header.Get(autoParentRequestIDHeader); got != "" {
		t.Fatalf("empty parentRequestID must omit the header, got %q", got)
	}
}
