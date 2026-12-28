package streaming

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	gwtrace "github.com/kaixuan/llm-gateway-go/internal/trace"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/upstream"
)

type anomalySink chan []any

type localTraceSink struct {
	gwtrace.NoopRecorder
	events []gwtrace.TraceEvent
}

func (s *localTraceSink) Append(_ context.Context, _ string, event gwtrace.TraceEvent) error {
	s.events = append(s.events, event)
	return nil
}

func TestLocalInferenceTraceKeepsStatusAfterCancellation(t *testing.T) {
	const marker = "test-private-echo"
	for _, local := range []bool{true, false} {
		sink := &localTraceSink{}
		h := &ChatHandler{traceRecorder: sink}
		r := httptest.NewRequest("POST", "/v1/chat/completions", nil)
		c := provider.Candidate{DirectLocal: local, RawModel: "m", BaseURL: "http://localhost"}
		ctx, cancel := context.WithCancel(provider.PinLocalInference(r.Context(), []provider.Candidate{c}))
		cancel()
		h.emitExecutionFailureTrace(ctx, "fixture", &upstream.Error{StatusCode: 503, Message: marker})
		// The terminal event can run on a fresh finalization context.
		logCtx := &RequestLogContext{Request: r.WithContext(ctx), ErrMsg: marker}
		h.emitTerminalTrace(context.Background(), "fixture", logCtx, gwtrace.FinalFailed, gwtrace.StageUpstreamRequest)
		if len(sink.events) != 2 || sink.events[0].Details["http_status"] != 503 {
			t.Fatal("missing status or terminal evidence")
		}
		for _, event := range sink.events {
			b, err := json.Marshal(event)
			if err != nil || strings.Contains(string(b), marker) == local {
				t.Errorf("unexpected trace content on %s, local=%v", event.Stage, local)
			}
		}
	}
}

func TestLocalInferenceStreamErrorOmitsUpstreamEcho(t *testing.T) {
	c := provider.Candidate{RawModel: "m", DirectLocal: true, BaseURL: "http://localhost"}
	ctx := provider.PinLocalInference(context.Background(), []provider.Candidate{c})
	for _, bridge := range []string{"chat", "anthropic"} {
		t.Run(bridge, func(t *testing.T) {
			const body = `{"error":{"code":"test-private-echo-code","message":"test-private-echo-message"}}`
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader(body + "\n")), Request: httptest.NewRequest("POST", "/", nil).WithContext(ctx)}
			rec := httptest.NewRecorder()
			logs, restore := captureLogs(t)
			defer restore()
			var out StreamOutcome
			if bridge == "chat" {
				out = StreamChat(ctx, rec, resp, "m", "m", nil)
			} else {
				out = StreamOpenAIToAnthropicSSE(ctx, rec, resp, "m", "m", "test", nil, nil)
			}
			if !out.Interrupted || out.Reason != "json_error_in_stream" || strings.Contains(logs.String(), "test-private-echo") {
				t.Errorf("expected interrupted stream with no echo in logs, reason=%q", out.Reason)
			}
		})
	}
}

func (s anomalySink) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	s <- args
	return pgconn.CommandTag{}, nil
}

func TestLocalInferenceAnomalyKeepsMetricsOnly(t *testing.T) {
	client := telemetry.NewClient()
	client.SetRequestLogSink(noopRequestLogSink{})
	defer client.Stop()
	sink := make(anomalySink, 2)
	h := &ChatHandler{telemetryClient: client, anomalyRecorder: NewFormatAnomalyRecorder(sink)}
	// Both values and upstream-generated JSON field names can echo input.
	body := []byte(`{"choices":[{"message":{"test-private-key":"test-private-value"}}]}`)
	for _, local := range []bool{true, false} {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c := provider.Candidate{ProviderID: 7, CredentialID: 8, RawModel: "m", BaseURL: "http://localhost", DirectLocal: local}
		r = r.WithContext(provider.PinLocalInference(r.Context(), []provider.Candidate{c}))
		logCtx := &RequestLogContext{Request: r, StartTime: time.Now(), ClientEndpoint: r.URL.Path}
		logCtx.RoutingTracker = executors.NewRoutingAttemptsTracker()
		logCtx.RoutingTracker.Add(executors.RoutingAttempt{ProviderID: 7, HTTPStatus: 503, Result: "error", ErrorMessage: "test-private-echo"})
		checkAttempts := func(entry *telemetry.RequestLogEntry) {
			t.Helper()
			attempts := string(entry.RoutingAttempts)
			if !strings.Contains(attempts, "503") || strings.Contains(attempts, "test-private") == local {
				t.Errorf("unexpected routing history for local=%t", local)
			}
		}
		checkAttempts(logCtx.BuildFailureEntry("failed", "failed", nil, nil))
		h.requestLogHook = checkAttempts
		result := &executors.ExecuteResult{Candidate: c, Response: &http.Response{Header: http.Header{}}, ResponseBody: body}
		h.emitTelemetry(audit.Event{RequestID: "sample", ClientModel: "m"}, result, "", nil, nil, "chat", nil, nil, body, logCtx)
		if !strings.Contains(logCtx.RoutingTracker.ToJSONString(), "test-private") {
			t.Error("logging mutated live retry state")
		}
		select {
		case row := <-sink:
			b, err := json.Marshal(row)
			if err != nil || strings.Contains(string(b), "test-private") == local ||
				row[5] != string(AnomalyExtractionFailed) || *row[10].(*int) != len(body) {
				t.Errorf("unexpected format anomaly for local=%t", local)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing extraction failure metric")
		}
	}
}

func frameDiagnosticContext(local bool) context.Context {
	c := provider.Candidate{RawModel: "m", DirectLocal: local, BaseURL: "http://localhost"}
	return provider.PinLocalInference(context.Background(), []provider.Candidate{c})
}

// A broken vendor can echo local input anywhere in a frame, including field
// names and error codes. Exercise the actual bridges and compare their failure
// decisions against the same unpinned request.
func TestLocalInferenceStreamFrameDiagnostics(t *testing.T) {
	const marker = "fixture-sse-4931"
	const first = "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n"
	const broken = "data: {\"text\":\"" + marker + "\"\n\n"
	const stopped = "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"" + marker + "\"}]}\n\n"
	const done = "data: [DONE]\n\n"
	const wrong = "event: " + marker + "\ndata: {\"choices\":[{\"delta\":{\"content\":\"" + marker + "\"}}]}\n\n"
	const terminal = "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"" + marker + "\",\"message\":\"" + marker + "\"}}\n\n"
	type bridge func(context.Context, http.ResponseWriter, *http.Response, string, string, string, *audit.StreamCapture, *pendingCapturer) StreamOutcome
	chat := func(ctx context.Context, w http.ResponseWriter, resp *http.Response, model, out, _ string, _ *audit.StreamCapture, _ *pendingCapturer) StreamOutcome {
		return StreamChat(ctx, w, resp, model, out, nil)
	}
	responses := func(ctx context.Context, w http.ResponseWriter, resp *http.Response, model, out, id string, capture *audit.StreamCapture, _ *pendingCapturer) StreamOutcome {
		return StreamResponsesSSE(ctx, w, resp, model, out, id, capture)
	}
	for _, tt := range []struct {
		name    string
		run     bridge
		input   string
		log     string
		readErr bool
	}{
		{"first", chat, broken, "malformed first SSE", false},
		{"mid", chat, first + broken + done, "malformed SSE frame detected mid-stream", false},
		{"in-band", chat, first + "data: {\"error\":{\"type\":\"" + marker + "\",\"code\":\"" + marker + "\"}}\n\n", "upstream in-band error", false},
		{"empty", chat, first + "data: {\"choices\":[],\"id\":\"" + marker + "\"}\n\n" + done, "dropping empty choices", false},
		{"early", chat, "data: {\"choices\":[{\"delta\":{}}],\"id\":\"" + marker + "\"}\n\n" + first + done, "early_empty_delta_detected", false},
		{"finish", chat, first + stopped, "benign non-compliant close", false},
		{"messages-mid", StreamOpenAIToAnthropicSSE, first + "data: {\"error\":{\"code\":\"" + marker + "\",\"message\":\"" + marker + "\"}}\n\n", "mid-stream JSON error", false},
		{"passthrough", StreamAnthropicPassthrough, terminal, "upstream terminal error event", false},
		{"messages-chat", StreamAnthropicSSEToOpenAI, terminal, "upstream terminal error event", false},
		{"messages-mismatch", StreamAnthropicSSEToOpenAI, wrong, "detected OpenAI-format data", false},
		{"responses-mismatch", StreamAnthropicSSEToResponses, wrong, "detected OpenAI-format data", false},
		{"responses-parse", StreamOpenAIToResponsesSSE, broken, "parse failed", false},
		{"responses-finish", StreamOpenAIToResponsesSSE, first + stopped, "benign non-compliant close", false},
		{"chat-read", chat, "", "stream first read failed", true},
		{"chat-read-mid", chat, first, "stream read error", true},
		{"responses-read", responses, "", "first-byte timeout", true},
		{"messages-read", StreamOpenAIToAnthropicSSE, "", "first-byte timeout", true},
		{"responses-chat-read", StreamOpenAIToResponsesSSE, "", "stream read error", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var normal StreamOutcome
			for _, local := range []bool{false, true} {
				ctx := frameDiagnosticContext(local)
				var body io.Reader = strings.NewReader(tt.input)
				if tt.readErr {
					body = io.MultiReader(body, iotest.ErrReader(errors.New(marker)))
				}
				upstream := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(body), Request: httptest.NewRequest("POST", "/", nil).WithContext(ctx)}
				w := httptest.NewRecorder()
				logs, restore := captureLogs(t)
				result := tt.run(ctx, w, upstream, "m", "m", "req", nil, nil)
				restore()
				hit := strings.Contains(logs.String(), marker)
				if !strings.Contains(logs.String(), tt.log) || hit == local {
					t.Errorf("local=%t marker=%t reason=%s event=%t", local, hit, result.Reason, strings.Contains(logs.String(), tt.log))
				}
				if tt.name == "first" && (!result.Resumable || result.Reason != "malformed_sse_frame" || w.Body.Len() != 0) {
					t.Error("broken first frame escaped the retry boundary")
				}
				if !local {
					normal = result
					continue
				}
				if normal.Reason != result.Reason || normal.Kind != result.Kind || normal.Resumable != result.Resumable || normal.Interrupted != result.Interrupted || normal.ChunkCount != result.ChunkCount {
					t.Error("local log policy changed stream semantics")
				}
			}
		})
	}
}

// Model text can also appear in a writer's error or recovered value. Fail
// on a real write or flush, including error responses after keepalive.
type echoingOutput struct {
	header http.Header
	op     string
	called int
}

func (w *echoingOutput) Header() http.Header { return w.header }
func (w *echoingOutput) WriteHeader(int)     {}
func (w *echoingOutput) Flush()              { _ = w.FlushError() }
func (w *echoingOutput) FlushError() error {
	switch w.op {
	case "flush":
		w.called++
		return errors.New("echo-fixture-1294")
	case "panic-flush":
		w.called++
		panic("echo-fixture-1294")
	}
	return nil
}
func (w *echoingOutput) Write(data []byte) (int, error) {
	switch w.op {
	case "write":
		w.called++
		return 0, errors.New("echo-fixture-1294")
	case "panic-write":
		w.called++
		panic("echo-fixture-1294")
	}
	return len(data), nil
}

func TestLocalInferenceStreamTransportDiagnostics(t *testing.T) {
	const first = "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n"
	for _, mode := range []string{"chat", "messages", "responses", "native", "warm"} {
		for _, op := range []string{"write", "panic-write", "flush", "panic-flush"} {
			if mode == "native" && strings.HasSuffix(op, "write") {
				continue
			}
			t.Run(mode+"/"+op, func(t *testing.T) {
				for _, local := range []bool{false, true} {
					ctx := frameDiagnosticContext(local)
					w := &echoingOutput{header: make(http.Header), op: op}
					resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(first)), Request: httptest.NewRequest("POST", "/", nil).WithContext(ctx)}
					logs, restore := captureLogs(t)
					switch mode {
					case "chat":
						StreamChat(ctx, w, resp, "m", "m", nil)
					case "messages":
						StreamOpenAIToAnthropicSSE(ctx, w, resp, "m", "m", "fixture", nil, nil)
					case "responses":
						StreamOpenAIToResponsesSSE(ctx, w, resp, "m", "m", "fixture", nil, nil)
					case "native":
						StreamNativeResponsesSSE(ctx, w, resp, "fixture", nil, nil)
					case "warm":
						writePrewarmedStreamError(ctx, w, "example", "server_error", "upstream_error")
					}
					restore()
					hit := strings.Contains(logs.String(), "echo-fixture-1294")
					diagnosed := strings.Contains(logs.String(), "level=WARN") || strings.Contains(logs.String(), "level=ERROR")
					if w.called == 0 || hit == local || !diagnosed {
						t.Errorf("local=%t marker=%t calls=%d", local, hit, w.called)
					}
				}
			})
		}
	}
}

// Fail in the bridge's error classification after a content block has
// already crossed the commit gate. The terminal must be rendered only once.
type localFramePanic string

func (e localFramePanic) Error() string { return "fixture read failure" }
func (e localFramePanic) Is(target error) bool {
	if target == context.DeadlineExceeded {
		panic(string(e))
	}
	return false
}

func TestLocalInferenceStreamPanicAfterCommit(t *testing.T) {
	const marker = "fixture-partial-914"
	const prefix = "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"visible\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"
	for _, local := range []bool{false, true} {
		ctx := frameDiagnosticContext(local)
		reader := io.MultiReader(strings.NewReader(prefix), iotest.ErrReader(localFramePanic(marker)))
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(reader), Request: httptest.NewRequest("POST", "/", nil).WithContext(ctx)}
		w := httptest.NewRecorder()
		logs, restore := captureLogs(t)
		out := StreamAnthropicSSEToOpenAI(ctx, w, resp, "m", "m", "fixture", nil, nil)
		restore()
		wire := w.Body.String()
		if !out.Interrupted || !out.TerminalRendered || out.Reason != "stream_panic" || !strings.Contains(wire, "visible") || strings.Count(wire, "[DONE]") != 1 || strings.Count(wire, "stream_panic") != 1 {
			t.Fatalf("unexpected terminal for local=%t reason=%s committed=%t done=%d", local, out.Reason, out.TerminalRendered, strings.Count(wire, "[DONE]"))
		}
		if strings.Contains(wire, marker) == local || strings.Contains(logs.String(), marker) == local || local && !strings.Contains(wire, "internal stream error") {
			t.Errorf("local=%t wire marker=%t log marker=%t", local, strings.Contains(wire, marker), strings.Contains(logs.String(), marker))
		}
	}
}
