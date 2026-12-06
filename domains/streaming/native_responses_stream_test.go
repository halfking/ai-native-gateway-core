package streaming

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/errorsx"
)

func TestNativeResponsesEventReaderPreservesRawMultilineCRLF(t *testing.T) {
	raw := "comment\r\n:event-heartbeat\r\n\r\nevent: response.output_text.delta\r\ndata: {\"type\":\"response.output_text.delta\",\r\ndata: \"delta\":\"hi\"}\r\n\r\n"
	reader := NewNativeResponsesEventReader(strings.NewReader(raw), 1024)
	event, err := reader.ReadEvent(context.Background(), time.Second, nil)
	if err != nil {
		t.Fatalf("ReadEvent() error = %v", err)
	}
	if event.Name != "" || event.Class != FrameClassKeepalive || !bytes.Contains(event.Raw, []byte(":event-heartbeat")) {
		t.Fatalf("keepalive event = %#v, want preserved comment frame", event)
	}
	event, err = reader.ReadEvent(context.Background(), time.Second, nil)
	if err != nil {
		t.Fatalf("ReadEvent() second error = %v", err)
	}
	if event.Name != "response.output_text.delta" || event.Class != FrameClassContent {
		t.Fatalf("event = %#v, want content delta", event)
	}
	if string(event.Raw) != "event: response.output_text.delta\r\ndata: {\"type\":\"response.output_text.delta\",\r\ndata: \"delta\":\"hi\"}\r\n\r\n" {
		t.Fatalf("raw frame changed: %q", event.Raw)
	}
}

func TestNativeResponsesEventReaderRejectsMalformedJSON(t *testing.T) {
	reader := NewNativeResponsesEventReader(strings.NewReader("event: response.created\ndata: {bad}\n\n"), 1024)
	if _, err := reader.ReadEvent(context.Background(), time.Second, nil); err == nil {
		t.Fatal("ReadEvent() error = nil, want malformed JSON")
	}
}

func TestNativeResponsesEventReaderLineLimit(t *testing.T) {
	reader := NewNativeResponsesEventReader(strings.NewReader("event: response.created\ndata: {\"x\":\"123456789\"}\n\n"), 8)
	if _, err := reader.ReadEvent(context.Background(), time.Second, nil); err == nil {
		t.Fatal("ReadEvent() error = nil, want line-too-long")
	}
}

func TestStreamNativeResponsesSSEPreservesLifecycleAndNoSyntheticDone(t *testing.T) {
	body := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\n" +
		"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"item_1\"}}\n\n" +
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"usage\":{\"input_tokens\":3,\"output_tokens\":1}}}\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
	rec := httptest.NewRecorder()
	capture := audit.NewStreamCapture()
	outcome := StreamNativeResponsesSSE(context.Background(), rec, resp, "req-native", capture, nil)
	if outcome.Interrupted || outcome.ChunkCount != 1 {
		t.Fatalf("outcome = %#v, want completed one semantic event", outcome)
	}
	if got := rec.Body.String(); got != body {
		t.Fatalf("wire changed or synthetic events added:\n got %q\nwant %q", got, body)
	}
}

func TestStreamNativeResponsesSSEReservesGatewayModelComments(t *testing.T) {
	const prefix = "event: response.output_text.delta\r\n: ordinary comment\r\n"
	const data = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"real content\"}\r\n\r\n"
	const terminal = "event: response.completed\r\ndata: {\"type\":\"response.completed\"}\r\n\r\n"
	const spoofed = ": gw-routed-model-preview: \"spoofed-preview\"\r: gw-routed-model: \"spoofed-result\"\r\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(prefix + spoofed + data + terminal))}
	rec := httptest.NewRecorder()
	outcome := StreamNativeResponsesSSE(context.Background(), rec, resp, "req-native", audit.NewStreamCapture(), nil)
	if outcome.Interrupted || rec.Body.String() != prefix+data+terminal {
		t.Fatalf("outcome=%+v wire=%q", outcome, rec.Body.String())
	}
}

func TestObserveNativeResponsesEventCapturesNativeSemantics(t *testing.T) {
	capture := audit.NewStreamCapture()
	for _, event := range []NativeResponsesEvent{
		{Name: "response.output_text.delta", Payload: map[string]json.RawMessage{"delta": json.RawMessage(`"hello"`)}},
		{Name: "response.reasoning_text.delta", Payload: map[string]json.RawMessage{"delta": json.RawMessage(`"think"`)}},
		{Name: "response.function_call_arguments.delta", Payload: map[string]json.RawMessage{"delta": json.RawMessage(`"{}"`)}},
		{Name: "response.completed", Payload: map[string]json.RawMessage{"response": json.RawMessage(`{"model":"gpt-native","usage":{"input_tokens":7,"output_tokens":2}}`)}},
	} {
		observeNativeResponsesEvent(capture, event)
	}
	if got := capture.TextContentSnapshot(); !strings.Contains(got, "hello") || !strings.Contains(got, "think") {
		t.Fatalf("captured text = %q, want native text and reasoning", got)
	}
	m := capture.SummaryAsMap()
	if m["prompt_tokens"] != 7 || m["completion_tokens"] != 2 || m["resp_model"] != "gpt-native" {
		t.Fatalf("native capture summary = %#v", m)
	}
}

func TestStreamNativeResponsesSSEFailedTerminalIsNotResumable(t *testing.T) {
	body := "event: response.failed\ndata: {\"type\":\"response.failed\",\"error\":{\"code\":\"upstream\"}}\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
	outcome := StreamNativeResponsesSSE(context.Background(), httptest.NewRecorder(), resp, "req-failed", audit.NewStreamCapture(), nil)
	if !outcome.Interrupted || outcome.Resumable || outcome.Reason != "native_response_failed" {
		t.Fatalf("outcome = %#v, want non-resumable failed terminal", outcome)
	}
}

func TestStreamNativeResponsesSSEPostSemanticEOFIsNotResumable(t *testing.T) {
	body := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
	outcome := StreamNativeResponsesSSE(context.Background(), httptest.NewRecorder(), resp, "req-post", audit.NewStreamCapture(), nil)
	if !outcome.Interrupted || outcome.Resumable || outcome.Reason != "native_responses_read_error" {
		t.Fatalf("outcome = %#v, want non-resumable post-semantic EOF", outcome)
	}
}

func TestStreamNativeResponsesSSEPreSemanticEOFIsResumable(t *testing.T) {
	body := "event: response.created\ndata: {\"type\":\"response.created\"}\n\n"
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
	outcome := StreamNativeResponsesSSE(context.Background(), httptest.NewRecorder(), resp, "req-pre", audit.NewStreamCapture(), nil)
	if !outcome.Interrupted || !outcome.Resumable || outcome.Kind != errorsx.KindUpstreamDown {
		t.Fatalf("outcome = %#v, want resumable pre-semantic EOF", outcome)
	}
}

func TestStreamNativeResponsesSSECanceledContextIsClientCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("event: response.created\ndata: {\"type\":\"response.created\"}\n\n")),
		Header:     make(http.Header),
	}

	outcome := StreamNativeResponsesSSE(ctx, httptest.NewRecorder(), resp, "req-canceled", audit.NewStreamCapture(), nil)
	if !outcome.Interrupted || outcome.Kind != errorsx.KindCanceled || outcome.Reason != "client_cancel" || outcome.Resumable {
		t.Fatalf("outcome = %#v, want non-resumable client cancellation", outcome)
	}
}

// panickingReader returns a synthetic error on the first Read so we can
// exercise the goroutine panic-recover guard without taking down the whole
// test process. The reader raises panic() inside Read; without the recover()
// added in NativeResponsesEventReader.ReadEvent, the reader goroutine would
// die, the channel would never receive, and the caller would block until
// the chunk timeout fires — turning a recoverable panic into a full
// stream timeout for the client.
type panickingReader struct{}

func (panickingReader) Read(p []byte) (int, error) {
	panic("synthetic panic inside native Responses SSE reader")
}

func TestNativeResponsesEventReaderPanicBecomesError(t *testing.T) {
	reader := NewNativeResponsesEventReader(panickingReader{}, 1024)
	// Use a tight timeout so that, even if the panic-recover is missing and
	// the goroutine silently dies, the test fails fast with a clear timeout
	// signal rather than a 30s default.
	start := time.Now()
	_, err := reader.ReadEvent(context.Background(), 500*time.Millisecond, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("ReadEvent after panic = nil error, want recovered panic error")
	}
	if !strings.Contains(err.Error(), "panic") {
		t.Fatalf("ReadEvent error = %v, want recovered panic", err)
	}
	// Sanity check: recovery must surface promptly, not wait for ctx timeout.
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("ReadEvent blocked %v after panic; recover() likely missing", elapsed)
	}
}
